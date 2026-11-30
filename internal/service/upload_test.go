package service_test

import (
	"bytes"
	"file_fire/internal/config"
	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"file_fire/internal/testsrv"
)

type upEnv struct {
	e         *testsrv.Env
	a, b      *testsrv.Client
	pa1, pa2  *testsrv.Page
	pb        *testsrv.Page
	room, alt string
}

func setupUpload(t *testing.T, mod func(*config.Config)) *upEnv {
	e := testsrv.Start(t, mod)
	u := &upEnv{e: e, a: e.NewClient(), b: e.NewClient()}
	u.pa1, u.pa2 = u.a.Dial(), u.a.Dial()
	var inv, inv2 string
	u.room, inv = u.pa1.CreateRoom()
	u.alt, inv2 = u.pa1.CreateRoom()
	u.pa2.MustCmd("room.resume", u.room, map[string]any{})
	u.pb = u.b.Dial()
	if err := u.pb.Join(u.room, inv, "ua-b"); err != nil {
		t.Fatal(err)
	}
	u.pb.MustJoin(u.alt, inv2, "ua-b")
	return u
}

func item(cmid, name string, size int) dto.BatchItemRequest {
	return dto.BatchItemRequest{ClientMessageID: cmid, Name: name, SizeBytes: int64(size)}
}

func TestUpload(t *testing.T) {
	u := setupUpload(t, nil)
	e, a := u.e, u.a
	f1, f2, f3 := []byte("first file"), []byte("second"), []byte("third!")

	// Connection binding: another user's or an unsubscribed connection is rejected.
	if _, st, err := a.CreateBatch(u.room, u.pb.ConnID, "s0", item("c1", "a.txt", 1)); err == nil || err.Code != apperr.ApiErrCodeInvalidConnection {
		t.Fatalf("foreign connection: %d %v", st, err)
	}
	lone := a.Dial()
	if _, _, err := a.CreateBatch(u.room, lone.ConnID, "s0", item("c1", "a.txt", 1)); err == nil || err.Code != apperr.ApiErrCodeInvalidConnection {
		t.Fatalf("unsubscribed connection: %v", err)
	}
	if _, st, _ := a.CreateBatch(u.room, u.pa1.ConnID, "s0", item("c1", "a.txt", 1), item("c1", "b.txt", 1)); st != int(apperr.ApiErrCodeInvalidRequest) {
		t.Fatalf("duplicate client ids: %d", st)
	}
	if _, st, _ := a.CreateBatch(u.room, u.pa1.ConnID, "s0", item("c1", "bad\x00name", 1)); st != int(apperr.ApiErrCodeInvalidRequest) {
		t.Fatalf("control char name: %d", st)
	}

	mark := u.pa2.Mark()
	b, st, err := a.CreateBatch(u.room, u.pa1.ConnID, "s1", item("c1", "one.txt", len(f1)), item("c2", "two.txt", len(f2)), item("c3", "three.txt", len(f3)))
	if err != nil || st != 0 || len(b.Items) != 3 || b.ConnectionID != u.pa1.ConnID {
		t.Fatalf("create: %d %v %+v", st, err, b)
	}
	// Other pages of the same user see the upload occupancy.
	u.pa2.WaitAfter(mark, "room.snapshot", u.room)
	if s := u.pa2.Snapshot(u.room); len(s.UploadingUserIDs) != 1 || s.UploadingUserIDs[0] != a.UserID {
		t.Fatalf("uploading ids %+v", s.UploadingUserIDs)
	}
	// Replay on the same connection returns the batch; another page is busy.
	if again, st, _ := a.CreateBatch(u.room, u.pa1.ConnID, "s1", item("c1", "one.txt", len(f1))); st != 0 || again.BatchID != b.BatchID {
		t.Fatalf("replay: %d", st)
	}
	if _, st, err := a.CreateBatch(u.room, u.pa2.ConnID, "s2", item("x", "x", 1)); err == nil || err.Code != apperr.ApiErrCodeUploadBusy {
		t.Fatalf("busy: %d %v", st, err)
	}
	// Text still works while busy; other users and rooms are independent.
	if _, err := u.pa2.Send(u.room, "t1", "text while busy"); err != nil {
		t.Fatal(err)
	}
	u.pb.Upload(u.room, "b1", "b.txt", []byte("bee"))
	u.pa2.MustCmd("room.resume", u.alt, map[string]any{})
	u.pa2.Upload(u.alt, "alt1", "alt.txt", []byte("alt"))

	// Order: item 2 before item 1 is rejected.
	if _, st, err := a.PutItem(u.room, b.BatchID, b.Items[1].UploadID, bytes.NewReader(f2), int64(len(f2))); err == nil || err.Code != apperr.ApiErrCodeUploadOutOfOrder {
		t.Fatalf("out of order: %d %v", st, err)
	}
	// Item 1 without Content-Length (chunked) succeeds; a retry returns the same message.
	it1, st, err := a.PutItem(u.room, b.BatchID, b.Items[0].UploadID, io.MultiReader(bytes.NewReader(f1)), -1)
	if err != nil || it1.Status != dto.ItemSucceeded || it1.Message == nil || it1.Message.Attachment == nil {
		t.Fatalf("put 1: %d %v %+v", st, err, it1)
	}
	again, _, _ := a.PutItem(u.room, b.BatchID, b.Items[0].UploadID, bytes.NewReader(f1), int64(len(f1)))
	if again.Message == nil || again.Message.ID != it1.Message.ID {
		t.Fatal("retry of a succeeded item must return the original message")
	}
	// Size lie: body longer than declared fails; the item may be retried correctly.
	if it, st, err := a.PutItem(u.room, b.BatchID, b.Items[1].UploadID, bytes.NewReader(append(f2, 'x')), -1); err == nil || err.Code != apperr.ApiErrCodeInvalidRequest || st != int(apperr.ApiErrCodeInvalidRequest) {
		t.Fatalf("size lie: %d %v %+v", st, err, it)
	}
	if bt, _, _ := decodeBatch(a, u.room, b.BatchID); bt.Items[1].Status != dto.ItemFailed || bt.Items[1].Error == nil {
		t.Fatalf("failed item recorded: %+v", bt.Items[1])
	}
	if _, _, err := a.PutItem(u.room, b.BatchID, b.Items[1].UploadID, bytes.NewReader(f2[:3]), int64(len(f2))); err == nil {
		t.Fatal("short body must fail")
	}
	if it, _, err := a.PutItem(u.room, b.BatchID, b.Items[1].UploadID, bytes.NewReader(f2), int64(len(f2))); err != nil || it.Status != dto.ItemSucceeded {
		t.Fatalf("retry after failure: %v", err)
	}
	// One file, one message, one used_bytes increment per success.
	if n := e.Count(`SELECT COUNT(*) FROM attachments WHERE room_id = ?`, u.room); n != 3 { // c1, c2, b1
		t.Fatalf("attachments %d", n)
	}
	used := e.Count(`SELECT used_bytes FROM rooms WHERE id = ?`, u.room)
	if used != len(f1)+len(f2)+3 {
		t.Fatalf("used_bytes %d", used)
	}
	resp := u.b.Raw("GET", it1.Message.Attachment.DownloadPath, nil, nil)
	got, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil || resp.StatusCode != http.StatusOK || !bytes.Equal(got, f1) {
		t.Fatalf("peer download: HTTP %d, %q, error %v", resp.StatusCode, got, readErr)
	}

	// Complete releases the lock; a new batch can reuse keys: succeeded items
	// come back without transfer, conflicting metadata is rejected.
	if st := a.Do("POST", "/api/room/"+u.room+"/upload/"+b.BatchID+"/complete", map[string]any{}, nil); st != 0 {
		t.Fatalf("complete %d", st)
	}
	if st := a.Do("POST", "/api/room/"+u.room+"/upload/"+b.BatchID+"/complete", map[string]any{}, nil); st != 0 {
		t.Fatalf("complete is idempotent: %d", st)
	}
	u.pa2.Wait("room.snapshot", u.room)
	testsrv.Eventually(t, func() bool { return len(u.pa2.Snapshot(u.room).UploadingUserIDs) == 0 }, "lock released")
	b2, _, err := a.CreateBatch(u.room, u.pa2.ConnID, "s3", item("c1", "one.txt", len(f1)), item("c2", "other-name.txt", len(f2)), item("c3", "three.txt", len(f3)))
	if err != nil || b2.Items[0].Status != dto.ItemSucceeded || b2.Items[0].Message.ID != it1.Message.ID ||
		b2.Items[1].Status != dto.ItemFailed || b2.Items[1].Error.Code != apperr.ApiErrCodeIdempotencyConflict || b2.Items[2].Status != dto.ItemPending {
		t.Fatalf("reuse keys: %v %+v", err, b2.Items)
	}
	// After a later item starts, an earlier failed item cannot be retried here.
	if _, _, err := a.PutItem(u.room, b2.BatchID, b2.Items[2].UploadID, bytes.NewReader(f3), int64(len(f3))); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.PutItem(u.room, b2.BatchID, b2.Items[1].UploadID, bytes.NewReader(f2), int64(len(f2))); err == nil {
		t.Fatal("failed item before a started item must not be retried in this batch")
	}
	// Disconnecting the bound page ends the batch and forgets its results.
	u.pa2.Close()
	testsrv.Eventually(t, func() bool {
		_, st, _ := decodeBatch(a, u.room, b2.BatchID)
		return st == int(apperr.ApiErrCodeUploadBatchNotFound)
	}, "batch dropped on disconnect")
	if _, _, err := decodeBatch(a, u.room, b2.BatchID); err.Code != apperr.ApiErrCodeUploadBatchNotFound {
		t.Fatalf("code %v", err)
	}

	// After restart old batches are gone; keys are reused without transfer.
	e.Restart(nil)
	p := a.Dial()
	p.MustCmd("room.resume", u.room, map[string]any{})
	b3, _, err := a.CreateBatch(u.room, p.ConnID, "s4", item("c3", "three.txt", len(f3)))
	if err != nil || b3.Items[0].Status != dto.ItemSucceeded {
		t.Fatalf("after restart: %v %+v", err, b3)
	}
	if n := e.Count(`SELECT COUNT(*) FROM messages WHERE room_id = ? AND kind IN ('file','image')`, u.room); n != 4 {
		t.Fatalf("attachment messages %d", n)
	}
}

func decodeBatch(c *testsrv.Client, room, batch string) (dto.UploadBatch, int, *apperr.APIError) {
	var b dto.UploadBatch
	resp := c.Raw("GET", "/api/room/"+room+"/upload/"+batch, nil, nil)
	defer resp.Body.Close()
	code, err := testsrv.Decode(resp, &b)
	return b, code, err
}

// TestUploadStaleAttempt: a stream cancelled by disconnect must not publish
// nor release the next batch's lock or reservation when it finally returns.
func TestUploadStaleAttempt(t *testing.T) {
	u := setupUpload(t, func(c *config.Config) { c.MaxFileBytes, c.MaxRoomBytes = 100, 150 })
	a, e := u.a, u.e
	b, _, _ := a.CreateBatch(u.room, u.pa1.ConnID, "s1", item("slow", "slow.bin", 100))
	pr, pw := io.Pipe()
	done := make(chan *apperr.APIError, 1)
	go func() {
		_, _, err := a.PutItem(u.room, b.BatchID, b.Items[0].UploadID, pr, 100)
		done <- err
	}()
	pw.Write(bytes.Repeat([]byte("x"), 50))
	testsrv.Eventually(t, func() bool {
		bt, _, _ := decodeBatch(a, u.room, b.BatchID)
		return len(bt.Items) == 1 && bt.Items[0].Status == dto.ItemUploading
	}, "uploading")
	u.pa1.Close() // page disconnects mid-upload
	// The new page takes a new batch and reserves capacity (100 of 150 left).
	testsrv.Eventually(t, func() bool {
		_, st, _ := a.CreateBatch(u.room, u.pa2.ConnID, "s2", item("next", "n.bin", 100))
		return st == 0
	}, "new batch after disconnect")
	b2, _, _ := a.CreateBatch(u.room, u.pa2.ConnID, "s2", item("next", "n.bin", 100))
	pr2, pw2 := io.Pipe()
	done2 := make(chan dto.UploadItem, 1)
	go func() {
		it, _, _ := a.PutItem(u.room, b2.BatchID, b2.Items[0].UploadID, pr2, 100)
		done2 <- it
	}()
	pw2.Write(bytes.Repeat([]byte("y"), 10))
	// The stale stream finishes its body; it must fail without side effects.
	pw.Write(bytes.Repeat([]byte("x"), 50))
	pw.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("stale upload must not succeed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stale upload did not return")
	}
	if n := e.Count(`SELECT COUNT(*) FROM messages WHERE client_message_id = 'slow'`); n != 0 {
		t.Fatal("stale upload published")
	}
	if s := u.pa2.Snapshot(u.room); len(s.UploadingUserIDs) != 1 {
		t.Fatal("stale upload released the new batch's lock")
	}
	// The new batch's reservation still holds: a third 100-byte item would exceed 150.
	bb, _, err := u.b.CreateBatch(u.room, u.pb.ConnID, "sb", item("bb", "b.bin", 60))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := u.b.PutItem(u.room, bb.BatchID, bb.Items[0].UploadID, bytes.NewReader(make([]byte, 60)), 60); err == nil || err.Code != apperr.ApiErrCodeRoomQuotaExceeded {
		t.Fatalf("reservation lost: %v", err)
	}
	pw2.Write(bytes.Repeat([]byte("y"), 90))
	pw2.Close()
	if it := <-done2; it.Status != dto.ItemSucceeded {
		t.Fatalf("new batch upload: %+v", it)
	}
	tmp, _ := os.ReadDir(filepath.Join(e.Cfg.DataDir, "rooms", u.room, ".tmp"))
	if len(tmp) != 0 {
		t.Fatalf("temp files left: %d", len(tmp))
	}
}

// TestUploadInterruptedOnDisconnect: canceling the batch must unblock a body
// read that is stalled waiting for the client.
func TestUploadInterruptedOnDisconnect(t *testing.T) {
	u := setupUpload(t, nil)
	b, _, _ := u.a.CreateBatch(u.room, u.pa1.ConnID, "s1", item("slow", "slow.bin", 100))
	pr, pw := io.Pipe()
	defer pw.Close()
	done := make(chan *apperr.APIError, 1)
	go func() {
		_, _, err := u.a.PutItem(u.room, b.BatchID, b.Items[0].UploadID, pr, 100)
		done <- err
	}()
	pw.Write(bytes.Repeat([]byte("x"), 50))
	testsrv.Eventually(t, func() bool {
		bt, _, _ := decodeBatch(u.a, u.room, b.BatchID)
		return len(bt.Items) == 1 && bt.Items[0].Status == dto.ItemUploading
	}, "uploading")
	u.pa1.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("interrupted upload must not succeed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stalled body read was not interrupted")
	}
}
