package service_test

import (
	"bytes"
	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/model"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"file_fire/internal/testsrv"
)

func TestRestart(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b := e.NewClient(), e.NewClient()
	pa := a.Dial()
	busy, inv := pa.CreateRoom()   // members present
	empty, _ := pa.CreateRoom()    // will be empty
	electing, _ := pa.CreateRoom() // election running
	doomed, _ := pa.CreateRoom()   // destroying
	pb := b.Dial()
	pb.MustJoin(busy, inv, "ua-b")
	pb.MustJoin(electing, a.Invite(electing), "ua-b")
	m, _ := pa.Send(busy, "keep", "survives restart")
	att := pa.Upload(busy, "file", "f.bin", []byte("content")).Message.Attachment
	// Empty room: everyone left; remember its empty_since.
	wantEmptyAt := model.TS(e.Clock.Now())
	pa.MustCmd("room.leave", empty, map[string]any{})
	emptyAt := e.EmptySince(empty)
	if emptyAt != wantEmptyAt {
		t.Fatalf("empty_since after leave: got %q, want %q", emptyAt, wantEmptyAt)
	}
	// Election running with a nomination.
	pa.MustCmd("room.leave", electing, map[string]any{})
	snap := pb.Snapshot(electing)
	testsrv.Eventually(t, func() bool { return pb.Snapshot(electing).Election != nil }, "election")
	snap = pb.Snapshot(electing)
	pb.MustCmd("election.nominate", electing, map[string]any{"election_id": snap.Election.ID})
	// Destroying with a failing cleanup.
	pa.Upload(doomed, "d", "d.bin", []byte("d"))
	ddir := filepath.Join(e.Cfg.DataDir, "rooms", doomed)
	os.Chmod(ddir, 0o500)
	pa.MustCmd("room.dissolve", doomed, map[string]any{})
	time.Sleep(50 * time.Millisecond)
	// An upload in progress leaves a temp file.
	bt, _, _ := b.CreateBatch(busy, pb.ConnID, "up", item("up", "u.bin", 100))
	pr, pw := io.Pipe()
	go b.PutItem(busy, bt.BatchID, bt.Items[0].UploadID, pr, 100)
	pw.Write(make([]byte, 10))
	testsrv.Eventually(t, func() bool {
		ents, _ := os.ReadDir(filepath.Join(e.Cfg.DataDir, "rooms", busy, ".tmp"))
		return len(ents) == 1
	}, "temp file")

	e.Stop()
	pw.Close()
	// While down: a crash left an unreferenced final file; used_bytes drifted.
	orphan := filepath.Join(e.Cfg.DataDir, "rooms", busy, "orphanAAAAAAAAAAAAAAAAA")
	os.WriteFile(orphan, []byte("x"), 0o600)
	stray := filepath.Join(e.Cfg.DataDir, "rooms", "no-such-room")
	os.MkdirAll(stray, 0o700)
	db := e.DB()
	db.Exec(`UPDATE rooms SET used_bytes = 999 WHERE id = ?`, busy)
	os.Chmod(ddir, 0o700)
	e.Clock.Advance(10 * time.Minute) // downtime
	start := e.Clock.Now()
	if err := e.TryOpen(); err != nil {
		t.Fatal(err)
	}

	// Members, content and ownership survive; everyone counts as disconnected at startup.
	if n := e.Count(`SELECT COUNT(*) FROM members WHERE room_id = ? AND offline_since = ?`, busy, start.UTC().Format("2006-01-02T15:04:05.000Z07:00")); n != 2 {
		t.Fatalf("members offline at startup: %d", n)
	}
	if n := e.Count(`SELECT COUNT(*) FROM rooms WHERE id = ? AND owner_id = ? AND owner_offline_since IS NOT NULL`, busy, a.UserID); n != 1 {
		t.Fatal("ownership lost")
	}
	if n := e.Count(`SELECT used_bytes FROM rooms WHERE id = ?`, busy); n != len("content") {
		t.Fatalf("used_bytes not reconciled: %d", n)
	}
	if got := e.EmptySince(empty); got != emptyAt {
		t.Fatalf("empty_since after restart: got %q, want %q", got, emptyAt)
	}
	// Temp and orphan files are gone, referenced files remain.
	if ents, _ := os.ReadDir(filepath.Join(e.Cfg.DataDir, "rooms", busy, ".tmp")); len(ents) != 0 {
		t.Fatal("temp upload left")
	}
	for _, p := range []string{orphan, stray, ddir} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s survived recovery", p)
		}
	}
	if n := e.Count(`SELECT COUNT(*) FROM rooms WHERE id = ?`, doomed); n != 0 {
		t.Fatal("destroying room not finished at startup")
	}
	// The election waits with its nominations voided; coming online restarts it.
	if n := e.Count(`SELECT COUNT(*) FROM elections WHERE room_id = ? AND phase = 'waiting' AND deadline IS NULL AND round = 0`, electing); n != 1 {
		t.Fatal("election not waiting after restart")
	}
	if n := e.Count(`SELECT COUNT(*) FROM election_candidates`); n != 0 {
		t.Fatal("nominations survived restart")
	}
	pb2 := b.Dial()
	pb2.MustCmd("room.resume", electing, map[string]any{})
	s := pb2.Snapshot(electing)
	if s.Election == nil || s.Election.Phase != model.PhaseNomination || s.Election.ID == snap.Election.ID || len(s.Election.CandidateIDs) != 0 {
		t.Fatalf("election after coming online: %+v", s.Election)
	}
	// Content readable; the old batch is gone; the item key can be resent.
	pa2 := a.Dial()
	pa2.MustCmd("room.resume", busy, map[string]any{})
	resp := a.Raw("GET", att.DownloadPath, nil, nil)
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(got) != "content" {
		t.Fatal("attachment lost")
	}
	var hist dto.HistoryPage
	a.Do("GET", "/api/room/"+busy+"/message?after_seq=0", nil, &hist)
	// Seq 1 is the join notice.
	if len(hist.Messages) != 3 || hist.Messages[1].ID != m.ID {
		t.Fatalf("history after restart: %+v", hist.Messages)
	}
	if _, st, _ := decodeBatch(b, busy, bt.BatchID); st != int(apperr.ApiErrCodeUploadBatchNotFound) {
		t.Fatal("old batch must be gone")
	}
	// Empty retention counts downtime: past the deadline the room is destroyed.
	e.Stop()
	e.Clock.Advance(e.Cfg.EmptyRetention)
	if err := e.TryOpen(); err != nil {
		t.Fatal(err)
	}
	e.Hub.Sweep(t.Context())
	testsrv.Eventually(t, func() bool { return e.Count(`SELECT COUNT(*) FROM rooms WHERE id = ?`, empty) == 0 }, "expired across downtime")
}

func TestRestartMissingFileRefusesReady(t *testing.T) {
	e := testsrv.Start(t, nil)
	a := e.NewClient()
	pa := a.Dial()
	room, _ := pa.CreateRoom()
	att := pa.Upload(room, "f", "f.bin", []byte("data")).Message.Attachment
	e.Stop()
	os.Remove(filepath.Join(e.Cfg.DataDir, "rooms", room, att.ID))
	if err := e.TryOpen(); err == nil {
		t.Fatal("startup must fail when a referenced file is missing")
	}
	if n := e.Count(`SELECT COUNT(*) FROM attachments WHERE id = ?`, att.ID); n != 1 {
		t.Fatal("history must not be silently deleted")
	}
}

// TestPublishRaceWithSweep: a file renamed into place but not yet committed is
// never treated as an orphan by the periodic sweep.
func TestPublishRaceWithSweep(t *testing.T) {
	e := testsrv.Start(t, nil)
	paused, resume := make(chan struct{}), make(chan struct{})
	e.AfterRename = func() {
		close(paused)
		<-resume
	}
	a := e.NewClient()
	pa := a.Dial()
	room, _ := pa.CreateRoom()
	bt, _, _ := a.CreateBatch(room, pa.ConnID, "s", item("f", "f.bin", 4))
	done := make(chan dto.UploadItem, 1)
	go func() {
		it, _, _ := a.PutItem(room, bt.BatchID, bt.Items[0].UploadID, bytes.NewReader([]byte("data")), 4)
		done <- it
	}()
	<-paused
	e.Hub.Sweep(t.Context())
	e.Hub.CheckRoom(t.Context(), room)
	ents, _ := os.ReadDir(filepath.Join(e.Cfg.DataDir, "rooms", room))
	files := 0
	for _, en := range ents {
		if !en.IsDir() {
			files++
		}
	}
	if files != 1 {
		t.Fatalf("published file removed by sweep (files=%d)", files)
	}
	close(resume)
	it := <-done
	if it.Status != dto.ItemSucceeded {
		t.Fatalf("publish after sweep: %+v", it)
	}
	resp := a.Raw("GET", it.Message.Attachment.DownloadPath, nil, nil)
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(got) != "data" {
		t.Fatal("download after paused publish")
	}
}
