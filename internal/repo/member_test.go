package repo

import (
	"path/filepath"
	"testing"
	"time"

	"file_fire/internal/db"
	"file_fire/internal/model"
)

func TestMemberInfoQueries(t *testing.T) {
	g, err := db.Open(filepath.Join(t.TempDir(), "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(g)
	r := NewRepos(g)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := r.User.Create(ctx, &model.User{Base: model.Base{ID: "u", CreatedAt: now}, CredentialHash: "credential", Nickname: "old"}); err != nil {
		t.Fatal(err)
	}
	for _, room := range []model.Room{
		{Base: model.Base{ID: "live", CreatedAt: now}, Status: model.RoomActive},
		{Base: model.Base{ID: "empty", CreatedAt: now}, Status: model.RoomActive, EmptySince: model.NullTime(now)},
		{Base: model.Base{ID: "destroying", CreatedAt: now}, Status: model.RoomDestroying},
	} {
		if err := r.Room.Create(ctx, &room); err != nil {
			t.Fatal(err)
		}
		if err := r.Member.Create(ctx, room.ID, "u", now); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := r.Member.SetOffline(ctx, "live", "u", now); err != nil || !ok {
		t.Fatalf("set offline: %v %v", ok, err)
	}
	if err := r.User.SetNickname(ctx, "u", "current"); err != nil {
		t.Fatal(err)
	}
	members, err := r.Member.InLiveRooms(ctx)
	if err != nil || len(members) != 1 {
		t.Fatalf("live members: %+v %v", members, err)
	}
	m := members[0]
	if m.RoomID != "live" || m.UserID != "u" || m.Nickname != "current" || !m.OfflineSince.Valid || !m.OfflineSince.Time.Equal(now) {
		t.Fatalf("member projection: %+v", m)
	}
	member, err := r.Member.Get(ctx, "live", "u")
	if err != nil || member == nil || *member != m {
		t.Fatalf("get member: %+v %v", member, err)
	}
	members, err = r.Member.List(ctx, "live")
	if err != nil || len(members) != 1 || members[0] != m {
		t.Fatalf("list members: %+v %v", members, err)
	}
	if member, err := r.Member.Get(ctx, "live", "missing"); err != nil || member != nil {
		t.Fatalf("missing member: %+v %v", member, err)
	}
}
