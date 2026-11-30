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
)

// Options are test seams; zero values use real time and crypto/rand.
type Options struct {
	Now    func() time.Time
	Pick   func(n int) (int, error) // uniform index in [0,n)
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
func (hub *Hub) recover() error {
	// 启动恢复独立于请求生命周期。
	ctx := context.Background()

	now := hub.now()
	err := hub.repo.Room.Transaction(ctx, func(tx *gorm.DB) error {
		if err := hub.repo.Member.SetLiveRoomsOfflineWithTx(ctx, tx, now); err != nil {
			return err
		}
		if err := hub.repo.Room.SetLiveOwnersOfflineWithTx(ctx, tx, now); err != nil {
			return err
		}
		return hub.repo.Election.ResetAllWithTx(ctx, tx)
	})
	if err != nil {
		return fmt.Errorf("recovery: %w", err)
	}
	members, err := hub.repo.Member.InLiveRooms(ctx)
	if err != nil {
		return fmt.Errorf("recovery: %w", err)
	}
	for _, member := range members {
		hub.rooms.get(member.RoomID).graceUntil[member.UserID] = now.Add(hub.cfg.MemberGracePeriod)
	}
	rooms, err := hub.repo.Room.All(ctx)
	if err != nil {
		return fmt.Errorf("recovery: %w", err)
	}
	status := map[string]string{}
	for _, room := range rooms {
		status[room.ID] = room.Status
	}
	if err := hub.reconcileFiles(ctx, status); err != nil {
		return err
	}
	for id, roomStatus := range status {
		if roomStatus == model.RoomDestroying {
			hub.rooms.get(id).cleanup() // failures are logged and retried by the sweeper
		} else {
			hub.CheckRoom(ctx, id)
		}
	}
	return nil
}

// reconcileFiles makes disk match rows after a crash. A missing or resized
// referenced file aborts startup rather than serve corrupt data.
func (hub *Hub) reconcileFiles(ctx context.Context, status map[string]string) error {
	attachments, err := hub.repo.Attachment.All(ctx)
	if err != nil {
		return err
	}
	atts := map[string]model.Attachment{} // "room/id" → attachment
	for _, attachment := range attachments {
		atts[storage.AttachmentPath(attachment.RoomID, attachment.ID)] = attachment
	}
	live := func(room string) bool {
		roomStatus, ok := status[room]
		return ok && roomStatus != model.RoomDestroying
	}
	root := hub.files.Rooms.FS()
	dirs, err := fs.ReadDir(root, ".")
	if err != nil {
		return fmt.Errorf("recovery: list rooms: %w", err)
	}
	for _, d := range dirs {
		if !d.IsDir() || !live(d.Name()) {
			// Remove rooms and their uploads that aren't live and aren't destroying.
			if !d.IsDir() || status[d.Name()] != model.RoomDestroying {
				if err := hub.files.RemoveRoom(d.Name()); err != nil {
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
			if err := hub.files.Rooms.RemoveAll(p); err != nil {
				return fmt.Errorf("recovery: remove orphan file: %w", err)
			}
			hub.log.Info("removed orphan upload file", "room_id", d.Name())
		}
	}
	for p, attachment := range atts {
		if !live(attachment.RoomID) {
			continue
		}
		fi, err := hub.files.Rooms.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() != attachment.SizeBytes {
			return fmt.Errorf("recovery: attachment file missing or damaged (room %s); restore data before starting", attachment.RoomID)
		}
	}
	return hub.repo.Room.ReconcileUsedBytes(ctx)
}

// Start marks the hub ready; the application runs maintenance separately.
func (hub *Hub) Start() { hub.ready.Store(true) }

func (hub *Hub) Ready() bool { return hub.ready.Load() && !hub.stopping.Load() }

func (hub *Hub) Config() config.Config { return hub.cfg }

func (hub *Hub) Now() time.Time { return hub.now() }

// MessageTime is now at the stored (millisecond) precision, so acks match history.
func (hub *Hub) MessageTime() time.Time { return hub.now().UTC().Truncate(time.Millisecond) }

// User returns the user, or unauthenticated when it no longer exists.
func (hub *Hub) User(ctx context.Context, userID string) (dto.User, error) {
	user, err := hub.repo.User.ByID(ctx, userID)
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
func (hub *Hub) Stop() {
	hub.stopOnce.Do(func() {
		hub.stopping.Store(true)
		for _, conn := range hub.conns.all() {
			hub.Disconnect(conn)
		}
		for _, room := range hub.rooms.all() {
			room.mu.Lock()
			room.cancelAll()
			room.mu.Unlock()
		}
	})
}

// Close stops the hub and waits for upload writers;
// the caller must also stop maintenance before closing the database and files.
func (hub *Hub) Close() {
	hub.Stop()
	hub.closeOnce.Do(func() {
		for _, rt := range hub.rooms.all() {
			rt.writers.Wait()
		}
	})
}

// Handler serves GET /ws behind NoStore, RequireOrigin and RequireUser, so a
// refused handshake answers like any API error.
func (hub *Hub) Handler(ctx *gin.Context) {
	user, err := middleware.UserOf(ctx)
	if err != nil {
		middleware.Abort(ctx, err)
		return
	}
	wsConn, err := ws.Accept(ctx.Writer, ctx.Request, &ws.AcceptOptions{InsecureSkipVerify: true, CompressionMode: ws.CompressionDisabled})
	if err != nil {
		return
	}
	wsConn.SetReadLimit(readLimit)
	conn, err := hub.Connect(ctx.Request.Context(), user.UserID)
	if err != nil {
		_ = wsConn.Close(ws.StatusTryAgainLater, "not ready")
		return
	}
	hub.serve(ctx.Request.Context(), wsConn, conn)
}

func (hub *Hub) serve(parent context.Context, wsConn *ws.Conn, conn *Conn) {
	ctx, cancel := context.WithCancel(parent)
	defer func() {
		cancel()
		hub.Disconnect(conn)
		_ = wsConn.CloseNow()
	}()
	go func() {
		select {
		case <-conn.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	go func() { // single writer: events leave in queue (commit) order
		defer cancel()
		for {
			select {
			case msg := <-conn.Out():
				err := wsConn.Write(ctx, ws.MessageText, msg)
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
				err := wsConn.Ping(ctx)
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
		hub.Dispatch(ctx, conn, data)
	}
}

// Connect registers a page. connection.ready carries the connection id the
// page must quote when it uploads over HTTP.
func (hub *Hub) Connect(ctx context.Context, userID string) (*Conn, error) {
	if !hub.Ready() {
		return nil, apperr.Err(apperr.ApiErrCodeStorageUnavailable, "服务未就绪")
	}
	user, err := hub.User(ctx, userID)
	if err != nil {
		return nil, err
	}
	id := model.NewID()
	ready, err := event(EvtConnectionReady, "", "", ReadyPayload{ConnectionID: id, User: user})
	if err != nil {
		return nil, err
	}
	conn := &Conn{ID: id, UserID: userID, out: make(chan []byte, outQueueSize), done: make(chan struct{}), rooms: map[string]struct{}{}}
	go conn.forward()
	hub.conns.add(conn)
	hub.send(conn, ready)
	return conn, nil
}

// Disconnect removes the connection from all rooms (idempotent).
func (hub *Hub) Disconnect(conn *Conn) {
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

	hub.conns.remove(conn)

	for _, id := range rooms {
		room := hub.rooms.get(id)
		room.mu.Lock()
		snapshotChanged := room.dropConnLocked(ctx, conn)
		// 快照发生改变且服务未停止则广播快照
		if snapshotChanged && !hub.stopping.Load() {
			room.broadcastSnapshot(ctx)
		}
		room.mu.Unlock()
	}
}

// schedule runs CheckRoom for roomID at (or shortly after) at. Callbacks are
// harmless when stale: CheckRoom re-evaluates the current persisted state.
func (hub *Hub) schedule(roomID string, at time.Time) {
	if hub.noTimers {
		return
	}
	d := max(at.Sub(hub.now()), 0) + 50*time.Millisecond
	time.AfterFunc(d, func() {
		if !hub.stopping.Load() {
			// 定时检查独立于请求生命周期。
			hub.CheckRoom(context.Background(), roomID)
		}
	})
}

// RunMaintenance checks room deadlines and retries cleanup until ctx is canceled.
// The application owns its goroutine and must wait for it before closing storage.
func (hub *Hub) RunMaintenance(ctx context.Context, interval time.Duration) {
	if hub.noTimers {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			hub.Sweep(ctx)
		}
	}
}

// Sweep is the safety net for what precise timers miss: they are not
// rescheduled after a restart or a failed write, and bans have none.
func (hub *Hub) Sweep(ctx context.Context) {
	if err := hub.repo.Ban.DeleteExpired(ctx, hub.now()); err != nil {
		hub.log.Error("ban sweep failed", "err", err)
	}
	hub.janitor.retry()
	rooms, err := hub.repo.Room.All(ctx)
	if err != nil {
		hub.log.Error("sweep failed", "err", err)
		return
	}
	for _, room := range rooms {
		if room.Status == model.RoomDestroying {
			hub.rooms.get(room.ID).cleanup()
		} else {
			hub.CheckRoom(ctx, room.ID)
		}
	}
	for _, rt := range hub.rooms.all() {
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
func (hub *Hub) CheckRoom(ctx context.Context, roomID string) {
	hub.rooms.get(roomID).checkDeadlines(ctx)
}

// Event delivery to pages and users.

// encode builds a fan-out event. The change is already committed, so a failure
// is logged and nil returned (send skips it); clients catch up via snapshot.
func (hub *Hub) encode(typ, roomID string, payload any) []byte {
	msg, err := event(typ, roomID, "", payload)
	if err != nil {
		hub.log.Error("event encode failed", "type", typ, "room_id", roomID, "err", err)
	}
	return msg
}

// send 暂存积压消息，不阻塞房间操作。
func (hub *Hub) send(conn *Conn, msg []byte) {
	if msg != nil {
		conn.enqueue(msg)
	}
}

func (hub *Hub) sendUser(userID string, msg []byte) {
	for _, c := range hub.conns.ofUser(userID) {
		hub.send(c, msg)
	}
}

// roomsChanged tells every connection of the users to refetch GET /api/rooms.
func (hub *Hub) roomsChanged(userIDs ...string) {
	msg := hub.encode(EvtRoomsChanged, "", struct{}{})
	for _, userID := range slices.Compact(slices.Sorted(slices.Values(userIDs))) {
		hub.sendUser(userID, msg)
	}
}

// OnlineCount counts members shown online (connected or within grace).
// It never changes presence.
func (hub *Hub) OnlineCount(ctx context.Context, roomID string) (int, error) {
	rt := hub.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	members, err := hub.repo.Member.List(ctx, rt.id)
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
func (hub *Hub) Expired(emptySince sql.NullTime) bool {
	return emptySince.Valid && !hub.now().Before(emptySince.Time.Add(hub.cfg.EmptyRetention))
}

// WithMember runs fn under the room lock after the membership check; fn may be
// nil and must not block.
func (hub *Hub) WithMember(ctx context.Context, roomID, userID string, fn func(rt *Room) error) error {
	rt := hub.rooms.get(roomID)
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
func (hub *Hub) newInvite(ctx context.Context, tx *gorm.DB, roomID, userID, origin string) (string, error) {
	secret := model.NewSecret()
	if err := hub.repo.Invitation.CreateWithTx(ctx, tx, &model.Invitation{
		Base: model.Base{
			ID:        model.NewID(),
			CreatedAt: hub.now(),
		},
		RoomID:     roomID,
		SecretHash: model.HashSecret(secret),
		CreatedBy:  userID,
	}); err != nil {
		return "", err
	}
	return hub.cfg.InviteURL(origin, roomID, secret), nil
}

// CreateInvite issues another independent invitation (members only); used by
// POST /api/room/:id/invite.
func (hub *Hub) CreateInvite(ctx context.Context, userID, roomID, origin string) (url string, err error) {
	err = hub.WithMember(ctx, roomID, userID, func(*Room) error {
		url, err = hub.newInvite(ctx, hub.repo.Invitation.GetDB(ctx), roomID, userID, origin)
		return err
	})
	return url, err
}

// deviceHash validates the browser's random device id (kept in localStorage)
// and returns its HMAC-SHA256, so the raw id is never stored.
func (hub *Hub) deviceHash(deviceID string) (string, error) {
	if deviceID == "" || len(deviceID) > maxDeviceIDLen {
		return "", apperr.ErrInvalid("设备信息无效")
	}
	mac := hmac.New(sha256.New, hub.files.DeviceKey)
	mac.Write([]byte(deviceID))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// Commands. The operator is always the connection's user; the command table
// and payload validation are in command.go.

// Dispatch validates the envelope and runs one command; failures are
// answered with command.error carrying the same request_id.
func (hub *Hub) Dispatch(ctx context.Context, conn *Conn, data []byte) {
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
		err = c.run(ctx, hub, cmd, env.RoomID, env.Payload)
	}
	if err != nil {
		hub.replyError(cmd, env.RoomID, err)
	}
}

// replyError queues command.error for a failed command.
func (hub *Hub) replyError(cmd Cmd, roomID string, err error) {
	msg, encErr := event(EvtCommandError, roomID, cmd.RequestID, apperr.ForClient(err))
	if encErr != nil {
		hub.log.Error("event encode failed", "type", EvtCommandError, "room_id", roomID, "err", encErr)
		return
	}
	hub.send(cmd.Conn, msg)
}

// ack queues command.ack; if it cannot be encoded the caller still gets an
// answer for its request_id, as command.error.
func (hub *Hub) ack(cmd Cmd, roomID string, payload any) {
	msg, err := event(EvtCommandAck, roomID, cmd.RequestID, payload)
	if err != nil {
		hub.replyError(cmd, roomID, err)
		return
	}
	hub.send(cmd.Conn, msg)
}

// rename changes the nickname; history reads resolve the current sender name.
func (hub *Hub) rename(ctx context.Context, cmd Cmd, nickname string) error {
	n, err := validNickname(nickname)
	if err != nil {
		return err
	}
	userID := cmd.Conn.UserID
	if err := hub.repo.User.SetNickname(ctx, userID, n); err != nil {
		return err
	}
	payload := dto.User{UserID: userID, Nickname: n}
	hub.ack(cmd, "", payload)
	hub.sendUser(userID, hub.encode(EvtUserRenamed, "", payload))
	rooms, err := hub.repo.Member.RoomIDs(ctx, userID)
	if err != nil {
		return nil // rename itself succeeded; snapshots refresh on next change
	}
	for _, id := range rooms {
		rt := hub.rooms.get(id)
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
func (hub *Hub) CreateBatch(ctx context.Context, userID, roomID string, req dto.BatchRequest, prepare func() ([]dto.UploadItem, error)) (dto.UploadBatch, bool, error) {
	rt := hub.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireMember(ctx, userID); err != nil {
		return dto.UploadBatch{}, false, err
	}
	conn := hub.conns.get(req.ConnectionID)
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
func (hub *Hub) GetBatch(ctx context.Context, userID, roomID, batchID string) (dto.UploadBatch, error) {
	rt := hub.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	uploadBatch, err := rt.findBatch(ctx, userID, batchID)
	if err != nil {
		return dto.UploadBatch{}, err
	}
	return uploadBatch.wire(), nil
}

// CompleteBatch ends the batch and releases the lock (idempotent).
func (hub *Hub) CompleteBatch(ctx context.Context, userID, roomID, batchID string) error {
	rt := hub.rooms.get(roomID)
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
func (hub *Hub) BeginItem(ctx context.Context, userID string, req dto.PutItemRequest, declared int64) (upload *ItemUpload, done *dto.UploadItem, err error) {
	rt := hub.rooms.get(req.RoomID)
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
	room, err := hub.repo.Room.Get(ctx, req.RoomID)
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
	return &ItemUpload{h: hub, rt: rt, b: uploadBatch, it: uploadItem, a: attempt, UserID: userID, RoomID: req.RoomID, Ctx: streamCtx,
		Name: uploadItem.Name, ClientMessageID: uploadItem.ClientMessageID, SubmissionID: uploadBatch.submissionID, Size: uploadItem.SizeBytes}, nil, nil
}

// Discard removes a file that ended up unreferenced; a failed removal is
// retried by the sweeper.
func (hub *Hub) Discard(path string) {
	hub.janitor.discard(path)
}

// createRoom allocates a runtime and forwards the creation request.
func (hub *Hub) createRoom(ctx context.Context, cmd Cmd) error {
	return hub.rooms.get(model.NewID()).create(ctx, cmd)
}
