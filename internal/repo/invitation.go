package repo

import (
	"context"
	"time"

	"file_fire/internal/model"

	"gorm.io/gorm"
)

type InvitationRepo struct{ *BaseRepo[model.Invitation] }

func NewInvitationRepo(db *gorm.DB) *InvitationRepo {
	return &InvitationRepo{
		BaseRepo: NewBaseRepo[model.Invitation](db),
	}
}

// Create stores only the secret's hash; the plaintext is never persisted.
func (repo *InvitationRepo) Create(ctx context.Context, roomID, secretHash, createdBy string, now time.Time) error {
	return repo.CreateWithTx(ctx, repo.GetDB(ctx), &model.Invitation{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: roomID, SecretHash: secretHash, CreatedBy: createdBy})
}

func (repo *InvitationRepo) CreateWithTx(ctx context.Context, tx *gorm.DB, invitation *model.Invitation) error {
	return tx.WithContext(ctx).Model(new(model.Invitation)).Create(invitation).Error
}

// Find returns nil when no invitation of the room has this hash.
func (repo *InvitationRepo) Find(ctx context.Context, roomID, secretHash string) (*model.Invitation, error) {
	return repo.BaseRepo.First(repo.GetDB(ctx).Where("secret_hash = ? AND room_id = ?", secretHash, roomID))
}

// Consume marks the invitation used; false means someone else used it first.
func (repo *InvitationRepo) Consume(ctx context.Context, invitationID, userID string, now time.Time) (bool, error) {
	return repo.ConsumeWithTx(ctx, repo.GetDB(ctx), &model.Invitation{Base: model.Base{ID: invitationID}, ConsumedBy: userID, ConsumedAt: model.NullTime(now)})
}

func (repo *InvitationRepo) ConsumeWithTx(ctx context.Context, tx *gorm.DB, invitation *model.Invitation) (bool, error) {
	result := tx.WithContext(ctx).Model(new(model.Invitation)).Where("id = ? AND consumed_by IS NULL", invitation.ID).
		Updates(map[string]any{"consumed_by": invitation.ConsumedBy, "consumed_at": model.TS(invitation.ConsumedAt.Time)})
	return result.RowsAffected == 1, result.Error
}

func (repo *InvitationRepo) DeleteByRoom(ctx context.Context, roomID string) error {
	return repo.DeleteByRoomWithTx(ctx, repo.GetDB(ctx), roomID)
}

func (repo *InvitationRepo) DeleteByRoomWithTx(ctx context.Context, tx *gorm.DB, roomID string) error {
	return tx.WithContext(ctx).Model(new(model.Invitation)).Where("room_id = ?", roomID).Delete(&model.Invitation{}).Error
}
