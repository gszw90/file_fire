package service_test

import (
	"bytes"
	"file_fire/internal/config"
	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"sync"
	"testing"

	"file_fire/internal/testsrv"
)

func TestCapacity(t *testing.T) {
	e := testsrv.Start(t, func(c *config.Config) { c.MaxFileBytes, c.MaxRoomBytes = 10, 20 })
	a, b := e.NewClient(), e.NewClient()
	pa := a.Dial()
	room, inv := pa.CreateRoom()
	pb := b.Dial()
	pb.MustJoin(room, inv, "ua-b")

	// Single file: equal allowed, one more byte rejected before transfer.
	pa.Upload(room, "f10", "ten.bin", make([]byte, 10))
	bt, _, _ := a.CreateBatch(room, pa.ConnID, "s11", item("f11", "eleven.bin", 11))
	if bt.Items[0].Status != dto.ItemFailed || bt.Items[0].Error.Code != apperr.ApiErrCodeFileTooLarge {
		t.Fatalf("11 bytes: %+v", bt.Items[0])
	}
	a.Do("POST", "/api/room/"+room+"/upload/"+bt.BatchID+"/complete", map[string]any{}, nil)

	// Concurrent reservations cannot exceed the 10 bytes left.
	ba, _, _ := a.CreateBatch(room, pa.ConnID, "ca", item("ca", "a.bin", 10))
	bb, _, _ := b.CreateBatch(room, pb.ConnID, "cb", item("cb", "b.bin", 10))
	var wg sync.WaitGroup
	results := make([]*apperr.APIError, 2)
	wg.Go(func() {
		_, _, results[0] = a.PutItem(room, ba.BatchID, ba.Items[0].UploadID, bytes.NewReader(make([]byte, 10)), 10)
	})
	wg.Go(func() {
		_, _, results[1] = b.PutItem(room, bb.BatchID, bb.Items[0].UploadID, bytes.NewReader(make([]byte, 10)), 10)
	})
	wg.Wait()
	okCount := 0
	for _, r := range results {
		if r == nil {
			okCount++
		} else if r.Code != apperr.ApiErrCodeRoomQuotaExceeded || r.Retryable {
			t.Fatalf("concurrent: %+v", r)
		}
	}
	if okCount != 1 || e.Count(`SELECT used_bytes FROM rooms WHERE id = ?`, room) != 20 {
		t.Fatalf("exactly one may fill the room: ok=%d", okCount)
	}
	// Full room: text still works; a zero-byte file is still accepted (20+0 ≤ 20).
	if _, err := pa.Send(room, "full", "room is full but text works"); err != nil {
		t.Fatal(err)
	}
	a.Do("POST", "/api/room/"+room+"/upload/"+ba.BatchID+"/complete", map[string]any{}, nil)
	b.Do("POST", "/api/room/"+room+"/upload/"+bb.BatchID+"/complete", map[string]any{}, nil)
	if it := pa.Upload(room, "zero", "empty.txt", nil); it.Status != dto.ItemSucceeded || it.Message.Attachment.SizeBytes != 0 {
		t.Fatalf("zero-byte file: %+v", it)
	}
	if n := e.Count(`SELECT COUNT(*) FROM rooms r WHERE r.used_bytes = (SELECT SUM(size_bytes) FROM attachments WHERE room_id = r.id) AND r.id = ?`, room); n != 1 {
		t.Fatal("used_bytes differs from attachments sum")
	}

	// Lower limits and restart: existing files stay downloadable, new ones are checked.
	files, _ := queryAttachments(e, room)
	e.Restart(func(c *config.Config) { c.MaxFileBytes, c.MaxRoomBytes = 5, 15 })
	pa = a.Dial()
	pa.MustCmd("room.resume", room, map[string]any{})
	if s := pa.Snapshot(room); s.MaxFileBytes != 5 || s.MaxRoomBytes != 15 || s.UsedBytes != 20 {
		t.Fatalf("snapshot limits: %+v", s)
	}
	for _, f := range files {
		if st := a.Do("GET", "/api/room/"+room+"/attachment/"+f+"/download", nil, nil); st != 0 {
			t.Fatalf("existing file after lowering: %d", st)
		}
	}
	bt2, _, _ := a.CreateBatch(room, pa.ConnID, "after", item("after", "x.bin", 1))
	if _, _, err := a.PutItem(room, bt2.BatchID, bt2.Items[0].UploadID, bytes.NewReader([]byte{1}), 1); err == nil || err.Code != apperr.ApiErrCodeRoomQuotaExceeded {
		t.Fatalf("over new limit: %v", err)
	}
	if _, err := pa.Send(room, "text-after", "text still allowed"); err != nil {
		t.Fatal(err)
	}
	if n := e.Count(`SELECT COUNT(*) FROM attachments WHERE room_id = ?`, room); n != len(files) {
		t.Fatal("lowering limits must not delete files")
	}
}

func queryAttachments(e *testsrv.Env, room string) ([]string, error) {
	rows, err := e.DB().Query(`SELECT id FROM attachments WHERE room_id = ?`, room)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		out = append(out, id)
	}
	return out, nil
}
