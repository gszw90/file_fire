package dto

import "file_fire/internal/model"

// NewChatMessage converts a stored message to its wire form.
func NewChatMessage(m model.Message) ChatMessage {
	out := ChatMessage{ID: m.ID, RoomID: m.RoomID, Seq: m.Seq, Kind: m.Kind, Text: m.Text,
		ClientMessageID: deref(m.ClientMessageID), SubmissionID: deref(m.SubmissionID), CreatedAt: m.CreatedAt}
	if m.SenderUserID != nil {
		out.Sender = &Sender{UserID: *m.SenderUserID, Nickname: deref(m.SenderNickname)}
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

// deref maps a NULL column to "".
func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
