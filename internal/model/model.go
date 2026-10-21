// Package model maps the database tables for GORM. Nullable columns are
// pointers; relations are plain IDs maintained by the service layer (the
// schema has no foreign keys). Times use the isotime serializer.
package model

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"time"
)

// Room status values.
const (
	RoomActive     = "active"
	RoomElecting   = "electing"
	RoomDestroying = "destroying"
)

// Election phases.
const (
	PhaseWaiting    = "waiting"
	PhaseNomination = "nomination"
	PhaseVoting     = "voting"
)

// Message kinds.
const (
	KindText   = "text"
	KindImage  = "image"
	KindFile   = "file"
	KindSystem = "system"
)

// Base holds the columns every table has. updated_at is maintained by the
// schema's touch triggers, so GORM only reads it.
type Base struct {
	ID        string    `gorm:"primaryKey"`
	CreatedAt time.Time `gorm:"serializer:isotime"`
	UpdatedAt time.Time `gorm:"serializer:isotime;->"`
}

type User struct {
	Base
	CredentialHash string
	Nickname       string
	DeviceHash     *string
}

type Room struct {
	Base
	OwnerID           *string
	OwnerOfflineSince *time.Time `gorm:"serializer:isotime"`
	Status            string
	EmptySince        *time.Time `gorm:"serializer:isotime"`
	LastMessageSeq    int64
	UsedBytes         int64
}

// Owner returns the owner's user id, or "" while there is none.
func (r Room) Owner() string { return deref(r.OwnerID) }

type Member struct {
	Base
	RoomID       string
	UserID       string
	JoinedAt     time.Time  `gorm:"serializer:isotime"`
	OfflineSince *time.Time `gorm:"serializer:isotime"`
}

type Invitation struct {
	Base
	RoomID     string
	SecretHash string
	CreatedBy  string
	ConsumedBy *string
	ConsumedAt *time.Time `gorm:"serializer:isotime"`
}

type Attachment struct {
	Base
	RoomID         string
	UploaderUserID string
	OriginalName   string
	SizeBytes      int64
	MediaType      string
	Previewable    bool
}

// Message is a chat message; Attachment is loaded with it for file/image kinds.
type Message struct {
	Base
	RoomID          string
	Seq             int64
	Kind            string
	SenderUserID    *string // nil for system messages
	SenderNickname  *string
	Text            string
	AttachmentID    *string
	ClientMessageID *string
	SubmissionID    *string
	Attachment      *Attachment `gorm:"foreignKey:AttachmentID"`
}

type Ban struct {
	Base
	RoomID     string
	UserID     string
	DeviceHash *string
	ExpiresAt  time.Time `gorm:"serializer:isotime"`
}

type Election struct {
	Base
	RoomID   string
	Phase    string
	Round    int
	Deadline *time.Time `gorm:"serializer:isotime"`
}

type ElectionCandidate struct {
	Base
	ElectionID string
	UserID     string
	Active     bool
}

type ElectionVoter struct {
	Base
	ElectionID string
	Round      int
	UserID     string
	Waiting    bool
}

type ElectionVote struct {
	Base
	ElectionID  string
	Round       int
	VoterID     string
	CandidateID *string // nil = abstain
}

// MemberInfo is a membership joined with the user's current nickname.
type MemberInfo struct {
	RoomID       string
	UserID       string
	Nickname     string
	OfflineSince *time.Time `gorm:"serializer:isotime"`
}

// UserRoom is one room in a user's room list.
type UserRoom struct {
	RoomID        string
	OwnerID       *string
	EmptySince    *time.Time `gorm:"serializer:isotime"`
	LastMessageAt *time.Time `gorm:"serializer:isotime"`
}

// NewID returns 128 random bits, base64url without padding.
func NewID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// NewSecret returns 256 random bits, base64url without padding.
func NewSecret() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// HashSecret is the stored form of a credential or invitation secret.
func HashSecret(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// Ptr returns nil for "" so the column stores NULL.
func Ptr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
