package websocket_test

import (
	"encoding/json"
	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"strings"
	"sync"
	"testing"

	"file_fire/internal/testsrv"
	"file_fire/internal/websocket"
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

	if _, err := pa.Send(room, "blank", " \n\t "); err == nil || err.Code != apperr.ApiErrCodeInvalidRequest {
		t.Fatalf("blank text: %v", err)
	}
	exact := "第一行\n" + strings.Repeat("字", 10_000-8) + "\n  x"
	m, err := pa.Send(room, "exact", exact)
	if err != nil || m.Text != exact || m.Seq != 1 {
		t.Fatalf("10000 code points: %v %d", err, m.Seq)
	}
	if _, err := pa.Send(room, "over", exact+"a"); err == nil || err.Code != apperr.ApiErrCodeTextTooLong {
		t.Fatalf("10001 code points: %v", err)
	}
	// Same key resend returns the original; different text conflicts.
	again, err := pa.Send(room, "exact", exact)
	if err != nil || again.ID != m.ID || again.Seq != 1 {
		t.Fatalf("resend: %v %+v", err, again)
	}
	if _, err := pa.Send(room, "exact", "other"); err == nil || err.Code != apperr.ApiErrCodeIdempotencyConflict {
		t.Fatalf("conflict: %v", err)
	}
	// Rejected sends consumed no seq.
	m2, _ := pa.Send(room, "next", "hi")
	if m2.Seq != 2 || e.Count(`SELECT COUNT(*) FROM messages WHERE room_id = ?`, room) != 2 {
		t.Fatalf("seq after rejects: %d", m2.Seq)
	}
	// The other member receives the server event with the same id.
	got := pb.Wait("message.created", room)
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

func TestPresenceAndMemberJoined(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b := e.NewClient(), e.NewClient()
	pa := a.Dial()
	room, inv := pa.CreateRoom()
	var p websocket.PresencePayload
	json.Unmarshal(pa.Wait(websocket.EvtRoomPresence, room).Payload, &p)
	if p.OnlineCount != 1 || p.OnlineUserIDs[0] != a.UserID {
		t.Fatalf("presence after create: %+v", p)
	}
	mark := pa.Mark()
	pb := b.Dial()
	if err := pb.Join(room, inv, "ua-b"); err != nil {
		t.Fatal(err)
	}
	var j websocket.MemberJoinedPayload
	json.Unmarshal(pa.WaitAfter(mark, websocket.EvtMemberJoined, room).Payload, &j)
	if j.User.UserID != b.UserID || j.User.Nickname != b.Nick {
		t.Fatalf("member.joined: %+v", j)
	}
	json.Unmarshal(pa.WaitAfter(mark, websocket.EvtRoomPresence, room).Payload, &p)
	if p.OnlineCount != 2 {
		t.Fatalf("presence after join: %+v", p)
	}
	// A snapshot that does not change who is online sends no presence.
	mark = pa.Mark()
	pa.MustCmd(websocket.CmdUserRename, "", websocket.RenamePayload{Nickname: "renamed"})
	pa.WaitAfter(mark, websocket.EvtRoomSnapshot, room)
	for _, ev := range pa.Events()[mark:] {
		if ev.Type == websocket.EvtRoomPresence {
			t.Fatal("presence resent without change")
		}
	}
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
	e.Hub.CheckRoom(room)
	home.WaitAfter(mark, websocket.EvtRoomsChanged, "")
	var list struct {
		Rooms []dto.RoomSummary `json:"rooms"`
	}
	if code := a.Do("GET", "/api/room", nil, &list); code != 0 || len(list.Rooms) != 1 || list.Rooms[0].OnlineCount != 1 {
		t.Fatalf("room list after grace: %d %+v", code, list)
	}
}
