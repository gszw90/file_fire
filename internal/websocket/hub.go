// Package websocket owns all realtime state; services reach it via Hub.
//
// A type's methods live in its file:
//
//	hub.go     Hub
//	room.go    Room (election, presence, access, snapshots), roomMgr
//	conn.go    Conn, connMgr (connections by id and user)
//	upload.go  batch, item, attempt, ItemUpload, fileJanitor
//
// Method-free: message.go (wire protocol), command.go (command table),
// provider.go (wire ProviderSet).
package websocket

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"math/big"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"file_fire/internal/config"
	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/model"
	"file_fire/internal/repo"
	"file_fire/internal/storage"

	"file_fire/internal/middleware"
	ws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const maxDeviceIDLen = 64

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
	pick  func(int) int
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
func NewHub(cfg config.Config, r *repo.Repos, files *storage.Files, opt Options) (*Hub, error) {
	h := &Hub{
		cfg: cfg, repo: r, files: files,
		now:      opt.Now,
		pick:     opt.Pick,
		log:      opt.Logger,
		noTimers: opt.NoTimers,
		conns:    newConnMgr(),
	}
	if h.now == nil {
		h.now = time.Now
	}
	if h.pick == nil {
		h.pick = cryptoPick
	}
	if h.log == nil {
		h.log = slog.Default()
	}
	h.rooms = newRoomMgr(h)
	h.janitor = newFileJanitor(files, h.log)
	if err := h.recover(); err != nil {
		return nil, err
	}
	return h, nil
}

func cryptoPick(n int) int {
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		panic(err)
	}
	return int(v.Int64())
}

// recover treats restart as everyone disconnecting: grace and owner timeouts
// restart (downtime costs no one their place); empty_since is kept (downtime
// counts toward expiry); elections are voided (voters are gone). Runs before
// listening, the only time a full orphan scan is safe.
func (h *Hub) recover() error {
	now := h.now()
	err := h.InTx(func(tx *repo.Repos) error {
		if err := tx.Member.SetLiveRoomsOffline(now); err != nil {
			return err
		}
		if err := tx.Room.SetLiveOwnersOffline(now); err != nil {
			return err
		}
		return tx.Election.ResetAll()
	})
	if err != nil {
		return fmt.Errorf("recovery: %w", err)
	}
	members, err := h.repo.Member.InLiveRooms()
	if err != nil {
		return fmt.Errorf("recovery: %w", err)
	}
	for _, m := range members {
		h.rooms.get(m.RoomID).graceUntil[m.UserID] = now.Add(h.cfg.MemberGracePeriod)
	}
	rooms, err := h.repo.Room.All()
	if err != nil {
		return fmt.Errorf("recovery: %w", err)
	}
	status := map[string]string{}
	for _, r := range rooms {
		status[r.ID] = r.Status
	}
	if err := h.reconcileFiles(status); err != nil {
		return err
	}
	for id, st := range status {
		if st == model.RoomDestroying {
			h.rooms.get(id).cleanup() // failures are logged and retried by the sweeper
		}
	}
	return nil
}

// reconcileFiles makes disk match rows after a crash. A missing or resized
// referenced file aborts startup rather than serve corrupt data.
func (h *Hub) reconcileFiles(status map[string]string) error {
	all, err := h.repo.Attachment.All()
	if err != nil {
		return err
	}
	atts := map[string]model.Attachment{} // "room/id" → attachment
	for _, a := range all {
		atts[storage.AttachmentPath(a.RoomID, a.ID)] = a
	}
	live := func(room string) bool { st, ok := status[room]; return ok && st != model.RoomDestroying }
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
	for p, a := range atts {
		if !live(a.RoomID) {
			continue
		}
		fi, err := h.files.Rooms.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() != a.SizeBytes {
			return fmt.Errorf("recovery: attachment file missing or damaged (room %s); restore data before starting", a.RoomID)
		}
	}
	return h.repo.Room.ReconcileUsedBytes()
}

// InTx runs fn with repositories bound to one transaction. fn must only use
// tx: the pool has one connection, so using other repositories would deadlock.
func (h *Hub) InTx(fn func(tx *repo.Repos) error) error {
	return apperr.Storage(h.repo.Room.Transaction(context.Background(), func(tx *gorm.DB) error { return fn(repo.NewRepos(tx)) }))
}

// Start marks the hub ready; the application runs maintenance separately.
func (h *Hub) Start() { h.ready.Store(true) }

func (h *Hub) Ready() bool { return h.ready.Load() && !h.stopping.Load() }

func (h *Hub) Config() config.Config { return h.cfg }

func (h *Hub) Now() time.Time { return h.now() }

// MessageTime is now at the stored (millisecond) precision, so acks match history.
func (h *Hub) MessageTime() time.Time { return h.now().UTC().Truncate(time.Millisecond) }

// User returns the user, or unauthenticated when it no longer exists.
func (h *Hub) User(id string) (dto.User, error) {
	u, err := h.repo.User.ByID(id)
	if err != nil {
		return dto.User{}, err
	}
	if u == nil {
		return dto.User{}, apperr.Err(apperr.ApiErrCodeUnauthenticated, "身份无效")
	}
	return dto.User{UserID: u.ID, Nickname: u.Nickname}, nil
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

// Connect registers a page. connection.ready carries the connection id the
// page must quote when it uploads over HTTP.
func (h *Hub) Connect(userID string) (*Conn, error) {
	if !h.Ready() {
		return nil, apperr.Err(apperr.ApiErrCodeStorageUnavailable, "服务未就绪")
	}
	u, err := h.User(userID)
	if err != nil {
		return nil, err
	}
	id := model.NewID()
	ready, err := event(EvtConnectionReady, "", "", ReadyPayload{ConnectionID: id, User: u})
	if err != nil {
		return nil, err
	}
	c := &Conn{ID: id, UserID: userID, out: make(chan []byte, outQueueSize), done: make(chan struct{}), rooms: map[string]struct{}{}}
	h.conns.add(c)
	h.send(c, ready)
	return c, nil
}

// Disconnect removes the connection from all rooms (idempotent).
func (h *Hub) Disconnect(c *Conn) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	rooms := make([]string, 0, len(c.rooms))
	for id := range c.rooms {
		rooms = append(rooms, id)
	}
	c.mu.Unlock()
	c.closeDone()

	h.conns.remove(c)

	for _, id := range rooms {
		rt := h.rooms.get(id)
		rt.mu.Lock()
		rt.dropConnLocked(c)
		if !h.stopping.Load() {
			rt.broadcastSnapshot()
		}
		rt.mu.Unlock()
	}
}

// kill closes a slow connection. Cleanup runs outside the caller's locks.
func (h *Hub) kill(c *Conn) {
	c.closeDone()
	go h.Disconnect(c)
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
			h.CheckRoom(roomID)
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
			h.Sweep()
		}
	}
}

// Sweep is the safety net for what precise timers miss: they are not
// rescheduled after a restart or a failed write, and bans have none.
func (h *Hub) Sweep() {
	if err := h.repo.Ban.DeleteExpired(h.now()); err != nil {
		h.log.Error("ban sweep failed", "err", err)
	}
	h.janitor.retry()
	rooms, err := h.repo.Room.All()
	if err != nil {
		h.log.Error("sweep failed", "err", err)
		return
	}
	for _, r := range rooms {
		if r.Status == model.RoomDestroying {
			h.rooms.get(r.ID).cleanup()
		} else {
			h.CheckRoom(r.ID)
		}
	}
	for _, rt := range h.rooms.all() {
		rt.mu.Lock()
		retry := rt.destroying && !rt.cleaning
		for id, b := range rt.batches {
			if !b.active && time.Since(b.finishedAt) > finishedBatchTTL {
				delete(rt.batches, id)
			}
		}
		rt.mu.Unlock()
		if retry {
			rt.cleanup()
		}
	}
}

// CheckRoom applies whatever deadlines of the room are due. It decides from
// persisted state only, so stale or duplicate timer calls are harmless.
func (h *Hub) CheckRoom(roomID string) {
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	r, err := h.repo.Room.Get(roomID)
	if err != nil || r == nil || r.Status == model.RoomDestroying || rt.destroying {
		return
	}
	if h.Expired(r.EmptySince) {
		rt.destroyLocked("expired")
		return
	}
	now := h.now()
	changed := false
	var lastGrace time.Time
	for u, until := range rt.graceUntil {
		if now.Before(until) || rt.actualOnline(u) {
			continue
		}
		delete(rt.graceUntil, u)
		changed = true
		if until.After(lastGrace) {
			lastGrace = until
		}
		if err := h.InTx(func(tx *repo.Repos) error { return tx.Election.MemberGone(roomID, u) }); err != nil {
			h.log.Error("grace processing failed", "room_id", roomID, "err", err)
		}
	}
	if changed {
		rt.markEmptyIfNoneOnlineLocked(lastGrace)
	}
	if r.Status == model.RoomActive && r.OwnerID != "" && !rt.actualOnline(r.OwnerID) && r.OwnerOfflineSince.Valid &&
		!now.Before(r.OwnerOfflineSince.Time.Add(h.cfg.OwnerOfflineTimeout)) {
		if err := h.InTx(func(tx *repo.Repos) error { return rt.startElectionTx(tx, now, "") }); err != nil {
			h.log.Error("owner timeout failed", "room_id", roomID, "err", err)
		}
		changed = true
	}
	if rt.advanceElectionLocked() {
		changed = true
	}
	if changed {
		rt.broadcastSnapshot()
	}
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
func (h *Hub) send(c *Conn, msg []byte) {
	if msg == nil {
		return
	}
	select {
	case <-c.done:
		return
	default:
	}
	select {
	case c.out <- msg:
	default:
		h.kill(c)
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
	for _, u := range slices.Compact(slices.Sorted(slices.Values(userIDs))) {
		h.sendUser(u, msg)
	}
}

// OnlineCount counts members shown online (connected or within grace).
// It never changes presence.
func (h *Hub) OnlineCount(roomID string) (int, error) {
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	ms, err := h.repo.Member.List(rt.id)
	n := 0
	for _, m := range ms {
		if rt.displayOnline(m) {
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
func (h *Hub) WithMember(roomID, userID string, fn func(rt *Room) error) error {
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireMember(userID); err != nil {
		return err
	}
	if fn == nil {
		return nil
	}
	return fn(rt)
}

// newInvite stores a fresh one-time invitation and returns its URL; the
// plaintext secret leaves only in that URL and is never stored.
func (h *Hub) newInvite(r *repo.Repos, roomID, userID string, now time.Time) (string, error) {
	secret := model.NewSecret()
	if err := r.Invitation.Create(roomID, model.HashSecret(secret), userID, now); err != nil {
		return "", err
	}
	return h.cfg.InviteURL(roomID, secret), nil
}

// CreateInvite issues another independent invitation (members only); used by
// POST /api/room/:id/invite.
func (h *Hub) CreateInvite(userID, roomID string) (url string, err error) {
	err = h.WithMember(roomID, userID, func(*Room) error {
		url, err = h.newInvite(h.repo, roomID, userID, h.now())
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
	m := hmac.New(sha256.New, h.files.DeviceKey)
	m.Write([]byte(deviceID))
	return hex.EncodeToString(m.Sum(nil)), nil
}

// Commands. The operator is always the connection's user; the command table
// and payload validation are in command.go.

// Dispatch validates the envelope and runs one command; failures are
// answered with command.error carrying the same request_id.
func (h *Hub) Dispatch(conn *Conn, data []byte) {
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
		err = c.run(h, cmd, env.RoomID, env.Payload)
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

// createRoom writes room, owner membership and first invitation in one
// transaction so no room can exist without an owner or a way in.
func (h *Hub) createRoom(cmd Cmd) error {
	u := cmd.Conn.UserID
	id := model.NewID()
	rt := h.rooms.get(id)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	now := h.now()
	var url string
	err := h.InTx(func(tx *repo.Repos) error {
		if err := tx.Room.Create(&model.Room{Base: model.Base{ID: id, CreatedAt: now}, OwnerID: u, Status: model.RoomActive}); err != nil {
			return err
		}
		if err := tx.Member.Create(id, u, now); err != nil {
			return err
		}
		var err error
		url, err = h.newInvite(tx, id, u, now)
		return err
	})
	if err != nil {
		return err
	}
	if err := rt.subscribeLocked(cmd.Conn); err != nil {
		return err
	}
	h.ack(cmd, id, RoomCreatedPayload{RoomID: id, InviteURL: url})
	rt.broadcastSnapshot()
	h.roomsChanged(u)
	return nil
}

// resume subscribes an existing member's connection (idempotent per page).
func (h *Hub) resume(cmd Cmd, roomID string) error {
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireMember(cmd.Conn.UserID); err != nil {
		return err
	}
	return h.resumeLocked(rt, cmd)
}

func (h *Hub) resumeLocked(rt *Room, cmd Cmd) error {
	if err := rt.subscribeLocked(cmd.Conn); err != nil {
		return err
	}
	h.ack(cmd, rt.id, struct{}{})
	rt.broadcastSnapshot()
	return nil
}

// leave removes the caller's membership; all of the caller's pages in the
// room lose access. An owner leaving starts the ownership election.
func (h *Hub) leave(cmd Cmd, roomID string) error {
	u := cmd.Conn.UserID
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	r, err := rt.requireMember(u)
	if err != nil {
		return err
	}
	now := h.now()
	err = h.InTx(func(tx *repo.Repos) error {
		if err := tx.Member.Delete(rt.id, u); err != nil {
			return err
		}
		if err := tx.Election.MemberGone(rt.id, u); err != nil {
			return err
		}
		if r.OwnerID == u {
			// The leaving owner's pages are removed below, so exclude them from "online".
			return rt.startElectionTx(tx, now, u)
		}
		return nil
	})
	if err != nil {
		return err
	}
	h.ack(cmd, rt.id, struct{}{})
	rt.removeMemberConnsLocked(u, h.encode(EvtMemberRemoved, rt.id, MemberRemovedPayload{Reason: "left"}))
	rt.markEmptyIfNoneOnlineLocked(now)
	rt.advanceElectionLocked()
	rt.broadcastSnapshot()
	h.roomsChanged(u)
	return nil
}

// join consumes the invitation and adds the member in one transaction under the
// room lock, so one link admits one person. Members and failures consume
// nothing.
func (h *Hub) join(cmd Cmd, roomID, secret, deviceID string) error {
	u := cmd.Conn.UserID
	dh, err := h.deviceHash(deviceID)
	if err != nil {
		return err
	}
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	r, err := h.repo.Room.Get(roomID)
	if err != nil {
		return err
	}
	if r == nil {
		return apperr.ErrRoomNotFound()
	}
	if err := rt.checkAlive(r); err != nil {
		return err
	}
	member, err := h.repo.Member.Exists(roomID, u)
	if err != nil {
		return err
	}
	if member {
		return h.resumeLocked(rt, cmd)
	}
	inv, err := h.repo.Invitation.Find(roomID, model.HashSecret(secret))
	if err != nil {
		return err
	}
	if inv == nil {
		return apperr.Err(apperr.ApiErrCodeInvalidInvite, "邀请链接无效或已失效")
	}
	if inv.ConsumedBy != "" {
		return inviteUsed()
	}
	now := h.now()
	if exp, err := h.repo.Ban.ActiveExpiry(roomID, u, dh, now); err != nil {
		return err
	} else if exp != nil {
		return bannedErr(*exp)
	}
	err = h.InTx(func(tx *repo.Repos) error {
		ok, err := tx.Invitation.Consume(inv.ID, u, now)
		if err != nil {
			return err
		}
		if !ok {
			return inviteUsed()
		}
		if err := tx.Member.Create(roomID, u, now); err != nil {
			return err
		}
		return tx.User.SetDeviceHash(u, dh)
	})
	if err != nil {
		return err
	}
	if err := rt.subscribeLocked(cmd.Conn); err != nil {
		return err
	}
	h.ack(cmd, roomID, struct{}{})
	rt.broadcastSnapshot()
	h.roomsChanged(u)
	return nil
}

// sendText is idempotent per client_message_id; another text under the same id
// is a conflict.
func (h *Hub) sendText(cmd Cmd, roomID, clientMessageID, submissionID, text string) error {
	if !ValidClientID(clientMessageID) || !ValidClientID(submissionID) {
		return apperr.ErrInvalid("client_message_id/submission_id 需为 1-128 字节")
	}
	if err := validText(text); err != nil {
		return err
	}
	u := cmd.Conn.UserID
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireMember(u); err != nil {
		return err
	}
	prev, err := h.repo.Message.FindByClientID(roomID, u, clientMessageID)
	if err != nil {
		return err
	}
	if prev != nil {
		if prev.Kind != model.KindText || prev.Text != text {
			return apperr.ErrIdempotencyConflict()
		}
		h.ack(cmd, roomID, MessagePayload{Message: dto.NewChatMessage(*prev)})
		return nil
	}
	me, err := h.User(u)
	if err != nil {
		return err
	}
	m := model.Message{Base: model.Base{ID: model.NewID(), CreatedAt: h.MessageTime()}, RoomID: roomID, Kind: model.KindText,
		SenderUserID: u, SenderNickname: me.Nickname, Text: text, ClientMessageID: clientMessageID, SubmissionID: submissionID}
	if err := h.InTx(func(tx *repo.Repos) error { return tx.Message.Insert(&m) }); err != nil {
		return err
	}
	payload := MessagePayload{Message: dto.NewChatMessage(m)}
	h.ack(cmd, roomID, payload)
	rt.broadcast(h.encode(EvtMessageCreated, roomID, payload))
	return nil
}

// rename changes the nickname; history reads resolve the current sender name.
func (h *Hub) rename(cmd Cmd, nickname string) error {
	n, err := validNickname(nickname)
	if err != nil {
		return err
	}
	u := cmd.Conn.UserID
	if err := h.repo.User.SetNickname(u, n); err != nil {
		return err
	}
	payload := dto.User{UserID: u, Nickname: n}
	h.ack(cmd, "", payload)
	h.sendUser(u, h.encode(EvtUserRenamed, "", payload))
	rooms, err := h.repo.Member.RoomIDs(u)
	if err != nil {
		return nil // rename itself succeeded; snapshots refresh on next change
	}
	for _, id := range rooms {
		rt := h.rooms.get(id)
		rt.mu.Lock()
		rt.broadcastSnapshot()
		rt.mu.Unlock()
	}
	return nil
}

// renameRoom sets the owner-chosen room name; blank clears it so clients
// fall back to the id. Every member's room list refreshes.
func (h *Hub) renameRoom(cmd Cmd, roomID, name string) error {
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxRoomNameRunes {
		return apperr.ErrInvalid("会话名称最多 40 个字符")
	}
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireOwner(cmd.Conn.UserID); err != nil {
		return err
	}
	if err := h.repo.Room.SetName(roomID, name); err != nil {
		return err
	}
	h.ack(cmd, roomID, struct{}{})
	rt.broadcastSnapshot()
	if members, err := h.repo.Member.UserIDs(roomID); err == nil {
		h.roomsChanged(members...)
	}
	return nil
}

// kick removes another member, bans them (user and device hash) for one hour
// and revokes all their pages and transfers. Their sent content stays.
func (h *Hub) kick(cmd Cmd, roomID, target string) error {
	u := cmd.Conn.UserID
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireOwner(u); err != nil {
		return err
	}
	if target == u {
		return apperr.ErrInvalid("不能踢出自己")
	}
	ok, err := h.repo.Member.Exists(roomID, target)
	if err != nil {
		return err
	}
	if !ok {
		return apperr.ErrNotMember()
	}
	now := h.now()
	expires := now.Add(BanDuration)
	err = h.InTx(func(tx *repo.Repos) error {
		if err := tx.Member.Delete(roomID, target); err != nil {
			return err
		}
		return tx.Ban.Create(roomID, target, expires, now)
	})
	if err != nil {
		return err
	}
	h.ack(cmd, roomID, struct{}{})
	retry := expires.UTC().Truncate(1e6)
	rt.removeMemberConnsLocked(target, h.encode(EvtMemberRemoved, roomID, MemberRemovedPayload{Reason: "kicked", RetryAt: &retry}))
	rt.broadcastSnapshot()
	h.roomsChanged(target)
	return nil
}

// transfer hands ownership to another member with an actual connection.
func (h *Hub) transfer(cmd Cmd, roomID, target string) error {
	u := cmd.Conn.UserID
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireOwner(u); err != nil {
		return err
	}
	if target == u {
		return apperr.ErrInvalid("不能转移给自己")
	}
	ok, err := h.repo.Member.Exists(roomID, target)
	if err != nil {
		return err
	}
	if !ok || !rt.actualOnline(target) {
		return apperr.Err(apperr.ApiErrCodeForbidden, "只能转移给在线的其他成员")
	}
	if err := h.repo.Room.SetOwner(roomID, target, sql.NullTime{}); err != nil {
		return err
	}
	h.ack(cmd, roomID, struct{}{})
	rt.broadcastSnapshot()
	return nil
}

// dissolve destroys the room immediately (confirmation is a frontend step).
func (h *Hub) dissolve(cmd Cmd, roomID string) error {
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireOwner(cmd.Conn.UserID); err != nil {
		return err
	}
	if !rt.markDestroyingLocked() {
		return apperr.Err(apperr.ApiErrCodeStorageUnavailable, "存储暂时不可用")
	}
	h.ack(cmd, roomID, struct{}{})
	rt.destroyLocked("dissolved")
	return nil
}

// nominate registers the caller (actually online) as a candidate.
func (h *Hub) nominate(cmd Cmd, roomID, electionID string) error {
	u := cmd.Conn.UserID
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireMember(u); err != nil {
		return err
	}
	e, err := h.repo.Election.Get(roomID)
	if err != nil {
		return err
	}
	if e == nil || e.ID != electionID || e.Phase != model.PhaseNomination || !rt.open(e) {
		return apperr.Err(apperr.ApiErrCodeElectionStale, "竞选阶段已变化")
	}
	if !rt.actualOnline(u) {
		return apperr.Err(apperr.ApiErrCodeNotEligible, "只有在线成员可以报名")
	}
	if err := h.repo.Election.Nominate(e.ID, u, h.now()); err != nil {
		return err
	}
	h.ack(cmd, roomID, struct{}{})
	rt.broadcastSnapshot()
	return nil
}

// vote records one immutable choice per voter per round; nil abstains.
func (h *Hub) vote(cmd Cmd, roomID, electionID string, round int, candidateID *string) error {
	u := cmd.Conn.UserID
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireMember(u); err != nil {
		return err
	}
	e, err := h.repo.Election.Get(roomID)
	if err != nil {
		return err
	}
	if e == nil || e.ID != electionID || e.Phase != model.PhaseVoting || e.Round != round || !rt.open(e) {
		return apperr.Err(apperr.ApiErrCodeElectionStale, "竞选阶段或轮次已变化")
	}
	if ok, err := h.repo.Election.IsVoter(e.ID, round, u); err != nil {
		return err
	} else if !ok {
		return apperr.Err(apperr.ApiErrCodeNotEligible, "你没有本轮投票资格")
	}
	if voted, _, err := h.repo.Election.VoteOf(e.ID, round, u); err != nil {
		return err
	} else if voted {
		return apperr.Err(apperr.ApiErrCodeAlreadyVoted, "本轮已投票")
	}
	if candidateID != nil {
		if ok, err := h.repo.Election.IsActiveCandidate(e.ID, *candidateID); err != nil {
			return err
		} else if !ok {
			return apperr.ErrInvalid("候选人无效")
		}
	}
	choice := ""
	if candidateID != nil {
		choice = *candidateID
	}
	if err := h.InTx(func(tx *repo.Repos) error {
		return tx.Election.RecordVote(e.ID, round, u, choice, h.now())
	}); err != nil {
		return err
	}
	h.ack(cmd, roomID, struct{}{})
	rt.advanceElectionLocked()
	rt.broadcastSnapshot()
	return nil
}

// Upload batches. Bytes stream over HTTP; batch state lives here so leave,
// kick and destroy can stop streams.

// CreateBatch takes the user's upload lock for one page; replaying the same
// submission returns the original batch. prepare runs under the room lock so
// earlier results cannot change meanwhile.
func (h *Hub) CreateBatch(userID, roomID, connID, submissionID string, prepare func() ([]dto.UploadItem, error)) (dto.UploadBatch, bool, error) {
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireMember(userID); err != nil {
		return dto.UploadBatch{}, false, err
	}
	conn := h.conns.get(connID)
	if conn == nil || conn.UserID != userID {
		return dto.UploadBatch{}, false, apperr.Err(apperr.ApiErrCodeInvalidConnection, "连接无效")
	}
	if !conn.subscribed(roomID) {
		return dto.UploadBatch{}, false, apperr.Err(apperr.ApiErrCodeInvalidConnection, "连接未进入该会话")
	}
	for _, b := range rt.batches {
		if b.conn == conn && b.submissionID == submissionID {
			return b.wire(), false, nil
		}
	}
	if rt.active[userID] != nil {
		return dto.UploadBatch{}, false, apperr.Err(apperr.ApiErrCodeUploadBusy, "本身份正在该会话发送附件")
	}
	items, err := prepare()
	if err != nil {
		return dto.UploadBatch{}, false, err
	}
	b := &batch{id: model.NewID(), userID: userID, submissionID: submissionID, conn: conn, active: true}
	for _, it := range items {
		b.items = append(b.items, &item{UploadItem: it})
	}
	rt.batches[b.id] = b
	rt.active[userID] = b
	rt.broadcastSnapshot()
	return b.wire(), true, nil
}

// GetBatch returns the batch state, used when an item result is uncertain.
func (h *Hub) GetBatch(userID, roomID, batchID string) (dto.UploadBatch, error) {
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	b, err := rt.findBatch(userID, batchID)
	if err != nil {
		return dto.UploadBatch{}, err
	}
	return b.wire(), nil
}

// CompleteBatch ends the batch and releases the lock (idempotent).
func (h *Hub) CompleteBatch(userID, roomID, batchID string) error {
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	b, err := rt.findBatch(userID, batchID)
	if err != nil {
		return err
	}
	if b.active {
		b.cancel(rt, apperr.ErrInvalid("批次已结束"))
		rt.broadcastSnapshot()
	}
	return nil
}

// BeginItem enforces order, page and capacity, then reserves the size. done is
// set instead of u if the item already succeeded; declared is -1 if unknown.
func (h *Hub) BeginItem(userID, roomID, batchID, uploadID string, declared int64) (u *ItemUpload, done *dto.UploadItem, err error) {
	rt := h.rooms.get(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	b, err := rt.findBatch(userID, batchID)
	if err != nil {
		return nil, nil, err
	}
	idx := -1
	for i, it := range b.items {
		if it.UploadID == uploadID {
			idx = i
		}
	}
	if idx < 0 {
		return nil, nil, apperr.Err(apperr.ApiErrCodeUploadBatchNotFound, "上传项不存在")
	}
	it := b.items[idx]
	if it.Status == dto.ItemSucceeded {
		return nil, new(it.UploadItem), nil
	}
	if !b.active {
		return nil, nil, apperr.Err(apperr.ApiErrCodeUploadBatchNotFound, "上传批次已结束")
	}
	if it.Status == dto.ItemUploading {
		return nil, nil, apperr.Err(apperr.ApiErrCodeUploadItemBusy, "该附件正在上传")
	}
	for j, other := range b.items {
		if (j < idx && (other.Status == dto.ItemPending || other.Status == dto.ItemUploading)) || (j > idx && other.started) {
			return nil, nil, apperr.Err(apperr.ApiErrCodeUploadOutOfOrder, "请按顺序上传")
		}
	}
	if !b.conn.subscribed(roomID) {
		return nil, nil, apperr.Err(apperr.ApiErrCodeInvalidConnection, "上传页面已断开")
	}
	r, err := h.repo.Room.Get(roomID)
	if err != nil || r == nil {
		return nil, nil, apperr.Err(apperr.ApiErrCodeStorageUnavailable, "存储暂时不可用")
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &attempt{size: it.SizeBytes, cancel: cancel}
	fail := func(e *apperr.APIError) (*ItemUpload, *dto.UploadItem, error) {
		cancel()
		it.started = true
		it.Status, it.Error, it.Message = dto.ItemFailed, e, nil
		return nil, nil, e
	}
	if declared >= 0 && declared != it.SizeBytes {
		return fail(apperr.ErrInvalid("文件大小与声明不符"))
	}
	if e := rt.reserveLocked(r, a); e != nil {
		return fail(e)
	}
	it.started, it.att = true, a
	it.Status, it.Error = dto.ItemUploading, nil
	rt.writers.Add(1)
	return &ItemUpload{h: h, rt: rt, b: b, it: it, a: a, UserID: userID, RoomID: roomID, Ctx: ctx,
		Name: it.Name, ClientMessageID: it.ClientMessageID, SubmissionID: b.submissionID, Size: it.SizeBytes}, nil, nil
}

// Discard removes a file that ended up unreferenced; a failed removal is
// retried by the sweeper.
func (h *Hub) Discard(path string) {
	h.janitor.discard(path)
}

const (
	readLimit    = 256 << 10
	pingInterval = 30 * time.Second
	pongTimeout  = 10 * time.Second
	writeTimeout = 10 * time.Second
)

// Handler serves GET /ws behind NoStore, RequireOrigin and RequireUser, so a
// refused handshake answers like any API error.
func (h *Hub) Handler(c *gin.Context) {
	wsConn, err := ws.Accept(c.Writer, c.Request, &ws.AcceptOptions{InsecureSkipVerify: true, CompressionMode: ws.CompressionDisabled})
	if err != nil {
		return
	}
	wsConn.SetReadLimit(readLimit)
	conn, err := h.Connect(middleware.UserOf(c).UserID)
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
		h.Dispatch(conn, data)
	}
}
