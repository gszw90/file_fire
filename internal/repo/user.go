package repo

import (
	"file_fire/internal/model"

	"gorm.io/gorm"
)

type UserRepo struct{ *BaseRepo[*model.User] }

func NewUserRepo(db *gorm.DB) *UserRepo {
	return &UserRepo{
		BaseRepo: NewBaseRepo[*model.User](db),
	}
}

func (r UserRepo) ByCredentialHash(hash string) (*model.User, error) {
	return first[model.User](r.db.Where("credential_hash = ?", hash))
}

func (r UserRepo) ByID(id string) (*model.User, error) {
	return first[model.User](r.db.Where("id = ?", id))
}

func (r UserRepo) Create(u *model.User) error { return wrap(r.db.Create(u)) }

func (r UserRepo) SetNickname(id, nickname string) error {
	return wrap(r.db.Model(&model.User{}).Where("id = ?", id).Update("nickname", nickname))
}

func (r UserRepo) SetDeviceHash(id, hash string) error {
	return wrap(r.db.Model(&model.User{}).Where("id = ?", id).Update("device_hash", hash))
}
