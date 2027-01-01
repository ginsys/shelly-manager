package sync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/seal"
)

// Upload is a backup file that a person gave the server, checked by the caller.
type Upload struct {
	// Path is the file as it was sent; Packing is how it is packed: "", ".gz" or ".zip".
	Path, Packing     string
	Name, RequestedBy string
	Devices           int
}

// UploadLimit is the largest file StoreUpload takes, as sent: what one stored export may hold.
func (e *SyncEngine) UploadLimit() int64 { return e.storeLimit }

// StoreUpload adds the file to the list of backups and keeps it as this database keeps its own
// backups: in the database, or for SQLite as a file in the backup directory. It returns the id.
func (e *SyncEngine) StoreUpload(ctx context.Context, upload Upload) (string, error) {
	info, err := os.Stat(upload.Path)
	if err != nil {
		return "", err
	}
	if info.Size() > e.storeLimit {
		return "", ErrExportTooLarge
	}
	// The form of the backup plugin's own names, which restore and download expect.
	filename := fmt.Sprintf("shelly-backup-%s-%s.sqlite%s",
		time.Now().Format("20060102-150405"), uuid.New().String()[:8], upload.Packing)
	record := &database.ExportHistory{
		ExportID: uuid.New().String(), PluginName: "backup", Format: "sqlite",
		Name: upload.Name, Description: "Uploaded from a file", RequestedBy: upload.RequestedBy,
		Success: true, RecordCount: upload.Devices, FileSize: info.Size(), CreatedAt: time.Now(),
	}

	var content *database.ExportContent
	remove := func() {}
	if e.databaseBacksItselfUp() {
		record.FilePath, remove, err = e.keepBackupFile(upload.Path, filename)
	} else {
		content = &database.ExportContent{ExportID: record.ExportID, Filename: filename}
		content.Content, err = os.ReadFile(upload.Path)
		if key := seal.KeyOf(e.dbManager.GetDB()); key != nil && err == nil {
			content.Content = database.SealStoredFile(key, content.Content)
		}
	}
	if err != nil {
		return "", err
	}

	err = e.inTransaction(ctx, func(tx *gorm.DB) error {
		record.ID = 0
		if createErr := tx.Create(record).Error; createErr != nil || content == nil {
			return createErr
		}
		return tx.Create(content).Error
	})
	if err != nil {
		remove()
		return "", fmt.Errorf("save the upload: %w", err)
	}
	if content != nil {
		if cleanupErr := e.CleanupExports(ctx, ""); cleanupErr != nil {
			e.logger.Warn("Old exports were not cleaned up", "error", cleanupErr)
		}
	}
	return record.ExportID, nil
}

// keepBackupFile copies the file at source into the backup directory under name, and returns where it
// lies with the function that removes it again.
func (e *SyncEngine) keepBackupFile(source, name string) (string, func(), error) {
	plugin, err := e.GetPlugin("backup")
	if err != nil {
		return "", nil, err
	}
	own, ok := plugin.(ownExportRoot)
	if !ok {
		return "", nil, errors.New("the backup plugin names no directory")
	}
	// Cleaned once, as for a backup made here: the file is opened and recorded by the same path, also
	// where the configured one holds a link followed by "..".
	root, err := filepath.Abs(own.OwnExportRoot())
	if err != nil {
		return "", nil, err
	}
	if err = EnsureExportRoot(root); err != nil {
		return "", nil, err
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = dir.Close() }()
	path := filepath.Join(root, name)
	remove := func() {
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			e.logger.Warn("A file that was not listed was not removed", "path", path, "error", removeErr)
		}
	}

	in, err := os.Open(source)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = in.Close() }()
	out, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", nil, err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if err = errors.Join(err, out.Close()); err != nil {
		remove()
		return "", nil, err
	}
	return path, remove, nil
}
