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

func (repo *UserRepo) ByCredentialHash(ctx context.Context, hash string) (*model.User, error) {
	return repo.BaseRepo.First(repo.GetDB(ctx).Where("credential_hash = ?", hash))
}

func (repo *UserRepo) ByID(ctx context.Context, userID string) (*model.User, error) {
	return repo.BaseRepo.First(repo.GetDB(ctx).Where("id = ?", userID))
}

func (repo *UserRepo) Create(ctx context.Context, user *model.User) error {
	return repo.GetDB(ctx).Create(user).Error
}

func (repo *UserRepo) SetNickname(ctx context.Context, userID, nickname string) error {
	return repo.GetDB(ctx).Where("id = ?", userID).Update("nickname", nickname).Error
}

func (repo *UserRepo) SetDeviceHash(ctx context.Context, userID, hash string) error {
	return repo.SetDeviceHashWithTx(ctx, repo.GetDB(ctx), userID, hash)
}

func (repo *UserRepo) SetDeviceHashWithTx(ctx context.Context, tx *gorm.DB, userID, hash string) error {
	return tx.WithContext(ctx).Model(new(model.User)).Where("id = ?", userID).Update("device_hash", hash).Error
}
