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
func (r *MessageRepo) withAttachment(ctx context.Context, tx *gorm.DB) *gorm.DB {
	return tx.WithContext(ctx).Model(new(model.Message)).
		Select("messages.*, COALESCE(sender.nickname, messages.sender_nickname) AS sender_nickname").
		Joins("LEFT JOIN users AS sender ON sender.id = messages.sender_user_id").
		Preload("Attachment")
}

// Create stores m without touching its attachment row; m.Seq must come from
// RoomRepo.NextSeq in the same transaction.
func (r *MessageRepo) Create(ctx context.Context, m *model.Message) error {
	return r.CreateWithTx(ctx, r.GetDB(ctx), m)
}

func (r *MessageRepo) CreateWithTx(ctx context.Context, tx *gorm.DB, m *model.Message) error {
	return tx.WithContext(ctx).Model(new(model.Message)).Omit(clause.Associations).Create(m).Error
}

// FindByClientID returns the message a sender created for clientMessageID, or nil.
func (r *MessageRepo) FindByClientID(ctx context.Context, roomID, userID, clientMessageID string) (*model.Message, error) {
	return r.FindByClientIDWithTx(ctx, r.GetDB(ctx), &model.Message{RoomID: roomID, SenderUserID: userID, ClientMessageID: clientMessageID})
}

func (r *MessageRepo) FindByClientIDWithTx(ctx context.Context, tx *gorm.DB, message *model.Message) (*model.Message, error) {
	return r.BaseRepo.First(r.withAttachment(ctx, tx).
		Where("messages.room_id = ? AND messages.sender_user_id = ? AND messages.client_message_id = ?", message.RoomID, message.SenderUserID, message.ClientMessageID))
}

func (r *MessageRepo) At(ctx context.Context, roomID string, seq int64) (*model.Message, error) {
	return r.BaseRepo.First(r.withAttachment(ctx, r.GetDB(ctx)).Where("messages.room_id = ? AND messages.seq = ?", roomID, seq))
}

// Before returns up to limit messages with seq < before, newest first.
func (r *MessageRepo) Before(ctx context.Context, roomID string, before int64, limit int) ([]model.Message, error) {
	return r.BaseRepo.All(r.withAttachment(ctx, r.GetDB(ctx)).Where("messages.room_id = ? AND messages.seq < ?", roomID, before).
		Order("messages.seq DESC").Limit(limit))
}

// After returns up to limit messages with seq > after, oldest first.
func (r *MessageRepo) After(ctx context.Context, roomID string, after int64, limit int) ([]model.Message, error) {
	return r.BaseRepo.All(r.withAttachment(ctx, r.GetDB(ctx)).Where("messages.room_id = ? AND messages.seq > ?", roomID, after).
		Order("messages.seq").Limit(limit))
}

func (r *MessageRepo) ExistsBefore(ctx context.Context, roomID string, seq int64) (bool, error) {
	return r.BaseRepo.Exists(r.GetDB(ctx).Where("room_id = ? AND seq < ?", roomID, seq))
}

func (r *MessageRepo) ExistsAfter(ctx context.Context, roomID string, seq int64) (bool, error) {
	return r.BaseRepo.Exists(r.GetDB(ctx).Where("room_id = ? AND seq > ?", roomID, seq))
}

// Search finds a literal substring (ASCII case-insensitive LIKE) in text
// messages and attachment names with seq < before, newest first. System
// messages are never searched.
func (r *MessageRepo) Search(ctx context.Context, roomID, q string, before int64, limit int) ([]model.Message, error) {
	pat := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
	return r.BaseRepo.All(r.withAttachment(ctx, r.GetDB(ctx)).
		Joins("LEFT JOIN attachments AS a ON a.id = messages.attachment_id").
		Where("messages.room_id = ? AND messages.kind <> ? AND messages.seq < ?", roomID, model.KindSystem, before).
		Where(`(messages.kind = ? AND messages.text LIKE ? ESCAPE '\') OR (a.original_name LIKE ? ESCAPE '\')`, model.KindText, pat, pat).
		Order("messages.seq DESC").Limit(limit))
}

func (r *MessageRepo) DeleteByRoom(ctx context.Context, roomID string) error {
	return r.DeleteByRoomWithTx(ctx, r.GetDB(ctx), roomID)
}

func (r *MessageRepo) DeleteByRoomWithTx(ctx context.Context, tx *gorm.DB, roomID string) error {
	return tx.WithContext(ctx).Model(new(model.Message)).Where("room_id = ?", roomID).Delete(&model.Message{}).Error
}

// Insert allocates a seq and stores m atomically, so failures consume no seq.
func (r *MessageRepo) Insert(ctx context.Context, m *model.Message) error {
	return r.Transaction(ctx, func(tx *gorm.DB) error {
		return r.InsertWithTx(ctx, tx, m)
	})
}

// InsertWithTx 由调用方提交或回滚。
func (r *MessageRepo) InsertWithTx(ctx context.Context, tx *gorm.DB, m *model.Message) error {
	seq, err := nextSeq(ctx, tx, m.RoomID)
	if err != nil {
		return err
	}
	m.Seq = seq
	return r.CreateWithTx(ctx, tx, m)
}
