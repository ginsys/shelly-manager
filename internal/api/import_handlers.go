package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	stdsync "sync"

	"github.com/gorilla/mux"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/security"
	"github.com/ginsys/shelly-manager/internal/security/apikey"
	"github.com/ginsys/shelly-manager/internal/sync"
)

// ImportHandlers provides HTTP handlers for import operations
type ImportHandlers struct {
	syncEngine *sync.SyncEngine
	logger     *logging.Logger

	adminKey apikey.Key
	// exportBaseDir, when set, is the directory stored backups must lie in. It is the same
	// directory export downloads are confined to (config.ExportRoot).
	exportBaseDir string
	// restoreLive is the SQLite file a restore replaces at the next start. Empty for any other
	// database, which is restored while the server runs, as SetPutBack allows.
	restoreLive string
	onSQLite    bool // a SQLite database without a file is none of those others
	live        *livePutBack
	key         *seal.Key // of this server, nil where none is set
	uploading   stdsync.Mutex
}

// NewImportHandlers creates new import handlers
func NewImportHandlers(syncEngine *sync.SyncEngine, logger *logging.Logger) *ImportHandlers {
	return &ImportHandlers{
		syncEngine: syncEngine,
		logger:     logger,
	}
}

// SetExportBaseDir confines the backups the restore preview will open to dir.
func (ih *ImportHandlers) SetExportBaseDir(dir string) {
	// Absolute, because the containment check compares it with the absolute path of the file, and
	// the configured directory can be relative (./data/exports).
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	ih.exportBaseDir = dir
}

// SetAdminAPIKey sets an optional admin API key for RBAC guarding of sensitive endpoints.
func (ih *ImportHandlers) SetAdminAPIKey(key string) {
	ih.adminKey.Set(key)
}

func (ih *ImportHandlers) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	key := ih.adminKey.Get()
	if key == "" {
		return true
	}
	if !apikey.Authorized(r, key) {
		apiresp.NewResponseWriter(ih.logger).WriteError(w, r, http.StatusUnauthorized, apiresp.ErrCodeUnauthorized, "Admin authorization required", nil)
		return false
	}
	return true
}

// AddImportRoutes adds import routes to the router
func (ih *ImportHandlers) AddImportRoutes(api *mux.Router) {
	// A backup file a person has becomes an entry in the list of backups
	api.HandleFunc("/import/backup-file", ih.UploadBackup).Methods("POST").Name(backupUploadRouteName)

	// Backup check: a stored backup is named by its export id, and is never restored
	api.HandleFunc("/import/restore-preview", ih.PreviewRestore).Methods("POST").Name(restorePreviewRouteName)

	// Restore: with SQLite, stage a checked copy that the server applies at its next start; with
	// another database, put the backup back now
	api.HandleFunc("/import/restore", ih.StageRestore).Methods("POST").Name(restoreRouteName)
	api.HandleFunc("/import/restore", ih.GetRestoreStatus).Methods("GET").Name(restoreStatusRouteName)
	api.HandleFunc("/import/restore", ih.CancelRestore).Methods("DELETE")
}

// backupFileName is the name the backup plugin gives its files. A stored path is only used when its
// base name has this shape, so a history row that names any other file is refused.
var backupFileName = regexp.MustCompile(`^shelly-backup-\d{8}-\d{6}-[0-9a-f]{8}\.sqlite(\.gz|\.zip)?$`)

// backupValidator is what the verify route needs from the backup plugin.
type backupValidator interface {
	ValidateBackup(ctx context.Context, backupPath string) (*provider.ValidationResult, error)
}

// backupFile returns the absolute path of a stored backup, or false when the file is not one this
// server wrote: wrong name, outside the export directory, or not a regular file (a symlink or a
// directory). The path comes from a database row, which is data, so it is checked like input.
func (ih *ImportHandlers) backupFile(stored string) (string, bool) {
	if !backupFileName.MatchString(filepath.Base(stored)) {
		return "", false
	}
	path, err := filepath.Abs(stored)
	if err != nil {
		return "", false
	}
	if ih.exportBaseDir != "" {
		// The symlink-resolving form: a symlinked directory inside the base must not lead out of it.
		// The unresolved path stays the one that is stat'ed, so a link as the file itself is refused below.
		if _, err = security.ValidatePathWithSymlinks(ih.exportBaseDir, path); err != nil {
			return "", false
		}
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return path, true
}

// storedBackup finds the backup a request names, and the file it points at. It writes the error
// answer itself and returns false when the backup is unknown, did not complete, or its file is not
// one this server wrote. what names the caller in the log.
func (ih *ImportHandlers) storedBackup(w http.ResponseWriter, r *http.Request, backupID, what string) (*database.ExportHistory, string, bool) {
	rw := apiresp.NewResponseWriter(ih.logger)
	rec, err := ih.syncEngine.GetExportHistory(r.Context(), backupID)
	if err != nil {
		ih.logger.Error(what+": history read failed", "error", err)
		rw.WriteInternalError(w, r, err)
		return nil, "", false
	}
	if rec == nil || rec.PluginName != "backup" {
		rw.WriteNotFoundError(w, r, "Backup")
		return nil, "", false
	}
	if !rec.Success {
		rw.WriteError(w, r, http.StatusUnprocessableEntity, apiresp.ErrCodeBadRequest, "This backup did not complete, so it cannot be checked", nil)
		return nil, "", false
	}
	path, ok := ih.backupFile(rec.FilePath)
	if !ok {
		ih.logger.Warn(what+": stored backup file refused", "export_id", rec.ExportID)
		rw.WriteError(w, r, http.StatusUnprocessableEntity, apiresp.ErrCodeBadRequest, "The backup file is not available", nil)
		return nil, "", false
	}
	return rec, path, true
}

// PreviewRestore checks a stored backup without restoring it. The client names the backup by its
// export id only; the path comes from the export history, so no request field reaches the file
// system. It restores nothing: StageRestore stages a backup for the next start.
func (ih *ImportHandlers) PreviewRestore(w http.ResponseWriter, r *http.Request) {
	if !ih.requireAdmin(w, r) {
		return
	}
	rw := apiresp.NewResponseWriter(ih.logger)

	var requestBody struct {
		BackupID string `json:"backup_id"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&requestBody); err != nil {
		rw.WriteValidationError(w, r, "Invalid request body: only backup_id is accepted")
		return
	}
	if requestBody.BackupID == "" {
		rw.WriteValidationError(w, r, "backup_id is required")
		return
	}

	if ih.putsBackLive() {
		ih.previewLive(w, r, requestBody.BackupID)
		return
	}
	rec, path, ok := ih.storedBackup(w, r, requestBody.BackupID, "Restore preview")
	if !ok {
		return
	}
	plugin, err := ih.syncEngine.GetPlugin("backup")
	validator, isValidator := plugin.(backupValidator)
	if err != nil || !isValidator {
		rw.WriteError(w, r, http.StatusNotImplemented, apiresp.ErrCodeNotImplemented, "Backup checking is not available", nil)
		return
	}
	res, err := validator.ValidateBackup(r.Context(), path)
	if err != nil {
		ih.logger.Error("Restore preview: validation failed", "error", err)
		rw.WriteInternalError(w, r, err)
		return
	}

	// The provider checks that the file exists, is not empty and can be opened, and nothing more.
	// Its error strings can carry the server path, so they go to the log and the answer says it in general terms.
	warnings := []string{"Only the file's presence and size were checked; its contents were not read."}
	problems := []string{}
	size := res.Size
	if !res.Valid {
		ih.logger.Warn("Restore preview: backup file not usable", "export_id", rec.ExportID, "errors", res.Errors)
		problems = append(problems, "The backup file is empty or cannot be opened")
		// The provider reports no size for a file it could not open; backupFile already stat'ed it.
		if fi, statErr := os.Lstat(path); statErr == nil {
			size = fi.Size()
		}
	}
	valid := res.Valid
	// A file without passwords is also opened as a restore opens it, to name what will need one. So is
	// any file on a server with a key table, to say whether it is of another key.
	need, other := []string{}, ""
	keys, err := ih.restoreKeys(r.Context(), database.RestoreKeys{})
	if err != nil {
		ih.logger.Error("Restore preview: check failed", "export_id", rec.ExportID, "error", err)
		rw.WriteInternalError(w, r, err)
		return
	}
	if without, err := restore.FileHoldsNoPasswords(path); err == nil && (without || keys.Table) && valid && ih.restoreLive != "" {
		var refused *restore.CheckError
		err = restore.Stage(r.Context(), ih.restoreLive, path, rec.ExportID, true, ih.keepSaved(&need),
			func(ctx context.Context, unpacked string) (err error) {
				other, err = keys.OtherKey(ctx, unpacked)
				return err
			})
		switch {
		case errors.As(err, &refused):
			valid, problems = false, append(problems, refused.Reason)
		case err != nil:
			ih.logger.Error("Restore preview: check failed", "export_id", rec.ExportID, "error", err)
			rw.WriteInternalError(w, r, err)
			return
		}
		warnings = []string{}
	}
	answer := map[string]interface{}{
		"backup_id":     rec.ExportID,
		"name":          rec.Name,
		"valid":         valid,
		"file_size":     size,
		"record_count":  rec.RecordCount,
		"created_at":    rec.CreatedAt,
		"errors":        problems,
		"warnings":      warnings,
		"need_password": need,
	}
	if other != "" {
		answer["other_key"] = other
	}
	rw.WriteSuccess(w, r, answer)
}
