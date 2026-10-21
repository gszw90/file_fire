package model

import "database/sql"

type Invitation struct {
	Base
	RoomID     string
	SecretHash string
	CreatedBy  string
	ConsumedBy string       `gorm:"serializer:nullstr"` // "" while unused
	ConsumedAt sql.NullTime `gorm:"serializer:isotime"`
}
