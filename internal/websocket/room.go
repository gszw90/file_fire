package websocket

import (
	"context"
	"database/sql"
	"sync"
	"time"

	apperr "file_fire/internal/errors"
	"file_fire/internal/model"
)

// Room is the in-memory runtime of one room. All fields are guarded by mu,
// which also serialises every state change of the room (SQL included).
type Room struct {
	id string
	mu sync.Mutex

	subs       map[string]map[*Conn]struct{} // userID → subscribed connections
	graceUntil map[string]time.Time          // users disconnected and still in grace
	batches    map[string]*batch             // batchID → batch (active or finished)
	active     map[string]*batch             // userID → active batch
	reserved   int64                         // bytes reserved by running uploads
	transfers  map[*transfer]struct{}        // open downloads
	writers    sync.WaitGroup                // running upload streams
	destroying bool                          // access refused; set before the persisted status
	notified   bool                          // room.destroyed already sent
	cleaning   bool                          // a cleanup run is in progress
	online     []string                      // last room.presence sent (sorted user ids)
}

type transfer struct {
	userID string
	cancel context.CancelFunc
}

// room returns the unique runtime for id, creating it on first use.
func (h *Hub) room(id string) *Room {
	h.mu.Lock()
	defer h.mu.Unlock()
	rt := h.rooms[id]
	if rt == nil {
		rt = &Room{
			id:         id,
			subs:       map[string]map[*Conn]struct{}{},
			graceUntil: map[string]time.Time{},
			batches:    map[string]*batch{},
			active:     map[string]*batch{},
			transfers:  map[*transfer]struct{}{},
		}
		h.rooms[id] = rt
	}
	return rt
}

func (h *Hub) forgetRoom(id string) {
	h.mu.Lock()
	delete(h.rooms, id)
	h.mu.Unlock()
}

func (rt *Room) actualOnline(userID string) bool { return len(rt.subs[userID]) > 0 }

// cancelAll aborts every upload and download of the room.
func (rt *Room) cancelAll() {
	for _, b := range rt.active {
		b.cancel(rt, apperr.ErrRoomDestroyed())
	}
	for t := range rt.transfers {
		t.cancel()
	}
}

// cancelUser aborts the uploads and downloads of one user.
func (rt *Room) cancelUser(userID string) {
	if b := rt.active[userID]; b != nil {
		b.cancel(rt, apperr.ErrNotMember())
	}
	for t := range rt.transfers {
		if t.userID == userID {
			t.cancel()
		}
	}
}

func (h *Hub) expired(emptySince sql.NullTime) bool {
	return emptySince.Valid && !h.now().Before(emptySince.Time.Add(h.cfg.EmptyRetention))
}

// requireMember checks, under rt.mu, that the room is usable and userID is a
// member. An expired room is destroyed on access instead of being revived.
func (h *Hub) requireMember(rt *Room, userID string) (*model.Room, error) {
	if rt.destroying { // cleanup may be deleting rows without the room lock
		return nil, apperr.ErrRoomDestroyed()
	}
	r, err := h.repo.Room.Get(rt.id)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, apperr.ErrRoomNotFound()
	}
	ok, err := h.repo.Member.Exists(rt.id, userID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apperr.ErrNotMember()
	}
	if err := h.checkAlive(rt, r); err != nil {
		return nil, err
	}
	return r, nil
}

// checkAlive rejects destroying rooms and destroys expired ones on access.
func (h *Hub) checkAlive(rt *Room, r *model.Room) error {
	if r.Status == model.RoomDestroying || rt.destroying {
		return apperr.ErrRoomDestroyed()
	}
	if h.expired(r.EmptySince) {
		h.destroyLocked(rt, "expired")
		return apperr.ErrRoomDestroyed()
	}
	return nil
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

// markEmptyIfNoneOnlineLocked starts the empty timer when nobody is shown online.
func (h *Hub) markEmptyIfNoneOnlineLocked(rt *Room, at time.Time) {
	ms, err := h.repo.Member.List(rt.id)
	if err != nil {
		return
	}
	for _, m := range ms {
		if h.displayOnline(rt, m) {
			return
		}
	}
	if err := h.repo.Room.MarkEmpty(rt.id, at); err != nil {
		h.log.Error("empty_since update failed", "room_id", rt.id, "err", err)
		return
	}
	h.schedule(rt.id, at.Add(h.cfg.EmptyRetention))
}

// Expired reports whether an empty room has outlived its retention.
func (h *Hub) Expired(emptySince sql.NullTime) bool { return h.expired(emptySince) }

// WithMember runs fn under the room lock once userID is checked to be a
// member of a usable room. fn may be nil for a bare membership check; it must
// not block (streams run after WithMember returns).
func (h *Hub) WithMember(roomID, userID string, fn func(rt *Room) error) error {
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := h.requireMember(rt, userID); err != nil {
		return err
	}
	if fn == nil {
		return nil
	}
	return fn(rt)
}

// OnlineCount counts members shown online (connected or within grace).
// It never changes presence.
func (h *Hub) OnlineCount(roomID string) (int, error) {
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	ms, err := h.repo.Member.List(rt.id)
	n := 0
	for _, m := range ms {
		if h.displayOnline(rt, m) {
			n++
		}
	}
	return n, err
}

// AddTransfer registers an open download (rt.mu held, inside WithMember).
// ctx is done when leave, kick or destroy stops it; remove unregisters it.
func (rt *Room) AddTransfer(userID string) (ctx context.Context, remove func()) {
	ctx, cancel := context.WithCancel(context.Background())
	t := &transfer{userID: userID, cancel: cancel}
	rt.transfers[t] = struct{}{}
	return ctx, func() {
		rt.mu.Lock()
		delete(rt.transfers, t)
		rt.mu.Unlock()
		cancel()
	}
}
