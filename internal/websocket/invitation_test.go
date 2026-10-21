package websocket_test

import (
	apperr "file_fire/internal/errors"
	"sync"
	"testing"

	"file_fire/internal/testsrv"
)

func TestInvitation(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b, c := e.NewClient(), e.NewClient(), e.NewClient()
	pa := a.Dial()
	room, inv1 := pa.CreateRoom()

	// Two identities race for one link: exactly one joins.
	pb, pc := b.Dial(), c.Dial()
	var wg sync.WaitGroup
	errs := make([]*apperr.APIError, 2)
	for i, p := range []*testsrv.Page{pb, pc} {
		wg.Go(func() { errs[i] = p.Join(room, inv1, "ua-"+string(rune('b'+i))) })
	}
	wg.Wait()
	winner, loser := pb, c
	switch {
	case errs[0] == nil && errs[1] != nil && errs[1].Code == apperr.ApiErrCodeInviteUsed:
	case errs[1] == nil && errs[0] != nil && errs[0].Code == apperr.ApiErrCodeInviteUsed:
		winner, loser = pc, b
	default:
		t.Fatalf("race result: %v %v", errs[0], errs[1])
	}
	if n := e.Count(`SELECT COUNT(*) FROM members WHERE room_id = ?`, room); n != 2 {
		t.Fatalf("members %d", n)
	}
	_ = winner

	// Unknown secret → invalid_invite, nothing consumed.
	if err := loser.Dial().Join(room, "x#invite=bogus", "ua"); err == nil || err.Code != apperr.ApiErrCodeInvalidInvite {
		t.Fatalf("bogus invite: %v", err)
	}

	// A second, independent link admits the next person.
	inv2 := a.Invite(room)
	if inv2 == inv1 {
		t.Fatal("invites must differ")
	}
	// An existing member opening a fresh link only resumes; nothing consumed.
	if err := pa.Join(room, inv2, "ua-a"); err != nil {
		t.Fatalf("member rejoin: %v", err)
	}
	if n := e.Count(`SELECT COUNT(*) FROM invitations WHERE consumed_by IS NOT NULL`); n != 1 {
		t.Fatalf("consumed %d", n)
	}
	// Invalid device data fails before anything is consumed.
	pl := loser.Dial()
	if _, err := pl.Cmd("room.join", room, map[string]any{"invite_secret": testsrv.Secret(inv2), "device": map[string]any{}}); err == nil || err.Code != apperr.ApiErrCodeInvalidRequest {
		t.Fatalf("bad device: %v", err)
	}
	if err := pl.Join(room, inv2, "ua-loser"); err != nil {
		t.Fatalf("second invite: %v", err)
	}

	// A banned identity's attempt does not consume the link.
	d := e.NewClient()
	pd := d.Dial()
	if err := pd.Join(room, a.Invite(room), "ua-d"); err != nil {
		t.Fatal(err)
	}
	pa.MustCmd("member.kick", room, map[string]any{"user_id": d.UserID})
	inv3 := a.Invite(room)
	if err := d.Dial().Join(room, inv3, "ua-d2"); err == nil || err.Code != apperr.ApiErrCodeBanned || err.RetryAt == nil {
		t.Fatalf("banned join: %v", err)
	}
	f := e.NewClient()
	if err := f.Dial().Join(room, inv3, "ua-f"); err != nil {
		t.Fatalf("link must survive a banned attempt: %v", err)
	}

	// After leaving, the used link cannot be reused, also across restarts.
	pb2 := winner
	pb2.MustCmd("room.leave", room, map[string]any{})
	leaver := b
	if winner == pc {
		leaver = c
	}
	if err := leaver.Dial().Join(room, inv1, "ua-again"); err == nil || err.Code != apperr.ApiErrCodeInviteUsed {
		t.Fatalf("reuse after leave: %v", err)
	}
	e.Restart(nil)
	g := e.NewClient()
	if err := g.Dial().Join(room, inv1, "ua-g"); err == nil || err.Code != apperr.ApiErrCodeInviteUsed {
		t.Fatalf("reuse after restart: %v", err)
	}
	if n := e.Count(`SELECT COUNT(*) FROM invitations WHERE secret_hash = ?`, testsrv.Secret(inv1)); n != 0 {
		t.Fatal("plaintext invite secret stored")
	}
}
