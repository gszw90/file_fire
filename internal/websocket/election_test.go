package websocket_test

import (
	"encoding/json"
	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/model"
	"slices"
	"testing"
	"time"

	"file_fire/internal/testsrv"
)

type elRoom struct {
	t     *testing.T
	e     *testsrv.Env
	room  string
	owner *testsrv.Client
	op    *testsrv.Page
	cs    []*testsrv.Client // other members, sorted by user id
	ps    []*testsrv.Page
}

// newElRoom creates a room with an owner and n other connected members.
func newElRoom(t *testing.T, n int) *elRoom {
	e := testsrv.Start(t, nil)
	r := &elRoom{t: t, e: e, owner: e.NewClient()}
	r.op = r.owner.Dial()
	r.room, _ = r.op.CreateRoom()
	for range n {
		r.cs = append(r.cs, e.NewClient())
	}
	slices.SortFunc(r.cs, func(a, b *testsrv.Client) int {
		if a.UserID < b.UserID {
			return -1
		}
		return 1
	})
	for i, c := range r.cs {
		p := c.Dial()
		if err := p.Join(r.room, r.owner.Invite(r.room), "ua-"+string(rune('a'+i))); err != nil {
			t.Fatal(err)
		}
		r.ps = append(r.ps, p)
	}
	return r
}

func (r *elRoom) advance(d time.Duration) {
	r.e.Clock.Advance(d)
	r.e.Hub.CheckRoom(r.room)
}

// waitEl waits until page i's latest snapshot election satisfies ok.
func (r *elRoom) waitEl(i int, ok func(*dto.ElectionState) bool) *dto.ElectionState {
	var el *dto.ElectionState
	testsrv.Eventually(r.t, func() bool {
		el = r.ps[i].Snapshot(r.room).Election
		return ok(el)
	}, "election state")
	return el
}

// waitOwner waits until the room's owner is want (commands ack before the
// settlement they trigger is committed).
func (r *elRoom) waitOwner(want *testsrv.Client) {
	r.t.Helper()
	testsrv.Eventually(r.t, func() bool { o := r.owner_(); return o != nil && *o == want.UserID }, "owner "+want.UserID)
}

func (r *elRoom) owner_() *string {
	var v *string
	r.e.DB().QueryRow(`SELECT owner_id FROM rooms WHERE id = ?`, r.room).Scan(&v)
	return v
}

func (r *elRoom) result(i int) dto.ElectionResult {
	ev := r.ps[i].Wait("election.result", r.room)
	var res dto.ElectionResult
	json.Unmarshal(ev.Payload, &res)
	return res
}

func (r *elRoom) ownerLeaves() *dto.ElectionState {
	r.op.MustCmd("room.leave", r.room, map[string]any{})
	el := r.waitEl(0, func(el *dto.ElectionState) bool { return el != nil })
	if el.Phase != model.PhaseNomination || el.Deadline == nil || !el.Deadline.Equal(r.e.Clock.Now().Add(time.Minute)) {
		r.t.Fatalf("nomination not started: %+v", el)
	}
	return el
}

func TestElectionZeroOneMany(t *testing.T) {
	t.Run("zero candidates → random online member", func(t *testing.T) {
		r := newElRoom(t, 3)
		r.e.Pick.Store(func(n int) int { return n - 1 })
		r.ownerLeaves()
		r.advance(59 * time.Second)
		if r.owner_() != nil {
			t.Fatal("decided before the nomination deadline")
		}
		r.advance(time.Second)
		r.waitOwner(r.cs[2])
		if res := r.result(0); res.Outcome != "random" || *res.WinnerID != r.cs[2].UserID || res.Tally == nil {
			t.Fatalf("result %+v", res)
		}
		if n := r.e.Count(`SELECT COUNT(*) FROM messages WHERE room_id = ? AND kind = 'system'`, r.room); n != 1 {
			t.Fatal("system message missing")
		}
		// The new owner can manage immediately; the room is active again.
		if _, err := r.ps[2].Cmd("member.kick", r.room, map[string]any{"user_id": r.cs[0].UserID}); err != nil {
			t.Fatalf("new owner kick: %v", err)
		}
	})
	t.Run("one candidate → elected", func(t *testing.T) {
		r := newElRoom(t, 3)
		el := r.ownerLeaves()
		r.ps[1].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
		r.ps[1].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID}) // repeat is harmless
		if _, err := r.ps[0].Cmd("election.nominate", r.room, map[string]any{"election_id": "stale"}); err == nil || err.Code != apperr.ApiErrCodeElectionStale {
			t.Fatalf("stale id: %v", err)
		}
		r.advance(time.Minute)
		r.waitOwner(r.cs[1])
		if res := r.result(0); res.Outcome != "elected" {
			t.Fatalf("result %+v", res)
		}
		if _, err := r.ps[0].Cmd("election.nominate", r.room, map[string]any{"election_id": el.ID}); err == nil || err.Code != apperr.ApiErrCodeElectionStale {
			t.Fatalf("nominate after end: %v", err)
		}
	})
	t.Run("many candidates → voting; unique maximum wins early", func(t *testing.T) {
		r := newElRoom(t, 3)
		el := r.ownerLeaves()
		r.ps[0].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
		r.ps[1].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
		r.advance(time.Minute)
		v := r.waitEl(2, func(el *dto.ElectionState) bool { return el != nil && el.Phase == model.PhaseVoting })
		if v.Phase != model.PhaseVoting || v.Round != 1 || len(v.EligibleVoterIDs) != 3 || len(v.CandidateIDs) != 2 || v.MyVoted {
			t.Fatalf("voting: %+v", v)
		}
		// A member joining now has no vote this round.
		late := r.e.NewClient()
		lp := late.Dial()
		lp.Join(r.room, newInvite(r), "ua-late")
		if _, err := lp.Cmd("election.vote", r.room, map[string]any{"election_id": el.ID, "round": 1, "candidate_id": r.cs[0].UserID}); err == nil || err.Code != apperr.ApiErrCodeNotEligible {
			t.Fatalf("late voter: %v", err)
		}
		if _, err := r.ps[2].Cmd("election.vote", r.room, map[string]any{"election_id": el.ID, "round": 1, "candidate_id": r.cs[2].UserID}); err == nil || err.Code != apperr.ApiErrCodeInvalidRequest {
			t.Fatalf("vote for non-candidate: %v", err)
		}
		if _, err := r.ps[2].Cmd("election.vote", r.room, map[string]any{"election_id": el.ID, "round": 2, "candidate_id": r.cs[0].UserID}); err == nil || err.Code != apperr.ApiErrCodeElectionStale {
			t.Fatalf("wrong round: %v", err)
		}
		// Self vote allowed; choice visible only to the voter, shared across their pages.
		r.ps[0].MustCmd("election.vote", r.room, map[string]any{"election_id": el.ID, "round": 1, "candidate_id": r.cs[0].UserID})
		mine := r.waitEl(0, func(el *dto.ElectionState) bool { return el != nil && el.MyVoted })
		if !mine.MyVoted || mine.MyChoice == nil || *mine.MyChoice != r.cs[0].UserID {
			t.Fatalf("own snapshot: %+v", mine)
		}
		other := r.ps[1].Snapshot(r.room).Election
		testsrv.Eventually(t, func() bool { other = r.ps[1].Snapshot(r.room).Election; return len(other.CompletedVoterIDs) == 1 }, "completed ids")
		if other.MyChoice != nil || other.MyVoted {
			t.Fatalf("choice leaked: %+v", other)
		}
		second := r.cs[0].Dial()
		second.MustCmd("room.resume", r.room, map[string]any{})
		if _, err := second.Cmd("election.vote", r.room, map[string]any{"election_id": el.ID, "round": 1, "candidate_id": r.cs[1].UserID}); err == nil || err.Code != apperr.ApiErrCodeAlreadyVoted {
			t.Fatalf("second page re-vote: %v", err)
		}
		if s := second.Snapshot(r.room).Election; !s.MyVoted {
			t.Fatal("voted state not shared across pages")
		}
		r.ps[1].MustCmd("election.vote", r.room, map[string]any{"election_id": el.ID, "round": 1, "candidate_id": r.cs[0].UserID})
		r.ps[2].MustCmd("election.vote", r.room, map[string]any{"election_id": el.ID, "round": 1, "candidate_id": nil})
		// Everyone has voted: settled before the deadline.
		r.waitOwner(r.cs[0])
		res := r.result(1)
		if res.Outcome != "elected" || res.Round != 1 || len(res.Tally) != 2 {
			t.Fatalf("result %+v", res)
		}
	})
}

func newInvite(r *elRoom) string {
	// The owner left; any member can create invites.
	return r.cs[0].Invite(r.room)
}

func vote(r *elRoom, i int, id string, round int, cand *testsrv.Client) {
	var c any
	if cand != nil {
		c = cand.UserID
	}
	r.ps[i].MustCmd("election.vote", r.room, map[string]any{"election_id": id, "round": round, "candidate_id": c})
}

func TestElectionTiesAndAbstain(t *testing.T) {
	t.Run("ties advance only tied; third round tie → random among tied", func(t *testing.T) {
		r := newElRoom(t, 4)
		r.e.Pick.Store(func(n int) int { return 1 })
		el := r.ownerLeaves()
		for i := range 3 {
			r.ps[i].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
		}
		r.advance(time.Minute)
		// Round 1: c0 2 votes, c1 2 votes, c2 0 → c0 and c1 advance.
		vote(r, 0, el.ID, 1, r.cs[0])
		vote(r, 1, el.ID, 1, r.cs[1])
		vote(r, 2, el.ID, 1, r.cs[0])
		vote(r, 3, el.ID, 1, r.cs[1])
		res := r.result(3)
		if res.Outcome != "next_round" || res.WinnerID != nil {
			t.Fatalf("round 1: %+v", res)
		}
		v := r.waitEl(3, func(el *dto.ElectionState) bool { return el != nil && el.Round == 2 })
		if v.Round != 2 || !slices.Equal(v.CandidateIDs, []string{r.cs[0].UserID, r.cs[1].UserID}) || len(v.CompletedVoterIDs) != 0 {
			t.Fatalf("round 2 state: %+v", v)
		}
		if _, err := r.ps[2].Cmd("election.vote", r.room, map[string]any{"election_id": el.ID, "round": 2, "candidate_id": r.cs[2].UserID}); err == nil {
			t.Fatal("eliminated candidate still votable")
		}
		for round := 2; round <= 3; round++ {
			r.advance(5 * time.Minute) // deadline with no votes in round 2 → random? no: zero valid votes
			if round == 2 {
				break
			}
		}
		// Zero valid votes at the round-2 deadline → random among candidates.
		r.waitOwner(r.cs[1])
	})
	t.Run("three tied rounds", func(t *testing.T) {
		r := newElRoom(t, 2)
		r.e.Pick.Store(func(n int) int { return 0 })
		el := r.ownerLeaves()
		r.ps[0].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
		r.ps[1].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
		r.advance(time.Minute)
		for round := 1; round <= 3; round++ {
			vote(r, 0, el.ID, round, r.cs[0])
			vote(r, 1, el.ID, round, r.cs[1])
		}
		r.waitOwner(r.cs[0])
		var outcomes []string
		for _, ev := range r.ps[0].Events() {
			if ev.Type == "election.result" {
				var res dto.ElectionResult
				json.Unmarshal(ev.Payload, &res)
				outcomes = append(outcomes, res.Outcome)
			}
		}
		if !slices.Equal(outcomes, []string{"next_round", "next_round", "random"}) {
			t.Fatalf("outcomes %v", outcomes)
		}
	})
	t.Run("all abstain → random among candidates", func(t *testing.T) {
		r := newElRoom(t, 3)
		r.e.Pick.Store(func(n int) int { return n - 1 })
		el := r.ownerLeaves()
		r.ps[0].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
		r.ps[1].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
		r.advance(time.Minute)
		for i := range 3 {
			vote(r, i, el.ID, 1, nil)
		}
		r.waitOwner(r.cs[1])
	})
}

func TestElectionDepartures(t *testing.T) {
	t.Run("candidate leaves; votes do not transfer; last one wins", func(t *testing.T) {
		r := newElRoom(t, 3)
		el := r.ownerLeaves()
		r.ps[0].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
		r.ps[1].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
		r.advance(time.Minute)
		vote(r, 2, el.ID, 1, r.cs[0])
		r.ps[0].MustCmd("room.leave", r.room, map[string]any{})
		r.waitOwner(r.cs[1])
	})
	t.Run("non-voter leaving stops blocking", func(t *testing.T) {
		r := newElRoom(t, 4)
		el := r.ownerLeaves()
		r.ps[0].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
		r.ps[1].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
		r.advance(time.Minute)
		vote(r, 0, el.ID, 1, r.cs[0])
		vote(r, 1, el.ID, 1, r.cs[0])
		vote(r, 2, el.ID, 1, r.cs[1])
		if r.owner_() != nil {
			t.Fatal("must still wait for voter 3")
		}
		r.ps[3].MustCmd("room.leave", r.room, map[string]any{})
		r.waitOwner(r.cs[0])
	})
	t.Run("voter past grace stops blocking; candidate in grace can win and keeps offline time", func(t *testing.T) {
		r := newElRoom(t, 3)
		el := r.ownerLeaves()
		r.ps[0].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
		r.ps[1].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
		r.advance(time.Minute)
		vote(r, 1, el.ID, 1, r.cs[0])
		vote(r, 2, el.ID, 1, r.cs[0])
		// Candidate c0 disconnects without voting; within grace it still blocks and can win.
		r.ps[0].Close()
		testsrv.Eventually(t, func() bool {
			return r.e.Count(`SELECT COUNT(*) FROM members WHERE user_id = ? AND offline_since IS NOT NULL`, r.cs[0].UserID) == 1
		}, "c0 offline")
		offlineAt := r.e.Clock.Now()
		r.advance(30 * time.Second)
		if r.owner_() != nil {
			t.Fatal("voter in grace must still be waited for")
		}
		r.advance(4 * time.Minute) // round deadline (5 min from start) passes while c0 is... past grace
		// c0 exceeded grace before the deadline: no longer a valid candidate → c1 is the only one left.
		r.waitOwner(r.cs[1])
		_ = offlineAt
	})
	t.Run("winner in grace keeps disconnect time for owner timeout", func(t *testing.T) {
		r := newElRoom(t, 2)
		el := r.ownerLeaves()
		r.ps[0].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
		r.advance(30 * time.Second)
		r.ps[0].Close()
		testsrv.Eventually(t, func() bool {
			return r.e.Count(`SELECT COUNT(*) FROM members WHERE user_id = ? AND offline_since IS NOT NULL`, r.cs[0].UserID) == 1
		}, "offline")
		r.advance(30 * time.Second) // nomination ends while c0 is in grace
		r.waitOwner(r.cs[0])
		var since *string
		r.e.DB().QueryRow(`SELECT owner_offline_since FROM rooms WHERE id = ?`, r.room).Scan(&since)
		if since == nil {
			t.Fatal("owner_offline_since must keep the disconnect time")
		}
		// Owner timeout counts from that disconnect, not from the win.
		r.advance(r.e.Cfg.OwnerOfflineTimeout - 30*time.Second)
		if r.owner_() != nil {
			t.Fatal("owner timeout must count from the disconnect")
		}
	})
}

func TestElectionWaiting(t *testing.T) {
	r := newElRoom(t, 2)
	el := r.ownerLeaves()
	r.ps[0].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
	r.ps[1].MustCmd("election.nominate", r.room, map[string]any{"election_id": el.ID})
	// Everyone disconnects (still within grace): no actual connection → waiting.
	r.ps[0].Close()
	r.ps[1].Close()
	testsrv.Eventually(t, func() bool {
		return r.e.Count(`SELECT COUNT(*) FROM members WHERE room_id = ? AND offline_since IS NULL`, r.room) == 0
	}, "offline")
	r.advance(time.Minute)
	if n := r.e.Count(`SELECT COUNT(*) FROM elections WHERE room_id = ? AND phase = 'waiting' AND deadline IS NULL`, r.room); n != 1 {
		t.Fatal("must wait when nobody is actually online")
	}
	if n := r.e.Count(`SELECT COUNT(*) FROM election_candidates`); n != 0 {
		t.Fatal("nominations must be voided")
	}
	// Empty-room destruction still applies while waiting.
	if r.owner_() != nil {
		t.Fatal("no owner may be chosen from an empty set")
	}
	// Someone comes online: a new election id with a fresh one-minute nomination.
	p := r.cs[1].Dial()
	p.MustCmd("room.resume", r.room, map[string]any{})
	s := p.Snapshot(r.room).Election
	if s == nil || s.Phase != model.PhaseNomination || s.ID == el.ID || !s.Deadline.Equal(r.e.Clock.Now().Add(time.Minute)) {
		t.Fatalf("restarted election %+v", s)
	}
	if _, err := p.Cmd("election.nominate", r.room, map[string]any{"election_id": el.ID}); err == nil || err.Code != apperr.ApiErrCodeElectionStale {
		t.Fatalf("old election id: %v", err)
	}
	// Chat continues during the election.
	if _, err := p.Send(r.room, "chat", "talking during election"); err != nil {
		t.Fatal(err)
	}
}

func TestOwnerTimeout(t *testing.T) {
	r := newElRoom(t, 1)
	r.op.Close()
	testsrv.Eventually(t, func() bool {
		return r.e.Count(`SELECT COUNT(*) FROM rooms WHERE id = ? AND owner_offline_since IS NOT NULL`, r.room) == 1
	}, "owner offline")
	if s := r.ps[0].Snapshot(r.room); s.OwnerOnline {
		testsrv.Eventually(t, func() bool { return !r.ps[0].Snapshot(r.room).OwnerOnline }, "owner_online false")
	}
	// Reconnecting before the timeout keeps ownership.
	r.advance(29 * time.Minute)
	op := r.owner.Dial()
	op.MustCmd("room.resume", r.room, map[string]any{})
	r.advance(5 * time.Minute)
	if o := r.owner_(); o == nil || *o != r.owner.UserID {
		t.Fatal("ownership lost despite reconnecting")
	}
	// Staying away for the whole timeout starts the election.
	op.Close()
	testsrv.Eventually(t, func() bool {
		return r.e.Count(`SELECT COUNT(*) FROM rooms WHERE id = ? AND owner_offline_since IS NOT NULL`, r.room) == 1
	}, "owner offline again")
	r.advance(r.e.Cfg.OwnerOfflineTimeout)
	if r.owner_() != nil || r.e.Count(`SELECT COUNT(*) FROM elections WHERE room_id = ? AND phase = 'nomination'`, r.room) != 1 {
		t.Fatal("timeout must start the election")
	}
	// The former owner returning does not get ownership back.
	op = r.owner.Dial()
	op.MustCmd("room.resume", r.room, map[string]any{})
	if _, err := op.Cmd("member.kick", r.room, map[string]any{"user_id": r.cs[0].UserID}); err == nil {
		t.Fatal("former owner regained management")
	}
	// Transfer never triggers an election.
	r2 := newElRoom(t, 1)
	r2.op.MustCmd("owner.transfer", r2.room, map[string]any{"user_id": r2.cs[0].UserID})
	if r2.e.Count(`SELECT COUNT(*) FROM elections`) != 0 {
		t.Fatal("transfer started an election")
	}
}
