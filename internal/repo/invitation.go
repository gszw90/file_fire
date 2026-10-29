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
func (r *InvitationRepo) Create(ctx context.Context, roomID, secretHash, createdBy string, now time.Time) error {
	return r.CreateWithTx(ctx, r.GetDB(ctx), &model.Invitation{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: roomID, SecretHash: secretHash, CreatedBy: createdBy})
}

func (r *InvitationRepo) CreateWithTx(ctx context.Context, tx *gorm.DB, invitation *model.Invitation) error {
	return tx.WithContext(ctx).Model(new(model.Invitation)).Create(invitation).Error
}

// Find returns nil when no invitation of the room has this hash.
func (r *InvitationRepo) Find(ctx context.Context, roomID, secretHash string) (*model.Invitation, error) {
	return r.BaseRepo.First(r.GetDB(ctx).Where("secret_hash = ? AND room_id = ?", secretHash, roomID))
}

// Consume marks the invitation used; false means someone else used it first.
func (r *InvitationRepo) Consume(ctx context.Context, id, userID string, now time.Time) (bool, error) {
	return r.ConsumeWithTx(ctx, r.GetDB(ctx), &model.Invitation{Base: model.Base{ID: id}, ConsumedBy: userID, ConsumedAt: model.NullTime(now)})
}

func (r *InvitationRepo) ConsumeWithTx(ctx context.Context, tx *gorm.DB, invitation *model.Invitation) (bool, error) {
	result := tx.WithContext(ctx).Model(new(model.Invitation)).Where("id = ? AND consumed_by IS NULL", invitation.ID).
		Updates(map[string]any{"consumed_by": invitation.ConsumedBy, "consumed_at": model.TS(invitation.ConsumedAt.Time)})
	return result.RowsAffected == 1, result.Error
}

func (r *InvitationRepo) DeleteByRoom(ctx context.Context, roomID string) error {
	return r.DeleteByRoomWithTx(ctx, r.GetDB(ctx), roomID)
}

func (r *InvitationRepo) DeleteByRoomWithTx(ctx context.Context, tx *gorm.DB, roomID string) error {
	return tx.WithContext(ctx).Model(new(model.Invitation)).Where("room_id = ?", roomID).Delete(&model.Invitation{}).Error
}
