package websocket

import (
	"slices"
	"sync"

	apperr "file_fire/internal/errors"
	"file_fire/internal/model"
)

const outQueueSize = 128

// Conn is one page's realtime connection. Events are immutable encoded
// envelopes queued in commit order; a single writer (websocket package)
// drains Out until Done is closed.
type Conn struct {
	ID     string
	UserID string

	out      chan []byte
	done     chan struct{}
	doneOnce sync.Once

	mu     sync.Mutex
	closed bool
	rooms  map[string]struct{}
}

func (c *Conn) Out() <-chan []byte    { return c.out }
func (c *Conn) Done() <-chan struct{} { return c.done }

func (c *Conn) closeDone() { c.doneOnce.Do(func() { close(c.done) }) }

func (c *Conn) subscribed(roomID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.rooms[roomID]
	return ok && !c.closed
}

// Connect registers a new connection for userID and queues connection.ready.
func (h *Hub) Connect(userID string) (*Conn, error) {
	if !h.Ready() {
		return nil, apperr.Err(apperr.ApiErrCodeStorageUnavailable, "服务未就绪")
	}
	u, err := h.User(userID)
	if err != nil {
		return nil, err
	}
	c := &Conn{ID: model.NewID(), UserID: userID, out: make(chan []byte, outQueueSize), done: make(chan struct{}), rooms: map[string]struct{}{}}
	h.mu.Lock()
	h.conns[c.ID] = c
	if h.userConns[userID] == nil {
		h.userConns[userID] = map[*Conn]struct{}{}
	}
	h.userConns[userID][c] = struct{}{}
	h.mu.Unlock()
	h.send(c, event(EvtConnectionReady, "", "", ReadyPayload{ConnectionID: c.ID, User: u}))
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

	h.mu.Lock()
	delete(h.conns, c.ID)
	if m := h.userConns[c.UserID]; m != nil {
		delete(m, c)
		if len(m) == 0 {
			delete(h.userConns, c.UserID)
		}
	}
	h.mu.Unlock()

	for _, id := range rooms {
		rt := h.room(id)
		rt.mu.Lock()
		h.dropConnLocked(rt, c)
		if !h.stopping.Load() {
			h.broadcastSnapshot(rt)
		}
		rt.mu.Unlock()
	}
}

// kill closes a slow connection. Cleanup runs outside the caller's locks.
func (h *Hub) kill(c *Conn) {
	c.closeDone()
	go h.Disconnect(c)
}

func (h *Hub) connByID(id string) *Conn {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.conns[id]
}

func (h *Hub) userConnList(userID string) []*Conn {
	h.mu.Lock()
	defer h.mu.Unlock()
	cs := make([]*Conn, 0, len(h.userConns[userID]))
	for c := range h.userConns[userID] {
		cs = append(cs, c)
	}
	return cs
}

// send queues msg without blocking; a full queue closes the connection and
// the client recovers missed events from history.
func (h *Hub) send(c *Conn, msg []byte) {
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
	for _, c := range h.userConnList(userID) {
		h.send(c, msg)
	}
}

// broadcast queues msg to every subscribed connection of the room (rt.mu held).
func (h *Hub) broadcast(rt *Room, msg []byte) {
	for _, cs := range rt.subs {
		for c := range cs {
			h.send(c, msg)
		}
	}
}

// roomsChanged tells every connection of the users to refetch GET /api/rooms.
func (h *Hub) roomsChanged(userIDs ...string) {
	msg := event(EvtRoomsChanged, "", "", struct{}{})
	for _, u := range slices.Compact(slices.Sorted(slices.Values(userIDs))) {
		h.sendUser(u, msg)
	}
}

// subscribeLocked adds c to the room (rt.mu held, membership already checked).
// A user's first actual connection ends grace/empty state.
func (h *Hub) subscribeLocked(rt *Room, c *Conn) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return apperr.Err(apperr.ApiErrCodeInvalidConnection, "连接已断开")
	}
	c.rooms[rt.id] = struct{}{}
	c.mu.Unlock()
	u := c.UserID
	wasOnline := rt.actualOnline(u)
	if rt.subs[u] == nil {
		rt.subs[u] = map[*Conn]struct{}{}
	}
	rt.subs[u][c] = struct{}{}
	if wasOnline {
		return nil
	}
	delete(rt.graceUntil, u)
	if err := h.repo.Member.SetOnline(rt.id, u); err != nil {
		return err
	}
	if err := h.repo.Room.MarkOnline(rt.id, u); err != nil {
		return err
	}
	return h.onActualOnlineLocked(rt)
}

// unsubscribeLocked removes c from the room without presence side effects;
// used when membership itself ends (leave, kick, destroy).
func (h *Hub) unsubscribeLocked(rt *Room, c *Conn) {
	c.mu.Lock()
	delete(c.rooms, rt.id)
	c.mu.Unlock()
	if cs := rt.subs[c.UserID]; cs != nil {
		delete(cs, c)
		if len(cs) == 0 {
			delete(rt.subs, c.UserID)
		}
	}
	rt.dropConnBatches(c)
}

// dropConnLocked handles a page disconnecting: its upload batch ends and, if
// it was the user's last connection, the grace period starts.
func (h *Hub) dropConnLocked(rt *Room, c *Conn) {
	h.unsubscribeLocked(rt, c)
	u := c.UserID
	if rt.actualOnline(u) || h.stopping.Load() { // on shutdown restart recovery rebuilds presence
		return
	}
	now := h.now()
	member, err := h.repo.Member.SetOffline(rt.id, u, now)
	if err != nil {
		h.log.Error("presence update failed", "room_id", rt.id, "err", err)
		return
	}
	if !member {
		return
	}
	if err := h.repo.Room.SetOwnerOffline(rt.id, u, now); err != nil {
		h.log.Error("presence update failed", "room_id", rt.id, "err", err)
	}
	rt.graceUntil[u] = now.Add(h.cfg.MemberGracePeriod)
	h.schedule(rt.id, rt.graceUntil[u])
	h.schedule(rt.id, now.Add(h.cfg.OwnerOfflineTimeout))
}

// removeMemberConnsLocked ends a user's participation on every page: used
// for leave and kick. Each page receives member.removed.
func (h *Hub) removeMemberConnsLocked(rt *Room, userID string, removed []byte) {
	for c := range rt.subs[userID] {
		h.send(c, removed)
		h.unsubscribeLocked(rt, c)
	}
	delete(rt.graceUntil, userID)
	rt.cancelUser(userID)
}
