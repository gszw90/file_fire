package dto

import (
	"database/sql"
	"time"

	"file_fire/internal/model"
)

// NewChatMessage converts a stored message to its wire form.
func NewChatMessage(m model.Message) ChatMessage {
	out := ChatMessage{ID: m.ID, RoomID: m.RoomID, Seq: m.Seq, Kind: m.Kind, Text: m.Text,
		ClientMessageID: m.ClientMessageID, SubmissionID: m.SubmissionID, CreatedAt: m.CreatedAt}
	if m.SenderUserID != "" {
		out.Sender = &Sender{UserID: m.SenderUserID, Nickname: m.SenderNickname}
	}
	if a := m.Attachment; a != nil {
		base := "/api/room/" + m.RoomID + "/attachment/" + a.ID
		out.Attachment = &Attachment{ID: a.ID, Name: a.OriginalName, SizeBytes: a.SizeBytes, MediaType: a.MediaType,
			Previewable: a.Previewable, DownloadPath: base + "/download"}
		if a.Previewable {
			out.Attachment.PreviewPath = base + "/preview"
		}
	}
	return out
}

func NewChatMessages(ms []model.Message) []ChatMessage {
	out := make([]ChatMessage, len(ms))
	for i, m := range ms {
		out[i] = NewChatMessage(m)
	}
	return out
}

// Ptr maps "" (a NULL column) to nil so JSON encodes null.
func Ptr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// TimePtr maps an unset time to nil so JSON encodes null.
func TimePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}
