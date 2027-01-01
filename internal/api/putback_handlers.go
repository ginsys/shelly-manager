package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	stdsync "sync"
	"time"

	"github.com/gorilla/mux"
	"gorm.io/gorm"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/gate"
	"github.com/ginsys/shelly-manager/internal/sync"
)

// The routes with a name of their own here. A restore, its status and the version stay open while a
// backup is put back; a preview, like a restore, reads a large file and has its deadline.
const (
	restoreRouteName        = "restore"
	restoreStatusRouteName  = "restore-status"
	restorePreviewRouteName = "restore-preview"
	versionRouteName        = "version"
)

// gateWait is how long a put back waits for the requests and jobs that run (tests shorten it).
var gateWait = 10 * time.Second

// putBackLimit ends a put back whose database stops answering, so that the gate opens again; not a
// MySQL commit without an answer. The largest file kept took under a minute (tests shorten it).
var putBackLimit = 15 * time.Minute

const busyPutBack = "A backup is being put back. Try again in a moment."

// holdGate lets a request in only while no backup is put back, and holds the gate until its handler
// returns, so that the database is not replaced under it.
func (h *Handler) holdGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if route := mux.CurrentRoute(r); route != nil &&
			slices.Contains([]string{restoreRouteName, restoreStatusRouteName, versionRouteName,
				deviceReservationRouteName, deviceReservationSaveRouteName, dhcpApplyRouteName}, route.GetName()) {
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
	db      *gorm.DB
	servers func(context.Context) (others int, listed bool, err error)
	gate    *gate.Gate
	forget  func() // drops what the server keeps of the rows that are replaced

	mu      stdsync.Mutex
	running bool
	last    *putBackResult
}

// putBackResult is how the last put back of this server ended.
type putBackResult struct {
	Status   string    `json:"status"` // "applied", "failed" or "unknown"
	BackupID string    `json:"backup_id"`
	Name     string    `json:"name"`
	At       time.Time `json:"at"`
	Error    string    `json:"error,omitempty"`
	// KeptAs names the backup of what was there before.
	KeptAs string `json:"kept_as,omitempty"`
}

// SetPutBack lets a restore put a backup back into the database of manager while the server runs. It
// takes effect where SetRestoreDatabase found no SQLite database.
func (ih *ImportHandlers) SetPutBack(manager *database.Manager, g *gate.Gate, forget func()) {
	ih.live = &livePutBack{db: manager.GetDB(), servers: manager.OtherServers, gate: g, forget: forget}
}

func (ih *ImportHandlers) putsBackLive() bool { return !ih.onSQLite && ih.live != nil }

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
	var unopened *provider.Refusal
	if errors.As(err, &unopened) {
		return nil, 0, refused(http.StatusUnprocessableEntity, unopened.Reason)
	}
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
	keys, err := ih.restoreKeys(r.Context(), database.RestoreKeys{})
	if err != nil {
		ih.writePutBackError(w, r, err)
		return
	}
	other, err := keys.OtherKeyOf(r.Context(), file.GetDB())
	var damaged *restore.CheckError
	if errors.As(err, &damaged) {
		answer["errors"] = []string{damaged.Reason}
		apiresp.NewResponseWriter(ih.logger).WriteSuccess(w, r, answer)
		return
	}
	if err != nil {
		ih.writePutBackError(w, r, err)
		return
	}
	if other != "" {
		answer["other_key"] = other
	}
	need, err := sync.KeepPasswords(r.Context(), ih.live.db, file.GetDB(), ih.key)
	if err != nil {
		ih.writePutBackError(w, r, err)
		return
	}
	content, err := database.CompareBackup(r.Context(), ih.live.db, file.GetDB())
	if err != nil {
		ih.writePutBackError(w, r, err)
		return
	}
	answer["valid"], answer["file_size"], answer["content"] = true, size, content
	answer["need_password"] = append([]string{}, need...)
	apiresp.NewResponseWriter(ih.logger).WriteSuccess(w, r, answer)
}

// putBackNow puts a stored backup back while the server runs.
func (ih *ImportHandlers) putBackNow(w http.ResponseWriter, r *http.Request, backupID string, dryRun bool,
	given database.RestoreKeys) {
	// A browser that gives up does not stop the work half way through its steps.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), putBackLimit)
	defer cancel()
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
		if !dryRun {
			result = howItEnded(rec, "", err)
		}
		ih.writePutBackError(w, r, err)
		return
	}
	defer func() { _ = file.Close() }()
	keys, err := ih.restoreKeys(ctx, given)
	if err != nil {
		ih.writePutBackError(w, r, err)
		return
	}
	// A file with passwords gets the key of this server before the gate closes, which can take long. One
	// without passwords gets the saved ones first, which are read behind the closed gate.
	without, err := database.HoldsNoPasswords(file.GetDB())
	if err != nil {
		ih.writePutBackError(w, r, err)
		return
	}
	prepare := func() error { return ih.prepareOpened(ctx, keys, file.GetDB()) }
	// A file without passwords has no key to give up: asking for that is refused here, before the gate.
	if !without || keys.Without {
		if err = prepare(); err != nil {
			if !dryRun {
				result = howItEnded(rec, "", err)
			}
			ih.writePutBackError(w, r, err)
			return
		}
		prepare = func() error { return nil }
	}
	if dryRun {
		need, kept := sync.KeepPasswords(ctx, ih.live.db, file.GetDB(), ih.key)
		if kept == nil {
			kept = prepare()
		}
		if kept != nil {
			ih.writePutBackError(w, r, kept)
			return
		}
		apiresp.NewResponseWriter(ih.logger).WriteSuccess(w, r, map[string]any{"backup_id": rec.ExportID, "dry_run": true,
			"valid": true, "need_password": append([]string{}, need...)})
		return
	}

	keptAs, need, err := ih.replace(ctx, r, rec, file.GetDB(), prepare)
	result = howItEnded(rec, keptAs, err)
	if err != nil {
		ih.writePutBackError(w, r, err)
		return
	}
	ih.logger.Info("Restore: backup put back", "export_id", rec.ExportID, "kept_as", keptAs)
	apiresp.NewResponseWriter(ih.logger).WriteSuccess(w, r, map[string]any{"backup_id": rec.ExportID, "applies": "now",
		"kept_as": keptAs, "need_password": append([]string{}, need...)})
}

const (
	putBackFailed = "Putting the backup back failed. The server log says why."
	putBackUnsure = "It is not known whether the backup was put back: look at the devices before you try again."
)

// howItEnded is the result of a put back of rec that ended with err.
func howItEnded(rec *database.ExportHistory, keptAs string, err error) *putBackResult {
	ended := &putBackResult{Status: "applied", BackupID: rec.ExportID, Name: rec.Name, At: time.Now().UTC(), KeptAs: keptAs}
	var no *refusal
	switch {
	case err == nil:
	case keptAs != "": // an error that names a copy: the rows may or may not have been replaced
		ended.Status, ended.Error = "unknown", putBackUnsure
	case errors.As(err, &no):
		ended.Status, ended.Error = "failed", no.reason
	default:
		ended.Status, ended.Error = "failed", putBackFailed
	}
	return ended
}

// prepareOpened gives the opened file the key of this server. A reason not to is one for the page.
func (ih *ImportHandlers) prepareOpened(ctx context.Context, keys database.RestoreKeys, file *gorm.DB) error {
	err := keys.PrepareOpened(ctx, file)
	var no *restore.CheckError
	if errors.As(err, &no) {
		return &refusal{http.StatusUnprocessableEntity, no.Reason}
	}
	return err
}

// replace closes the gate, keeps a backup of what is there, and puts the opened file back. It returns
// the name of the backup it kept, and what needs a password after a backup without them. prepare is what
// is left to do to the file once the saved passwords are in it.
func (ih *ImportHandlers) replace(ctx context.Context, r *http.Request, rec *database.ExportHistory, file *gorm.DB,
	prepare func() error) (string, []string, error) {
	waiting, cancel := context.WithTimeout(ctx, gateWait)
	defer cancel()
	open, err := ih.live.gate.Close(waiting)
	if err != nil {
		return "", nil, refused(http.StatusConflict, "Something is still running. Try again when it has ended.")
	}
	defer open()

	others, listed, err := ih.live.servers(ctx)
	if err != nil {
		return "", nil, fmt.Errorf("list the servers: %w", err)
	}
	if !listed {
		return "", nil, refused(http.StatusConflict, "This server is not listed on the database. Try again in a moment.")
	}
	if others > 0 {
		return "", nil, refused(http.StatusConflict,
			fmt.Sprintf("Stop the other Shelly Manager servers first: %d run on this database.", others+1))
	}
	store := database.NewProvisionerStore(ih.live.db)
	session, err := store.RunningSession(ctx)
	if err != nil {
		return "", nil, fmt.Errorf("read the running setup: %w", err)
	}
	if session != nil {
		return "", nil, refused(http.StatusConflict, "End the setup of new devices first.")
	}
	// A report since the last look is not on its row yet, and the closed gate holds the next look off.
	settled := store.SettleSessions(ctx, time.Now())
	joining, err := store.JoiningDevices(ctx)
	if err = errors.Join(settled, err); err != nil {
		return "", nil, fmt.Errorf("read the devices that wait to be configured: %w", err)
	}
	if len(joining) > 0 {
		return "", nil, refused(http.StatusConflict,
			"Devices that just got the Wi-Fi are still being configured. Try again in a few minutes.")
	}

	// The passwords saved now: read behind the closed gate, so that none can change before the rows
	// do. Before the copy of what is there, so that a failed read leaves none.
	need, err := sync.KeepPasswords(ctx, ih.live.db, file, ih.key)
	if err == nil {
		err = prepare()
	}
	if err != nil {
		return "", nil, err
	}

	keptAs := "Before putting back " + rec.Name
	request := sync.ExportRequest{
		PluginName: "backup", Format: "sqlite", Output: sync.OutputConfig{Type: "file"}, NoCleanup: true,
		Config: map[string]any{"name": keptAs, "compression": true, "compression_algo": "gzip"},
	}
	made, err := ih.syncEngine.ExportAndStore(ctx, request, requesterFrom(r))
	if err != nil || made == nil || !made.Success {
		ih.logger.Error("Restore: the backup of what is there was not made", "error", err)
		return "", nil, refused(http.StatusInternalServerError, "A copy of what is there now could not be made.")
	}

	err = database.PutBack(ctx, ih.live.db, file)
	var row *database.RefusedRowError
	if errors.As(err, &row) && ctx.Err() == nil { // a row that the deadline cut off was not refused
		ih.logger.Error("Restore: the database refused a row", "error", err)
		// Nothing was written, so the copy goes: it would push an older backup out of the list.
		if gone := ih.syncEngine.DeleteExport(ctx, made.ExportID, nil); gone != nil {
			ih.logger.Warn("Restore: the copy was not removed", "export_id", made.ExportID, "error", gone)
		}
		return "", nil, refused(http.StatusUnprocessableEntity,
			fmt.Sprintf("The database did not take a row of %s. The server log says why.", row.Table))
	}
	// The database may have committed before an error, so the rows may be other rows now.
	ih.live.forget()
	if err != nil {
		ih.logger.Error("Restore: the end of the put back is not known", "error", err)
		return keptAs, nil, &refusal{http.StatusInternalServerError, putBackUnsure + " What was there was kept as '" + keptAs + "'."}
	}
	if old := ih.syncEngine.CleanupExports(ctx, rec.ExportID); old != nil {
		ih.logger.Warn("Old exports were not cleaned up", "error", old)
	}
	return keptAs, need, nil
}
