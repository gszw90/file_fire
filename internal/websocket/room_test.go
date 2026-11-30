package websocket_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/model"
	"file_fire/internal/testsrv"
	"file_fire/internal/websocket"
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

func (electionRoom *elRoom) advance(d time.Duration) {
	electionRoom.e.Clock.Advance(d)
	electionRoom.e.Hub.CheckRoom(electionRoom.t.Context(), electionRoom.room)
}

// waitEl waits until page i's latest snapshot election satisfies ok.
func (electionRoom *elRoom) waitEl(i int, ok func(*dto.ElectionState) bool) *dto.ElectionState {
	var el *dto.ElectionState
	testsrv.Eventually(electionRoom.t, func() bool {
		el = electionRoom.ps[i].Snapshot(electionRoom.room).Election
		return ok(el)
	}, "election state")
	return el
}

// waitOwner waits until the room's owner is want (commands ack before the
// settlement they trigger is committed).
func (electionRoom *elRoom) waitOwner(want *testsrv.Client) {
	electionRoom.t.Helper()
	testsrv.Eventually(electionRoom.t, func() bool { o := electionRoom.ownerID(); return o != nil && *o == want.UserID }, "owner "+want.UserID)
}

func (electionRoom *elRoom) ownerID() *string {
	var v *string
	electionRoom.e.DB().QueryRow(`SELECT owner_id FROM rooms WHERE id = ?`, electionRoom.room).Scan(&v)
	return v
}

func (electionRoom *elRoom) result(i int) dto.ElectionResult {
	ev := electionRoom.ps[i].Wait("election.result", electionRoom.room)
	var res dto.ElectionResult
	json.Unmarshal(ev.Payload, &res)
	return res
}

func (electionRoom *elRoom) ownerLeaves() *dto.ElectionState {
	electionRoom.op.MustCmd("room.leave", electionRoom.room, map[string]any{})
	el := electionRoom.waitEl(0, func(el *dto.ElectionState) bool { return el != nil })
	if el.Phase != model.PhaseNomination || el.Deadline == nil || !el.Deadline.Equal(electionRoom.e.Clock.Now().Add(time.Minute)) {
		electionRoom.t.Fatalf("nomination not started: %+v", el)
	}
	return el
}

func TestElectionZeroOneMany(t *testing.T) {
	t.Run("zero candidates → random online member", func(t *testing.T) {
		r := newElRoom(t, 3)
		r.e.Pick.Store(func(n int) (int, error) { return n - 1, nil })
		r.ownerLeaves()
		r.advance(59 * time.Second)
		if r.ownerID() != nil {
			t.Fatal("decided before the nomination deadline")
		}
		r.advance(time.Second)
		r.waitOwner(r.cs[2])
		if res := r.result(0); res.Outcome != "random" || *res.WinnerID != r.cs[2].UserID || res.Tally == nil {
			t.Fatalf("result %+v", res)
		}
		if n := r.e.Count(`SELECT COUNT(*) FROM messages WHERE room_id = ? AND kind = 'system' AND text LIKE '%成为新的所有者'`, r.room); n != 1 {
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
		lp.MustJoin(r.room, r.cs[0].Invite(r.room), "ua-late") // owner left; any member invites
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
		r.e.Pick.Store(func(n int) (int, error) { return 1, nil })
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
		r.e.Pick.Store(func(n int) (int, error) { return 0, nil })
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
		r.e.Pick.Store(func(n int) (int, error) { return n - 1, nil })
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
		if r.ownerID() != nil {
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
		r.advance(30 * time.Second)
		if r.ownerID() != nil {
			t.Fatal("voter in grace must still be waited for")
		}
		r.advance(4 * time.Minute) // round deadline passes; c0 is past grace by now
		// c0 exceeded grace before the deadline: no longer a valid candidate → c1 is the only one left.
		r.waitOwner(r.cs[1])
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
		if r.ownerID() != nil {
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
	if r.ownerID() != nil {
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
	if o := r.ownerID(); o == nil || *o != r.owner.UserID {
		t.Fatal("ownership lost despite reconnecting")
	}
	// Staying away for the whole timeout starts the election.
	op.Close()
	testsrv.Eventually(t, func() bool {
		return r.e.Count(`SELECT COUNT(*) FROM rooms WHERE id = ? AND owner_offline_since IS NOT NULL`, r.room) == 1
	}, "owner offline again")
	r.advance(r.e.Cfg.OwnerOfflineTimeout)
	if r.ownerID() != nil || r.e.Count(`SELECT COUNT(*) FROM elections WHERE room_id = ? AND phase = 'nomination'`, r.room) != 1 {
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

func TestDestroy(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b := e.NewClient(), e.NewClient()
	pa := a.Dial()
	room, inv := pa.CreateRoom()
	pb := b.Dial()
	pb.MustJoin(room, inv, "ua-b")
	att := pa.Upload(room, "f", "f.txt", []byte("file")).Message.Attachment
	pa.Close()
	pb.Close()
	testsrv.Eventually(t, func() bool {
		return e.Count(`SELECT COUNT(*) FROM members WHERE room_id = ? AND offline_since IS NULL`, room) == 0
	}, "all disconnected")
	// Not empty while members are within grace.
	e.Hub.CheckRoom(t.Context(), room)
	if e.EmptySince(room) != "" {
		t.Fatal("empty during grace")
	}
	disconnect := e.Clock.Now()
	e.Clock.Advance(e.Cfg.MemberGracePeriod + 5*time.Second)
	e.Hub.CheckRoom(t.Context(), room)
	es := e.EmptySince(room)
	if es != disconnect.Add(e.Cfg.MemberGracePeriod).UTC().Format("2006-01-02T15:04:05.000Z07:00") {
		t.Fatalf("empty_since %q should be the grace end", es)
	}
	// Downloads neither revive nor reset the empty timer.
	if st := b.Do("GET", att.DownloadPath, nil, nil); st != 0 {
		t.Fatalf("download %d", st)
	}
	if e.EmptySince(room) != es {
		t.Fatal("download changed empty_since")
	}
	// Re-entry within retention stops the timer.
	pb = b.Dial()
	pb.MustCmd("room.resume", room, map[string]any{})
	if e.EmptySince(room) != "" {
		t.Fatal("re-entry must clear empty_since")
	}
	pb.Close()
	testsrv.Eventually(t, func() bool {
		return e.Count(`SELECT COUNT(*) FROM members WHERE room_id = ? AND offline_since IS NULL`, room) == 0
	}, "offline again")
	e.Clock.Advance(e.Cfg.MemberGracePeriod)
	e.Hub.CheckRoom(t.Context(), room)
	// Expired: access is refused immediately even before the sweeper runs.
	inv2 := a.Invite(room)
	e.Clock.Advance(e.Cfg.EmptyRetention)
	if _, err := b.Dial().Cmd("room.resume", room, map[string]any{}); err == nil || err.Code != apperr.ApiErrCodeRoomDestroyed {
		t.Fatalf("resume after expiry: %v", err)
	}
	if err := e.NewClient().Dial().Join(room, inv2, "ua-x"); err == nil || (err.Code != apperr.ApiErrCodeRoomDestroyed && err.Code != apperr.ApiErrCodeRoomNotFound) {
		t.Fatalf("join after expiry: %v", err)
	}
	testsrv.Eventually(t, func() bool { return e.Count(`SELECT COUNT(*) FROM rooms WHERE id = ?`, room) == 0 }, "cleaned")
	if _, err := os.Stat(filepath.Join(e.Cfg.DataDir, "rooms", room)); !os.IsNotExist(err) {
		t.Fatal("files left")
	}
}

// TestDestroyCleanupFailure: a failing cleanup keeps the room destroying and
// inaccessible; the sweeper finishes it once storage recovers.
func TestDestroyCleanupFailure(t *testing.T) {
	e := testsrv.Start(t, nil)
	a := e.NewClient()
	pa := a.Dial()
	room, _ := pa.CreateRoom()
	att := pa.Upload(room, "f", "f.txt", []byte("file")).Message.Attachment
	dir := filepath.Join(e.Cfg.DataDir, "rooms", room)
	os.Chmod(dir, 0o500) // entries cannot be removed
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	pa.MustCmd("room.dissolve", room, map[string]any{})
	time.Sleep(100 * time.Millisecond)
	if n := e.Count(`SELECT COUNT(*) FROM rooms WHERE id = ? AND status = 'destroying'`, room); n != 1 {
		t.Fatal("room must stay destroying while cleanup fails")
	}
	if st := a.Do("GET", att.DownloadPath, nil, nil); st != int(apperr.ApiErrCodeRoomDestroyed) {
		t.Fatalf("access during failed cleanup: %d", st)
	}
	e.Hub.Sweep(t.Context()) // still failing: no harm
	os.Chmod(dir, 0o700)
	e.Hub.Sweep(t.Context())
	testsrv.Eventually(t, func() bool { return e.Count(`SELECT COUNT(*) FROM rooms WHERE id = ?`, room) == 0 }, "retried cleanup")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("directory left")
	}
}

// Joining shows both members online; a snapshot that leaves the online set
// unchanged does not make every member refetch its room list.
func TestJoinPresence(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b := e.NewClient(), e.NewClient()
	pa := a.Dial()
	room, inv := pa.CreateRoom()
	mark := pa.Mark()
	pb := b.Dial()
	if err := pb.Join(room, inv, "ua-b"); err != nil {
		t.Fatal(err)
	}
	for {
		var s dto.RoomSnapshot
		json.Unmarshal(pa.WaitAfter(mark, websocket.EvtRoomSnapshot, room).Payload, &s)
		mark = pa.Mark()
		if online(s) == 2 {
			break
		}
	}
	pa.MustCmd(websocket.CmdUserRename, "", websocket.RenamePayload{Nickname: "renamed"})
	pa.WaitAfter(mark, websocket.EvtRoomSnapshot, room)
	for _, ev := range pa.Events()[mark:] {
		if ev.Type == websocket.EvtRoomsChanged {
			t.Fatal("rooms.changed without an online change")
		}
	}
}

func online(s dto.RoomSnapshot) int {
	n := 0
	for _, m := range s.Members {
		if m.Online {
			n++
		}
	}
	return n
}

// A member whose grace ends drops out of every member's room list count,
// including pages not subscribed to the room.
func TestPresenceRefreshesRoomLists(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b := e.NewClient(), e.NewClient()
	pa := a.Dial()
	room, inv := pa.CreateRoom()
	pb := b.Dial()
	if err := pb.Join(room, inv, "ua-b"); err != nil {
		t.Fatal(err)
	}
	home := a.Dial()
	mark := home.Mark()
	pb.Close()
	testsrv.Eventually(t, func() bool {
		return e.Count(`SELECT COUNT(*) FROM members WHERE room_id = ? AND offline_since IS NOT NULL`, room) == 1
	}, "b disconnected")
	e.Clock.Advance(e.Cfg.MemberGracePeriod)
	e.Hub.CheckRoom(t.Context(), room)
	home.WaitAfter(mark, websocket.EvtRoomsChanged, "")
	var list struct {
		Rooms []dto.RoomSummary `json:"rooms"`
	}
	if code := a.Do("GET", "/api/room", nil, &list); code != 0 || len(list.Rooms) != 1 || list.Rooms[0].OnlineCount != 1 {
		t.Fatalf("room list after grace: %d %+v", code, list)
	}
}

func TestElectionPickerFailure(t *testing.T) {
	cases := []struct {
		name string
		pick func(int) (int, error)
	}{
		{name: "random source error", pick: func(int) (int, error) { return 0, errors.New("random source unavailable") }},
		{name: "negative index", pick: func(int) (int, error) { return -1, nil }},
		{name: "index past candidates", pick: func(count int) (int, error) { return count, nil }},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			electionRoom := newElRoom(t, 2)
			electionRoom.e.Pick.Store(testCase.pick)
			election := electionRoom.ownerLeaves()
			electionRoom.advance(time.Minute)
			if owner := electionRoom.ownerID(); owner != nil {
				t.Fatalf("failed selection assigned owner: %s", *owner)
			}
			var phase string
			if err := electionRoom.e.DB().QueryRow("SELECT phase FROM elections WHERE id = ?", election.ID).Scan(&phase); err != nil {
				t.Fatal(err)
			}
			if phase != model.PhaseNomination || !electionRoom.e.Hub.Ready() {
				t.Fatalf("failed selection changed election or stopped hub: phase=%s", phase)
			}
			electionRoom.e.Pick.Store(func(int) (int, error) { return 0, nil })
			electionRoom.e.Hub.CheckRoom(t.Context(), electionRoom.room)
			electionRoom.waitOwner(electionRoom.cs[0])
		})
	}
}

func TestDisconnectSnapshotChanges(t *testing.T) {
	for _, name := range []string{"other page stays online", "completed batch", "active batch", "last owner page", "last member page"} {
		t.Run(name, func(t *testing.T) {
			env := testsrv.Start(t, nil)
			owner, guest := env.NewClient(), env.NewClient()
			connect := func(userID string) *websocket.Conn {
				conn, err := env.Hub.Connect(t.Context(), userID)
				if err != nil {
					t.Fatal(err)
				}
				return conn
			}
			dispatch := func(conn *websocket.Conn, command, roomID string, payload any) {
				body, err := json.Marshal(payload)
				if err != nil {
					t.Fatal(err)
				}
				data, err := json.Marshal(dto.Envelope{V: 1, Type: command, RoomID: roomID, RequestID: command, Payload: body})
				if err != nil {
					t.Fatal(err)
				}
				env.Hub.Dispatch(t.Context(), conn, data)
			}
			drain := func(conn *websocket.Conn) []dto.Envelope {
				var events []dto.Envelope
				for {
					select {
					case data := <-conn.Out():
						var event dto.Envelope
						if err := json.Unmarshal(data, &event); err != nil {
							t.Fatal(err)
						}
						if event.Type == websocket.EvtCommandError {
							t.Fatalf("command failed: %s", data)
						}
						events = append(events, event)
					default:
						return events
					}
				}
			}
			ownerConn := connect(owner.UserID)
			dispatch(ownerConn, websocket.CmdRoomCreate, "", struct{}{})
			var created websocket.RoomCreatedPayload
			for _, event := range drain(ownerConn) {
				if event.Type == websocket.EvtCommandAck {
					if err := json.Unmarshal(event.Payload, &created); err != nil {
						t.Fatal(err)
					}
				}
			}
			if created.RoomID == "" {
				t.Fatal("room creation returned no room")
			}
			inviteURL, err := env.Hub.CreateInvite(t.Context(), owner.UserID, created.RoomID, "")
			if err != nil {
				t.Fatal(err)
			}
			guestConn := connect(guest.UserID)
			dispatch(guestConn, websocket.CmdRoomJoin, created.RoomID, websocket.JoinPayload{InviteSecret: testsrv.Secret(inviteURL), DeviceID: "guest-device"})
			closingConn, observingConn := ownerConn, guestConn
			if name == "last member page" {
				closingConn, observingConn = guestConn, ownerConn
			} else if name != "last owner page" {
				closingConn = connect(owner.UserID)
				dispatch(closingConn, websocket.CmdRoomResume, created.RoomID, struct{}{})
			}
			if name == "active batch" || name == "completed batch" {
				batch, _, err := env.Hub.CreateBatch(t.Context(), owner.UserID, created.RoomID,
					dto.BatchRequest{ConnectionID: closingConn.ID, SubmissionID: "upload"},
					func() ([]dto.UploadItem, error) {
						return []dto.UploadItem{{UploadID: "item", ClientMessageID: "message", Name: "file.txt", SizeBytes: 1, Status: dto.ItemPending}}, nil
					})
				if err != nil {
					t.Fatal(err)
				}
				if name == "completed batch" {
					if err := env.Hub.CompleteBatch(t.Context(), owner.UserID, created.RoomID, batch.BatchID); err != nil {
						t.Fatal(err)
					}
				}
			}
			drain(ownerConn)
			drain(guestConn)
			drain(closingConn)
			env.Hub.Disconnect(closingConn)
			snapshots := []dto.RoomSnapshot{}
			for _, event := range drain(observingConn) {
				if event.Type == websocket.EvtRoomSnapshot {
					var snapshot dto.RoomSnapshot
					if err := json.Unmarshal(event.Payload, &snapshot); err != nil {
						t.Fatal(err)
					}
					snapshots = append(snapshots, snapshot)
				}
			}
			wantSnapshot := name == "active batch" || name == "last owner page" || name == "last member page"
			if !wantSnapshot {
				if len(snapshots) != 0 {
					t.Fatalf("unchanged room broadcast %d snapshots", len(snapshots))
				}
			} else {
				if len(snapshots) != 1 {
					t.Fatalf("changed room broadcast %d snapshots", len(snapshots))
				}
				snapshot := snapshots[0]
				if snapshot.OwnerOnline != (name != "last owner page") || len(snapshot.UploadingUserIDs) != 0 {
					t.Fatalf("incorrect owner/upload state: %+v", snapshot)
				}
				for _, member := range snapshot.Members {
					if member.UserID == closingConn.UserID && name != "active batch" && (member.OfflineSince == nil || !member.Online) {
						t.Fatalf("disconnected member must have offline time and remain in grace: %+v", member)
					}
				}
			}
			env.Hub.Disconnect(closingConn)
			if events := drain(observingConn); len(events) != 0 {
				t.Fatalf("repeated disconnect emitted events: %+v", events)
			}
		})
	}
}

func TestMembershipNotices(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b, c := e.NewClient(), e.NewClient(), e.NewClient()
	pa := a.Dial()
	var created map[string]any
	json.Unmarshal(pa.MustCmd("room.create", "", map[string]any{}), &created)
	room, _ := created["room_id"].(string)
	if _, ok := created["invite_url"]; ok || e.Count(`SELECT COUNT(*) FROM invitations WHERE room_id = ?`, room) != 0 {
		t.Fatalf("room.create issued an invitation: %v", created)
	}
	pb, pc := b.Dial(), c.Dial()
	pb.MustJoin(room, a.Invite(room), "ua-b")
	pc.MustJoin(room, a.Invite(room), "ua-c")
	pb.MustCmd("room.leave", room, map[string]any{})
	pa.MustCmd("member.kick", room, map[string]any{"user_id": c.UserID})

	var hist dto.HistoryPage
	a.Do("GET", "/api/room/"+room+"/message?after_seq=0", nil, &hist)
	want := []string{
		a.Nick + " 邀请 " + b.Nick + " 加入了会话",
		a.Nick + " 邀请 " + c.Nick + " 加入了会话",
		b.Nick + " 离开了会话",
		a.Nick + " 将 " + c.Nick + " 移出了会话",
	}
	var got []string
	for _, m := range hist.Messages {
		if m.Kind == model.KindSystem {
			got = append(got, m.Text)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("notices %q, want %q", got, want)
	}
	pa.WaitAfter(0, "message.created", room) // owner saw them live
}

func TestDeleteAttachment(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b, c := e.NewClient(), e.NewClient(), e.NewClient()
	pa := a.Dial()
	room, inv := pa.CreateRoom()
	pb, pc := b.Dial(), c.Dial()
	pb.MustJoin(room, inv, "ua-b")
	pc.MustJoin(room, a.Invite(room), "ua-c")
	byB := pb.Upload(room, "b-file", "b.txt", []byte("bbbb")).Message
	byC := pc.Upload(room, "c-file", "c.txt", []byte("cc")).Message

	del := func(p *testsrv.Page, m *dto.ChatMessage) (dto.ChatMessage, *apperr.APIError) {
		raw, err := p.Cmd("attachment.delete", room, map[string]any{"attachment_id": m.Attachment.ID})
		var v websocket.MessagePayload
		json.Unmarshal(raw, &v)
		return v.Message, err
	}
	if _, err := del(pc, byB); err == nil || err.Code != apperr.ApiErrCodeForbidden {
		t.Fatalf("other member delete: %v", err)
	}
	mark := pc.Mark()
	got, err := del(pb, byB) // uploader
	if err != nil || got.ID != byB.ID || got.Seq != byB.Seq || got.Kind != model.KindSystem || got.Attachment != nil ||
		got.Text != b.Nick+" 删除了文件 b.txt" {
		t.Fatalf("uploader delete: %v %+v", err, got)
	}
	ev := pc.WaitAfter(mark, websocket.EvtMessageUpdated, room)
	var upd websocket.MessagePayload
	json.Unmarshal(ev.Payload, &upd)
	if upd.Message.ID != byB.ID {
		t.Fatalf("message.updated: %+v", upd.Message)
	}
	if code, _ := testsrv.Decode(b.Raw("GET", byB.Attachment.DownloadPath, nil, nil), nil); code != int(apperr.ApiErrCodeNotFound) {
		t.Fatalf("download after delete: code %d", code)
	}
	if _, err := del(pb, byB); err == nil || err.Code != apperr.ApiErrCodeNotFound {
		t.Fatalf("second delete: %v", err)
	}
	if _, err := del(pa, byC); err != nil { // owner
		t.Fatalf("owner delete: %v", err)
	}
	if n := e.Count(`SELECT used_bytes FROM rooms WHERE id = ?`, room); n != 0 {
		t.Fatalf("used_bytes = %d after deleting everything", n)
	}
	if n := e.Count(`SELECT COUNT(*) FROM attachments WHERE room_id = ?`, room); n != 0 {
		t.Fatalf("%d attachment rows left", n)
	}
}
