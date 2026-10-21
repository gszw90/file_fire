package repo

import (
	"file_fire/internal/model"

	"gorm.io/gorm"
)

type AttachmentRepo struct{ *BaseRepo[*model.Attachment] }

func NewAttachmentRepo(db *gorm.DB) *AttachmentRepo {
	return &AttachmentRepo{
		BaseRepo: NewBaseRepo[*model.Attachment](db),
	}
}

func (r AttachmentRepo) Create(a *model.Attachment) error { return wrap(r.db.Create(a)) }

// Get returns nil when the room has no such attachment.
func (r AttachmentRepo) Get(roomID, id string) (*model.Attachment, error) {
	return first[model.Attachment](r.db.Where("id = ? AND room_id = ?", id, roomID))
}

func (r AttachmentRepo) All() ([]model.Attachment, error) { return all[model.Attachment](r.db) }

func (r AttachmentRepo) DeleteByRoom(roomID string) error {
	return wrap(r.db.Where("room_id = ?", roomID).Delete(&model.Attachment{}))
}
