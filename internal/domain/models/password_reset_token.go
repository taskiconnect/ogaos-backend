// internal/domain/models/password_reset_token.go
package models

import (
	"time"

	"github.com/google/uuid"
)

// PasswordResetToken stores the SHA-256 digest of a single-use reset token.
// The raw token only ever exists in the emailed link.
type PasswordResetToken struct {
	ID        uuid.UUID  `gorm:"type:uuid;primaryKey;default:uuid_generate_v4()"`
	UserID    uuid.UUID  `gorm:"type:uuid;not null;index"`
	TokenHash string     `gorm:"size:64;not null;uniqueIndex"`
	ExpiresAt time.Time  `gorm:"not null"`
	UsedAt    *time.Time // set when consumed OR invalidated by a newer request
	CreatedAt time.Time
}

func (PasswordResetToken) TableName() string { return "password_reset_tokens" }
