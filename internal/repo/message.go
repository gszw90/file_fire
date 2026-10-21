package repo

import (
	"strings"

	"file_fire/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type MessageRepo struct{ *BaseRepo[*model.Message] }

func NewMessageRepo(db *gorm.DB) *MessageRepo {
	return &MessageRepo{
		BaseRepo: NewBaseRepo[*model.Message](db),
	}
}

// withAttachment loads messages with their attachment. Preload, not
// Joins: a joined NULL attachment would come back as a zero struct because
// the isotime serializer hides the NULLs from GORM.
func (r MessageRepo) withAttachment() *gorm.DB {
	return r.db.Model(&model.Message{}).
		Select("messages.*, COALESCE(sender.nickname, messages.sender_nickname) AS sender_nickname").
		Joins("LEFT JOIN users AS sender ON sender.id = messages.sender_user_id").
		Preload("Attachment")
}

// Create stores m without touching its attachment row; m.Seq must come from
// RoomRepo.NextSeq in the same transaction.
func (r MessageRepo) Create(m *model.Message) error {
	return wrap(r.db.Omit(clause.Associations).Create(m))
}

// FindByClientID returns the message a sender created for clientMessageID, or nil.
func (r MessageRepo) FindByClientID(roomID, userID, clientMessageID string) (*model.Message, error) {
	return first[model.Message](r.withAttachment().
		Where("messages.room_id = ? AND messages.sender_user_id = ? AND messages.client_message_id = ?", roomID, userID, clientMessageID))
}

func (r MessageRepo) At(roomID string, seq int64) (*model.Message, error) {
	return first[model.Message](r.withAttachment().Where("messages.room_id = ? AND messages.seq = ?", roomID, seq))
}

// Before returns up to limit messages with seq < before, newest first.
func (r MessageRepo) Before(roomID string, before int64, limit int) ([]model.Message, error) {
	return all[model.Message](r.withAttachment().Where("messages.room_id = ? AND messages.seq < ?", roomID, before).
		Order("messages.seq DESC").Limit(limit))
}

// After returns up to limit messages with seq > after, oldest first.
func (r MessageRepo) After(roomID string, after int64, limit int) ([]model.Message, error) {
	return all[model.Message](r.withAttachment().Where("messages.room_id = ? AND messages.seq > ?", roomID, after).
		Order("messages.seq").Limit(limit))
}

func (r MessageRepo) ExistsBefore(roomID string, seq int64) (bool, error) {
	return exists(r.db.Model(&model.Message{}).Where("room_id = ? AND seq < ?", roomID, seq))
}

func (r MessageRepo) ExistsAfter(roomID string, seq int64) (bool, error) {
	return exists(r.db.Model(&model.Message{}).Where("room_id = ? AND seq > ?", roomID, seq))
}

// Search finds a literal substring (ASCII case-insensitive LIKE) in text
// messages and attachment names with seq < before, newest first. System
// messages are never searched.
func (r MessageRepo) Search(roomID, q string, before int64, limit int) ([]model.Message, error) {
	pat := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
	return all[model.Message](r.withAttachment().
		Joins("LEFT JOIN attachments AS a ON a.id = messages.attachment_id").
		Where("messages.room_id = ? AND messages.kind <> ? AND messages.seq < ?", roomID, model.KindSystem, before).
		Where(`(messages.kind = ? AND messages.text LIKE ? ESCAPE '\') OR (a.original_name LIKE ? ESCAPE '\')`, model.KindText, pat, pat).
		Order("messages.seq DESC").Limit(limit))
}

func (r MessageRepo) DeleteByRoom(roomID string) error {
	return wrap(r.db.Where("room_id = ?", roomID).Delete(&model.Message{}))
}

// Insert allocates the next seq for the room and stores m. Call it inside a
// transaction so a rollback consumes no seq.
func (r MessageRepo) Insert(m *model.Message) error {
	seq, err := NewRoomRepo(r.db).NextSeq(m.RoomID)
	if err != nil {
		return err
	}
	m.Seq = seq
	return r.Create(m)
}
