package repo

import (
	"context"
	"errors"
	"gorm.io/gorm"
	"path/filepath"
	"testing"
	"time"

	"file_fire/internal/db"
	"file_fire/internal/model"
)

// TestStoredFormat checks the schema rules GORM could silently break: times
// are fixed-width UTC ISO text, empty optionals are NULL, updated_at is
// left to the touch trigger, and NextSeq returns the incremented value.
func TestStoredFormat(t *testing.T) {
	g, err := db.Open(filepath.Join(t.TempDir(), "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(g)
	r := NewRepos(g)
	now := time.Date(2026, 10, 20, 1, 2, 3, 4_000_000, time.FixedZone("x", 8*3600))
	if err := r.Room.Create(&model.Room{Base: model.Base{ID: "r", CreatedAt: now}, Status: model.RoomActive}); err != nil {
		t.Fatal(err)
	}
	var created string
	var ownerNull, emptyNull bool
	g.Raw(`SELECT created_at, owner_id IS NULL, empty_since IS NULL FROM rooms WHERE id = 'r'`).Row().Scan(&created, &ownerNull, &emptyNull)
	if created != "2026-10-19T17:02:03.004Z" || !ownerNull || !emptyNull {
		t.Fatalf("stored %q owner NULL %v empty NULL %v", created, ownerNull, emptyNull)
	}
	if err := r.Room.MarkEmpty("r", now); err != nil {
		t.Fatal(err)
	}
	room, err := r.Room.Get("r")
	if err != nil || !room.EmptySince.Valid || !room.EmptySince.Time.Equal(now) || room.UpdatedAt.IsZero() {
		t.Fatalf("reload %+v %v", room, err)
	}
	for want := int64(1); want <= 2; want++ {
		if seq, err := r.Room.NextSeq("r"); err != nil || seq != want {
			t.Fatalf("seq %d %v want %d", seq, err, want)
		}
	}
	if m, err := r.Message.At("r", 1); err != nil || m != nil {
		t.Fatalf("missing message must be nil, got %+v %v", m, err)
	}
}

func TestCommonHelpersPreserveErrors(t *testing.T) {
	g, err := db.Open(filepath.Join(t.TempDir(), "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(g)
	checks := []struct {
		name string
		run  func(*gorm.DB) error
	}{
		{"wrap", wrap},
		{"affected", func(q *gorm.DB) error { _, err := affected(q); return err }},
		{"first", func(q *gorm.DB) error { _, err := first[model.User](q); return err }},
		{"all", func(q *gorm.DB) error { _, err := all[model.User](q); return err }},
		{"exists", func(q *gorm.DB) error { _, err := exists(q); return err }},
		{"column", func(q *gorm.DB) error { _, err := column(q, "id"); return err }},
		{"user lookup", func(q *gorm.DB) error { _, err := NewUserRepo(q).ByID("u"); return err }},
		{"user write", func(q *gorm.DB) error { return NewUserRepo(q).SetNickname("u", "name") }},
		{"room lookup", func(q *gorm.DB) error { _, err := NewRoomRepo(q).Get("r"); return err }},
		{"room write", func(q *gorm.DB) error { return NewRoomRepo(q).SetName("r", "name") }},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			for _, cause := range []error{errors.New("query failed"), context.Canceled} {
				q := g.Model(&model.User{})
				q.AddError(cause)
				if err := check.run(q); err != cause {
					t.Fatalf("error changed: got %T %v, want %v", err, err, cause)
				}
			}
		})
	}
}

func TestCommonTransactionPreservesErrors(t *testing.T) {
	g, err := db.Open(filepath.Join(t.TempDir(), "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(g)
	r := NewUserRepo(g)
	cause := errors.New("operation rejected")
	err = r.Transaction(t.Context(), func(*gorm.DB) error { return cause })
	if err != cause {
		t.Fatalf("callback error changed: got %T %v, want %v", err, err, cause)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = r.Transaction(ctx, func(*gorm.DB) error {
		t.Fatal("canceled transaction ran callback")
		return nil
	})
	if err != context.Canceled {
		t.Fatalf("cancellation changed: got %T %v", err, err)
	}
}
