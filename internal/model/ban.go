package model

import "time"

type Ban struct {
	Base
	RoomID     string
	UserID     string
	DeviceHash string    `gorm:"serializer:nullstr"`
	ExpiresAt  time.Time `gorm:"serializer:isotime"`
}
