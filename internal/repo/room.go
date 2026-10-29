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
func (r *RoomRepo) Get(ctx context.Context, id string) (*model.Room, error) {
	return r.BaseRepo.First(r.GetDB(ctx).Where("id = ?", id))
}

func (r *RoomRepo) Create(ctx context.Context, room *model.Room) error {
	return r.CreateWithTx(ctx, r.GetDB(ctx), room)
}

func (r *RoomRepo) CreateWithTx(ctx context.Context, tx *gorm.DB, room *model.Room) error {
	return tx.WithContext(ctx).Model(new(model.Room)).Create(room).Error
}

type UserRoomRepo struct{ *BaseRepo[model.UserRoom] }

func NewUserRoomRepo(db *gorm.DB) *UserRoomRepo {
	return &UserRoomRepo{BaseRepo: NewBaseRepo[model.UserRoom](db)}
}

// ListForUser returns the user's rooms that are not being destroyed, in join order.
func (r *UserRoomRepo) ListForUser(ctx context.Context, userID string) ([]model.UserRoom, error) {
	return r.BaseRepo.All(r.GetDB(ctx).Table("members AS m").
		Select("r.id AS room_id, r.name, r.owner_id, r.empty_since, (SELECT MAX(created_at) FROM messages WHERE room_id = r.id) AS last_message_at").
		Joins("JOIN rooms AS r ON r.id = m.room_id").
		Where("m.user_id = ? AND r.status <> ?", userID, model.RoomDestroying).
		Order("m.joined_at"))
}

func (r *RoomRepo) SetName(ctx context.Context, id, name string) error {
	return r.GetDB(ctx).Where("id = ?", id).Update("name", name).Error
}

// NextSeq allocates the next message seq; inside a transaction a rollback
// consumes nothing.
func (r *RoomRepo) NextSeq(ctx context.Context, id string) (int64, error) {
	return r.NextSeqWithTx(ctx, r.GetDB(ctx), id)
}

func (r *RoomRepo) NextSeqWithTx(ctx context.Context, tx *gorm.DB, id string) (int64, error) {
	return nextSeq(ctx, tx, id)
}

func nextSeq(ctx context.Context, tx *gorm.DB, id string) (int64, error) {
	var room model.Room
	result := tx.WithContext(ctx).Model(&room).Clauses(clause.Returning{Columns: []clause.Column{{Name: "last_message_seq"}}}).
		Where("id = ?", id).UpdateColumn("last_message_seq", gorm.Expr("last_message_seq + 1"))
	return room.LastMessageSeq, result.Error
}

// MarkOnline: userID came online, so the room is no longer empty and, if
// userID owns it, the owner is no longer offline.
func (r *RoomRepo) MarkOnline(ctx context.Context, id, userID string) error {
	return r.GetDB(ctx).Where("id = ?", id).Updates(map[string]any{
		"empty_since":         nil,
		"owner_offline_since": gorm.Expr("CASE WHEN owner_id = ? THEN NULL ELSE owner_offline_since END", userID),
	}).Error
}

func (r *RoomRepo) SetOwnerOffline(ctx context.Context, id, ownerID string, at time.Time) error {
	return r.GetDB(ctx).Where("id = ? AND owner_id = ?", id, ownerID).Update("owner_offline_since", model.TS(at)).Error
}

// MarkEmpty starts the empty timer unless it is already running.
func (r *RoomRepo) MarkEmpty(ctx context.Context, id string, at time.Time) error {
	return r.GetDB(ctx).Where("id = ? AND empty_since IS NULL", id).Update("empty_since", model.TS(at)).Error
}

// SetOwner makes ownerID the active owner; offlineSince keeps a winner's
// disconnect time so the owner-offline timeout still counts from it.
func (r *RoomRepo) SetOwner(ctx context.Context, id, ownerID string, offlineSince sql.NullTime) error {
	return r.SetOwnerWithTx(ctx, r.GetDB(ctx), &model.Room{Base: model.Base{ID: id}, OwnerID: ownerID, OwnerOfflineSince: offlineSince})
}

func (r *RoomRepo) SetOwnerWithTx(ctx context.Context, tx *gorm.DB, room *model.Room) error {
	var off any
	if room.OwnerOfflineSince.Valid {
		off = model.TS(room.OwnerOfflineSince.Time)
	}
	return tx.WithContext(ctx).Model(new(model.Room)).Where("id = ?", room.ID).Updates(map[string]any{
		"owner_id": room.OwnerID, "owner_offline_since": off, "status": model.RoomActive,
	}).Error
}

// RevokeOwner removes the owner and puts the room into election.
func (r *RoomRepo) RevokeOwner(ctx context.Context, id string) error {
	return r.RevokeOwnerWithTx(ctx, r.GetDB(ctx), id)
}

func (r *RoomRepo) RevokeOwnerWithTx(ctx context.Context, tx *gorm.DB, id string) error {
	return tx.WithContext(ctx).Model(new(model.Room)).Where("id = ?", id).Updates(map[string]any{
		"owner_id": nil, "owner_offline_since": nil, "status": model.RoomElecting,
	}).Error
}

func (r *RoomRepo) MarkDestroying(ctx context.Context, id string) error {
	return r.GetDB(ctx).Where("id = ?", id).Update("status", model.RoomDestroying).Error
}

func (r *RoomRepo) AddUsedBytes(ctx context.Context, id string, n int64) error {
	return r.AddUsedBytesWithTx(ctx, r.GetDB(ctx), id, n)
}

func (r *RoomRepo) AddUsedBytesWithTx(ctx context.Context, tx *gorm.DB, id string, n int64) error {
	return tx.WithContext(ctx).Model(new(model.Room)).Where("id = ?", id).Update("used_bytes", gorm.Expr("used_bytes + ?", n)).Error
}

func (r *RoomRepo) Delete(ctx context.Context, id string) error {
	return r.DeleteWithTx(ctx, r.GetDB(ctx), id)
}

func (r *RoomRepo) DeleteWithTx(ctx context.Context, tx *gorm.DB, id string) error {
	return tx.WithContext(ctx).Model(new(model.Room)).Where("id = ?", id).Delete(&model.Room{}).Error
}

// liveRooms selects rooms with someone shown online at shutdown.
func liveRooms(ctx context.Context, tx *gorm.DB) *gorm.DB {
	return tx.WithContext(ctx).Model(new(model.Room)).Select("id").Where("empty_since IS NULL AND status <> ?", model.RoomDestroying)
}

// 启动时仅为原本在线的房主补记离线时间。
func (r *RoomRepo) SetLiveOwnersOffline(ctx context.Context, at time.Time) error {
	return r.SetLiveOwnersOfflineWithTx(ctx, r.GetDB(ctx), at)
}

func (r *RoomRepo) SetLiveOwnersOfflineWithTx(ctx context.Context, tx *gorm.DB, at time.Time) error {
	return tx.WithContext(ctx).Model(new(model.Room)).Where("owner_id IS NOT NULL AND owner_offline_since IS NULL AND id IN (?)", liveRooms(ctx, tx)).Update("owner_offline_since", model.TS(at)).Error
}

// ReconcileUsedBytes recomputes used_bytes from the attachments (startup recovery).
func (r *RoomRepo) ReconcileUsedBytes(ctx context.Context) error {
	return r.GetDB(ctx).Where("status <> ?", model.RoomDestroying).
		Update("used_bytes", gorm.Expr("(SELECT COALESCE(SUM(size_bytes), 0) FROM attachments WHERE room_id = rooms.id)")).Error
}

func (r *RoomRepo) All(ctx context.Context) ([]model.Room, error) {
	return r.BaseRepo.All(r.GetDB(ctx))
}
