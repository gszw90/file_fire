package websocket_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	ws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/model"
	"file_fire/internal/testsrv"
)

func TestMessage(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b := e.NewClient(), e.NewClient()
	pa := a.Dial()
	room, inv := pa.CreateRoom()
	pb := b.Dial()
	if err := pb.Join(room, inv, "ua-b"); err != nil {
		t.Fatal(err)
	}
	pb.Wait("message.created", room) // b's own join notice
	afterJoin := pb.Mark()

	if _, err := pa.Send(room, "blank", " \n\t "); err == nil || err.Code != apperr.ApiErrCodeInvalidRequest {
		t.Fatalf("blank text: %v", err)
	}
	// Seq 1 is b's join notice.
	exact := "第一行\n" + strings.Repeat("字", 10_000-8) + "\n  x"
	m, err := pa.Send(room, "exact", exact)
	if err != nil || m.Text != exact || m.Seq != 2 {
		t.Fatalf("10000 code points: %v %d", err, m.Seq)
	}
	if _, err := pa.Send(room, "over", exact+"a"); err == nil || err.Code != apperr.ApiErrCodeTextTooLong {
		t.Fatalf("10001 code points: %v", err)
	}
	// Same key resend returns the original; different text conflicts.
	again, err := pa.Send(room, "exact", exact)
	if err != nil || again.ID != m.ID || again.Seq != 2 {
		t.Fatalf("resend: %v %+v", err, again)
	}
	if _, err := pa.Send(room, "exact", "other"); err == nil || err.Code != apperr.ApiErrCodeIdempotencyConflict {
		t.Fatalf("conflict: %v", err)
	}
	// Rejected sends consumed no seq.
	m2, _ := pa.Send(room, "next", "hi")
	if m2.Seq != 3 || e.Count(`SELECT COUNT(*) FROM messages WHERE room_id = ?`, room) != 3 {
		t.Fatalf("seq after rejects: %d", m2.Seq)
	}
	// The other member receives the server event with the same id.
	got := pb.WaitAfter(afterJoin, "message.created", room)
	var ev struct {
		Message dto.ChatMessage `json:"message"`
	}
	json.Unmarshal(got.Payload, &ev)
	if ev.Message.ID != m.ID || ev.Message.Sender.UserID != a.UserID || ev.Message.Sender.Nickname != a.Nick {
		t.Fatalf("broadcast: %+v", ev.Message)
	}

	// Subscribing while messages are committed concurrently leaves no gap:
	// every seq after the first snapshot's last_message_seq arrives live.
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range 60 {
			pa.Send(room, "c"+string(rune('A'+i%26))+string(rune('a'+i/26)), "concurrent")
		}
	})
	pc := b.Dial()
	pc.MustCmd("room.resume", room, map[string]any{})
	wg.Wait()
	last := int64(e.Count(`SELECT last_message_seq FROM rooms WHERE id = ?`, room))
	first := int64(-1)
	seen := map[int64]bool{}
	testsrv.Eventually(t, func() bool {
		first, seen = -1, map[int64]bool{}
		for _, ev := range pc.Events() {
			switch ev.Type {
			case "room.snapshot":
				if first < 0 {
					var s dto.RoomSnapshot
					json.Unmarshal(ev.Payload, &s)
					first = s.LastMessageSeq
				}
			case "message.created":
				var v struct {
					Message dto.ChatMessage `json:"message"`
				}
				json.Unmarshal(ev.Payload, &v)
				seen[v.Message.Seq] = true
			}
		}
		return seen[last]
	}, "last message delivered")
	for s := first + 1; s <= last; s++ {
		if !seen[s] {
			t.Fatalf("gap at seq %d (first=%d last=%d)", s, first, last)
		}
	}
}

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
	if _, err := pl.Cmd("room.join", room, map[string]any{"invite_secret": testsrv.Secret(inv2), "device_id": ""}); err == nil || err.Code != apperr.ApiErrCodeInvalidRequest {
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
	winner.MustCmd("room.leave", room, map[string]any{})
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

func TestOwner(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b, c := e.NewClient(), e.NewClient(), e.NewClient()
	pa := a.Dial()
	room, inv := pa.CreateRoom()
	pb, pc := b.Dial(), c.Dial()
	pb.MustJoin(room, inv, "ua-b")
	pc.MustJoin(room, a.Invite(room), "ua-c")

	for _, cmd := range []string{"member.kick", "owner.transfer"} {
		if _, err := pb.Cmd(cmd, room, map[string]any{"user_id": c.UserID}); err == nil || err.Code != apperr.ApiErrCodeForbidden {
			t.Fatalf("member %s: %v", cmd, err)
		}
	}
	if _, err := pb.Cmd("room.dissolve", room, map[string]any{}); err == nil || err.Code != apperr.ApiErrCodeForbidden {
		t.Fatalf("member dissolve: %v", err)
	}
	// Transfer only to an actually connected member: grace is offline.
	pc.Close()
	testsrv.Eventually(t, func() bool {
		return e.Count(`SELECT COUNT(*) FROM members WHERE user_id = ? AND offline_since IS NOT NULL`, c.UserID) == 1
	}, "c offline")
	if _, err := pa.Cmd("owner.transfer", room, map[string]any{"user_id": c.UserID}); err == nil || err.Code != apperr.ApiErrCodeForbidden {
		t.Fatalf("transfer to member in grace: %v", err)
	}
	if _, err := pa.Cmd("owner.transfer", room, map[string]any{"user_id": a.UserID}); err == nil {
		t.Fatal("transfer to self accepted")
	}
	mark := pb.Mark()
	pa.MustCmd("owner.transfer", room, map[string]any{"user_id": b.UserID})
	pb.WaitAfter(mark, "room.snapshot", room)
	if s := pb.Snapshot(room); s.OwnerID == nil || *s.OwnerID != b.UserID || s.Status != "active" || s.Election != nil {
		t.Fatalf("after transfer: %+v", s)
	}
	// The former owner's management is refused immediately.
	if _, err := pa.Cmd("member.kick", room, map[string]any{"user_id": b.UserID}); err == nil || err.Code != apperr.ApiErrCodeForbidden {
		t.Fatalf("old owner kick: %v", err)
	}
	// During an election management is paused but chat continues.
	pb.MustCmd("room.leave", room, map[string]any{})
	if _, err := pa.Cmd("member.kick", room, map[string]any{"user_id": c.UserID}); err == nil || err.Code != apperr.ApiErrCodeElectionInProgress {
		t.Fatalf("kick during election: %v", err)
	}
	if _, err := pa.Cmd("room.dissolve", room, map[string]any{}); err == nil || err.Code != apperr.ApiErrCodeElectionInProgress {
		t.Fatalf("dissolve during election: %v", err)
	}
	if _, err := pa.Send(room, "chat", "still chatting"); err != nil {
		t.Fatal(err)
	}
}

func TestBan(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b, c := e.NewClient(), e.NewClient(), e.NewClient()
	pa := a.Dial()
	room, inv := pa.CreateRoom()
	pb1, pb2 := b.Dial(), b.Dial()
	if err := pb1.Join(room, inv, "device-B"); err != nil {
		t.Fatal(err)
	}
	pb2.MustCmd("room.resume", room, map[string]any{})
	pb1.Send(room, "kept", "content stays after kick")

	pa.MustCmd("member.kick", room, map[string]any{"user_id": b.UserID})
	for _, p := range []*testsrv.Page{pb1, pb2} {
		ev := p.Wait("member.removed", room)
		var v struct {
			Reason  string     `json:"reason"`
			RetryAt *time.Time `json:"retry_at"`
		}
		json.Unmarshal(ev.Payload, &v)
		if v.Reason != "kicked" || v.RetryAt == nil || !v.RetryAt.Equal(e.Clock.Now().Add(time.Hour)) {
			t.Fatalf("kicked payload %+v", v)
		}
	}
	if _, err := pb1.Send(room, "after", "x"); err == nil || err.Code != apperr.ApiErrCodeNotMember {
		t.Fatalf("send after kick: %v", err)
	}
	if n := e.Count(`SELECT COUNT(*) FROM messages WHERE client_message_id = 'kept'`); n != 1 {
		t.Fatal("kicked member's content removed")
	}
	// Same identity on a new device, or a new identity on the same device: refused.
	if err := b.Dial().Join(room, a.Invite(room), "device-new"); err == nil || err.Code != apperr.ApiErrCodeBanned {
		t.Fatalf("same user: %v", err)
	}
	if err := c.Dial().Join(room, a.Invite(room), "device-B"); err == nil || err.Code != apperr.ApiErrCodeBanned || err.RetryAt == nil {
		t.Fatalf("same device: %v", err)
	}
	// A missing or over-long device id is rejected before any ban lookup.
	for _, dev := range []string{"", strings.Repeat("x", 65)} {
		if err := e.NewClient().Dial().Join(room, a.Invite(room), dev); err == nil || err.Code != apperr.ApiErrCodeInvalidRequest {
			t.Fatalf("device id %q: %v", dev, err)
		}
	}
	// Same IP (all clients are 127.0.0.1) but different identity and device: allowed.
	d := e.NewClient()
	if err := d.Dial().Join(room, a.Invite(room), "device-D"); err != nil {
		t.Fatalf("same IP different person: %v", err)
	}
	// Bans survive restart and expire after one hour.
	e.Restart(nil)
	pa = a.Dial()
	pa.MustCmd("room.resume", room, map[string]any{})
	if err := b.Dial().Join(room, a.Invite(room), "device-new"); err == nil || err.Code != apperr.ApiErrCodeBanned {
		t.Fatalf("after restart: %v", err)
	}
	// The device key survives restart, so the device hash still matches.
	if err := e.NewClient().Dial().Join(room, a.Invite(room), "device-B"); err == nil || err.Code != apperr.ApiErrCodeBanned {
		t.Fatalf("same device after restart: %v", err)
	}
	e.Clock.Advance(time.Hour)
	e.Hub.Sweep(t.Context())
	if n := e.Count(`SELECT COUNT(*) FROM bans`); n != 0 {
		t.Fatal("expired ban not removed")
	}
	if err := b.Dial().Join(room, a.Invite(room), "device-B"); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	// Raw device ids are never stored.
	raw, _ := os.ReadFile(filepath.Join(e.Cfg.DataDir, "store.sqlite"))
	wal, _ := os.ReadFile(filepath.Join(e.Cfg.DataDir, "store.sqlite-wal"))
	for _, blob := range [][]byte{raw, wal} {
		if bytes.Contains(blob, []byte("device-B")) {
			t.Fatal("raw device id persisted")
		}
	}
}

// TestBanWithoutDeviceHash: a kicked user without a device hash (a room
// creator) produces a ban that no other device can match.
func TestBanWithoutDeviceHash(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b, c := e.NewClient(), e.NewClient(), e.NewClient()
	pb := b.Dial()
	room, inv := pb.CreateRoom() // b has no device hash
	pa := a.Dial()
	pa.MustJoin(room, inv, "device-A")
	pb.MustCmd("owner.transfer", room, map[string]any{"user_id": a.UserID})
	pa.MustCmd("member.kick", room, map[string]any{"user_id": b.UserID})
	if n := e.Count(`SELECT COUNT(*) FROM bans WHERE device_hash IS NULL`); n != 1 {
		t.Fatal("ban without device hash expected")
	}
	if err := c.Dial().Join(room, a.Invite(room), "device-C"); err != nil {
		t.Fatalf("unrelated device blocked: %v", err)
	}
}

func TestDissolve(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b := e.NewClient(), e.NewClient()
	pa := a.Dial()
	room, inv := pa.CreateRoom()
	pb := b.Dial()
	pb.MustJoin(room, inv, "ua-b")
	att := pb.Upload(room, "f", "f.txt", []byte("data")).Message.Attachment
	pa.MustCmd("room.dissolve", room, map[string]any{})
	for _, p := range []*testsrv.Page{pa, pb} {
		ev := p.Wait("room.destroyed", room)
		var v struct{ Reason string }
		json.Unmarshal(ev.Payload, &v)
		if v.Reason != "dissolved" {
			t.Fatalf("reason %q", v.Reason)
		}
	}
	// Every access fails at once; cleanup removes files and rows.
	if _, err := pb.Send(room, "late", "x"); err == nil || (err.Code != apperr.ApiErrCodeRoomDestroyed && err.Code != apperr.ApiErrCodeRoomNotFound) {
		t.Fatalf("send after dissolve: %v", err)
	}
	if st := b.Do("GET", att.DownloadPath, nil, nil); st != int(apperr.ApiErrCodeRoomDestroyed) && st != int(apperr.ApiErrCodeRoomNotFound) && st != int(apperr.ApiErrCodeNotFound) {
		t.Fatalf("download after dissolve: %d", st)
	}
	testsrv.Eventually(t, func() bool { return e.Count(`SELECT COUNT(*) FROM rooms WHERE id = ?`, room) == 0 }, "rows cleaned")
	for _, tbl := range []string{"messages", "attachments", "invitations", "members", "bans", "elections"} {
		if n := e.Count(`SELECT COUNT(*) FROM `+tbl+` WHERE room_id = ?`, room); n != 0 {
			t.Fatalf("%s left: %d", tbl, n)
		}
	}
	if _, err := os.Stat(filepath.Join(e.Cfg.DataDir, "rooms", room)); !os.IsNotExist(err) {
		t.Fatal("room directory not removed")
	}
	if n := e.Count(`SELECT COUNT(*) FROM users WHERE id IN (?, ?)`, a.UserID, b.UserID); n != 2 {
		t.Fatal("identities must survive room destruction")
	}
}

func TestRenameRoom(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b := e.NewClient(), e.NewClient()
	pa := a.Dial()
	room, inv := pa.CreateRoom()
	pb := b.Dial()
	pb.MustJoin(room, inv, "ua-b")

	if _, err := pb.Cmd("room.rename", room, map[string]any{"name": "x"}); err == nil || err.Code != apperr.ApiErrCodeForbidden {
		t.Fatalf("member rename: %v", err)
	}
	long := string(bytes.Repeat([]byte("名"), 41))
	if _, err := pa.Cmd("room.rename", room, map[string]any{"name": long}); err == nil || err.Code != apperr.ApiErrCodeInvalidRequest {
		t.Fatalf("41-rune name: %v", err)
	}
	mark := pb.Mark()
	pa.MustCmd("room.rename", room, map[string]any{"name": "  设计稿  "})
	pb.WaitAfter(mark, "room.snapshot", room)
	if s := pb.Snapshot(room); s.Name != "设计稿" {
		t.Fatalf("snapshot name %q", s.Name)
	}
	var list struct {
		Rooms []struct {
			RoomID string `json:"room_id"`
			Name   string `json:"name"`
		} `json:"rooms"`
	}
	if code := b.Do("GET", "/api/room", nil, &list); code != 0 || len(list.Rooms) != 1 || list.Rooms[0].Name != "设计稿" {
		t.Fatalf("room list: %d %+v", code, list)
	}
	// Blank clears the name.
	pa.MustCmd("room.rename", room, map[string]any{"name": " "})
	if code := b.Do("GET", "/api/room", nil, &list); code != 0 || list.Rooms[0].Name != "" {
		t.Fatalf("cleared: %+v", list)
	}
}

func TestRecoverOwnerTimeout(t *testing.T) {
	for _, tc := range []struct {
		name         string
		disconnected bool
		empty        bool
		downtime     time.Duration
		timeout      time.Duration
		electing     bool
	}{
		{name: "online owner starts timeout at startup", downtime: time.Hour, timeout: 30 * time.Minute},
		{name: "offline owner before deadline", disconnected: true, downtime: 30*time.Minute - time.Millisecond, timeout: 30 * time.Minute},
		{name: "offline owner at deadline", disconnected: true, downtime: 30 * time.Minute, timeout: 30 * time.Minute, electing: true},
		{name: "offline owner past deadline", disconnected: true, downtime: 31 * time.Minute, timeout: 30 * time.Minute, electing: true},
		{name: "shortened timeout", disconnected: true, downtime: 20 * time.Minute, timeout: 10 * time.Minute, electing: true},
		{name: "extended timeout", disconnected: true, downtime: 40 * time.Minute, timeout: time.Hour},
		{name: "empty room retains owner before deadline", disconnected: true, empty: true, downtime: 20 * time.Minute, timeout: 30 * time.Minute},
		{name: "empty room owner reaches deadline", disconnected: true, empty: true, downtime: 30 * time.Minute, timeout: 30 * time.Minute, electing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := testsrv.Start(t, nil)
			a, b := e.NewClient(), e.NewClient()
			pa, pb := a.Dial(), b.Dial()
			room, invitation := pa.CreateRoom()
			pb.MustJoin(room, invitation, "ua-b")
			since := e.Clock.Now()
			if tc.disconnected {
				pa.Close()
				testsrv.Eventually(t, func() bool {
					return e.Count(`SELECT COUNT(*) FROM rooms WHERE id = ? AND owner_offline_since IS NOT NULL`, room) == 1
				}, "owner disconnected")
			}
			if tc.empty {
				pb.Close()
				testsrv.Eventually(t, func() bool {
					return e.Count(`SELECT COUNT(*) FROM members WHERE room_id = ? AND offline_since IS NULL`, room) == 0
				}, "members disconnected")
				e.Clock.Advance(e.Cfg.MemberGracePeriod)
				e.Hub.CheckRoom(t.Context(), room)
				if e.EmptySince(room) == "" {
					t.Fatal("room must be empty before restart")
				}
			}
			e.Stop()
			e.Clock.Advance(tc.downtime - e.Clock.Now().Sub(since))
			e.Cfg.OwnerOfflineTimeout = tc.timeout
			if err := e.TryOpen(); err != nil {
				t.Fatal(err)
			}
			if tc.electing {
				if n := e.Count(`SELECT COUNT(*) FROM rooms WHERE id = ? AND owner_id IS NULL AND status = ?`, room, model.RoomElecting); n != 1 {
					t.Fatal("overdue owner must enter election at startup")
				}
				if n := e.Count(`SELECT COUNT(*) FROM elections WHERE room_id = ? AND phase = ?`, room, model.PhaseWaiting); n != 1 {
					t.Fatal("election must wait while nobody is connected")
				}
				return
			}
			if !tc.disconnected {
				since = e.Clock.Now()
			}
			if n := e.Count(`SELECT COUNT(*) FROM rooms WHERE id = ? AND owner_id = ? AND status = ? AND owner_offline_since = ?`, room, a.UserID, model.RoomActive, model.TS(since)); n != 1 {
				t.Fatal("owner and original offline deadline must survive restart")
			}
			if n := e.Count(`SELECT COUNT(*) FROM elections WHERE room_id = ?`, room); n != 0 {
				t.Fatal("owner must not enter election before the configured timeout")
			}
			e.Restart(nil)
			e.Clock.Advance(since.Add(tc.timeout).Sub(e.Clock.Now()))
			e.Hub.CheckRoom(t.Context(), room)
			if n := e.Count(`SELECT COUNT(*) FROM rooms WHERE id = ? AND owner_id IS NULL AND status = ?`, room, model.RoomElecting); n != 1 {
				t.Fatal("repeated restart must not extend the owner timeout")
			}
		})
	}
}

func TestRecoverTransaction(t *testing.T) {
	for _, tc := range []struct {
		name    string
		trigger string
	}{
		{name: "commit"},
		{name: "owner update rolls back members", trigger: `CREATE TRIGGER fail_recovery BEFORE UPDATE OF owner_offline_since ON rooms BEGIN SELECT RAISE(ABORT, 'forced recovery'); END`},
		{name: "election update rolls back all changes", trigger: `CREATE TRIGGER fail_recovery BEFORE UPDATE OF phase ON elections BEGIN SELECT RAISE(ABORT, 'forced recovery'); END`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := testsrv.Start(t, nil)
			a := e.NewClient()
			room, _ := a.Dial().CreateRoom()
			e.Stop()
			store := e.DB()
			for _, stmt := range []string{
				`UPDATE members SET offline_since = NULL`,
				`UPDATE rooms SET owner_offline_since = NULL`,
				`INSERT INTO elections (id, room_id, phase, round, deadline) VALUES ('e', ?, 'voting', 1, '2026-10-29T00:00:00.000Z')`,
				`INSERT INTO election_candidates (id, election_id, user_id) VALUES ('c', 'e', 'u')`,
				`INSERT INTO election_voters (id, election_id, round, user_id) VALUES ('v', 'e', 1, 'u')`,
				`INSERT INTO election_votes (id, election_id, round, voter_id) VALUES ('vote', 'e', 1, 'u')`,
			} {
				var args []any
				if strings.Contains(stmt, "?") {
					args = append(args, room)
				}
				if _, err := store.ExecContext(t.Context(), stmt, args...); err != nil {
					t.Fatal(err)
				}
			}
			if tc.trigger != "" {
				if _, err := store.ExecContext(t.Context(), tc.trigger); err != nil {
					t.Fatal(err)
				}
			}
			err := e.TryOpen()
			if tc.trigger != "" {
				if err == nil || !strings.Contains(err.Error(), "forced recovery") {
					t.Fatalf("expected recovery failure, got %v", err)
				}
				if e.Count(`SELECT COUNT(*) FROM members WHERE offline_since IS NULL`) != 1 ||
					e.Count(`SELECT COUNT(*) FROM rooms WHERE owner_offline_since IS NULL`) != 1 ||
					e.Count(`SELECT COUNT(*) FROM elections WHERE phase = 'voting' AND round = 1 AND deadline IS NOT NULL`) != 1 {
					t.Fatal("failed recovery left partial updates")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if e.Count(`SELECT COUNT(*) FROM members WHERE offline_since = ?`, model.TS(e.Clock.Now())) != 1 ||
					e.Count(`SELECT COUNT(*) FROM rooms WHERE owner_offline_since = ?`, model.TS(e.Clock.Now())) != 1 ||
					e.Count(`SELECT COUNT(*) FROM elections WHERE phase = 'waiting' AND round = 0 AND deadline IS NULL`) != 1 {
					t.Fatal("recovery did not update members, owner and election together")
				}
			}
			for _, table := range []string{"election_candidates", "election_voters", "election_votes"} {
				want := 0
				if tc.trigger != "" {
					want = 1
				}
				if got := e.Count("SELECT COUNT(*) FROM " + table); got != want {
					t.Fatalf("%s: got %d rows, want %d", table, got, want)
				}
			}
		})
	}
}

func TestSlowConnectionStaysConnected(t *testing.T) {
	env := testsrv.Start(t, nil)
	user := env.NewClient()
	conn, err := env.Hub.Connect(t.Context(), user.UserID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { env.Hub.Disconnect(conn) })
	const count = 160
	const extra = 40
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		for index := range count {
			data := []byte(fmt.Sprintf(`{"v":1,"type":"unknown","request_id":"request-%d","payload":{}}`, index))
			env.Hub.Dispatch(t.Context(), conn, data)
		}
	}()
	select {
	case <-sent:
	case <-time.After(2 * time.Second):
		t.Fatal("slow connection blocked message dispatch")
	}
	select {
	case <-conn.Done():
		t.Fatal("output backlog disconnected the client")
	case <-time.After(250 * time.Millisecond):
	}
	for index := range count + extra + 1 {
		if index == 64 {
			for offset := range extra {
				data := []byte(fmt.Sprintf(`{"v":1,"type":"unknown","request_id":"request-%d","payload":{}}`, count+offset))
				env.Hub.Dispatch(t.Context(), conn, data)
			}
		}
		select {
		case data := <-conn.Out():
			var event dto.Envelope
			if err := json.Unmarshal(data, &event); err != nil {
				t.Fatal(err)
			}
			if index == 0 {
				if event.Type != "connection.ready" {
					t.Fatalf("first event: %s", event.Type)
				}
			} else if event.Type != "command.error" || event.RequestID != fmt.Sprintf("request-%d", index-1) {
				t.Fatalf("event %d out of order: %+v", index, event)
			}
		case <-time.After(time.Second):
			t.Fatalf("event %d was lost after the backlog drained", index)
		}
	}
	for index := range count {
		data := []byte(fmt.Sprintf(`{"v":1,"type":"unknown","request_id":"closing-%d","payload":{}}`, index))
		env.Hub.Dispatch(t.Context(), conn, data)
	}
	env.Hub.Disconnect(conn)
	select {
	case <-conn.Done():
	default:
		t.Fatal("explicit disconnect did not close the connection")
	}
}

type socketWriteGate struct {
	active      atomic.Bool
	blocked     chan struct{}
	release     chan struct{}
	closed      chan struct{}
	blockedOnce sync.Once
	closeOnce   sync.Once
}

type gatedSocketListener struct {
	net.Listener
	gate *socketWriteGate
}

func (listener *gatedSocketListener) Accept() (net.Conn, error) {
	conn, err := listener.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &gatedSocketConn{Conn: conn, gate: listener.gate}, nil
}

type gatedSocketConn struct {
	net.Conn
	gate *socketWriteGate
}

func (conn *gatedSocketConn) Write(data []byte) (int, error) {
	if conn.gate.active.Load() {
		conn.gate.blockedOnce.Do(func() { close(conn.gate.blocked) })
		select {
		case <-conn.gate.release:
		case <-conn.gate.closed:
			return 0, net.ErrClosed
		}
	}
	return conn.Conn.Write(data)
}

func (conn *gatedSocketConn) Close() error {
	conn.gate.closeOnce.Do(func() { close(conn.gate.closed) })
	return conn.Conn.Close()
}

func TestSlowSocketWriteStaysConnected(t *testing.T) {
	env := testsrv.Start(t, nil)
	user := env.NewClient()
	gate := &socketWriteGate{blocked: make(chan struct{}), release: make(chan struct{}), closed: make(chan struct{})}
	release := sync.OnceFunc(func() { close(gate.release) })
	defer release()
	router := gin.New()
	router.GET("/ws", func(ctx *gin.Context) {
		ctx.Set("file_fire.user", dto.User{UserID: user.UserID})
		env.Hub.Handler(ctx)
	})
	server := httptest.NewUnstartedServer(router)
	server.Listener = &gatedSocketListener{Listener: server.Listener, gate: gate}
	server.Start()
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	conn, _, err := ws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatal(err)
	}
	gate.active.Store(true)
	if err := conn.Write(ctx, ws.MessageText, []byte(`{"v":1,"type":"unknown","request_id":"slow-write","payload":{}}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gate.blocked:
	case <-ctx.Done():
		t.Fatal("server write did not block")
	}
	select {
	case <-gate.closed:
		t.Fatal("blocked write closed the connection")
	case <-time.After(11 * time.Second):
	}
	release()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("write did not resume: %v", err)
	}
	var event dto.Envelope
	if err := json.Unmarshal(data, &event); err != nil {
		t.Fatal(err)
	}
	if event.Type != "command.error" || event.RequestID != "slow-write" {
		t.Fatalf("unexpected resumed reply: %+v", event)
	}
}

func TestSlowConnectionDoesNotBlockOtherUser(t *testing.T) {
	env := testsrv.Start(t, nil)
	slowUser, fastUser := env.NewClient(), env.NewClient()
	slowConn, err := env.Hub.Connect(t.Context(), slowUser.UserID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { env.Hub.Disconnect(slowConn) })
	fastConn, err := env.Hub.Connect(t.Context(), fastUser.UserID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { env.Hub.Disconnect(fastConn) })
	select {
	case <-fastConn.Out():
	case <-time.After(time.Second):
		t.Fatal("fast connection did not receive ready event")
	}
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		for index := range 160 {
			data := []byte(fmt.Sprintf(`{"v":1,"type":"unknown","request_id":"slow-%d","payload":{}}`, index))
			env.Hub.Dispatch(t.Context(), slowConn, data)
		}
		env.Hub.Dispatch(t.Context(), fastConn, []byte(`{"v":1,"type":"unknown","request_id":"fast","payload":{}}`))
	}()
	select {
	case <-sent:
	case <-time.After(time.Second):
		t.Fatal("slow connection blocked dispatch for another user")
	}
	select {
	case data := <-fastConn.Out():
		var event dto.Envelope
		if err := json.Unmarshal(data, &event); err != nil {
			t.Fatal(err)
		}
		if event.Type != "command.error" || event.RequestID != "fast" {
			t.Fatalf("unexpected reply for fast user: %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("fast user was blocked by another connection backlog")
	}
	select {
	case <-slowConn.Done():
		t.Fatal("slow connection was disconnected")
	default:
	}
}
