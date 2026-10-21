// Package model maps the database tables for GORM, one file per table.
// Nullable columns are value types: strings use the nullstr serializer
// ("" is NULL) and times are sql.NullTime. Relations are plain IDs maintained
// by the service layer (the schema has no foreign keys). Times use the
// isotime serializer.
package model

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"time"
)

// Base holds the columns every table has. updated_at is maintained by the
// schema's touch triggers, so GORM only reads it.
type Base struct {
	ID        string    `gorm:"primaryKey"`
	CreatedAt time.Time `gorm:"serializer:isotime"`
	UpdatedAt time.Time `gorm:"serializer:isotime;->"`
}

// NewID returns 128 random bits, base64url without padding.
func NewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// NewSecret returns 256 random bits, base64url without padding.
func NewSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// HashSecret is the stored form of a credential or invitation secret.
func HashSecret(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// NullTime wraps t as a set sql.NullTime.
func NullTime(t time.Time) sql.NullTime {
	return sql.NullTime{
		Time:  t,
		Valid: true,
	}
}
