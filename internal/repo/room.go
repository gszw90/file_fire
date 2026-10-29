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
func (repo *RoomRepo) Get(ctx context.Context, roomID string) (*model.Room, error) {
	return repo.BaseRepo.First(repo.GetDB(ctx).Where("id = ?", roomID))
}

func (repo *RoomRepo) Create(ctx context.Context, room *model.Room) error {
	return repo.CreateWithTx(ctx, repo.GetDB(ctx), room)
}

func (repo *RoomRepo) CreateWithTx(ctx context.Context, tx *gorm.DB, room *model.Room) error {
	return tx.WithContext(ctx).Model(new(model.Room)).Create(room).Error
}

type UserRoomRepo struct{ *BaseRepo[model.UserRoom] }

func NewUserRoomRepo(db *gorm.DB) *UserRoomRepo {
	return &UserRoomRepo{BaseRepo: NewBaseRepo[model.UserRoom](db)}
}

// ListForUser returns the user's rooms that are not being destroyed, in join order.
func (repo *UserRoomRepo) ListForUser(ctx context.Context, userID string) ([]model.UserRoom, error) {
	return repo.BaseRepo.All(repo.GetDB(ctx).Table("members AS m").
		Select("r.id AS room_id, r.name, r.owner_id, r.empty_since, (SELECT MAX(created_at) FROM messages WHERE room_id = r.id) AS last_message_at").
		Joins("JOIN rooms AS r ON r.id = m.room_id").
		Where("m.user_id = ? AND r.status <> ?", userID, model.RoomDestroying).
		Order("m.joined_at"))
}

func (repo *RoomRepo) SetName(ctx context.Context, roomID, name string) error {
	return repo.GetDB(ctx).Where("id = ?", roomID).Update("name", name).Error
}

// NextSeq allocates the next message seq; inside a transaction a rollback
// consumes nothing.
func (repo *RoomRepo) NextSeq(ctx context.Context, roomID string) (int64, error) {
	return repo.NextSeqWithTx(ctx, repo.GetDB(ctx), roomID)
}

func (repo *RoomRepo) NextSeqWithTx(ctx context.Context, tx *gorm.DB, roomID string) (int64, error) {
	return nextSeq(ctx, tx, roomID)
}

func nextSeq(ctx context.Context, tx *gorm.DB, roomID string) (int64, error) {
	var room model.Room
	result := tx.WithContext(ctx).Model(&room).Clauses(clause.Returning{Columns: []clause.Column{{Name: "last_message_seq"}}}).
		Where("id = ?", roomID).UpdateColumn("last_message_seq", gorm.Expr("last_message_seq + 1"))
	return room.LastMessageSeq, result.Error
}

// MarkOnline: userID came online, so the room is no longer empty and, if
// userID owns it, the owner is no longer offline.
func (repo *RoomRepo) MarkOnline(ctx context.Context, roomID, userID string) error {
	return repo.GetDB(ctx).Where("id = ?", roomID).Updates(map[string]any{
		"empty_since":         nil,
		"owner_offline_since": gorm.Expr("CASE WHEN owner_id = ? THEN NULL ELSE owner_offline_since END", userID),
	}).Error
}

func (repo *RoomRepo) SetOwnerOffline(ctx context.Context, roomID, ownerID string, at time.Time) error {
	return repo.GetDB(ctx).Where("id = ? AND owner_id = ?", roomID, ownerID).Update("owner_offline_since", model.TS(at)).Error
}

// MarkEmpty starts the empty timer unless it is already running.
func (repo *RoomRepo) MarkEmpty(ctx context.Context, roomID string, at time.Time) error {
	return repo.GetDB(ctx).Where("id = ? AND empty_since IS NULL", roomID).Update("empty_since", model.TS(at)).Error
}

// SetOwner makes ownerID the active owner; offlineSince keeps a winner's
// disconnect time so the owner-offline timeout still counts from it.
func (repo *RoomRepo) SetOwner(ctx context.Context, roomID, ownerID string, offlineSince sql.NullTime) error {
	return repo.SetOwnerWithTx(ctx, repo.GetDB(ctx), &model.Room{Base: model.Base{ID: roomID}, OwnerID: ownerID, OwnerOfflineSince: offlineSince})
}

func (repo *RoomRepo) SetOwnerWithTx(ctx context.Context, tx *gorm.DB, room *model.Room) error {
	var ownerOfflineSince any
	if room.OwnerOfflineSince.Valid {
		ownerOfflineSince = model.TS(room.OwnerOfflineSince.Time)
	}
	return tx.WithContext(ctx).Model(new(model.Room)).Where("id = ?", room.ID).Updates(map[string]any{
		"owner_id": room.OwnerID, "owner_offline_since": ownerOfflineSince, "status": model.RoomActive,
	}).Error
}

// RevokeOwner removes the owner and puts the room into election.
func (repo *RoomRepo) RevokeOwner(ctx context.Context, roomID string) error {
	return repo.RevokeOwnerWithTx(ctx, repo.GetDB(ctx), roomID)
}

func (repo *RoomRepo) RevokeOwnerWithTx(ctx context.Context, tx *gorm.DB, roomID string) error {
	return tx.WithContext(ctx).Model(new(model.Room)).Where("id = ?", roomID).Updates(map[string]any{
		"owner_id": nil, "owner_offline_since": nil, "status": model.RoomElecting,
	}).Error
}

func (repo *RoomRepo) MarkDestroying(ctx context.Context, roomID string) error {
	return repo.GetDB(ctx).Where("id = ?", roomID).Update("status", model.RoomDestroying).Error
}

func (repo *RoomRepo) AddUsedBytes(ctx context.Context, roomID string, byteCount int64) error {
	return repo.AddUsedBytesWithTx(ctx, repo.GetDB(ctx), roomID, byteCount)
}

func (repo *RoomRepo) AddUsedBytesWithTx(ctx context.Context, tx *gorm.DB, roomID string, byteCount int64) error {
	return tx.WithContext(ctx).Model(new(model.Room)).Where("id = ?", roomID).Update("used_bytes", gorm.Expr("used_bytes + ?", byteCount)).Error
}

func (repo *RoomRepo) Delete(ctx context.Context, roomID string) error {
	return repo.DeleteWithTx(ctx, repo.GetDB(ctx), roomID)
}

func (repo *RoomRepo) DeleteWithTx(ctx context.Context, tx *gorm.DB, roomID string) error {
	return tx.WithContext(ctx).Model(new(model.Room)).Where("id = ?", roomID).Delete(&model.Room{}).Error
}

// liveRooms selects rooms with someone shown online at shutdown.
func liveRooms(ctx context.Context, tx *gorm.DB) *gorm.DB {
	return tx.WithContext(ctx).Model(new(model.Room)).Select("id").Where("empty_since IS NULL AND status <> ?", model.RoomDestroying)
}

// 启动时仅为原本在线的房主补记离线时间。
func (repo *RoomRepo) SetLiveOwnersOffline(ctx context.Context, at time.Time) error {
	return repo.SetLiveOwnersOfflineWithTx(ctx, repo.GetDB(ctx), at)
}

func (repo *RoomRepo) SetLiveOwnersOfflineWithTx(ctx context.Context, tx *gorm.DB, at time.Time) error {
	return tx.WithContext(ctx).Model(new(model.Room)).Where("owner_id IS NOT NULL AND owner_offline_since IS NULL AND id IN (?)", liveRooms(ctx, tx)).Update("owner_offline_since", model.TS(at)).Error
}

// ReconcileUsedBytes recomputes used_bytes from the attachments (startup recovery).
func (repo *RoomRepo) ReconcileUsedBytes(ctx context.Context) error {
	return repo.GetDB(ctx).Where("status <> ?", model.RoomDestroying).
		Update("used_bytes", gorm.Expr("(SELECT COALESCE(SUM(size_bytes), 0) FROM attachments WHERE room_id = rooms.id)")).Error
}

func (repo *RoomRepo) All(ctx context.Context) ([]model.Room, error) {
	return repo.BaseRepo.All(repo.GetDB(ctx))
}
