// Package websocket owns all realtime state; services reach it via Hub.
//
// A type's methods live in its file:
//
//	hub.go     Hub
//	room.go    Room (commands, ownership, elections, presence, snapshots), roomMgr
//	conn.go    Conn, connMgr (connections by id and user)
//	upload.go  batch, item, attempt, ItemUpload, fileJanitor
//
// Method-free: message.go (wire protocol), command.go (command table),
// provider.go (wire ProviderSet).
package websocket

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"file_fire/internal/config"
	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/middleware"
	"file_fire/internal/model"
	"file_fire/internal/repo"
	"file_fire/internal/storage"

	ws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	maxDeviceIDLen = 64
	readLimit      = 256 << 10
	pingInterval   = 30 * time.Second
	pongTimeout    = 10 * time.Second
	writeTimeout   = 10 * time.Second
)

// Options are test seams; zero values use real time and crypto/rand.
type Options struct {
	Now    func() time.Time
	Pick   func(n int) int // uniform index in [0,n)
	Logger *slog.Logger
	// NoTimers disables precise deadline timers so tests drive time via CheckRoom/Sweep.
	NoTimers bool
	// AfterPublishRename runs after an upload's file is renamed into place and
	// before its database commit (crash/race tests only).
	AfterPublishRename func()
}

// Hub owns the realtime state of rooms and connections.
//
// Lock order: Room.mu → manager mu → Conn.mu. No room lock while holding a
// later one or open rows.
type Hub struct {
	cfg   config.Config
	repo  *repo.Repos
	files *storage.Files
	now   func() time.Time
	log   *slog.Logger

	noTimers bool

	rooms   *roomMgr
	conns   *connMgr
	janitor *fileJanitor

	ready     atomic.Bool
	stopping  atomic.Bool
	stopOnce  sync.Once
	closeOnce sync.Once
}

// New runs startup recovery over the repositories and files. The caller owns
// (and closes) both; the hub is not ready until Start.
func NewHub(cfg config.Config, repos *repo.Repos, files *storage.Files, opt Options) (*Hub, error) {
	h := &Hub{
		cfg: cfg, repo: repos, files: files,
		now:      opt.Now,
		log:      opt.Logger,
		noTimers: opt.NoTimers,
		conns:    newConnMgr(),
	}
	if h.now == nil {
		h.now = time.Now
	}
	if h.log == nil {
		h.log = slog.Default()
	}
	h.rooms = newRoomMgr(h, opt.Pick)
	h.janitor = newFileJanitor(files, h.log)
	if err := h.recover(); err != nil {
		return nil, err
	}
	return h, nil
}

// recover 恢复在线状态、选举和文件，并按配置检查到期状态。
func (h *Hub) recover() error {
	// 启动恢复独立于请求生命周期。
	ctx := context.Background()

	now := h.now()
	err := h.repo.Room.Transaction(ctx, func(tx *gorm.DB) error {
		if err := h.repo.Member.SetLiveRoomsOfflineWithTx(ctx, tx, now); err != nil {
			return err
		}
		if err := h.repo.Room.SetLiveOwnersOfflineWithTx(ctx, tx, now); err != nil {
			return err
		}
		return h.repo.Election.ResetAllWithTx(ctx, tx)
	})
	if err != nil {
		return fmt.Errorf("recovery: %w", err)
	}
	members, err := h.repo.Member.InLiveRooms(ctx)
	if err != nil {
		return fmt.Errorf("recovery: %w", err)
	}
	for _, member := range members {
		h.rooms.get(member.RoomID).graceUntil[member.UserID] = now.Add(h.cfg.MemberGracePeriod)
	}
	rooms, err := h.repo.Room.All(ctx)
	if err != nil {
		return fmt.Errorf("recovery: %w", err)
	}
	status := map[string]string{}
	for _, room := range rooms {
		status[room.ID] = room.Status
	}
	if err := h.reconcileFiles(ctx, status); err != nil {
		return err
	}
	for id, roomStatus := range status {
		if roomStatus == model.RoomDestroying {
			h.rooms.get(id).cleanup() // failures are logged and retried by the sweeper
		} else {
			h.CheckRoom(ctx, id)
		}
	}
	return nil
}

// reconcileFiles makes disk match rows after a crash. A missing or resized
// referenced file aborts startup rather than serve corrupt data.
func (h *Hub) reconcileFiles(ctx context.Context, status map[string]string) error {
	all, err := h.repo.Attachment.All(ctx)
	if err != nil {
		return err
	}
	atts := map[string]model.Attachment{} // "room/id" → attachment
	for _, attachment := range all {
		atts[storage.AttachmentPath(attachment.RoomID, attachment.ID)] = attachment
	}
	live := func(room string) bool {
		roomStatus, ok := status[room]
		return ok && roomStatus != model.RoomDestroying
	}
	root := h.files.Rooms.FS()
	dirs, err := fs.ReadDir(root, ".")
	if err != nil {
		return fmt.Errorf("recovery: list rooms: %w", err)
	}
	for _, d := range dirs {
		if !d.IsDir() || !live(d.Name()) {
			if !d.IsDir() || status[d.Name()] != model.RoomDestroying {
				if err := h.files.RemoveRoom(d.Name()); err != nil {
					return fmt.Errorf("recovery: remove orphan %s: %w", d.Name(), err)
				}
			}
			continue
		}
		files, err := fs.ReadDir(root, d.Name())
		if err != nil {
			return err
		}
		for _, f := range files {
			p := d.Name() + "/" + f.Name()
			if _, ok := atts[p]; ok && f.Type().IsRegular() {
				continue
			}
			if err := h.files.Rooms.RemoveAll(p); err != nil {
				return fmt.Errorf("recovery: remove orphan file: %w", err)
			}
			h.log.Info("removed orphan upload file", "room_id", d.Name())
		}
	}
	for p, attachment := range atts {
		if !live(attachment.RoomID) {
			continue
		}
		fi, err := h.files.Rooms.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() != attachment.SizeBytes {
			return fmt.Errorf("recovery: attachment file missing or damaged (room %s); restore data before starting", attachment.RoomID)
		}
	}
	return h.repo.Room.ReconcileUsedBytes(ctx)
}

// Start marks the hub ready; the application runs maintenance separately.
func (h *Hub) Start() { h.ready.Store(true) }

func (h *Hub) Ready() bool { return h.ready.Load() && !h.stopping.Load() }

func (h *Hub) Config() config.Config { return h.cfg }

func (h *Hub) Now() time.Time { return h.now() }

// MessageTime is now at the stored (millisecond) precision, so acks match history.
func (h *Hub) MessageTime() time.Time { return h.now().UTC().Truncate(time.Millisecond) }

// User returns the user, or unauthenticated when it no longer exists.
func (h *Hub) User(ctx context.Context, userID string) (dto.User, error) {
	user, err := h.repo.User.ByID(ctx, userID)
	if err != nil {
		return dto.User{}, err
	}
	if user == nil {
		return dto.User{}, apperr.Err(apperr.ApiErrCodeUnauthenticated, "身份无效")
	}
	return dto.User{UserID: user.ID, Nickname: user.Nickname}, nil
}

// Stop refuses new work, closes realtime connections and cancels transfers.
// HTTP handlers may still be finishing; call Close after the server stops.
func (h *Hub) Stop() {
	h.stopOnce.Do(func() {
		h.stopping.Store(true)
		for _, c := range h.conns.all() {
			h.Disconnect(c)
		}
		for _, rt := range h.rooms.all() {
			rt.mu.Lock()
			rt.cancelAll()
			rt.mu.Unlock()
		}
	})
}

// Close stops the hub and waits for upload writers;
// the caller must also stop maintenance before closing the database and files.
func (h *Hub) Close() {
	h.Stop()
	h.closeOnce.Do(func() {
		for _, rt := range h.rooms.all() {
			rt.writers.Wait()
		}
	})
}

// Handler serves GET /ws behind NoStore, RequireOrigin and RequireUser, so a
// refused handshake answers like any API error.
func (h *Hub) Handler(c *gin.Context) {
	wsConn, err := ws.Accept(c.Writer, c.Request, &ws.AcceptOptions{InsecureSkipVerify: true, CompressionMode: ws.CompressionDisabled})
	if err != nil {
		return
	}
	wsConn.SetReadLimit(readLimit)
	conn, err := h.Connect(c.Request.Context(), middleware.UserOf(c).UserID)
	if err != nil {
		_ = wsConn.Close(ws.StatusTryAgainLater, "not ready")
		return
	}
	h.serve(c.Request.Context(), wsConn, conn)
}

func (h *Hub) serve(parent context.Context, wsConn *ws.Conn, conn *Conn) {
	ctx, cancel := context.WithCancel(parent)
	defer func() {
		cancel()
		h.Disconnect(conn)
		_ = wsConn.CloseNow()
	}()
	go func() { // single writer: events leave in queue (commit) order
		defer cancel()
		for {
			select {
			case msg := <-conn.Out():
				wsCtx, wsCancel := context.WithTimeout(ctx, writeTimeout)
				err := wsConn.Write(wsCtx, ws.MessageText, msg)
				wsCancel()
				if err != nil {
					return
				}
			case <-conn.Done():
				_ = wsConn.Close(ws.StatusPolicyViolation, "connection closed by server")
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		t := time.NewTicker(pingInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				pingCtx, pingCancel := context.WithTimeout(ctx, pongTimeout)
				err := wsConn.Ping(pingCtx)
				pingCancel()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	for {
		typ, data, err := wsConn.Read(ctx)
		if err != nil {
			return
		}
		if typ != ws.MessageText {
			continue
		}
		h.Dispatch(ctx, conn, data)
	}
}

// Connect registers a page. connection.ready carries the connection id the
// page must quote when it uploads over HTTP.
func (h *Hub) Connect(ctx context.Context, userID string) (*Conn, error) {
	if !h.Ready() {
		return nil, apperr.Err(apperr.ApiErrCodeStorageUnavailable, "服务未就绪")
	}
	user, err := h.User(ctx, userID)
	if err != nil {
		return nil, err
	}
	id := model.NewID()
	ready, err := event(EvtConnectionReady, "", "", ReadyPayload{ConnectionID: id, User: user})
	if err != nil {
		return nil, err
	}
	c := &Conn{ID: id, UserID: userID, out: make(chan []byte, outQueueSize), done: make(chan struct{}), rooms: map[string]struct{}{}}
	h.conns.add(c)
	h.send(c, ready)
	return c, nil
}

// Disconnect removes the connection from all rooms (idempotent).
func (h *Hub) Disconnect(conn *Conn) {
	// 断线清理不能随连接取消。
	ctx := context.Background()

	conn.mu.Lock()
	if conn.closed {
		conn.mu.Unlock()
		return
	}
	conn.closed = true
	rooms := make([]string, 0, len(conn.rooms))
	for id := range conn.rooms {
		rooms = append(rooms, id)
	}
	conn.mu.Unlock()
	conn.closeDone()

	h.conns.remove(conn)

	for _, id := range rooms {
		rt := h.rooms.get(id)
		rt.mu.Lock()
		rt.dropConnLocked(ctx, conn)
		if !h.stopping.Load() {
			rt.broadcastSnapshot(ctx)
		}
		rt.mu.Unlock()
	}
}

// kill closes a slow connection. Cleanup runs outside the caller's locks.
func (h *Hub) kill(conn *Conn) {
	conn.closeDone()
	go h.Disconnect(conn)
}

// schedule runs CheckRoom for roomID at (or shortly after) at. Callbacks are
// harmless when stale: CheckRoom re-evaluates the current persisted state.
func (h *Hub) schedule(roomID string, at time.Time) {
	if h.noTimers {
		return
	}
	d := max(at.Sub(h.now()), 0) + 50*time.Millisecond
	time.AfterFunc(d, func() {
		if !h.stopping.Load() {
			// 定时检查独立于请求生命周期。
			h.CheckRoom(context.Background(), roomID)
		}
	})
}

// RunMaintenance checks room deadlines and retries cleanup until ctx is canceled.
// The application owns its goroutine and must wait for it before closing storage.
func (h *Hub) RunMaintenance(ctx context.Context, interval time.Duration) {
	if h.noTimers {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.Sweep(ctx)
		}
	}
}

// Sweep is the safety net for what precise timers miss: they are not
// rescheduled after a restart or a failed write, and bans have none.
func (h *Hub) Sweep(ctx context.Context) {
	if err := h.repo.Ban.DeleteExpired(ctx, h.now()); err != nil {
		h.log.Error("ban sweep failed", "err", err)
	}
	h.janitor.retry()
	rooms, err := h.repo.Room.All(ctx)
	if err != nil {
		h.log.Error("sweep failed", "err", err)
		return
	}
	for _, room := range rooms {
		if room.Status == model.RoomDestroying {
			h.rooms.get(room.ID).cleanup()
		} else {
			h.CheckRoom(ctx, room.ID)
		}
	}
	for _, rt := range h.rooms.all() {
		rt.mu.Lock()
		retry := rt.destroying && !rt.cleaning
		for id, uploadBatch := range rt.batches {
			if !uploadBatch.active && time.Since(uploadBatch.finishedAt) > finishedBatchTTL {
				delete(rt.batches, id)
			}
		}
		rt.mu.Unlock()
		if retry {
			rt.cleanup()
		}
	}
}

// CheckRoom asks the room to apply any deadlines that are due.
func (h *Hub) CheckRoom(ctx context.Context, roomID string) {
	h.rooms.get(roomID).checkDeadlines(ctx)
}

// Event delivery to pages and users.

// encode builds a fan-out event. The change is already committed, so a failure
// is logged and nil returned (send skips it); clients catch up via snapshot.
func (h *Hub) encode(typ, roomID string, payload any) []byte {
	msg, err := event(typ, roomID, "", payload)
	if err != nil {
		h.log.Error("event encode failed", "type", typ, "room_id", roomID, "err", err)
	}
	return msg
}

// send never blocks: a full queue closes the connection and the client
// refills from history.
func (h *Hub) send(conn *Conn, msg []byte) {
	if msg == nil {
		return
	}
	select {
	case <-conn.done:
		return
	default:
	}
	select {
	case conn.out <- msg:
	default:
		h.kill(conn)
	}
}

func (h *Hub) sendUser(userID string, msg []byte) {
	for _, c := range h.conns.ofUser(userID) {
		h.send(c, msg)
	}
}

// roomsChanged tells every connection of the users to refetch GET /api/rooms.
func (h *Hub) roomsChanged(userIDs ...string) {
	msg := h.encode(EvtRoomsChanged, "", struct{}{})
	for _, userID := range slices.Compact(slices.Sorted(slices.Values(userIDs))) {
		h.sendUser(userID, msg)
	}
}

// OnlineCount counts members shown online (connected or within grace).
// It never changes presence.
func (h *Hub) OnlineCount(ctx context.Context, roomID string) (int, error) {
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	members, err := h.repo.Member.List(ctx, rt.id)
	n := 0
	for _, member := range members {
		if rt.displayOnline(member) {
			n++
		}
	}
	return n, err
}

// Access: room expiry, invitations, device hash.

// Expired reports whether an empty room has outlived its retention.
func (h *Hub) Expired(emptySince sql.NullTime) bool {
	return emptySince.Valid && !h.now().Before(emptySince.Time.Add(h.cfg.EmptyRetention))
}

// WithMember runs fn under the room lock after the membership check; fn may be
// nil and must not block.
func (h *Hub) WithMember(ctx context.Context, roomID, userID string, fn func(rt *Room) error) error {
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireMember(ctx, userID); err != nil {
		return err
	}
	if fn == nil {
		return nil
	}
	return fn(rt)
}

// newInvite stores a fresh one-time invitation and returns its URL; the
// plaintext secret leaves only in that URL and is never stored.
func (h *Hub) newInvite(ctx context.Context, tx *gorm.DB, roomID, userID string) (string, error) {
	secret := model.NewSecret()
	if err := h.repo.Invitation.CreateWithTx(ctx, tx, &model.Invitation{Base: model.Base{ID: model.NewID(), CreatedAt: h.now()}, RoomID: roomID, SecretHash: model.HashSecret(secret), CreatedBy: userID}); err != nil {
		return "", err
	}
	return h.cfg.InviteURL(roomID, secret), nil
}

// CreateInvite issues another independent invitation (members only); used by
// POST /api/room/:id/invite.
func (h *Hub) CreateInvite(ctx context.Context, userID, roomID string) (url string, err error) {
	err = h.WithMember(ctx, roomID, userID, func(*Room) error {
		url, err = h.newInvite(ctx, h.repo.Invitation.GetDB(ctx), roomID, userID)
		return err
	})
	return url, err
}

// deviceHash validates the browser's random device id (kept in localStorage)
// and returns its HMAC-SHA256, so the raw id is never stored.
func (h *Hub) deviceHash(deviceID string) (string, error) {
	if deviceID == "" || len(deviceID) > maxDeviceIDLen {
		return "", apperr.ErrInvalid("设备信息无效")
	}
	mac := hmac.New(sha256.New, h.files.DeviceKey)
	mac.Write([]byte(deviceID))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// Commands. The operator is always the connection's user; the command table
// and payload validation are in command.go.

// Dispatch validates the envelope and runs one command; failures are
// answered with command.error carrying the same request_id.
func (h *Hub) Dispatch(ctx context.Context, conn *Conn, data []byte) {
	var env dto.Envelope
	err := json.Unmarshal(data, &env)
	cmd := Cmd{Conn: conn, RequestID: env.RequestID}
	c, known := commands[env.Type]
	switch {
	case err != nil, env.V != 1, len(env.RequestID) < 1, len(env.RequestID) > 128, !known:
		err = invalid()
	case c.needsRoom && env.RoomID == "":
		err = invalid()
	case env.Payload == nil:
		err = invalid()
	default:
		err = c.run(ctx, h, cmd, env.RoomID, env.Payload)
	}
	if err != nil {
		h.replyError(cmd, env.RoomID, err)
	}
}

// replyError queues command.error for a failed command.
func (h *Hub) replyError(cmd Cmd, roomID string, err error) {
	msg, encErr := event(EvtCommandError, roomID, cmd.RequestID, apperr.ForClient(err))
	if encErr != nil {
		h.log.Error("event encode failed", "type", EvtCommandError, "room_id", roomID, "err", encErr)
		return
	}
	h.send(cmd.Conn, msg)
}

// ack queues command.ack; if it cannot be encoded the caller still gets an
// answer for its request_id, as command.error.
func (h *Hub) ack(cmd Cmd, roomID string, payload any) {
	msg, err := event(EvtCommandAck, roomID, cmd.RequestID, payload)
	if err != nil {
		h.replyError(cmd, roomID, err)
		return
	}
	h.send(cmd.Conn, msg)
}

// rename changes the nickname; history reads resolve the current sender name.
func (h *Hub) rename(ctx context.Context, cmd Cmd, nickname string) error {
	n, err := validNickname(nickname)
	if err != nil {
		return err
	}
	userID := cmd.Conn.UserID
	if err := h.repo.User.SetNickname(ctx, userID, n); err != nil {
		return err
	}
	payload := dto.User{UserID: userID, Nickname: n}
	h.ack(cmd, "", payload)
	h.sendUser(userID, h.encode(EvtUserRenamed, "", payload))
	rooms, err := h.repo.Member.RoomIDs(ctx, userID)
	if err != nil {
		return nil // rename itself succeeded; snapshots refresh on next change
	}
	for _, id := range rooms {
		rt := h.rooms.get(id)
		rt.mu.Lock()
		rt.broadcastSnapshot(ctx)
		rt.mu.Unlock()
	}
	return nil
}

// Upload batches. Bytes stream over HTTP; batch state lives here so leave,
// kick and destroy can stop streams.

// CreateBatch takes the user's upload lock for one page; replaying the same
// submission returns the original batch. prepare runs under the room lock so
// earlier results cannot change meanwhile.
func (h *Hub) CreateBatch(ctx context.Context, userID, roomID string, req dto.BatchRequest, prepare func() ([]dto.UploadItem, error)) (dto.UploadBatch, bool, error) {
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireMember(ctx, userID); err != nil {
		return dto.UploadBatch{}, false, err
	}
	conn := h.conns.get(req.ConnectionID)
	if conn == nil || conn.UserID != userID {
		return dto.UploadBatch{}, false, apperr.Err(apperr.ApiErrCodeInvalidConnection, "连接无效")
	}
	if !conn.subscribed(roomID) {
		return dto.UploadBatch{}, false, apperr.Err(apperr.ApiErrCodeInvalidConnection, "连接未进入该会话")
	}
	for _, uploadBatch := range rt.batches {
		if uploadBatch.conn == conn && uploadBatch.submissionID == req.SubmissionID {
			return uploadBatch.wire(), false, nil
		}
	}
	if rt.active[userID] != nil {
		return dto.UploadBatch{}, false, apperr.Err(apperr.ApiErrCodeUploadBusy, "本身份正在该会话发送附件")
	}
	items, err := prepare()
	if err != nil {
		return dto.UploadBatch{}, false, err
	}
	uploadBatch := &batch{id: model.NewID(), userID: userID, submissionID: req.SubmissionID, conn: conn, active: true}
	for _, uploadItem := range items {
		uploadBatch.items = append(uploadBatch.items, &item{UploadItem: uploadItem})
	}
	rt.batches[uploadBatch.id] = uploadBatch
	rt.active[userID] = uploadBatch
	rt.broadcastSnapshot(ctx)
	return uploadBatch.wire(), true, nil
}

// GetBatch returns the batch state, used when an item result is uncertain.
func (h *Hub) GetBatch(ctx context.Context, userID, roomID, batchID string) (dto.UploadBatch, error) {
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	uploadBatch, err := rt.findBatch(ctx, userID, batchID)
	if err != nil {
		return dto.UploadBatch{}, err
	}
	return uploadBatch.wire(), nil
}

// CompleteBatch ends the batch and releases the lock (idempotent).
func (h *Hub) CompleteBatch(ctx context.Context, userID, roomID, batchID string) error {
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	uploadBatch, err := rt.findBatch(ctx, userID, batchID)
	if err != nil {
		return err
	}
	if uploadBatch.active {
		uploadBatch.cancel(rt, apperr.ErrInvalid("批次已结束"))
		rt.broadcastSnapshot(ctx)
	}
	return nil
}

// BeginItem 校验上传约束，成功项通过 done 返回。
func (h *Hub) BeginItem(ctx context.Context, userID string, req dto.PutItemRequest, declared int64) (upload *ItemUpload, done *dto.UploadItem, err error) {
	rt := h.rooms.get(req.RoomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	uploadBatch, err := rt.findBatch(ctx, userID, req.BatchID)
	if err != nil {
		return nil, nil, err
	}
	idx := -1
	for i, uploadItem := range uploadBatch.items {
		if uploadItem.UploadID == req.UploadID {
			idx = i
		}
	}
	if idx < 0 {
		return nil, nil, apperr.Err(apperr.ApiErrCodeUploadBatchNotFound, "上传项不存在")
	}
	uploadItem := uploadBatch.items[idx]
	if uploadItem.Status == dto.ItemSucceeded {
		return nil, new(uploadItem.UploadItem), nil
	}
	if !uploadBatch.active {
		return nil, nil, apperr.Err(apperr.ApiErrCodeUploadBatchNotFound, "上传批次已结束")
	}
	if uploadItem.Status == dto.ItemUploading {
		return nil, nil, apperr.Err(apperr.ApiErrCodeUploadItemBusy, "该附件正在上传")
	}
	for j, other := range uploadBatch.items {
		if (j < idx && (other.Status == dto.ItemPending || other.Status == dto.ItemUploading)) || (j > idx && other.started) {
			return nil, nil, apperr.Err(apperr.ApiErrCodeUploadOutOfOrder, "请按顺序上传")
		}
	}
	if !uploadBatch.conn.subscribed(req.RoomID) {
		return nil, nil, apperr.Err(apperr.ApiErrCodeInvalidConnection, "上传页面已断开")
	}
	room, err := h.repo.Room.Get(ctx, req.RoomID)
	if err != nil || room == nil {
		return nil, nil, apperr.Err(apperr.ApiErrCodeStorageUnavailable, "存储暂时不可用")
	}
	streamCtx, cancel := context.WithCancel(ctx)
	attempt := &attempt{size: uploadItem.SizeBytes, cancel: cancel}
	fail := func(reserveErr *apperr.APIError) (*ItemUpload, *dto.UploadItem, error) {
		cancel()
		uploadItem.started = true
		uploadItem.Status, uploadItem.Error, uploadItem.Message = dto.ItemFailed, reserveErr, nil
		return nil, nil, reserveErr
	}
	if declared >= 0 && declared != uploadItem.SizeBytes {
		return fail(apperr.ErrInvalid("文件大小与声明不符"))
	}
	if reserveErr := rt.reserveLocked(room, attempt); reserveErr != nil {
		return fail(reserveErr)
	}
	uploadItem.started, uploadItem.att = true, attempt
	uploadItem.Status, uploadItem.Error = dto.ItemUploading, nil
	rt.writers.Add(1)
	return &ItemUpload{h: h, rt: rt, b: uploadBatch, it: uploadItem, a: attempt, UserID: userID, RoomID: req.RoomID, Ctx: streamCtx,
		Name: uploadItem.Name, ClientMessageID: uploadItem.ClientMessageID, SubmissionID: uploadBatch.submissionID, Size: uploadItem.SizeBytes}, nil, nil
}

// Discard removes a file that ended up unreferenced; a failed removal is
// retried by the sweeper.
func (h *Hub) Discard(path string) {
	h.janitor.discard(path)
}

// createRoom allocates a runtime and forwards the creation request.
func (h *Hub) createRoom(ctx context.Context, cmd Cmd) error {
	return h.rooms.get(model.NewID()).create(ctx, cmd)
}
