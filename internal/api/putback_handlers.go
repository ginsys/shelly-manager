package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	stdsync "sync"
	"time"

	"github.com/gorilla/mux"
	"gorm.io/gorm"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/gate"
	"github.com/ginsys/shelly-manager/internal/sync"
)

// The routes of a restore. Both stay open while a backup is put back: the one does it, and the other
// says how it ended.
const (
	restoreRouteName       = "restore"
	restoreStatusRouteName = "restore-status"
)

// gateWait is how long a put back waits for the requests and jobs that run (tests shorten it).
var gateWait = 10 * time.Second

const busyPutBack = "A backup is being put back. Try again in a moment."

// holdGate lets a request in only while no backup is put back, and holds the gate until its handler
// returns, so that the database is not replaced under it.
func (h *Handler) holdGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if route := mux.CurrentRoute(r); route != nil &&
			(route.GetName() == restoreRouteName || route.GetName() == restoreStatusRouteName) {
			next.ServeHTTP(w, r)
			return
		}
		leave, ok := h.gate.Enter()
		if !ok {
			h.writeBusyPutBack(w, r)
			return
		}
		defer leave()
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) writeBusyPutBack(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Retry-After", "5")
	h.responseWriter().WriteError(w, r, http.StatusServiceUnavailable, apiresp.ErrCodeServiceUnavailable, busyPutBack, nil)
}

// Gate is what every request and background job holds while it uses the database.
func (h *Handler) Gate() *gate.Gate { return h.gate }

// livePutBack is what a restore needs on a database without a file of its own, where it happens
// while the server runs.
type livePutBack struct {
	db     *gorm.DB
	gate   *gate.Gate
	forget func() // drops what the server keeps of the rows that are replaced

	mu      stdsync.Mutex
	running bool
	last    *putBackResult
}

// putBackResult is how the last put back of this server ended.
type putBackResult struct {
	Status   string    `json:"status"` // "applied" or "failed"
	BackupID string    `json:"backup_id"`
	Name     string    `json:"name"`
	At       time.Time `json:"at"`
	Error    string    `json:"error,omitempty"`
	// KeptAs names the backup of what was there before.
	KeptAs string `json:"kept_as,omitempty"`
}

// SetPutBack lets a restore put a backup back into db while the server runs. It takes effect where
// SetRestoreDatabase found no SQLite file.
func (ih *ImportHandlers) SetPutBack(db *gorm.DB, g *gate.Gate, forget func()) {
	ih.live = &livePutBack{db: db, gate: g, forget: forget}
}

func (ih *ImportHandlers) putsBackLive() bool { return ih.restoreLive == "" && ih.live != nil }

func (ih *ImportHandlers) liveStatus() map[string]any {
	ih.live.mu.Lock()
	defer ih.live.mu.Unlock()
	return map[string]any{"applies": "now", "pending": nil, "running": ih.live.running, "last_result": ih.live.last}
}

// refusal is a reason not to put a backup back, in words for the page.
type refusal struct {
	status int
	reason string
}

func (e *refusal) Error() string { return e.reason }

func refused(status int, reason string) error {
	return &refusal{status: status, reason: reason + " Nothing was changed."}
}

// openStored opens the stored backup that rec names, in dir.
func (ih *ImportHandlers) openStored(ctx context.Context, rec *database.ExportHistory, dir string) (*database.Manager, int, error) {
	content, err := ih.syncEngine.GetExportContent(ctx, rec.ExportID)
	if err != nil {
		return nil, 0, err
	}
	if content == nil {
		return nil, 0, refused(http.StatusUnprocessableEntity, "The backup file is not available.")
	}
	// The stored name says how the file is compressed, and nothing else of it is used.
	path := filepath.Join(dir, "stored"+filepath.Ext(content.Filename))
	if err = os.WriteFile(path, content.Content, 0o600); err != nil {
		return nil, 0, fmt.Errorf("write the backup: %w", err)
	}
	opened, err := database.OpenBackup(ctx, path, dir, ih.logger)
	var damaged *restore.CheckError
	switch {
	case errors.Is(err, database.ErrNewerDatabase):
		return nil, 0, refused(http.StatusUnprocessableEntity, "This file is from a newer version of Shelly Manager.")
	case errors.As(err, &damaged):
		ih.logger.Warn("Restore: backup refused", "export_id", rec.ExportID, "reason", damaged.Reason)
		return nil, 0, refused(http.StatusUnprocessableEntity, "This file is damaged or is no backup.")
	case err != nil:
		return nil, 0, err
	}
	return opened, len(content.Content), nil
}

// storedRecord reads the record of the backup a request names, and answers when there is none.
func (ih *ImportHandlers) storedRecord(w http.ResponseWriter, r *http.Request, backupID string) (*database.ExportHistory, bool) {
	rw := apiresp.NewResponseWriter(ih.logger)
	rec, err := ih.syncEngine.GetExportHistory(r.Context(), backupID)
	switch {
	case err != nil:
		ih.logger.Error("Restore: history read failed", "error", err)
		rw.WriteInternalError(w, r, err)
	case rec == nil || rec.PluginName != "backup":
		rw.WriteNotFoundError(w, r, "Backup")
	case !rec.Success:
		rw.WriteError(w, r, http.StatusUnprocessableEntity, apiresp.ErrCodeBadRequest, "This backup did not complete, so it cannot be checked", nil)
	default:
		return rec, true
	}
	return nil, false
}

func (ih *ImportHandlers) writePutBackError(w http.ResponseWriter, r *http.Request, err error) {
	rw := apiresp.NewResponseWriter(ih.logger)
	var no *refusal
	if errors.As(err, &no) {
		code := apiresp.ErrCodeBadRequest
		if no.status == http.StatusConflict {
			code = apiresp.ErrCodeConflict
		}
		rw.WriteError(w, r, no.status, code, no.reason, nil)
		return
	}
	ih.logger.Error("Restore: failed", "error", err)
	rw.WriteInternalError(w, r, err)
}

// previewLive opens a stored backup and says what it holds against what is there now.
func (ih *ImportHandlers) previewLive(w http.ResponseWriter, r *http.Request, backupID string) {
	rec, ok := ih.storedRecord(w, r, backupID)
	if !ok {
		return
	}
	answer := map[string]any{
		"backup_id": rec.ExportID, "name": rec.Name, "valid": false, "file_size": rec.FileSize,
		"record_count": rec.RecordCount, "created_at": rec.CreatedAt,
		"errors": []string{}, "warnings": []string{},
	}
	dir, err := os.MkdirTemp("", "shelly-restore-")
	if err != nil {
		ih.writePutBackError(w, r, err)
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file, size, err := ih.openStored(r.Context(), rec, dir)
	var no *refusal
	if errors.As(err, &no) {
		answer["errors"] = []string{no.reason}
		apiresp.NewResponseWriter(ih.logger).WriteSuccess(w, r, answer)
		return
	}
	if err != nil {
		ih.writePutBackError(w, r, err)
		return
	}
	defer func() { _ = file.Close() }()
	content, err := database.CompareBackup(r.Context(), ih.live.db, file.GetDB())
	if err != nil {
		ih.writePutBackError(w, r, err)
		return
	}
	answer["valid"], answer["file_size"], answer["content"] = true, size, content
	apiresp.NewResponseWriter(ih.logger).WriteSuccess(w, r, answer)
}

// putBackNow puts a stored backup back while the server runs.
func (ih *ImportHandlers) putBackNow(w http.ResponseWriter, r *http.Request, backupID string, dryRun bool) {
	// A browser that gives up does not stop the work half way through its steps.
	ctx := context.WithoutCancel(r.Context())
	// This route does not hold the gate, so it may not read the database while another put back runs.
	ih.live.mu.Lock()
	if ih.live.running {
		ih.live.mu.Unlock()
		ih.writePutBackError(w, r, refused(http.StatusConflict, "A backup is already being put back."))
		return
	}
	ih.live.running = true
	ih.live.mu.Unlock()
	var result *putBackResult
	defer func() {
		ih.live.mu.Lock()
		defer ih.live.mu.Unlock()
		ih.live.running = false
		if result != nil {
			ih.live.last = result
		}
	}()

	rec, ok := ih.storedRecord(w, r, backupID)
	if !ok {
		return
	}
	dir, err := os.MkdirTemp("", "shelly-restore-")
	if err != nil {
		ih.writePutBackError(w, r, err)
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file, _, err := ih.openStored(ctx, rec, dir)
	if err != nil {
		ih.writePutBackError(w, r, err)
		return
	}
	defer func() { _ = file.Close() }()
	if dryRun {
		apiresp.NewResponseWriter(ih.logger).WriteSuccess(w, r, map[string]any{"backup_id": rec.ExportID, "dry_run": true, "valid": true})
		return
	}

	keptAs, err := ih.replace(ctx, r, rec, file.GetDB())
	result = &putBackResult{Status: "applied", BackupID: rec.ExportID, Name: rec.Name, At: time.Now().UTC(), KeptAs: keptAs}
	if err != nil {
		result.Status, result.Error = "failed", "Putting the backup back failed. The server log says why."
		var no *refusal
		if errors.As(err, &no) {
			result.Error = no.reason
		}
		ih.writePutBackError(w, r, err)
		return
	}
	ih.logger.Info("Restore: backup put back", "export_id", rec.ExportID, "kept_as", keptAs)
	apiresp.NewResponseWriter(ih.logger).WriteSuccess(w, r, map[string]any{"backup_id": rec.ExportID, "applies": "now", "kept_as": keptAs})
}

// replace closes the gate, keeps a backup of what is there, and puts the opened file back. It returns
// the name of the backup it kept.
func (ih *ImportHandlers) replace(ctx context.Context, r *http.Request, rec *database.ExportHistory, file *gorm.DB) (string, error) {
	waiting, cancel := context.WithTimeout(ctx, gateWait)
	defer cancel()
	open, err := ih.live.gate.Close(waiting)
	if err != nil {
		return "", refused(http.StatusConflict, "Something is still running. Try again when it has ended.")
	}
	defer open()

	servers, err := database.ServerCount(ctx, ih.live.db)
	if err != nil {
		return "", fmt.Errorf("count the servers: %w", err)
	}
	if servers > 1 {
		return "", refused(http.StatusConflict,
			fmt.Sprintf("Stop the other Shelly Manager servers first: %d run on this database.", servers))
	}
	session, err := database.NewProvisionerStore(ih.live.db).RunningSession(ctx)
	if err != nil {
		return "", fmt.Errorf("read the running setup: %w", err)
	}
	if session != nil {
		return "", refused(http.StatusConflict, "End the setup of new devices first.")
	}

	keptAs := "Before putting back " + rec.Name
	request := sync.ExportRequest{
		PluginName: "backup", Format: "sqlite", Output: sync.OutputConfig{Type: "file"}, Spare: rec.ExportID,
		Config: map[string]any{"name": keptAs, "compression": true, "compression_algo": "gzip"},
	}
	markAPIExport(&request)
	made, err := ih.syncEngine.ExportAndStore(ctx, request, requesterFrom(r))
	if err != nil || made == nil || !made.Success {
		ih.logger.Error("Restore: the backup of what is there was not made", "error", err)
		return "", refused(http.StatusInternalServerError, "A copy of what is there now could not be made.")
	}

	err = database.PutBack(ctx, ih.live.db, file)
	var row *database.RefusedRowError
	if errors.As(err, &row) {
		ih.logger.Error("Restore: the database refused a row", "error", err)
		return keptAs, refused(http.StatusUnprocessableEntity,
			fmt.Sprintf("The database did not take a row of %s. The server log says why.", row.Table))
	}
	if err != nil {
		return keptAs, fmt.Errorf("put the backup back: %w", err)
	}
	ih.live.forget()
	return keptAs, nil
}
