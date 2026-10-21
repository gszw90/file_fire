package websocket_test

import (
	"bytes"
	"encoding/json"
	apperr "file_fire/internal/errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"file_fire/internal/testsrv"
)

func TestOwner(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b, c := e.NewClient(), e.NewClient(), e.NewClient()
	pa := a.Dial()
	room, inv := pa.CreateRoom()
	pb, pc := b.Dial(), c.Dial()
	pb.Join(room, inv, "ua-b")
	pc.Join(room, a.Invite(room), "ua-c")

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
	if _, err := pa.Cmd("owner.transfer", room, map[string]any{"user_id": c.UserID}); err == nil {
		t.Fatal("transfer to member in grace accepted")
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
	e.Clock.Advance(time.Hour)
	e.Hub.Sweep()
	if n := e.Count(`SELECT COUNT(*) FROM bans`); n != 0 {
		t.Fatal("expired ban not removed")
	}
	if err := b.Dial().Join(room, a.Invite(room), "device-B"); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	// Raw device traits are never stored.
	raw, _ := os.ReadFile(filepath.Join(e.Cfg.DataDir, "store.sqlite"))
	wal, _ := os.ReadFile(filepath.Join(e.Cfg.DataDir, "store.sqlite-wal"))
	for _, blob := range [][]byte{raw, wal} {
		if bytes.Contains(blob, []byte("device-B")) || bytes.Contains(blob, []byte("Asia/Shanghai")) {
			t.Fatal("raw device traits persisted")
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
	pa.Join(room, inv, "device-A")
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
	pb.Join(room, inv, "ua-b")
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
	pb.Join(room, inv, "ua-b")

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
