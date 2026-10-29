package repo

import (
	"context"

	"file_fire/internal/model"

	"gorm.io/gorm"
)

type AttachmentRepo struct{ *BaseRepo[model.Attachment] }

func NewAttachmentRepo(db *gorm.DB) *AttachmentRepo {
	return &AttachmentRepo{
		BaseRepo: NewBaseRepo[model.Attachment](db),
	}
}

func (r *AttachmentRepo) Create(ctx context.Context, a *model.Attachment) error {
	return r.CreateWithTx(ctx, r.GetDB(ctx), a)
}

func (r *AttachmentRepo) CreateWithTx(ctx context.Context, tx *gorm.DB, a *model.Attachment) error {
	return tx.WithContext(ctx).Model(new(model.Attachment)).Create(a).Error
}

// Get returns nil when the room has no such attachment.
func (r *AttachmentRepo) Get(ctx context.Context, roomID, id string) (*model.Attachment, error) {
	return r.BaseRepo.First(r.GetDB(ctx).Where("id = ? AND room_id = ?", id, roomID))
}

func (r *AttachmentRepo) DeleteByRoom(ctx context.Context, roomID string) error {
	return r.DeleteByRoomWithTx(ctx, r.GetDB(ctx), roomID)
}

func (r *AttachmentRepo) DeleteByRoomWithTx(ctx context.Context, tx *gorm.DB, roomID string) error {
	return tx.WithContext(ctx).Model(new(model.Attachment)).Where("room_id = ?", roomID).Delete(&model.Attachment{}).Error
}

func (r *AttachmentRepo) All(ctx context.Context) ([]model.Attachment, error) {
	return r.BaseRepo.All(r.GetDB(ctx))
}
