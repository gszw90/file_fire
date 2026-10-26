package repo

import (
	"context"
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
func (r BanRepo) Create(ctx context.Context, roomID, userID string, expires, now time.Time) error {
	u, err := NewUserRepo(r.GetDB(ctx)).ByID(ctx, userID)
	if err != nil {
		return err
	}
	b := model.Ban{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: roomID, UserID: userID, ExpiresAt: expires}
	if u != nil {
		b.DeviceHash = u.DeviceHash
	}
	return r.Wrap(r.GetDB(ctx).Create(&b))
}

// ActiveExpiry returns the latest unexpired ban expiry matching the user or
// the device hash, or nil.
func (r BanRepo) ActiveExpiry(ctx context.Context, roomID, userID, deviceHash string, now time.Time) (*time.Time, error) {
	b, err := r.BaseRepo.First(ctx, r.GetDB(ctx).Where("room_id = ? AND expires_at > ? AND (user_id = ? OR (device_hash IS NOT NULL AND device_hash = ?))",
		roomID, model.TS(now), userID, deviceHash).Order("expires_at DESC"))
	if b == nil || err != nil {
		return nil, err
	}
	return &b.ExpiresAt, nil
}

func (r BanRepo) DeleteExpired(ctx context.Context, now time.Time) error {
	return r.Wrap(r.GetDB(ctx).Where("expires_at <= ?", model.TS(now)).Delete(&model.Ban{}))
}

func (r BanRepo) DeleteByRoom(ctx context.Context, roomID string) error {
	return r.Wrap(r.GetDB(ctx).Where("room_id = ?", roomID).Delete(&model.Ban{}))
}
