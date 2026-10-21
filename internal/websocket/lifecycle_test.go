package websocket_test

import (
	apperr "file_fire/internal/errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"file_fire/internal/testsrv"
)

func TestDestroy(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b := e.NewClient(), e.NewClient()
	pa := a.Dial()
	room, inv := pa.CreateRoom()
	pb := b.Dial()
	pb.Join(room, inv, "ua-b")
	att := pa.Upload(room, "f", "f.txt", []byte("file")).Message.Attachment
	pa.Close()
	pb.Close()
	testsrv.Eventually(t, func() bool {
		return e.Count(`SELECT COUNT(*) FROM members WHERE room_id = ? AND offline_since IS NULL`, room) == 0
	}, "all disconnected")
	// Not empty while members are within grace.
	e.Hub.CheckRoom(room)
	if e.EmptySince(room) != "" {
		t.Fatal("empty during grace")
	}
	disconnect := e.Clock.Now()
	e.Clock.Advance(e.Cfg.MemberGracePeriod + 5*time.Second)
	e.Hub.CheckRoom(room)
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
	e.Hub.CheckRoom(room)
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
	e.Hub.Sweep() // still failing: no harm
	os.Chmod(dir, 0o700)
	e.Hub.Sweep()
	testsrv.Eventually(t, func() bool { return e.Count(`SELECT COUNT(*) FROM rooms WHERE id = ?`, room) == 0 }, "retried cleanup")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("directory left")
	}
}
