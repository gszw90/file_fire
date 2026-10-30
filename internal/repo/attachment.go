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

func (repo *AttachmentRepo) Create(ctx context.Context, attachment *model.Attachment) error {
	return repo.CreateWithTx(ctx, repo.GetDB(ctx), attachment)
}

func (repo *AttachmentRepo) CreateWithTx(ctx context.Context, tx *gorm.DB, attachment *model.Attachment) error {
	return tx.WithContext(ctx).Model(new(model.Attachment)).Create(attachment).Error
}

// Get returns nil when the room has no such attachment.
func (repo *AttachmentRepo) Get(ctx context.Context, roomID, attachmentID string) (*model.Attachment, error) {
	return repo.BaseRepo.First(repo.GetDB(ctx).Where("id = ? AND room_id = ?", attachmentID, roomID))
}

func (repo *AttachmentRepo) DeleteByRoom(ctx context.Context, roomID string) error {
	return repo.DeleteByRoomWithTx(ctx, repo.GetDB(ctx), roomID)
}

func (repo *AttachmentRepo) DeleteByRoomWithTx(ctx context.Context, tx *gorm.DB, roomID string) error {
	return tx.WithContext(ctx).Model(new(model.Attachment)).Where("room_id = ?", roomID).Delete(&model.Attachment{}).Error
}

func (repo *AttachmentRepo) All(ctx context.Context) ([]model.Attachment, error) {
	return repo.BaseRepo.All(repo.GetDB(ctx))
}

func (repo *AttachmentRepo) DeleteWithTx(ctx context.Context, tx *gorm.DB, roomID, attachmentID string) error {
	return tx.WithContext(ctx).Model(new(model.Attachment)).Where("id = ? AND room_id = ?", attachmentID, roomID).Delete(&model.Attachment{}).Error
}
