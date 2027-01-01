package database

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/database/seal"
)

// SealStoredFile encrypts the content of a stored export whole. It uses the memory of data.
func SealStoredFile(key *seal.Key, data []byte) []byte {
	return key.SealFile(data, restore.HoldsNoPasswords(data[:min(len(data), restore.StartSize)]))
}

// passFiles is passTables for the stored exports, which are encrypted whole: every one at the first
// key, and with a replaced key those that old encrypted. A file of a lost key stays as it is. One file
// is held at a time.
func passFiles(tx *gorm.DB, old *seal.Key, lost bool, key *seal.Key, progress func(done, total int)) error {
	if lost {
		return nil
	}
	var ids []string
	if err := tx.Model(&ExportContent{}).Pluck("export_id", &ids).Error; err != nil {
		return err
	}
	for i, id := range ids {
		if err := passFile(tx, id, old, key); err != nil {
			return fmt.Errorf("export_contents.content: %w", err)
		}
		if progress != nil {
			progress(i+1, len(ids))
		}
	}
	return nil
}

func passFile(tx *gorm.DB, id string, old, key *seal.Key) error {
	var file ExportContent
	if err := tx.Where("export_id = ?", id).Take(&file).Error; err != nil {
		return err
	}
	data := file.Content
	if old != nil {
		var err error
		if data, err = old.OpenFile(data); err != nil {
			// Not opened by it: a file of the server, of a key that is gone, or a damaged one. It stays.
			return nil
		}
	}
	sealed := SealStoredFile(key, data)
	written := sha256.Sum256(sealed)
	if err := tx.Exec("UPDATE export_contents SET content = ? WHERE export_id = ?", sealed, id).Error; err != nil {
		return err
	}
	reached("written", tx)
	// As for a column: what is there counts.
	var stored []byte
	err := tx.Raw("SELECT content FROM export_contents WHERE export_id = ?", id).Row().Scan(&stored)
	switch {
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return err
	case sha256.Sum256(stored) != written:
		return notWritten("export_contents", "content")
	}
	return nil
}
