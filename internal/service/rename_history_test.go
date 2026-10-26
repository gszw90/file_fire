package service_test

import (
	"file_fire/internal/dto"
	"file_fire/internal/testsrv"
	"testing"
)

func TestRenameUpdatesHistoryAndSearchSenders(t *testing.T) {
	e := testsrv.Start(t, nil)
	a, b := e.NewClient(), e.NewClient()
	pa, pb := a.Dial(), b.Dial()
	room, inv := pa.CreateRoom()
	if err := pb.Join(room, inv, "rename-peer"); err != nil {
		t.Fatal(err)
	}
	msg, err := pa.Send(room, "rename-old-text", "rename-needle")
	if err != nil {
		t.Fatal(err)
	}
	attachment := pa.Upload(room, "rename-old-file", "rename-needle.txt", []byte("file"))
	pa.MustCmd("user.rename", "", map[string]any{"nickname": "新的昵称"})
	for _, query := range []dto.HistoryQuery{
		{After: new(int64(0)), Limit: 200},
		{Before: new(int64(1000)), Limit: 200},
		{Around: new(msg.Seq), Limit: 200},
	} {
		page, err := e.Svc.Message.History(t.Context(), b.UserID, room, query)
		if err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, m := range page.Messages {
			if m.ID == msg.ID || m.ID == attachment.Message.ID {
				found++
				if m.Sender.Nickname != "新的昵称" {
					t.Fatalf("history sender: %+v", m.Sender)
				}
			}
		}
		if found != 2 {
			t.Fatalf("expected text and attachment, got %d", found)
		}
	}
	hits, searchErr := e.Svc.Message.Search(t.Context(), b.UserID, dto.SearchRequest{RoomID: room, Q: "rename-needle", Limit: 100})
	if searchErr != nil || len(hits.Hits) != 2 {
		t.Fatalf("search: %v %+v", searchErr, hits)
	}
	for _, hit := range hits.Hits {
		if hit.Sender.Nickname != "新的昵称" {
			t.Fatalf("search sender: %+v", hit.Sender)
		}
	}
	again, err := pa.Send(room, "rename-old-text", "rename-needle")
	if err != nil || again.ID != msg.ID || again.Sender.Nickname != "新的昵称" {
		t.Fatalf("deduplicated reply: %v %+v", err, again)
	}
}
