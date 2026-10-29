package repo

import (
	"context"
	"errors"
	"time"

	"file_fire/internal/model"

	"gorm.io/gorm"
)

type BanRepo struct{ *BaseRepo[model.Ban] }

func NewBanRepo(db *gorm.DB) *BanRepo {
	return &BanRepo{
		BaseRepo: NewBaseRepo[model.Ban](db),
	}
}

// Create bans the user and the device hash recorded on their user row.
func (repo *BanRepo) Create(ctx context.Context, roomID, userID string, expires, now time.Time) error {
	return repo.CreateWithTx(ctx, repo.GetDB(ctx), &model.Ban{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: roomID, UserID: userID, ExpiresAt: expires})
}

func (repo *BanRepo) CreateWithTx(ctx context.Context, tx *gorm.DB, ban *model.Ban) error {
	var user model.User
	err := tx.WithContext(ctx).Model(new(model.User)).Where("id = ?", ban.UserID).Take(&user).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	ban.DeviceHash = user.DeviceHash
	return tx.WithContext(ctx).Model(new(model.Ban)).Create(ban).Error
}

// ActiveExpiry returns the latest unexpired ban expiry matching the user or
// the device hash, or nil.
func (repo *BanRepo) ActiveExpiry(ctx context.Context, roomID, userID, deviceHash string, now time.Time) (*time.Time, error) {
	ban, err := repo.BaseRepo.First(repo.GetDB(ctx).Where("room_id = ? AND expires_at > ? AND (user_id = ? OR (device_hash IS NOT NULL AND device_hash = ?))",
		roomID, model.TS(now), userID, deviceHash).Order("expires_at DESC"))
	if ban == nil || err != nil {
		return nil, err
	}
	return &ban.ExpiresAt, nil
}

func (repo *BanRepo) DeleteExpired(ctx context.Context, now time.Time) error {
	return repo.GetDB(ctx).Where("expires_at <= ?", model.TS(now)).Delete(&model.Ban{}).Error
}

func (repo *BanRepo) DeleteByRoom(ctx context.Context, roomID string) error {
	return repo.DeleteByRoomWithTx(ctx, repo.GetDB(ctx), roomID)
}

func (repo *BanRepo) DeleteByRoomWithTx(ctx context.Context, tx *gorm.DB, roomID string) error {
	return tx.WithContext(ctx).Model(new(model.Ban)).Where("room_id = ?", roomID).Delete(&model.Ban{}).Error
}
