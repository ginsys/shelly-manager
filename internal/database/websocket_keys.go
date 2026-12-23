package database

import (
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// WebSocketKey is a key that opens the live metrics connection once. Only a hash of the key is kept.
type WebSocketKey struct {
	Hash string `gorm:"primaryKey;size:64"`
	// ExpiresAt is in Unix nanoseconds, so that every database compares it the same way.
	ExpiresAt int64 `gorm:"not null"`
}

// TableName names the table of the live connection's keys.
func (WebSocketKey) TableName() string { return "websocket_keys" }

// ownStatement runs the next statement by itself, not inside a transaction.
func ownStatement(db *gorm.DB) *gorm.DB {
	return db.Session(&gorm.Session{SkipDefaultTransaction: true})
}

// AddWebSocketKey records the hash of a new key that ends at expiresAt.
func AddWebSocketKey(db *gorm.DB, hash string, expiresAt int64) error {
	return provider.SealOperationError(db.Create(&WebSocketKey{Hash: hash, ExpiresAt: expiresAt}).Error)
}

// UseWebSocketKey removes the key with this hash and reports whether it was there and had not ended
// at now. One statement does both, so a key is used once on every server of the database.
func UseWebSocketKey(db *gorm.DB, hash string, now int64) (bool, error) {
	result := ownStatement(db).Where("hash = ? AND expires_at > ?", hash, now).Delete(&WebSocketKey{})
	if result.Error != nil {
		return false, provider.SealOperationError(result.Error)
	}
	return result.RowsAffected == 1, nil
}

// RemoveEndedWebSocketKeys removes the keys that have ended at now.
func RemoveEndedWebSocketKeys(db *gorm.DB, now int64) error {
	return provider.SealOperationError(ownStatement(db).Where("expires_at <= ?", now).Delete(&WebSocketKey{}).Error)
}
