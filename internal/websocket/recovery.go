package websocket

import (
	"fmt"
	"io/fs"

	"file_fire/internal/model"
	"file_fire/internal/repo"
	"file_fire/internal/storage"
)

// recover runs before the service listens, while it holds the exclusive data
// directory lock: no upload can be in flight, so a full orphan scan is safe.
//
//   - non-empty rooms: every member counts as disconnected at startup, so the
//     grace period and owner timeout restart from now; empty rooms keep their
//     original empty_since (downtime counts);
//   - running elections become waiting and their nominations/votes are void;
//   - temp files and unreferenced files are deleted, referenced files must
//     exist with the recorded size, used_bytes is reconciled;
//   - destroying rooms finish their cleanup.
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
		h.room(m.RoomID).graceUntil[m.UserID] = now.Add(h.cfg.MemberGracePeriod)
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
			h.cleanup(h.room(id)) // failures are logged and retried by the sweeper
		}
	}
	return nil
}

// reconcileFiles deletes temp and unreferenced files, verifies referenced
// ones and recomputes used_bytes. status maps every room id to its status.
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
