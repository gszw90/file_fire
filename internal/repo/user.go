package repo

import (
	"context"
	"file_fire/internal/model"

	"gorm.io/gorm"
)

type UserRepo struct{ *BaseRepo[model.User] }

func NewUserRepo(db *gorm.DB) *UserRepo {
	return &UserRepo{
		BaseRepo: NewBaseRepo[model.User](db),
	}
}

func (r *UserRepo) ByCredentialHash(ctx context.Context, hash string) (*model.User, error) {
	return r.BaseRepo.First(r.GetDB(ctx).Where("credential_hash = ?", hash))
}

func (r *UserRepo) ByID(ctx context.Context, id string) (*model.User, error) {
	return r.BaseRepo.First(r.GetDB(ctx).Where("id = ?", id))
}

func (r *UserRepo) Create(ctx context.Context, u *model.User) error {
	return r.GetDB(ctx).Create(u).Error
}

func (r *UserRepo) SetNickname(ctx context.Context, id, nickname string) error {
	return r.GetDB(ctx).Where("id = ?", id).Update("nickname", nickname).Error
}

func (r *UserRepo) SetDeviceHash(ctx context.Context, id, hash string) error {
	return r.SetDeviceHashWithTx(ctx, r.GetDB(ctx), id, hash)
}

func (r *UserRepo) SetDeviceHashWithTx(ctx context.Context, tx *gorm.DB, id, hash string) error {
	return tx.WithContext(ctx).Model(new(model.User)).Where("id = ?", id).Update("device_hash", hash).Error
}
