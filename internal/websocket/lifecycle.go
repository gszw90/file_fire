package websocket

import (
	"time"

	"file_fire/internal/model"
	"file_fire/internal/repo"
)

// markDestroyingLocked persists the destroying state; from here on every
// access to the room is refused (rt.destroying also covers a failed write).
func (h *Hub) markDestroyingLocked(rt *Room) bool {
	rt.destroying = true
	if err := h.repo.Room.MarkDestroying(rt.id); err != nil {
		h.log.Error("room cleanup failed", "room_id", rt.id, "stage", "mark", "err", err)
		return false
	}
	return true
}

// destroyLocked ends the room: access is revoked, pages are notified,
// transfers are cancelled and cleanup starts in the background (rt.mu held).
func (h *Hub) destroyLocked(rt *Room, reason string) {
	if !rt.destroying {
		h.markDestroyingLocked(rt)
	}
	if rt.notified {
		return
	}
	rt.notified = true
	members, err := h.repo.Member.UserIDs(rt.id)
	if err != nil {
		members = nil
	}
	msg := event(EvtRoomDestroyed, rt.id, "", RoomDestroyedPayload{Reason: reason})
	for u, cs := range rt.subs {
		for c := range cs {
			h.send(c, msg)
			h.unsubscribeLocked(rt, c)
		}
		members = append(members, u)
	}
	rt.graceUntil = map[string]time.Time{}
	rt.cancelAll()
	h.roomsChanged(members...)
	go h.cleanup(rt)
}

// cleanup waits for upload writers to exit, deletes the room's files and then
// its rows. Failures keep the room destroying; the sweeper retries.
func (h *Hub) cleanup(rt *Room) {
	rt.mu.Lock()
	if rt.cleaning {
		rt.mu.Unlock()
		return
	}
	rt.cleaning = true
	if !rt.destroying {
		rt.destroying = true
		rt.cancelAll()
	}
	rt.mu.Unlock()
	defer func() {
		rt.mu.Lock()
		rt.cleaning = false
		rt.mu.Unlock()
	}()
	rt.writers.Wait()
	if err := h.repo.Room.MarkDestroying(rt.id); err != nil {
		h.log.Error("room cleanup failed", "room_id", rt.id, "stage", "mark", "err", err)
		return
	}
	if err := h.files.RemoveRoom(rt.id); err != nil {
		h.log.Error("room cleanup failed", "room_id", rt.id, "stage", "files", "err", err)
		return
	}
	// No foreign keys: every row belonging to the room is removed here.
	err := h.InTx(func(tx *repo.Repos) error {
		for _, del := range []func(string) error{
			tx.Election.DeleteByRoom, tx.Message.DeleteByRoom, tx.Attachment.DeleteByRoom,
			tx.Invitation.DeleteByRoom, tx.Ban.DeleteByRoom, tx.Member.DeleteByRoom, tx.Room.Delete,
		} {
			if err := del(rt.id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		h.log.Error("room cleanup failed", "room_id", rt.id, "stage", "rows", "err", err)
		return
	}
	h.forgetRoom(rt.id)
}

// CheckRoom applies every due deadline of one room: grace end, empty
// retention, owner timeout and election steps. Safe to call at any time.
func (h *Hub) CheckRoom(roomID string) {
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	r, err := h.repo.Room.Get(roomID)
	if err != nil || r == nil || r.Status == model.RoomDestroying || rt.destroying {
		return
	}
	if h.expired(r.EmptySince) {
		h.destroyLocked(rt, "expired")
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
		h.markEmptyIfNoneOnlineLocked(rt, lastGrace)
	}
	if r.Status == model.RoomActive && r.OwnerID != "" && !rt.actualOnline(r.OwnerID) && r.OwnerOfflineSince.Valid &&
		!now.Before(r.OwnerOfflineSince.Time.Add(h.cfg.OwnerOfflineTimeout)) {
		if err := h.InTx(func(tx *repo.Repos) error { return h.startElectionTx(tx, rt, now, "") }); err != nil {
			h.log.Error("owner timeout failed", "room_id", roomID, "err", err)
		}
		changed = true
	}
	if h.advanceElectionLocked(rt) {
		changed = true
	}
	if changed {
		h.broadcastSnapshot(rt)
	}
}

const finishedBatchTTL = 10 * time.Minute

// Sweep is the periodic safety net: expired bans, failed-publish file
// retries, destroying rooms, every room's deadlines and finished batches.
func (h *Hub) Sweep() {
	if err := h.repo.Ban.DeleteExpired(h.now()); err != nil {
		h.log.Error("ban sweep failed", "err", err)
	}
	h.retryPendingDeletes()
	rooms, err := h.repo.Room.All()
	if err != nil {
		h.log.Error("sweep failed", "err", err)
		return
	}
	for _, r := range rooms {
		if r.Status == model.RoomDestroying {
			h.cleanup(h.room(r.ID))
		} else {
			h.CheckRoom(r.ID)
		}
	}
	h.mu.Lock()
	rts := h.roomList()
	h.mu.Unlock()
	for _, rt := range rts {
		rt.mu.Lock()
		retry := rt.destroying && !rt.cleaning
		for id, b := range rt.batches {
			if !b.active && time.Since(b.finishedAt) > finishedBatchTTL {
				delete(rt.batches, id)
			}
		}
		rt.mu.Unlock()
		if retry {
			h.cleanup(rt)
		}
	}
}

// retryPendingDeletes removes files of failed publishes recorded at runtime.
// Only these exact paths are touched; no directory-wide orphan scan runs
// while the service is live.
func (h *Hub) retryPendingDeletes() {
	h.mu.Lock()
	paths := make([]string, 0, len(h.pendingDeletes))
	for p := range h.pendingDeletes {
		paths = append(paths, p)
	}
	h.mu.Unlock()
	for _, p := range paths {
		if err := h.files.Remove(p); err != nil {
			h.log.Error("failed publish cleanup", "path", p, "err", err)
			continue
		}
		h.mu.Lock()
		delete(h.pendingDeletes, p)
		h.mu.Unlock()
	}
}

func (h *Hub) addPendingDelete(p string) {
	h.mu.Lock()
	h.pendingDeletes[p] = struct{}{}
	h.mu.Unlock()
}
