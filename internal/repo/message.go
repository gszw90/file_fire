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
func (repo *MessageRepo) withAttachment(ctx context.Context, tx *gorm.DB) *gorm.DB {
	return tx.WithContext(ctx).Model(new(model.Message)).
		Select("messages.*, COALESCE(sender.nickname, messages.sender_nickname) AS sender_nickname").
		Joins("LEFT JOIN users AS sender ON sender.id = messages.sender_user_id").
		Preload("Attachment")
}

// Create 不写入附件，序号须由同一事务分配。
func (repo *MessageRepo) Create(ctx context.Context, message *model.Message) error {
	return repo.CreateWithTx(ctx, repo.GetDB(ctx), message)
}

func (repo *MessageRepo) CreateWithTx(ctx context.Context, tx *gorm.DB, message *model.Message) error {
	return tx.WithContext(ctx).Model(new(model.Message)).Omit(clause.Associations).Create(message).Error
}

// FindByClientID returns the message a sender created for clientMessageID, or nil.
func (repo *MessageRepo) FindByClientID(ctx context.Context, roomID, userID, clientMessageID string) (*model.Message, error) {
	return repo.FindByClientIDWithTx(ctx, repo.GetDB(ctx), &model.Message{RoomID: roomID, SenderUserID: userID, ClientMessageID: clientMessageID})
}

func (repo *MessageRepo) FindByClientIDWithTx(ctx context.Context, tx *gorm.DB, message *model.Message) (*model.Message, error) {
	return repo.BaseRepo.First(repo.withAttachment(ctx, tx).
		Where("messages.room_id = ? AND messages.sender_user_id = ? AND messages.client_message_id = ?", message.RoomID, message.SenderUserID, message.ClientMessageID))
}

func (repo *MessageRepo) At(ctx context.Context, roomID string, seq int64) (*model.Message, error) {
	return repo.BaseRepo.First(repo.withAttachment(ctx, repo.GetDB(ctx)).Where("messages.room_id = ? AND messages.seq = ?", roomID, seq))
}

// ByAttachment returns nil when no message carries the attachment.
func (repo *MessageRepo) ByAttachment(ctx context.Context, roomID, attachmentID string) (*model.Message, error) {
	return repo.BaseRepo.First(repo.withAttachment(ctx, repo.GetDB(ctx)).Where("messages.room_id = ? AND messages.attachment_id = ?", roomID, attachmentID))
}

// ToSystemWithTx turns a message into a system notice in place, keeping its seq.
func (repo *MessageRepo) ToSystemWithTx(ctx context.Context, tx *gorm.DB, message *model.Message) error {
	return tx.WithContext(ctx).Model(new(model.Message)).Where("id = ?", message.ID).
		Updates(map[string]any{"kind": model.KindSystem, "text": message.Text, "attachment_id": nil}).Error
}

// Before returns up to limit messages with seq < before, newest first.
func (repo *MessageRepo) Before(ctx context.Context, roomID string, before int64, limit int) ([]model.Message, error) {
	return repo.BaseRepo.All(repo.withAttachment(ctx, repo.GetDB(ctx)).Where("messages.room_id = ? AND messages.seq < ?", roomID, before).
		Order("messages.seq DESC").Limit(limit))
}

// After returns up to limit messages with seq > after, oldest first.
func (repo *MessageRepo) After(ctx context.Context, roomID string, after int64, limit int) ([]model.Message, error) {
	return repo.BaseRepo.All(repo.withAttachment(ctx, repo.GetDB(ctx)).Where("messages.room_id = ? AND messages.seq > ?", roomID, after).
		Order("messages.seq").Limit(limit))
}

func (repo *MessageRepo) ExistsBefore(ctx context.Context, roomID string, seq int64) (bool, error) {
	return repo.BaseRepo.Exists(repo.GetDB(ctx).Where("room_id = ? AND seq < ?", roomID, seq))
}

func (repo *MessageRepo) ExistsAfter(ctx context.Context, roomID string, seq int64) (bool, error) {
	return repo.BaseRepo.Exists(repo.GetDB(ctx).Where("room_id = ? AND seq > ?", roomID, seq))
}

// Search finds a literal substring (ASCII case-insensitive LIKE) in text
// messages and attachment names with seq < before, newest first. System
// messages are never searched.
func (repo *MessageRepo) Search(ctx context.Context, roomID, searchText string, before int64, limit int) ([]model.Message, error) {
	pat := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(searchText) + "%"
	return repo.BaseRepo.All(repo.withAttachment(ctx, repo.GetDB(ctx)).
		Joins("LEFT JOIN attachments AS a ON a.id = messages.attachment_id").
		Where("messages.room_id = ? AND messages.kind <> ? AND messages.seq < ?", roomID, model.KindSystem, before).
		Where(`(messages.kind = ? AND messages.text LIKE ? ESCAPE '\') OR (a.original_name LIKE ? ESCAPE '\')`, model.KindText, pat, pat).
		Order("messages.seq DESC").Limit(limit))
}

func (repo *MessageRepo) DeleteByRoom(ctx context.Context, roomID string) error {
	return repo.DeleteByRoomWithTx(ctx, repo.GetDB(ctx), roomID)
}

func (repo *MessageRepo) DeleteByRoomWithTx(ctx context.Context, tx *gorm.DB, roomID string) error {
	return tx.WithContext(ctx).Model(new(model.Message)).Where("room_id = ?", roomID).Delete(&model.Message{}).Error
}

// Insert 原子分配序号并写入消息。
func (repo *MessageRepo) Insert(ctx context.Context, message *model.Message) error {
	return repo.Transaction(ctx, func(tx *gorm.DB) error {
		return repo.InsertWithTx(ctx, tx, message)
	})
}

// InsertWithTx 由调用方提交或回滚。
func (repo *MessageRepo) InsertWithTx(ctx context.Context, tx *gorm.DB, message *model.Message) error {
	seq, err := nextSeq(ctx, tx, message.RoomID)
	if err != nil {
		return err
	}
	message.Seq = seq
	return repo.CreateWithTx(ctx, tx, message)
}
