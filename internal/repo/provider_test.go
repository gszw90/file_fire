package repo

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"file_fire/internal/db"
	apperr "file_fire/internal/errors"
	"file_fire/internal/model"

	"gorm.io/gorm"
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
	if err := r.Room.Create(t.Context(), &model.Room{Base: model.Base{ID: "r", CreatedAt: now}, Status: model.RoomActive}); err != nil {
		t.Fatal(err)
	}
	var created string
	var ownerNull, emptyNull bool
	g.Raw(`SELECT created_at, owner_id IS NULL, empty_since IS NULL FROM rooms WHERE id = 'r'`).Row().Scan(&created, &ownerNull, &emptyNull)
	if created != "2026-10-19T17:02:03.004Z" || !ownerNull || !emptyNull {
		t.Fatalf("stored %q owner NULL %v empty NULL %v", created, ownerNull, emptyNull)
	}
	if err := r.Room.MarkEmpty(t.Context(), "r", now); err != nil {
		t.Fatal(err)
	}
	room, err := r.Room.Get(t.Context(), "r")
	if err != nil || !room.EmptySince.Valid || !room.EmptySince.Time.Equal(now) || room.UpdatedAt.IsZero() {
		t.Fatalf("reload %+v %v", room, err)
	}
	for want := int64(1); want <= 2; want++ {
		if seq, err := r.Room.NextSeq(t.Context(), "r"); err != nil || seq != want {
			t.Fatalf("seq %d %v want %d", seq, err, want)
		}
	}
	if m, err := r.Message.At(t.Context(), "r", 1); err != nil || m != nil {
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
		{"first", func(q *gorm.DB) error { _, err := NewBaseRepo[model.User](g).First(q); return err }},
		{"all", func(q *gorm.DB) error { _, err := NewBaseRepo[model.User](g).All(q); return err }},
		{"exists", func(q *gorm.DB) error { _, err := NewBaseRepo[model.User](g).Exists(q); return err }},
		{"column", func(q *gorm.DB) error { _, err := NewBaseRepo[model.User](g).Column(q, "id"); return err }},
		{"user lookup", func(q *gorm.DB) error { _, err := NewUserRepo(q).ByID(t.Context(), "u"); return err }},
		{"user write", func(q *gorm.DB) error { return NewUserRepo(q).SetNickname(t.Context(), "u", "name") }},
		{"room lookup", func(q *gorm.DB) error { _, err := NewRoomRepo(q).Get(t.Context(), "r"); return err }},
		{"room write", func(q *gorm.DB) error { return NewRoomRepo(q).SetName(t.Context(), "r", "name") }},
		{"member lookup", func(q *gorm.DB) error { _, err := NewMemberRepo(q).Get(t.Context(), "r", "u"); return err }},
		{"member list", func(q *gorm.DB) error { _, err := NewMemberRepo(q).List(t.Context(), "r"); return err }},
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

func TestReposUseContext(t *testing.T) {
	g, err := db.Open(filepath.Join(t.TempDir(), "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(g)
	r := NewRepos(g)
	type traceKey struct{}
	ctx := context.WithValue(t.Context(), traceKey{}, "request-trace")
	query := r.Room.GetDB(ctx)
	if _, ok := query.Statement.Model.(*model.Room); !ok {
		t.Fatalf("unexpected room model: %T", query.Statement.Model)
	}
	if query.Statement.Context.Value(traceKey{}) != "request-trace" {
		t.Fatal("query lost context values")
	}
	if err := r.Room.Transaction(ctx, func(tx *gorm.DB) error {
		if tx.Statement.Context.Value(traceKey{}) != "request-trace" {
			t.Fatal("transaction lost context values")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	checks := []struct {
		name string
		run  func(context.Context) error
	}{
		{"member recovery with tx", func(ctx context.Context) error {
			return r.Member.SetLiveRoomsOfflineWithTx(ctx, g, time.Now())
		}},
		{"owner recovery with tx", func(ctx context.Context) error {
			return r.Room.SetLiveOwnersOfflineWithTx(ctx, g, time.Now())
		}},
		{"election recovery with tx", func(ctx context.Context) error {
			return r.Election.ResetAllWithTx(ctx, g)
		}},
		{"first helper", func(ctx context.Context) error {
			_, err := r.User.BaseRepo.First(r.User.GetDB(ctx))
			return err
		}},
		{"all helper", func(ctx context.Context) error {
			_, err := r.User.BaseRepo.All(r.User.GetDB(ctx))
			return err
		}},
		{"exists helper", func(ctx context.Context) error {
			_, err := r.User.BaseRepo.Exists(r.User.GetDB(ctx))
			return err
		}},
		{"column helper", func(ctx context.Context) error {
			_, err := r.User.BaseRepo.Column(r.User.GetDB(ctx), "id")
			return err
		}},
		{"member exists", func(ctx context.Context) error {
			_, err := r.Member.Exists(ctx, "r", "u")
			return err
		}},
		{"member user IDs", func(ctx context.Context) error {
			_, err := r.Member.UserIDs(ctx, "r")
			return err
		}},
		{"user", func(ctx context.Context) error { _, err := r.User.ByID(ctx, "u"); return err }},
		{"room", func(ctx context.Context) error { _, err := r.Room.All(ctx); return err }},
		{"member", func(ctx context.Context) error { _, err := r.Member.List(ctx, "r"); return err }},
		{"member lookup", func(ctx context.Context) error { _, err := r.Member.Get(ctx, "r", "u"); return err }},
		{"member recovery", func(ctx context.Context) error { _, err := r.Member.InLiveRooms(ctx); return err }},
		{"user rooms", func(ctx context.Context) error { _, err := r.UserRoom.ListForUser(ctx, "u"); return err }},
		{"election candidate", func(ctx context.Context) error {
			_, err := NewElectionCandidateRepo(g).Get(ctx, "e", "u")
			return err
		}},
		{"election vote", func(ctx context.Context) error {
			_, err := NewElectionVoteRepo(g).Get(ctx, "e", 1, "u")
			return err
		}},
		{"message", func(ctx context.Context) error { _, err := r.Message.Before(ctx, "r", 10, 10); return err }},
		{"attachment", func(ctx context.Context) error { _, err := r.Attachment.Get(ctx, "r", "a"); return err }},
		{"invitation", func(ctx context.Context) error { _, err := r.Invitation.Find(ctx, "r", "secret"); return err }},
		{"ban", func(ctx context.Context) error {
			_, err := r.Ban.ActiveExpiry(ctx, "r", "u", "device", time.Now())
			return err
		}},
		{"election", func(ctx context.Context) error { _, err := r.Election.ActiveCandidates(ctx, "e"); return err }},
		{"write", func(ctx context.Context) error { return r.User.Create(ctx, &model.User{Base: model.Base{ID: "u"}}) }},
		{"transaction", func(ctx context.Context) error {
			return r.Message.Insert(ctx, &model.Message{Base: model.Base{ID: "m"}, RoomID: "r"})
		}},
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	expired, cancelDeadline := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancelDeadline()
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			if err := check.run(canceled); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation lost: %v", err)
			}
			if err := check.run(expired); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("deadline lost: %v", err)
			}
		})
	}
	if user, err := r.User.ByID(t.Context(), "u"); err != nil || user != nil {
		t.Fatalf("canceled write created a user: %+v %v", user, err)
	}
}

func TestMessageTransactions(t *testing.T) {
	g, err := db.Open(filepath.Join(t.TempDir(), "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(g)
	r := NewRepos(g)
	now := time.Now()
	if err := r.Room.Create(t.Context(), &model.Room{Base: model.Base{ID: "r", CreatedAt: now}, Status: model.RoomActive}); err != nil {
		t.Fatal(err)
	}
	m := model.Message{Base: model.Base{ID: "m", CreatedAt: now}, RoomID: "r", Kind: model.KindText, Text: "hello"}

	// 写入失败不能消耗消息序号。
	if err := g.Exec(`CREATE TRIGGER fail_message BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT, 'forced'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.Message.Insert(t.Context(), &m); err == nil {
		t.Fatal("expected message insert failure")
	}
	room, err := r.Room.Get(t.Context(), "r")
	if err != nil || room == nil || room.LastMessageSeq != 0 {
		t.Fatalf("failed insert consumed a sequence: %+v %v", room, err)
	}
	if err := g.Exec(`DROP TRIGGER fail_message`).Error; err != nil {
		t.Fatal(err)
	}

	// 跨 Repo 写入必须一起回滚。
	rejected := apperr.ErrInvalid("reject transaction")
	err = r.Room.Transaction(t.Context(), func(tx *gorm.DB) error {
		if err := r.Message.InsertWithTx(t.Context(), tx, &m); err != nil {
			return err
		}
		if err := r.Room.AddUsedBytesWithTx(t.Context(), tx, "r", 10); err != nil {
			return err
		}
		return rejected
	})
	if !errors.Is(err, rejected) {
		t.Fatalf("business error changed: %v", err)
	}
	room, err = r.Room.Get(t.Context(), "r")
	if err != nil || room == nil || room.LastMessageSeq != 0 || room.UsedBytes != 0 {
		t.Fatalf("outer rollback left room changes: %+v %v", room, err)
	}
	if msg, err := r.Message.At(t.Context(), "r", 1); err != nil || msg != nil {
		t.Fatalf("outer rollback left a message: %+v %v", msg, err)
	}
	if err := r.Message.Insert(t.Context(), &m); err != nil || m.Seq != 1 {
		t.Fatalf("insert after rollback: seq=%d err=%v", m.Seq, err)
	}
}

func TestElectionTransactions(t *testing.T) {
	g, err := db.Open(filepath.Join(t.TempDir(), "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(g)
	r := NewElectionRepo(g)
	now := time.Now()
	for _, err := range []error{
		r.Create(t.Context(), &model.Election{Base: model.Base{ID: "e", CreatedAt: now}, RoomID: "r", Phase: model.PhaseVoting, Round: 1}),
		r.Nominate(t.Context(), "e", "u", now),
		r.CreateVoter(t.Context(), "e", 1, "u", now),
		g.Exec(`CREATE TRIGGER fail_voter BEFORE UPDATE OF waiting ON election_voters BEGIN SELECT RAISE(ABORT, 'forced'); END`).Error,
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := r.RecordVote(t.Context(), model.ElectionVote{Base: model.Base{CreatedAt: now}, ElectionID: "e", Round: 1, VoterID: "u", CandidateID: "u"}); err == nil {
		t.Fatal("expected voter update failure")
	}
	if voted, _, err := r.VoteOf(t.Context(), "e", 1, "u"); err != nil || voted {
		t.Fatalf("failed voter update left a vote: voted=%v err=%v", voted, err)
	}
	if err := r.MemberGone(t.Context(), "r", "u"); err == nil {
		t.Fatal("expected voter update failure")
	}
	if active, err := r.IsActiveCandidate(t.Context(), "e", "u"); err != nil || !active {
		t.Fatalf("failed voter update removed candidate: active=%v err=%v", active, err)
	}
	if err := g.Exec(`DROP TRIGGER fail_voter`).Error; err != nil {
		t.Fatal(err)
	}
	rejected := apperr.ErrInvalid("reject transaction")
	err = r.Transaction(t.Context(), func(tx *gorm.DB) error {
		if err := r.MemberGoneWithTx(t.Context(), tx, "r", "u"); err != nil {
			return err
		}
		return rejected
	})
	if !errors.Is(err, rejected) {
		t.Fatalf("business error changed: %v", err)
	}
	if active, err := r.IsActiveCandidate(t.Context(), "e", "u"); err != nil || !active {
		t.Fatalf("outer rollback removed candidate: active=%v err=%v", active, err)
	}
	if waiting, err := r.WaitingVoters(t.Context(), "e", 1); err != nil || waiting != 1 {
		t.Fatalf("outer rollback changed voter: waiting=%d err=%v", waiting, err)
	}
}

func TestBaseRepoQueries(t *testing.T) {
	g, err := db.Open(filepath.Join(t.TempDir(), "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(g)
	r := NewUserRepo(g)
	ctx := t.Context()
	if users, err := r.All(r.GetDB(ctx)); err != nil || users == nil || len(users) != 0 {
		t.Fatalf("empty users: %+v %v", users, err)
	}
	if user, err := r.First(r.GetDB(ctx).Where("id = ?", "missing")); err != nil || user != nil {
		t.Fatalf("missing user: %+v %v", user, err)
	}
	for _, id := range []string{"a", "b"} {
		if err := r.Create(ctx, &model.User{Base: model.Base{ID: id, CreatedAt: time.Now()}, CredentialHash: id, Nickname: id}); err != nil {
			t.Fatal(err)
		}
	}
	if user, err := r.First(r.GetDB(ctx).Where("id = ? AND nickname = ?", "b", "b")); err != nil || user == nil || user.ID != "b" {
		t.Fatalf("filtered user: %+v %v", user, err)
	}
	if users, err := r.All(r.GetDB(ctx)); err != nil || len(users) != 2 {
		t.Fatalf("all users: %+v %v", users, err)
	}
	if users, err := r.All(r.GetDB(ctx).Where("id = ? AND nickname = ?", "b", "b")); err != nil || len(users) != 1 || users[0].ID != "b" {
		t.Fatalf("filtered users: %+v %v", users, err)
	}
	if users, err := r.All(r.GetDB(ctx).Where("id = ?", "missing")); err != nil || users == nil || len(users) != 0 {
		t.Fatalf("no matching users: %+v %v", users, err)
	}
	if users, err := r.All(r.GetDB(ctx).Order("id DESC").Limit(1)); err != nil || len(users) != 1 || users[0].ID != "b" {
		t.Fatalf("ordered limited users: %+v %v", users, err)
	}
	if user, err := r.First(r.GetDB(ctx).Select("nickname").Order("id DESC")); err != nil || user == nil || user.ID != "" || user.Nickname != "b" {
		t.Fatalf("selected user: %+v %v", user, err)
	}
	for _, id := range []string{"b", "missing"} {
		if exists, err := r.Exists(r.GetDB(ctx).Where("id = ?", id)); err != nil || exists != (id == "b") {
			t.Fatalf("exists %s: %v %v", id, exists, err)
		}
	}
	if ids, err := r.Column(r.GetDB(ctx).Order("id DESC").Limit(1), "id"); err != nil || len(ids) != 1 || ids[0] != "b" {
		t.Fatalf("ordered limited column: %+v %v", ids, err)
	}
	if ids, err := r.Column(r.GetDB(ctx).Where("id = ?", "missing"), "id"); err != nil || ids == nil || len(ids) != 0 {
		t.Fatalf("no matching column: %+v %v", ids, err)
	}
}
