package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"gorm.io/gorm"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/sync"
)

// SetRestoreDatabase tells the restore routes which database a restore replaces, and the key of this
// server.
func (ih *ImportHandlers) SetRestoreDatabase(cfg provider.DatabaseConfig) {
	ih.key = cfg.Key
	ih.restoreLive, _ = database.RestoreTarget(cfg)
	// A SQLite database without a file takes no live put back either. The name is read as the factory does.
	name := strings.ToLower(strings.TrimSpace(cfg.Provider))
	ih.onSQLite = name == "sqlite" || name == "sqlite3"
}

// restoreAvailable answers 501 and returns false where no restore can be staged.
func (ih *ImportHandlers) restoreAvailable(w http.ResponseWriter, r *http.Request) bool {
	if ih.restoreLive == "" {
		reason := "Restore is not available for this database"
		if ih.putsBackLive() { // only a cancel gets here then
			reason = "Nothing is staged to cancel: a backup is put back at once."
		}
		apiresp.NewResponseWriter(ih.logger).WriteError(w, r, http.StatusNotImplemented, apiresp.ErrCodeNotImplemented,
			reason, nil)
		return false
	}
	return true
}

// StageRestore checks a stored backup and stages it, so that the server applies it at its next start.
// The client names the backup by its export id only; the path comes from the export history, as in
// PreviewRestore. A dry run runs the checks and stages nothing. Staging leaves the live database alone.
func (ih *ImportHandlers) StageRestore(w http.ResponseWriter, r *http.Request) {
	if !ih.requireAdmin(w, r) {
		return
	}
	if !ih.putsBackLive() && !ih.restoreAvailable(w, r) {
		return
	}
	rw := apiresp.NewResponseWriter(ih.logger)

	// The old key is a secret: it goes into no log, answer or record.
	var requestBody struct {
		BackupID         string `json:"backup_id"`
		DryRun           bool   `json:"dry_run"`
		OldKey           string `json:"old_key"`
		WithoutPasswords bool   `json:"without_passwords"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&requestBody); err != nil {
		rw.WriteValidationError(w, r, "Invalid request body: only backup_id, dry_run, old_key and without_passwords are accepted")
		return
	}
	if requestBody.BackupID == "" {
		rw.WriteValidationError(w, r, "backup_id is required")
		return
	}
	given := database.RestoreKeys{Old: database.Secret(requestBody.OldKey), Without: requestBody.WithoutPasswords}

	if ih.putsBackLive() {
		ih.putBackNow(w, r, requestBody.BackupID, requestBody.DryRun, given)
		return
	}
	rec, path, ok := ih.storedBackup(w, r, requestBody.BackupID, "Restore")
	if !ok {
		return
	}
	keys, err := ih.restoreKeys(r.Context(), given)
	if err != nil {
		ih.logger.Error("Restore: staging failed", "export_id", rec.ExportID, "error", err)
		rw.WriteInternalError(w, r, err)
		return
	}
	need := []string{}
	// The passwords saved here go in first: the key step encrypts what the file then holds.
	err = restore.Stage(r.Context(), ih.restoreLive, path, rec.ExportID, requestBody.DryRun, ih.keepSaved(&need),
		func(ctx context.Context, unpacked string) error { return keys.PrepareFile(ctx, unpacked, ih.logger) })
	var refused *restore.CheckError
	if errors.As(err, &refused) {
		ih.logger.Warn("Restore: backup refused", "export_id", rec.ExportID, "reason", refused.Reason)
		rw.WriteError(w, r, http.StatusUnprocessableEntity, apiresp.ErrCodeBadRequest, refused.Reason, nil)
		return
	}
	if err != nil {
		ih.logger.Error("Restore: staging failed", "export_id", rec.ExportID, "error", err)
		rw.WriteInternalError(w, r, err)
		return
	}
	if requestBody.DryRun {
		rw.WriteSuccess(w, r, map[string]interface{}{
			"backup_id":     rec.ExportID,
			"dry_run":       true,
			"valid":         true,
			"need_password": need,
		})
		return
	}
	rw.WriteAccepted(w, r, map[string]interface{}{
		"backup_id":     rec.ExportID,
		"applies":       "at the next start",
		"need_password": need,
	})
}

// restoreKeys is what a restore knows of the keys: what the person gave, and this server's.
func (ih *ImportHandlers) restoreKeys(ctx context.Context, given database.RestoreKeys) (database.RestoreKeys, error) {
	var live *gorm.DB
	if ih.live != nil {
		live = ih.live.db
	}
	keys, err := database.ServerKeys(ctx, live, ih.key)
	keys.Old, keys.Without = given.Old, given.Without
	return keys, err
}

// keepSaved gives a backup without passwords, as it is staged, the ones saved now, and adds to need the
// places that stay without one.
func (ih *ImportHandlers) keepSaved(need *[]string) restore.Keep {
	return func(ctx context.Context, unpacked string) error {
		names, err := sync.KeepPasswordsFromFile(ctx, ih.restoreLive, unpacked, ih.key)
		*need = append(*need, names...)
		return err
	}
}

// GetRestoreStatus reports the staged restore, if any, and what the last start did with one.
func (ih *ImportHandlers) GetRestoreStatus(w http.ResponseWriter, r *http.Request) {
	if !ih.requireAdmin(w, r) {
		return
	}
	if ih.putsBackLive() {
		apiresp.NewResponseWriter(ih.logger).WriteSuccess(w, r, ih.liveStatus())
		return
	}
	if !ih.restoreAvailable(w, r) {
		return
	}
	rw := apiresp.NewResponseWriter(ih.logger)
	pending, err := restore.Pending(ih.restoreLive)
	if err != nil {
		ih.logger.Error("Restore: pending read failed", "error", err)
		rw.WriteInternalError(w, r, err)
		return
	}
	last, err := restore.LastResult(ih.restoreLive)
	if err != nil {
		ih.logger.Error("Restore: result read failed", "error", err)
		rw.WriteInternalError(w, r, err)
		return
	}
	rw.WriteSuccess(w, r, map[string]interface{}{"pending": pending, "last_result": last})
}

// CancelRestore removes a staged restore before it is applied.
func (ih *ImportHandlers) CancelRestore(w http.ResponseWriter, r *http.Request) {
	if !ih.requireAdmin(w, r) {
		return
	}
	if !ih.restoreAvailable(w, r) {
		return
	}
	rw := apiresp.NewResponseWriter(ih.logger)
	cancelled, err := restore.Cancel(ih.restoreLive)
	if err != nil {
		ih.logger.Error("Restore: cancel failed", "error", err)
		rw.WriteInternalError(w, r, err)
		return
	}
	if !cancelled {
		rw.WriteNotFoundError(w, r, "Pending restore")
		return
	}
	rw.WriteNoContent(w, r)
}
