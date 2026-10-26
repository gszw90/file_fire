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
func (r InvitationRepo) Create(ctx context.Context, roomID, secretHash, createdBy string, now time.Time) error {
	return wrap(r.GetDB(ctx).Create(&model.Invitation{Base: model.Base{ID: model.NewID(), CreatedAt: now},
		RoomID: roomID, SecretHash: secretHash, CreatedBy: createdBy}))
}

// Find returns nil when no invitation of the room has this hash.
func (r InvitationRepo) Find(ctx context.Context, roomID, secretHash string) (*model.Invitation, error) {
	return first[model.Invitation](ctx, r.GetDB(ctx).Where("secret_hash = ? AND room_id = ?", secretHash, roomID))
}

// Consume marks the invitation used; false means someone else used it first.
func (r InvitationRepo) Consume(ctx context.Context, id, userID string, now time.Time) (bool, error) {
	n, err := affected(r.GetDB(ctx).Where("id = ? AND consumed_by IS NULL", id).
		Updates(map[string]any{"consumed_by": userID, "consumed_at": model.TS(now)}))
	return n == 1, err
}

func (r InvitationRepo) DeleteByRoom(ctx context.Context, roomID string) error {
	return wrap(r.GetDB(ctx).Where("room_id = ?", roomID).Delete(&model.Invitation{}))
}
