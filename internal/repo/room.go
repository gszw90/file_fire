package repo

import (
	"context"
	"database/sql"
	"time"

	"file_fire/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type RoomRepo struct{ *BaseRepo[model.Room] }

func NewRoomRepo(db *gorm.DB) *RoomRepo {
	return &RoomRepo{
		BaseRepo: NewBaseRepo[model.Room](db),
	}
}

// Get returns nil when the room does not exist.
func (r RoomRepo) Get(ctx context.Context, id string) (*model.Room, error) {
	return r.BaseRepo.First(ctx, r.GetDB(ctx).Where("id = ?", id))
}

func (r RoomRepo) All(ctx context.Context) ([]model.Room, error) {
	return r.BaseRepo.All(ctx, r.GetDB(ctx))
}

func (r RoomRepo) Create(ctx context.Context, room *model.Room) error {
	return r.Wrap(r.GetDB(ctx).Create(room))
}

// ListForUser returns the user's rooms that are not being destroyed, in join order.
func (r RoomRepo) ListForUser(ctx context.Context, userID string) ([]model.UserRoom, error) {
	return NewBaseRepo[model.UserRoom](r.GetDB(ctx)).All(ctx, r.GetDB(ctx).Table("members AS m").
		Select("r.id AS room_id, r.name, r.owner_id, r.empty_since, (SELECT MAX(created_at) FROM messages WHERE room_id = r.id) AS last_message_at").
		Joins("JOIN rooms AS r ON r.id = m.room_id").
		Where("m.user_id = ? AND r.status <> ?", userID, model.RoomDestroying).
		Order("m.joined_at"))
}

func (r RoomRepo) SetName(ctx context.Context, id, name string) error {
	return r.Wrap(r.GetDB(ctx).Where("id = ?", id).Update("name", name))
}

// NextSeq allocates the next message seq; inside a transaction a rollback
// consumes nothing.
func (r RoomRepo) NextSeq(ctx context.Context, id string) (int64, error) {
	var room model.Room
	tx := r.GetDB(ctx).Model(&room).Clauses(clause.Returning{Columns: []clause.Column{{Name: "last_message_seq"}}}).
		Where("id = ?", id).UpdateColumn("last_message_seq", gorm.Expr("last_message_seq + 1"))
	return room.LastMessageSeq, r.Wrap(tx)
}

// MarkOnline: userID came online, so the room is no longer empty and, if
// userID owns it, the owner is no longer offline.
func (r RoomRepo) MarkOnline(ctx context.Context, id, userID string) error {
	return r.Wrap(r.GetDB(ctx).Where("id = ?", id).Updates(map[string]any{
		"empty_since":         nil,
		"owner_offline_since": gorm.Expr("CASE WHEN owner_id = ? THEN NULL ELSE owner_offline_since END", userID),
	}))
}

func (r RoomRepo) SetOwnerOffline(ctx context.Context, id, ownerID string, at time.Time) error {
	return r.Wrap(r.GetDB(ctx).Where("id = ? AND owner_id = ?", id, ownerID).Update("owner_offline_since", model.TS(at)))
}

// MarkEmpty starts the empty timer unless it is already running.
func (r RoomRepo) MarkEmpty(ctx context.Context, id string, at time.Time) error {
	return r.Wrap(r.GetDB(ctx).Where("id = ? AND empty_since IS NULL", id).Update("empty_since", model.TS(at)))
}

// SetOwner makes ownerID the active owner; offlineSince keeps a winner's
// disconnect time so the owner-offline timeout still counts from it.
func (r RoomRepo) SetOwner(ctx context.Context, id, ownerID string, offlineSince sql.NullTime) error {
	var off any
	if offlineSince.Valid {
		off = model.TS(offlineSince.Time)
	}
	return r.Wrap(r.GetDB(ctx).Where("id = ?", id).Updates(map[string]any{
		"owner_id": ownerID, "owner_offline_since": off, "status": model.RoomActive,
	}))
}

// RevokeOwner removes the owner and puts the room into election.
func (r RoomRepo) RevokeOwner(ctx context.Context, id string) error {
	return r.Wrap(r.GetDB(ctx).Where("id = ?", id).Updates(map[string]any{
		"owner_id": nil, "owner_offline_since": nil, "status": model.RoomElecting,
	}))
}

func (r RoomRepo) MarkDestroying(ctx context.Context, id string) error {
	return r.Wrap(r.GetDB(ctx).Where("id = ?", id).Update("status", model.RoomDestroying))
}

func (r RoomRepo) AddUsedBytes(ctx context.Context, id string, n int64) error {
	return r.Wrap(r.GetDB(ctx).Where("id = ?", id).Update("used_bytes", gorm.Expr("used_bytes + ?", n)))
}

func (r RoomRepo) Delete(ctx context.Context, id string) error {
	return r.Wrap(r.GetDB(ctx).Where("id = ?", id).Delete(&model.Room{}))
}

// liveRooms selects rooms with someone shown online at shutdown.
func (r RoomRepo) liveRooms(ctx context.Context) *gorm.DB {
	return r.GetDB(ctx).Select("id").Where("empty_since IS NULL AND status <> ?", model.RoomDestroying)
}

// SetLiveOwnersOffline restarts the owner-offline timeout of live rooms (startup recovery).
func (r RoomRepo) SetLiveOwnersOffline(ctx context.Context, at time.Time) error {
	return r.Wrap(r.GetDB(ctx).Where("owner_id IS NOT NULL AND id IN (?)", r.liveRooms(ctx)).Update("owner_offline_since", model.TS(at)))
}

// ReconcileUsedBytes recomputes used_bytes from the attachments (startup recovery).
func (r RoomRepo) ReconcileUsedBytes(ctx context.Context) error {
	return r.Wrap(r.GetDB(ctx).Where("status <> ?", model.RoomDestroying).
		Update("used_bytes", gorm.Expr("(SELECT COALESCE(SUM(size_bytes), 0) FROM attachments WHERE room_id = rooms.id)")))
}
