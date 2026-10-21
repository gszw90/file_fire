package model

import "database/sql"

// Room status values.
const (
	RoomActive     = "active"
	RoomElecting   = "electing"
	RoomDestroying = "destroying"
)

type Room struct {
	Base
	Name              string       // "" while unnamed
	OwnerID           string       `gorm:"serializer:nullstr"` // "" while there is no owner
	OwnerOfflineSince sql.NullTime `gorm:"serializer:isotime"`
	Status            string
	EmptySince        sql.NullTime `gorm:"serializer:isotime"`
	LastMessageSeq    int64
	UsedBytes         int64
}

// UserRoom is one room in a user's room list.
type UserRoom struct {
	RoomID        string
	Name          string
	OwnerID       string       `gorm:"serializer:nullstr"`
	EmptySince    sql.NullTime `gorm:"serializer:isotime"`
	LastMessageAt sql.NullTime `gorm:"serializer:isotime"`
}
