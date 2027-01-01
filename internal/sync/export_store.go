package sync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/database/seal"
)

const (
	// maxStoredExport is the largest content one export may keep in the database, on every provider.
	// It is below the smallest standard limit of the three for one value, the 64 MiB packet of MySQL 8.
	maxStoredExport = 32 << 20
	// keptExports and keptExportAge bound the exports whose content the database keeps.
	keptExports   = 50
	keptExportAge = 30 * 24 * time.Hour
)

var (
	// ErrExportTooLarge refuses an export that is above the limit and has no other place than the database.
	ErrExportTooLarge = errors.New("export too large")
	// ErrExportNotFound says that no record has the id.
	ErrExportNotFound = errors.New("export not found")
	// ErrBackupNotMade is a copy of the database that could not be finished. It leaves no record.
	ErrBackupNotMade = errors.New("the backup file could not be made")
)

// The records of removed exports keep what is at their path: deleting one removes no file. The path of
// a GitOps export was a folder of the operator's, so what is there now is never served either.
const (
	FormerGitOpsPlugin = "gitops"
	formerSMAPlugin    = "sma"
)

// ExportAndStore runs an export, and writes its record, and what it produced, to the database, so that
// every server on it can serve and delete the export. A plugin that writes under the export directory
// and got no output_path keeps no file on this server.
func (e *SyncEngine) ExportAndStore(ctx context.Context, request ExportRequest, requestedBy string) (*ExportResult, error) {
	plugin, err := e.GetPlugin(request.PluginName)
	// A backup of a database without a file of its own is a copy that the database keeps, whatever
	// output_path says: a file with all passwords stays on no server.
	copied := err == nil && plugin.Info().Name == "backup" && !e.databaseBacksItselfUp()
	stores := copied || err == nil && writesFiles(plugin)
	// A backup without passwords copies the database first, and a killed one leaves that copy.
	if err == nil && plugin.Info().Name == "backup" {
		if own, ok := plugin.(ownExportRoot); ok {
			e.removeLeftovers(own.OwnExportRoot())
		}
	}

	temporary := ""
	if outputPath, _ := request.Config["output_path"].(string); stores && (outputPath == "" || copied) {
		temporary, err = e.temporaryExportDir(plugin)
		if err != nil {
			return nil, fmt.Errorf("create a directory for the export: %w", err)
		}
		defer func() {
			if removeErr := os.RemoveAll(temporary); removeErr != nil {
				e.logger.Warn("A temporary export directory was not removed", "path", temporary, "error", removeErr)
			}
		}()
		config := maps.Clone(request.Config)
		if config == nil {
			config = map[string]interface{}{}
		}
		config["output_path"] = temporary
		request.Config = config
	}

	started := time.Now()
	result, err := e.Export(ctx, request)
	if err != nil {
		if result != nil && !errors.Is(err, ErrBackupNotMade) {
			if temporary != "" {
				result.OutputPath = ""
			}
			_ = e.SaveExportHistory(ctx, request, result, requestedBy)
		}
		return result, err
	}

	var content *database.ExportContent
	if stores && result.Success && result.OutputPath != "" {
		// A copy's temporary directory can lie in the plugin's own root, not the export directory.
		root := e.exportBaseDir
		if temporary != "" {
			root = filepath.Dir(temporary)
		}
		content, err = e.readExport(root, result)
		switch {
		case errors.Is(err, ErrExportTooLarge) && temporary == "":
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"the export is not stored in the database (%v): only this server can serve it", err))
		case err != nil:
			if copied && errors.Is(err, ErrExportTooLarge) {
				err = fmt.Errorf("%w. Use Gzip compression, or a backup of the database itself, made by whoever runs it", err)
			}
			failed := failedExportResult(result.ExportID, request, started, err)
			_ = e.SaveExportHistory(ctx, request, failed, requestedBy)
			return failed, err
		}
	}

	record := exportRecord(request, result, requestedBy)
	if temporary != "" {
		result.OutputPath, record.FilePath = "", ""
	}
	err = e.inTransaction(ctx, func(tx *gorm.DB) error {
		record.ID = 0
		if createErr := tx.Create(record).Error; createErr != nil || content == nil {
			return createErr
		}
		content.ExportID = record.ExportID
		return tx.Create(content).Error
	})
	if err != nil {
		return nil, fmt.Errorf("save the export: %w", err)
	}
	if content != nil && !request.NoCleanup {
		if cleanupErr := e.CleanupExports(ctx, ""); cleanupErr != nil {
			e.logger.Warn("Old exports were not cleaned up", "error", cleanupErr)
		}
	}
	return result, nil
}

// writesFiles reports whether what a plugin produces is a file under the export directory, which is
// what the database keeps. A backup is a file of the database itself and stays where it is written.
func writesFiles(plugin SyncPlugin) bool {
	if plugin.Info().Name == "backup" {
		return false
	}
	switch plugin.(type) {
	case ExportPathRestrictedPlugin, PathRestrictedPlugin:
		return true
	}
	return false
}

// databaseBacksItselfUp reports whether the database has its own way to a backup file: SQLite.
func (e *SyncEngine) databaseBacksItselfUp() bool {
	if e.dbManager == nil {
		return false
	}
	_, ok := e.dbManager.GetProvider().(provider.BackupProvider)
	return ok
}

// temporaryName is the form of the names that temporaryExportDir makes, and the backup plugin for its
// private copy of the database.
var temporaryName = regexp.MustCompile(`^\.(export|backup-copy)-[0-9]+$`)

// leftoverAge is longer than any export runs.
const leftoverAge = time.Hour

// removeLeftovers removes the temporary directories that a killed process left in root: they hold
// what an export wrote, credentials included. A link is never followed.
func (e *SyncEngine) removeLeftovers(root string) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return
	}
	defer func() { _ = dir.Close() }()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !temporaryName.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil || time.Since(info.ModTime()) < leftoverAge {
			continue
		}
		if err := dir.RemoveAll(entry.Name()); err != nil {
			e.logger.Warn("A leftover export directory was not removed", "name", entry.Name(), "error", err)
		}
	}
}

// ownExportRoot is a plugin that writes under a directory of its own when none is configured.
type ownExportRoot interface{ OwnExportRoot() string }

// temporaryExportDir makes a directory below the export directory, or the plugin's own one, that only
// this process can read: an export can hold credentials.
func (e *SyncEngine) temporaryExportDir(plugin SyncPlugin) (string, error) {
	root := e.exportBaseDir
	if own, ok := plugin.(ownExportRoot); ok {
		root = own.OwnExportRoot()
	}
	if root == "" {
		root = DefaultExportRoot
	}
	if err := EnsureExportRoot(root); err != nil {
		return "", err
	}
	e.removeLeftovers(root)
	dir, err := os.MkdirTemp(root, ".export-")
	if err != nil {
		return "", err
	}
	return filepath.Abs(dir)
}

// openUnder opens the directory root and returns path's name below it, as the file system resolves it
// now. Nothing done through the returned os.Root can leave the directory, whatever is swapped in later.
// It returns a nil root and no error for a path that leads outside, or whose directory is not there.
func openUnder(root, path string) (*os.Root, string, error) {
	if root == "" {
		root = DefaultExportRoot
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, "", err
	}
	// A relative path is relative to the working directory, which is where os.Open would take it.
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, "", err
	}
	if rel, relErr := filepath.Rel(absRoot, abs); relErr != nil || !filepath.IsLocal(rel) {
		return nil, "", nil
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	parent := ""
	if err == nil {
		parent, err = filepath.EvalSymlinks(filepath.Dir(abs))
	}
	if isAbsent(err) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	name, err := filepath.Rel(realRoot, filepath.Join(parent, filepath.Base(abs)))
	if err != nil || !filepath.IsLocal(name) {
		return nil, "", nil
	}
	dir, err := os.OpenRoot(realRoot)
	if err != nil {
		return nil, "", err
	}
	return dir, name, nil
}

// isAbsent reports that a path names nothing here: it does not exist, or runs through a file.
func isAbsent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// readExport reads the file an export wrote below the export directory. A link is followed only while
// it stays inside that directory. It returns ErrExportTooLarge without holding more than the limit in
// memory.
func (e *SyncEngine) readExport(root string, result *ExportResult) (*database.ExportContent, error) {
	dir, rel, err := openUnder(root, result.OutputPath)
	if err != nil {
		return nil, err
	}
	if dir == nil {
		return nil, errors.New("the export wrote no file below the export directory")
	}
	defer func() { _ = dir.Close() }()
	// Stat follows a relative link inside the directory, as the plugins' writes do, and refuses one out.
	info, err := dir.Stat(rel)
	if err != nil {
		return nil, fmt.Errorf("the export wrote no file: %w", err)
	}
	changed := errors.New("the export changed while it was read")
	name := filepath.Base(result.OutputPath)
	tooLarge := func(size int64) error {
		return fmt.Errorf("%w: it is %d bytes, above the limit of %d bytes", ErrExportTooLarge, size, e.storeLimit)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("the export is not a regular file")
	}
	if info.Size() > e.storeLimit {
		return nil, tooLarge(info.Size())
	}
	file, err := dir.Open(rel)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	if opened, statErr := file.Stat(); statErr != nil || !os.SameFile(info, opened) {
		return nil, changed
	}
	data, err := io.ReadAll(io.LimitReader(file, e.storeLimit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > e.storeLimit {
		return nil, tooLarge(int64(len(data)))
	}
	return &database.ExportContent{Filename: name, Content: data}, nil
}

// inTransaction runs fn in a transaction, and again when another connection's lock made it fail.
func (e *SyncEngine) inTransaction(ctx context.Context, fn func(tx *gorm.DB) error) error {
	db := e.dbManager.GetDB()
	if db == nil {
		return nil
	}
	return provider.RepeatTransaction(db.WithContext(ctx), fn)
}

// GetExportContent returns the stored content of an export, or nil when the database holds none. A file
// that cannot be opened is a *provider.Refusal, whose reason is for the page.
func (e *SyncEngine) GetExportContent(ctx context.Context, exportID string) (*database.ExportContent, error) {
	db := e.dbManager.GetDB()
	if db == nil {
		return nil, nil
	}
	var content database.ExportContent
	err := db.WithContext(ctx).Where("export_id = ?", exportID).First(&content).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// A database without a key encrypts no file, so there no content is read as an encrypted one.
	key := seal.KeyOf(db)
	if key == nil {
		return &content, nil
	}
	id, _, sealed := seal.FileKey(content.Content)
	switch {
	case !sealed && seal.Marked(content.Content):
		return nil, &provider.Refusal{Reason: damagedFile}
	case !sealed:
		return &content, nil
	case id != key.ID():
		return nil, &provider.Refusal{Reason: "This backup was encrypted with key " + id +
			", which is not the key of this server. It cannot be opened."}
	}
	if content.Content, err = key.OpenFile(content.Content); err != nil {
		return nil, &provider.Refusal{Reason: damagedFile}
	}
	return &content, nil
}

const damagedFile = "This file is damaged or is no backup."

// StoredWithoutPasswords reports whether the database holds the content of an export, and whether that
// says that it holds no passwords. A file that is encrypted whole says it in its first line.
func (e *SyncEngine) StoredWithoutPasswords(ctx context.Context, exportID string) (without, stored bool, err error) {
	db := e.dbManager.GetDB()
	if db == nil {
		return false, false, nil
	}
	var start []byte
	err = db.WithContext(ctx).Model(&database.ExportContent{}).Where("export_id = ?", exportID).
		Select("substr(content, 1, ?)", restore.StartSize).Row().Scan(&start)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if seal.KeyOf(db) != nil {
		if _, noted, sealed := seal.FileKey(start); sealed {
			return noted, true, nil
		}
	}
	return restore.HoldsNoPasswords(start), true, nil
}

// DeleteExport removes an export's record and content. With fileRoot it also removes the export's
// file on this server, if that is a regular file inside the directory fileRoot names for the plugin;
// a removal that fails keeps the record. It returns ErrExportNotFound for an unknown id.
func (e *SyncEngine) DeleteExport(ctx context.Context, exportID string, fileRoot func(pluginName string) string) error {
	record, err := e.GetExportHistory(ctx, exportID)
	if err != nil {
		return fmt.Errorf("read export history: %w", err)
	}
	if record == nil {
		return ErrExportNotFound
	}
	former := record.PluginName == FormerGitOpsPlugin || record.PluginName == formerSMAPlugin
	if fileRoot != nil && record.FilePath != "" && !former {
		if err := removeExportFile(fileRoot(record.PluginName), record.FilePath); err != nil {
			return fmt.Errorf("delete export file: %w", err)
		}
	}
	return e.deleteExportRows(ctx, exportID)
}

// removeExportFile removes path if it is a regular file inside root. A file that is not on this
// server, a directory and a path outside root are left alone. A path it cannot inspect is an error.
func removeExportFile(root, path string) error {
	dir, name, err := openUnder(root, path)
	if dir == nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	info, err := dir.Lstat(name)
	if err == nil && info.Mode().IsRegular() {
		err = dir.Remove(name)
	}
	if isAbsent(err) {
		return nil
	}
	return err
}

func (e *SyncEngine) deleteExportRows(ctx context.Context, exportID string) error {
	err := e.inTransaction(ctx, func(tx *gorm.DB) error {
		if err := tx.Where("export_id = ?", exportID).Delete(&database.ExportContent{}).Error; err != nil {
			return err
		}
		return tx.Where("export_id = ?", exportID).Delete(&database.ExportHistory{}).Error
	})
	if err != nil {
		return fmt.Errorf("delete export history: %w", err)
	}
	return nil
}

// CleanupExports removes the exports with stored content that are older than keptExportAge or beyond
// the newest keptExports, and content that no record names; it keeps the one that spare names. It
// reads the ids first and deletes each one in its own transaction, so two servers that clean up hold
// no lock over a range. It touches no file, and leaves records without content alone.
func (e *SyncEngine) CleanupExports(ctx context.Context, spare string) error {
	db := e.dbManager.GetDB()
	if db == nil {
		return nil
	}
	var stored []database.ExportHistory
	err := db.WithContext(ctx).Model(&database.ExportHistory{}).
		Select("export_histories.export_id, export_histories.created_at").
		Joins("JOIN export_contents ON export_contents.export_id = export_histories.export_id").
		Order("export_histories.created_at DESC, export_histories.id DESC").
		Find(&stored).Error
	if err != nil {
		return err
	}
	oldest := time.Now().Add(-e.keepAge)
	var old []string
	for i, record := range stored {
		if record.ExportID != spare && (i >= e.keepCount || record.CreatedAt.Before(oldest)) {
			old = append(old, record.ExportID)
		}
	}
	var unnamed []string
	err = db.WithContext(ctx).Model(&database.ExportContent{}).
		Joins("LEFT JOIN export_histories ON export_histories.export_id = export_contents.export_id").
		Where("export_histories.id IS NULL").
		Pluck("export_contents.export_id", &unnamed).Error
	if err != nil {
		return err
	}
	for _, id := range append(old, unnamed...) {
		if err := e.deleteExportRows(ctx, id); err != nil {
			return err
		}
	}
	return nil
}
