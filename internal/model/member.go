package model

import (
	"database/sql"
	"time"
)

type Member struct {
	Base
	RoomID       string
	UserID       string
	JoinedAt     time.Time    `gorm:"serializer:isotime"`
	OfflineSince sql.NullTime `gorm:"serializer:isotime"`
}

// MemberInfo is a membership joined with the user's current nickname.
type MemberInfo struct {
	RoomID       string
	UserID       string
	Nickname     string
	OfflineSince sql.NullTime `gorm:"serializer:isotime"`
}
