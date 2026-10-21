package model

// Message kinds.
const (
	KindText   = "text"
	KindImage  = "image"
	KindFile   = "file"
	KindSystem = "system"
)

// Message is a chat message; Attachment is loaded with it for file/image kinds.
type Message struct {
	Base
	RoomID          string
	Seq             int64
	Kind            string
	SenderUserID    string `gorm:"serializer:nullstr"` // "" for system messages
	SenderNickname  string `gorm:"serializer:nullstr"`
	Text            string
	AttachmentID    string      `gorm:"serializer:nullstr"`
	ClientMessageID string      `gorm:"serializer:nullstr"`
	SubmissionID    string      `gorm:"serializer:nullstr"`
	Attachment      *Attachment `gorm:"foreignKey:AttachmentID"` // nil when there is none
}
