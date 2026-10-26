package repo

import (
	"context"
	"strings"

	"file_fire/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type MessageRepo struct{ *BaseRepo[model.Message] }

func NewMessageRepo(db *gorm.DB) *MessageRepo {
	return &MessageRepo{
		BaseRepo: NewBaseRepo[model.Message](db),
	}
}

// withAttachment loads messages with their attachment. Preload, not
// Joins: a joined NULL attachment would come back as a zero struct because
// the isotime serializer hides the NULLs from GORM.
func (r MessageRepo) withAttachment(ctx context.Context) *gorm.DB {
	return r.GetDB(ctx).
		Select("messages.*, COALESCE(sender.nickname, messages.sender_nickname) AS sender_nickname").
		Joins("LEFT JOIN users AS sender ON sender.id = messages.sender_user_id").
		Preload("Attachment")
}

// Create stores m without touching its attachment row; m.Seq must come from
// RoomRepo.NextSeq in the same transaction.
func (r MessageRepo) Create(ctx context.Context, m *model.Message) error {
	return r.Wrap(r.GetDB(ctx).Omit(clause.Associations).Create(m))
}

// FindByClientID returns the message a sender created for clientMessageID, or nil.
func (r MessageRepo) FindByClientID(ctx context.Context, roomID, userID, clientMessageID string) (*model.Message, error) {
	return r.BaseRepo.First(ctx, r.withAttachment(ctx).
		Where("messages.room_id = ? AND messages.sender_user_id = ? AND messages.client_message_id = ?", roomID, userID, clientMessageID))
}

func (r MessageRepo) At(ctx context.Context, roomID string, seq int64) (*model.Message, error) {
	return r.BaseRepo.First(ctx, r.withAttachment(ctx).Where("messages.room_id = ? AND messages.seq = ?", roomID, seq))
}

// Before returns up to limit messages with seq < before, newest first.
func (r MessageRepo) Before(ctx context.Context, roomID string, before int64, limit int) ([]model.Message, error) {
	return r.BaseRepo.All(ctx, r.withAttachment(ctx).Where("messages.room_id = ? AND messages.seq < ?", roomID, before).
		Order("messages.seq DESC").Limit(limit))
}

// After returns up to limit messages with seq > after, oldest first.
func (r MessageRepo) After(ctx context.Context, roomID string, after int64, limit int) ([]model.Message, error) {
	return r.BaseRepo.All(ctx, r.withAttachment(ctx).Where("messages.room_id = ? AND messages.seq > ?", roomID, after).
		Order("messages.seq").Limit(limit))
}

func (r MessageRepo) ExistsBefore(ctx context.Context, roomID string, seq int64) (bool, error) {
	return r.BaseRepo.Exists(ctx, r.GetDB(ctx).Where("room_id = ? AND seq < ?", roomID, seq))
}

func (r MessageRepo) ExistsAfter(ctx context.Context, roomID string, seq int64) (bool, error) {
	return r.BaseRepo.Exists(ctx, r.GetDB(ctx).Where("room_id = ? AND seq > ?", roomID, seq))
}

// Search finds a literal substring (ASCII case-insensitive LIKE) in text
// messages and attachment names with seq < before, newest first. System
// messages are never searched.
func (r MessageRepo) Search(ctx context.Context, roomID, q string, before int64, limit int) ([]model.Message, error) {
	pat := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
	return r.BaseRepo.All(ctx, r.withAttachment(ctx).
		Joins("LEFT JOIN attachments AS a ON a.id = messages.attachment_id").
		Where("messages.room_id = ? AND messages.kind <> ? AND messages.seq < ?", roomID, model.KindSystem, before).
		Where(`(messages.kind = ? AND messages.text LIKE ? ESCAPE '\') OR (a.original_name LIKE ? ESCAPE '\')`, model.KindText, pat, pat).
		Order("messages.seq DESC").Limit(limit))
}

func (r MessageRepo) DeleteByRoom(ctx context.Context, roomID string) error {
	return r.Wrap(r.GetDB(ctx).Where("room_id = ?", roomID).Delete(&model.Message{}))
}

// Insert allocates a seq and stores m atomically, so failures consume no seq.
func (r MessageRepo) Insert(ctx context.Context, m *model.Message) error {
	return r.Transaction(ctx, func(tx *gorm.DB) error {
		return r.InsertTx(ctx, tx, m)
	})
}

// InsertTx joins the caller's transaction; the caller commits or rolls it back.
func (r MessageRepo) InsertTx(ctx context.Context, tx *gorm.DB, m *model.Message) error {
	seq, err := NewRoomRepo(tx).NextSeq(ctx, m.RoomID)
	if err != nil {
		return err
	}
	m.Seq = seq
	return NewMessageRepo(tx).Create(ctx, m)
}
