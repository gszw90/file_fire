package websocket_test

import (
	apperr "file_fire/internal/errors"
	"testing"
	"time"

	"file_fire/internal/testsrv"
)

func waitFrontendOffline(t *testing.T, e *testsrv.Env, room string, count int) {
	t.Helper()
	db := e.DB()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		var n int
		if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM members WHERE room_id = ? AND offline_since IS NOT NULL`, room).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == count {
			return
		}
		select {
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatal("connections did not become offline")
}

func TestFrontendTransferGraceUsesForbidden(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b := e.NewClient(), e.NewClient()
	pa, pb := a.Dial(), b.Dial()
	room, invite := pa.CreateRoom()
	if err := pb.Join(room, invite, "target"); err != nil {
		t.Fatal(err)
	}
	pb.Close()
	waitFrontendOffline(t, e, room, 1)
	if _, err := pa.Cmd("owner.transfer", room, map[string]any{"user_id": b.UserID}); err == nil || err.Code != apperr.ApiErrCodeForbidden {
		t.Fatalf("offline transfer must return forbidden, got %v", err)
	}
	pa.MustCmd("room.resume", room, map[string]any{})
	if owner := pa.Snapshot(room).OwnerID; owner == nil || *owner != a.UserID {
		t.Fatalf("owner changed: %v", owner)
	}
}

func TestFrontendElectionWaitingRestartsNomination(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b, c := e.NewClient(), e.NewClient(), e.NewClient()
	pa, pb, pc := a.Dial(), b.Dial(), c.Dial()
	room, invite := pa.CreateRoom()
	if err := pb.Join(room, invite, "b"); err != nil {
		t.Fatal(err)
	}
	if err := pc.Join(room, a.Invite(room), "c"); err != nil {
		t.Fatal(err)
	}
	pa.MustCmd("room.leave", room, map[string]any{})
	var oldID string
	if err := e.DB().QueryRowContext(t.Context(), `SELECT id FROM elections WHERE room_id = ?`, room).Scan(&oldID); err != nil {
		t.Fatal(err)
	}
	pb.MustCmd("election.nominate", room, map[string]any{"election_id": oldID})
	pb.Close()
	pc.Close()
	waitFrontendOffline(t, e, room, 2)
	e.Clock.Advance(e.Cfg.MemberGracePeriod)
	e.Hub.CheckRoom(room)
	var phase string
	if err := e.DB().QueryRowContext(t.Context(), `SELECT phase FROM elections WHERE room_id = ?`, room).Scan(&phase); err != nil {
		t.Fatal(err)
	}
	if phase != "waiting" {
		t.Fatalf("all offline must wait, got %s", phase)
	}
	returned := b.Dial()
	returned.MustCmd("room.resume", room, map[string]any{})
	fresh := returned.Snapshot(room)
	if fresh.Election == nil || fresh.Election.ID == oldID || fresh.Election.Phase != "nomination" || len(fresh.Election.CandidateIDs) != 0 {
		t.Fatalf("stale election restored: %+v", fresh.Election)
	}
}
