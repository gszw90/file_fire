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

func (r AttachmentRepo) Create(ctx context.Context, a *model.Attachment) error {
	return wrap(r.GetDB(ctx).Create(a))
}

// Get returns nil when the room has no such attachment.
func (r AttachmentRepo) Get(ctx context.Context, roomID, id string) (*model.Attachment, error) {
	return first[model.Attachment](ctx, r.GetDB(ctx).Where("id = ? AND room_id = ?", id, roomID))
}

func (r AttachmentRepo) All(ctx context.Context) ([]model.Attachment, error) {
	return all[model.Attachment](ctx, r.GetDB(ctx))
}

func (r AttachmentRepo) DeleteByRoom(ctx context.Context, roomID string) error {
	return wrap(r.GetDB(ctx).Where("room_id = ?", roomID).Delete(&model.Attachment{}))
}
