package dto

import (
	"database/sql"
	"time"

	"file_fire/internal/model"
)

// NewChatMessage converts a stored message to its wire form.
func NewChatMessage(message model.Message) ChatMessage {
	out := ChatMessage{ID: message.ID, RoomID: message.RoomID, Seq: message.Seq, Kind: message.Kind, Text: message.Text,
		ClientMessageID: message.ClientMessageID, SubmissionID: message.SubmissionID, CreatedAt: message.CreatedAt}
	if message.SenderUserID != "" {
		out.Sender = &Sender{UserID: message.SenderUserID, Nickname: message.SenderNickname}
	}
	if attachment := message.Attachment; attachment != nil {
		base := "/api/room/" + message.RoomID + "/attachment/" + attachment.ID
		out.Attachment = &Attachment{ID: attachment.ID, Name: attachment.OriginalName, SizeBytes: attachment.SizeBytes, MediaType: attachment.MediaType,
			Previewable: attachment.Previewable, DownloadPath: base + "/download"}
		if attachment.Previewable {
			out.Attachment.PreviewPath = base + "/preview"
		}
	}
	return out
}

func NewChatMessages(messages []model.Message) []ChatMessage {
	out := make([]ChatMessage, len(messages))
	for i, message := range messages {
		out[i] = NewChatMessage(message)
	}
	return out
}

// Ptr maps "" (a NULL column) to nil so JSON encodes null.
func Ptr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// TimePtr maps an unset time to nil so JSON encodes null.
func TimePtr(timestamp sql.NullTime) *time.Time {
	if !timestamp.Valid {
		return nil
	}
	return &timestamp.Time
}
