package websocket

import (
	"slices"

	"file_fire/internal/dto"
	"file_fire/internal/model"
)

// displayOnline: an actual connection or still within the grace period.
func (h *Hub) displayOnline(rt *Room, m model.MemberInfo) bool {
	if rt.actualOnline(m.UserID) {
		return true
	}
	return m.OfflineSince.Valid && h.now().Before(m.OfflineSince.Time.Add(h.cfg.MemberGracePeriod))
}

// buildSnapshot returns the shared part of the room snapshot (rt.mu held).
func (h *Hub) buildSnapshot(rt *Room) (*dto.RoomSnapshot, error) {
	r, err := h.repo.Room.Get(rt.id)
	if err != nil || r == nil || r.Status == model.RoomDestroying {
		return nil, err
	}
	ms, err := h.repo.Member.List(rt.id)
	if err != nil {
		return nil, err
	}
	snap := &dto.RoomSnapshot{
		RoomID: rt.id, Name: r.Name, Status: r.Status, OwnerID: dto.Ptr(r.OwnerID),
		OwnerOnline:    r.OwnerID != "" && rt.actualOnline(r.OwnerID),
		LastMessageSeq: r.LastMessageSeq, UsedBytes: r.UsedBytes,
		MaxFileBytes: h.cfg.MaxFileBytes, MaxRoomBytes: h.cfg.MaxRoomBytes,
		Members: make([]dto.Member, 0, len(ms)),
		UploadingUserIDs: slices.Sorted(func(yield func(string) bool) {
			for u := range rt.active {
				if !yield(u) {
					return
				}
			}
		}),
	}
	if snap.UploadingUserIDs == nil {
		snap.UploadingUserIDs = []string{}
	}
	for _, m := range ms {
		snap.Members = append(snap.Members, dto.Member{
			UserID: m.UserID, Nickname: m.Nickname,
			Online: h.displayOnline(rt, m), OfflineSince: dto.TimePtr(m.OfflineSince),
		})
	}
	e, err := h.repo.Election.Get(rt.id)
	if err != nil || e == nil {
		return snap, err
	}
	st := &dto.ElectionState{ID: e.ID, Phase: e.Phase, Round: e.Round, Deadline: dto.TimePtr(e.Deadline)}
	if st.CandidateIDs, err = h.repo.Election.ActiveCandidates(e.ID); err != nil {
		return nil, err
	}
	if st.EligibleVoterIDs, err = h.repo.Election.Voters(e.ID, e.Round); err != nil {
		return nil, err
	}
	if st.CompletedVoterIDs, err = h.repo.Election.CompletedVoters(e.ID, e.Round); err != nil {
		return nil, err
	}
	snap.Election = st
	return snap, nil
}

// personalize fills the recipient-only election fields on a copy.
func (h *Hub) personalize(base *dto.RoomSnapshot, userID string) dto.RoomSnapshot {
	snap := *base
	if base.Election == nil {
		return snap
	}
	e := *base.Election
	var choice string
	e.MyVoted, choice, _ = h.repo.Election.VoteOf(e.ID, e.Round, userID)
	e.MyChoice = dto.Ptr(choice)
	snap.Election = &e
	return snap
}

// broadcastSnapshot sends each subscribed user its own snapshot (rt.mu held).
// It runs without subscribers too: presence changes still reach room lists.
func (h *Hub) broadcastSnapshot(rt *Room) {
	base, err := h.buildSnapshot(rt)
	if err != nil || base == nil {
		if err != nil {
			h.log.Error("snapshot failed", "room_id", rt.id, "err", err)
		}
		return
	}
	h.broadcastPresence(rt, base)
	for u, cs := range rt.subs {
		msg := event(EvtRoomSnapshot, rt.id, "", h.personalize(base, u))
		for c := range cs {
			h.send(c, msg)
		}
	}
}

// broadcastPresence sends room.presence when the set of members shown online
// differs from the last one sent (rt.mu held). Snapshots are broadcast on
// every room change, so presence piggybacks on them. Every member's room
// list shows the online count, so members also get rooms.changed.
func (h *Hub) broadcastPresence(rt *Room, snap *dto.RoomSnapshot) {
	online := []string{}
	for _, m := range snap.Members {
		if m.Online {
			online = append(online, m.UserID)
		}
	}
	slices.Sort(online)
	if rt.online != nil && slices.Equal(online, rt.online) {
		return
	}
	rt.online = online
	h.broadcast(rt, event(EvtRoomPresence, rt.id, "", PresencePayload{OnlineCount: len(online), OnlineUserIDs: online}))
	members := make([]string, 0, len(snap.Members))
	for _, m := range snap.Members {
		members = append(members, m.UserID)
	}
	h.roomsChanged(members...)
}
