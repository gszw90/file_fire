package websocket

import (
	"database/sql"
	"slices"
	"time"

	"file_fire/internal/dto"
	"file_fire/internal/model"
	"file_fire/internal/repo"
)

// actualOnlineUsers lists users with at least one subscribed connection, sorted.
func (rt *Room) actualOnlineUsers(exclude string) []string {
	var out []string
	for u, cs := range rt.subs {
		if len(cs) > 0 && u != exclude {
			out = append(out, u)
		}
	}
	slices.Sort(out)
	return out
}

// newElectionTx replaces any election of the room with a fresh one: a one
// minute nomination when someone is actually online, otherwise waiting.
func (h *Hub) newElectionTx(tx *repo.Repos, rt *Room, now time.Time, exclude string) error {
	if err := tx.Election.DeleteByRoom(rt.id); err != nil {
		return err
	}
	e := model.Election{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: rt.id, Phase: model.PhaseWaiting}
	if len(rt.actualOnlineUsers(exclude)) > 0 {
		deadline := now.Add(NominationDuration)
		e.Phase, e.Deadline = model.PhaseNomination, model.NullTime(deadline)
		h.schedule(rt.id, deadline)
	}
	return tx.Election.Create(&e)
}

// startElectionTx revokes the owner and starts succession. exclude is a user
// whose connections are about to be removed (the leaving owner).
func (h *Hub) startElectionTx(tx *repo.Repos, rt *Room, now time.Time, exclude string) error {
	if err := tx.Room.RevokeOwner(rt.id); err != nil {
		return err
	}
	return h.newElectionTx(tx, rt, now, exclude)
}

func (h *Hub) restartElection(rt *Room) error {
	return h.InTx(func(tx *repo.Repos) error { return h.newElectionTx(tx, rt, h.now(), "") })
}

// onActualOnlineLocked: someone came online; a waiting election restarts
// with a new id and a fresh one-minute nomination.
func (h *Hub) onActualOnlineLocked(rt *Room) error {
	e, err := h.repo.Election.Get(rt.id)
	if err != nil || e == nil || e.Phase != model.PhaseWaiting {
		return err
	}
	return h.restartElection(rt)
}

// open reports whether the phase deadline has not passed yet.
func (h *Hub) open(e *model.Election) bool {
	return e.Deadline.Valid && h.now().Before(e.Deadline.Time)
}

// advanceElectionLocked settles every election step that is due (rt.mu held).
// It is idempotent: stale timer callbacks find nothing to do.
func (h *Hub) advanceElectionLocked(rt *Room) (changed bool) {
	for range 8 {
		step, err := h.electionStepLocked(rt)
		if err != nil {
			h.log.Error("election step failed", "room_id", rt.id, "err", err)
			return changed
		}
		if !step {
			return changed
		}
		changed = true
	}
	return changed
}

func (h *Hub) electionStepLocked(rt *Room) (bool, error) {
	e, err := h.repo.Election.Get(rt.id)
	if err != nil || e == nil || e.Phase == model.PhaseWaiting {
		return false, err
	}
	if len(rt.actualOnlineUsers("")) == 0 {
		return true, h.restartElection(rt)
	}
	due := e.Deadline.Valid && !h.open(e)
	cands, err := h.repo.Election.ActiveCandidates(e.ID)
	if err != nil {
		return false, err
	}
	if e.Phase == model.PhaseNomination {
		if !due {
			return false, nil
		}
		return true, h.settle(rt, e, cands, nil)
	}
	waiting, err := h.repo.Election.WaitingVoters(e.ID, e.Round)
	if err != nil {
		return false, err
	}
	if !due && waiting > 0 && len(cands) > 1 {
		return false, nil
	}
	tally := make([]dto.TallyEntry, 0, len(cands))
	for _, c := range cands {
		t := dto.TallyEntry{CandidateID: c}
		if t.Votes, err = h.repo.Election.Votes(e.ID, e.Round, c); err != nil {
			return false, err
		}
		tally = append(tally, t)
	}
	return true, h.settle(rt, e, cands, tally)
}

// settle ends a nomination (tally nil) or a voting round.
func (h *Hub) settle(rt *Room, e *model.Election, cands []string, tally []dto.TallyEntry) error {
	now := h.now()
	online := rt.actualOnlineUsers("")
	if len(online) == 0 {
		// Nobody actually online: wait, discarding nominations and votes.
		return h.restartElection(rt)
	}
	switch {
	case len(cands) == 0:
		return h.elect(rt, e, online[h.pick(len(online))], "random", tally)
	case len(cands) == 1:
		return h.elect(rt, e, cands[0], "elected", tally)
	case tally == nil: // nomination with several candidates: first vote
		return h.startRound(rt, e, 1, nil, online, now)
	}
	best, top := 0, []string{}
	for _, t := range tally {
		switch {
		case t.Votes > best:
			best, top = t.Votes, []string{t.CandidateID}
		case t.Votes == best && best > 0:
			top = append(top, t.CandidateID)
		}
	}
	switch {
	case best == 0:
		return h.elect(rt, e, cands[h.pick(len(cands))], "random", tally)
	case len(top) == 1:
		return h.elect(rt, e, top[0], "elected", tally)
	case e.Round >= MaxElectionRounds:
		return h.elect(rt, e, top[h.pick(len(top))], "random", tally)
	}
	if err := h.startRound(rt, e, e.Round+1, top, online, now); err != nil {
		return err
	}
	h.broadcast(rt, event(EvtElectionResult, rt.id, "", dto.ElectionResult{ElectionID: e.ID, Round: e.Round, Outcome: "next_round", Tally: tally}))
	return nil
}

// startRound freezes the voters (actually online now) for a voting round;
// only the tied candidates advance when keep is non-nil.
func (h *Hub) startRound(rt *Room, e *model.Election, round int, keep, voters []string, now time.Time) error {
	deadline := now.Add(VotingDuration)
	err := h.InTx(func(tx *repo.Repos) error {
		if keep != nil {
			if err := tx.Election.KeepCandidates(e.ID, keep); err != nil {
				return err
			}
		}
		for _, v := range voters {
			if err := tx.Election.CreateVoter(e.ID, round, v, now); err != nil {
				return err
			}
		}
		return tx.Election.StartVoting(e.ID, round, deadline)
	})
	h.schedule(rt.id, deadline)
	return err
}

// elect makes winner the owner, ends the election and posts a system message.
// A winner disconnected within grace keeps their disconnect time, so the
// owner-offline timeout still counts from it.
func (h *Hub) elect(rt *Room, e *model.Election, winner, outcome string, tally []dto.TallyEntry) error {
	var offline sql.NullTime
	if !rt.actualOnline(winner) {
		if m, _ := h.repo.Member.Get(rt.id, winner); m != nil && m.OfflineSince.Valid {
			offline = m.OfflineSince
			h.schedule(rt.id, offline.Time.Add(h.cfg.OwnerOfflineTimeout))
		}
	}
	nick := ""
	if u, err := h.User(winner); err == nil {
		nick = u.Nickname
	}
	var msg dto.ChatMessage
	err := h.InTx(func(tx *repo.Repos) error {
		if err := tx.Room.SetOwner(rt.id, winner, offline); err != nil {
			return err
		}
		if err := tx.Election.DeleteByRoom(rt.id); err != nil {
			return err
		}
		var err error
		msg, err = h.systemMessageTx(tx, rt.id, nick+" 成为新的所有者")
		return err
	})
	if err != nil {
		return err
	}
	if tally == nil {
		tally = []dto.TallyEntry{}
	}
	h.broadcast(rt, event(EvtElectionResult, rt.id, "", dto.ElectionResult{ElectionID: e.ID, Round: e.Round, Outcome: outcome, WinnerID: &winner, Tally: tally}))
	h.broadcast(rt, event(EvtMessageCreated, rt.id, "", MessagePayload{Message: msg}))
	return nil
}

// systemMessageTx stores a system notice inside an existing transaction.
func (h *Hub) systemMessageTx(tx *repo.Repos, roomID, text string) (dto.ChatMessage, error) {
	m := model.Message{Base: model.Base{ID: model.NewID(), CreatedAt: h.MessageTime()}, RoomID: roomID, Kind: model.KindSystem, Text: text}
	err := tx.Message.Insert(&m)
	return dto.NewChatMessage(m), err
}
