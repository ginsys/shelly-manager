package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/backup"
	"github.com/ginsys/shelly-manager/internal/security/apikey"
	"github.com/ginsys/shelly-manager/internal/sync"
)

// SyncHandlers provides HTTP handlers for sync operations (export/import)
type SyncHandlers struct {
	syncEngine *sync.SyncEngine
	logger     *logging.Logger

	// Security controls
	adminKey      apikey.Key
	exportBaseDir string
}

// ExportHandlers provides backward compatibility
type ExportHandlers = SyncHandlers

// NewSyncHandlers creates new sync handlers
func NewSyncHandlers(syncEngine *sync.SyncEngine, logger *logging.Logger) *SyncHandlers {
	return &SyncHandlers{
		syncEngine: syncEngine,
		logger:     logger,
	}
}

// NewExportHandlers creates new export handlers (backward compatibility)
func NewExportHandlers(exportEngine *sync.ExportEngine, logger *logging.Logger) *ExportHandlers {
	return (*ExportHandlers)(NewSyncHandlers((*sync.SyncEngine)(exportEngine), logger))
}

// SetAdminAPIKey sets an optional admin API key for RBAC guarding of sensitive endpoints.
// When set, endpoints in this handler require either `Authorization: Bearer <key>` or `X-API-Key: <key>`.
func (eh *SyncHandlers) SetAdminAPIKey(key string) {
	eh.adminKey.Set(key)
}

// SetExportBaseDir sets the export directory for downloads. Empty means the default
// (./data/exports). Any served file must be within it (after path resolution).
func (eh *SyncHandlers) SetExportBaseDir(dir string) {
	eh.exportBaseDir = dir
}

// requireAdmin checks admin credentials if configured. It writes a standardized
// error response and returns false when access is denied.
func (eh *SyncHandlers) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	key := eh.adminKey.Get()
	if key == "" {
		return true
	}
	if !apikey.Authorized(r, key) {
		eh.logger.WithFields(map[string]any{
			"path":      r.URL.Path,
			"method":    r.Method,
			"component": "rbac",
			"event":     "access_denied",
		}).Warn("Admin RBAC check failed")
		apiresp.NewResponseWriter(eh.logger).WriteError(w, r, http.StatusUnauthorized, apiresp.ErrCodeUnauthorized, "Admin authorization required", nil)
		return false
	}
	return true
}

// AddExportRoutes adds export routes to the router
func (eh *SyncHandlers) AddExportRoutes(api *mux.Router) {
	// The devices file handlers are guarded here, at registration, with the admin key when one is set.
	guard := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !eh.requireAdmin(w, r) {
				return
			}
			next(w, r)
		}
	}
	// Backups
	api.HandleFunc("/export/backup", eh.CreateBackup).Methods("POST").Name(backupRouteName)
	api.HandleFunc("/export/backup/{id}", eh.GetExportResult).Methods("GET")
	api.HandleFunc("/export/backup/{id}/download", eh.DownloadBackup).Methods("GET").Name(backupDownloadRouteName)
	api.HandleFunc("/export/backup/{id}", eh.DeleteBackup).Methods("DELETE")

	api.HandleFunc("/export/backups", eh.ListBackupsCompat).Methods("GET")

	// The devices and the templates as one file.
	api.HandleFunc("/devices-file", guard(eh.DownloadDevicesFile)).Methods("POST")
	api.HandleFunc("/devices-file/check", guard(eh.CheckDevicesFile)).Methods("POST")
	api.HandleFunc("/devices-file/import", guard(eh.ImportDevicesFile)).Methods("POST")
}

// CreateBackup creates a new backup export
func (eh *SyncHandlers) CreateBackup(w http.ResponseWriter, r *http.Request) {
	if !eh.requireAdmin(w, r) {
		return
	}
	eh.logger.Info("Creating backup export")

	var requestBody struct {
		Name        string                 `json:"name"`
		Description string                 `json:"description"`
		Format      string                 `json:"format"`
		Devices     []uint                 `json:"devices"`
		Config      map[string]interface{} `json:"config"`
		Filters     sync.ExportFilters     `json:"filters"`
		Options     sync.ExportOptions     `json:"options"`
		// Whole says whether the file holds passwords, keys and tokens: it does when left out. A field
		// named after a password makes the code scan take this yes or no for one.
		Whole *bool `json:"include_passwords"`
	}

	if err := json.NewDecoder(r.Body).Decode(&requestBody); err != nil {
		eh.logger.Error("Invalid request body", "error", err)
		apiresp.NewResponseWriter(eh.logger).WriteValidationError(w, r, "Invalid request body")
		return
	}

	// Normalize and enrich config
	if requestBody.Config == nil {
		requestBody.Config = map[string]interface{}{}
	}
	if requestBody.Name != "" {
		requestBody.Config["name"] = requestBody.Name
	}
	if requestBody.Description != "" {
		requestBody.Config["description"] = requestBody.Description
	}
	// The request's own field is the one way to ask.
	if _, set := requestBody.Config["include_passwords"]; set {
		apiresp.NewResponseWriter(eh.logger).WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeValidationFailed,
			"include_passwords stands beside config, not in it.", nil)
		return
	}
	requestBody.Config["include_passwords"] = requestBody.Whole == nil || *requestBody.Whole
	// Apply device filters if provided
	if len(requestBody.Devices) > 0 {
		requestBody.Filters.DeviceIDs = requestBody.Devices
	}
	// Create export request
	exportRequest := sync.ExportRequest{
		PluginName: "backup",
		Format: func() string {
			if requestBody.Format != "" {
				return requestBody.Format
			}
			return "sqlite"
		}(),
		Config:  requestBody.Config,
		Filters: requestBody.Filters,
		Output:  sync.OutputConfig{Type: "file"},
		Options: requestBody.Options,
	}

	// Perform the export
	result, err := eh.syncEngine.ExportAndStore(r.Context(), exportRequest, requesterFrom(r))
	if err != nil {
		eh.logger.Error("Backup export failed", "error", err)
		rw := apiresp.NewResponseWriter(eh.logger)
		switch {
		case errors.Is(err, database.ErrNewerDatabase):
			rw.WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict,
				"The backup file could not be made: the database is of a newer version than this server. "+
					"Try again when the update has finished.", nil)
		case errors.Is(err, sync.ErrBackupNotMade):
			rw.WriteError(w, r, http.StatusInternalServerError, apiresp.ErrCodeInternalServer,
				"The backup file could not be made. The server log says why.", nil)
		case errors.Is(err, sync.ErrExportTooLarge):
			// The reason is the message, which is what the page shows.
			rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeValidationFailed, err.Error(), nil)
		default:
			eh.writeSyncError(w, r, err)
		}
		return
	}
	apiresp.NewResponseWriter(eh.logger).WriteSuccess(w, r, result)
}

func (eh *SyncHandlers) writeSyncError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, sync.ErrInvalidPluginConfig),
		errors.Is(err, sync.ErrPluginNotFound),
		errors.Is(err, sync.ErrUnsupportedFormat),
		errors.Is(err, sync.ErrInvalidExportPath):
		apiresp.NewResponseWriter(eh.logger).WriteValidationError(w, r, err.Error())
	default:
		apiresp.NewResponseWriter(eh.logger).WriteInternalError(w, r, err)
	}
}

// GetExportResult returns the result of an export operation
func (eh *SyncHandlers) GetExportResult(w http.ResponseWriter, r *http.Request) {
	if !eh.requireAdmin(w, r) {
		return
	}
	vars := mux.Vars(r)
	exportID := vars["id"]

	res, err := eh.syncEngine.FindExportResult(r.Context(), exportID)
	if err != nil {
		apiresp.NewResponseWriter(eh.logger).WriteInternalError(w, r, err)
		return
	}
	if res != nil {
		apiresp.NewResponseWriter(eh.logger).WriteSuccess(w, r, res)
		return
	}
	apiresp.NewResponseWriter(eh.logger).WriteNotFoundError(w, r, "Export result")
}

// DownloadBackup serves a backup file for download
func (eh *SyncHandlers) DownloadBackup(w http.ResponseWriter, r *http.Request) {
	if !eh.requireAdmin(w, r) {
		return
	}
	vars := mux.Vars(r)
	backupID := vars["id"]
	eh.serveExportByID(w, r, backupID)
}

// DeleteBackup deletes an export: its record, its stored content and its file on this server.
func (eh *SyncHandlers) DeleteBackup(w http.ResponseWriter, r *http.Request) {
	if !eh.requireAdmin(w, r) {
		return
	}
	id := mux.Vars(r)["id"]
	if id == "" {
		apiresp.NewResponseWriter(eh.logger).WriteValidationError(w, r, "Missing export ID")
		return
	}
	err := eh.syncEngine.DeleteExport(r.Context(), id, eh.downloadRoot)
	switch {
	case errors.Is(err, sync.ErrExportNotFound):
		apiresp.NewResponseWriter(eh.logger).WriteNotFoundError(w, r, "Export")
	case err != nil:
		apiresp.NewResponseWriter(eh.logger).WriteInternalError(w, r, err)
	default:
		apiresp.NewResponseWriter(eh.logger).WriteNoContent(w, r)
	}
}

// downloadRoot is the directory a file of the named plugin may be served from: the export root, except that
// with none configured a backup lives where the backup plugin writes it, in its own default directory.
func (eh *SyncHandlers) downloadRoot(pluginName string) string {
	if eh.exportBaseDir == "" && pluginName == "backup" {
		return backup.DefaultBackupDir
	}
	return eh.exportBaseDir
}

// serveExportByID serves an export: its stored content, which every server on the database has, or
// else, for an export without stored content, the file its record names on this server.
func (eh *SyncHandlers) serveExportByID(w http.ResponseWriter, r *http.Request, id string) {
	rw := apiresp.NewResponseWriter(eh.logger)
	// The content is read before the record: a delete removes both at once, so a record read after it
	// is never one whose content the delete took away, which would be served from a file instead.
	content, err := eh.syncEngine.GetExportContent(r.Context(), id)
	var unopened *provider.Refusal
	if errors.As(err, &unopened) {
		rw.WriteError(w, r, http.StatusUnprocessableEntity, apiresp.ErrCodeBadRequest, unopened.Reason, nil)
		return
	}
	if err != nil {
		rw.WriteInternalError(w, r, err)
		return
	}
	rec, err := eh.syncEngine.GetExportHistory(r.Context(), id)
	if err != nil {
		rw.WriteInternalError(w, r, err)
		return
	}
	if rec == nil {
		rw.WriteNotFoundError(w, r, "Export result")
		return
	}
	if content != nil {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", content.Filename))
		setContentTypeForPath(w, content.Filename)
		http.ServeContent(w, r, content.Filename, rec.CreatedAt, bytes.NewReader(content.Content))
		return
	}
	if rec.FilePath == "" || rec.PluginName == sync.FormerGitOpsPlugin {
		rw.WriteNotFoundError(w, r, "Export file")
		return
	}
	// A relative recorded path is read from the working directory, as the delete reads it. The same
	// path is checked and served.
	path, err := filepath.Abs(rec.FilePath)
	if err != nil {
		rw.WriteInternalError(w, r, err)
		return
	}
	// The file must lie inside the export root (the default one when none is configured)
	if _, err = sync.ResolveUnderRoot(eh.downloadRoot(rec.PluginName), path); err != nil {
		rw.WriteError(w, r, http.StatusForbidden, apiresp.ErrCodeForbidden, "Download path not allowed", nil)
		return
	}
	// A directory has no file to give, and is never listed.
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && info.IsDir()) {
		rw.WriteNotFoundError(w, r, "Export file")
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", filepath.Base(path)))
	setContentTypeForPath(w, path)
	http.ServeFile(w, r, path)
}

// setContentTypeForPath sets Content-Type header based on file extension for better UX
func setContentTypeForPath(w http.ResponseWriter, path string) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".gz":
		w.Header().Set("Content-Type", "application/gzip")
	case ".zip":
		w.Header().Set("Content-Type", "application/zip")
	case ".json":
		w.Header().Set("Content-Type", "application/json")
	case ".yaml", ".yml":
		w.Header().Set("Content-Type", "application/yaml")
	case ".sma":
		// Files of the former SMA export, which were gzip-compressed
		w.Header().Set("Content-Type", "application/gzip")
	case ".sqlite":
		w.Header().Set("Content-Type", "application/octet-stream")
	default:
		// leave default; http.ServeFile may infer
	}
}

// ListBackupsCompat provides a compatibility layer for UI expecting { backups: [...] }
func (eh *SyncHandlers) ListBackupsCompat(w http.ResponseWriter, r *http.Request) {
	if !eh.requireAdmin(w, r) {
		return
	}
	q := r.URL.Query()
	page := parseIntDefault(q.Get("page"), 1)
	pageSize := parseIntDefault(q.Get("page_size"), 20)
	successParam := q.Get("success")
	var success *bool
	if successParam != "" {
		v := strings.ToLower(successParam)
		b := v == "true" || v == "1" || v == "yes"
		success = &b
	}
	formatFilter := strings.ToLower(strings.TrimSpace(q.Get("format")))

	items, total, err := eh.syncEngine.ListExportHistory(r.Context(), page, pageSize, "backup", success)
	if err != nil {
		apiresp.NewResponseWriter(eh.logger).WriteInternalError(w, r, err)
		return
	}
	// Map to UI BackupItem shape
	type BackupItem struct {
		ID          uint      `json:"id"`
		BackupID    string    `json:"backup_id"`
		Name        string    `json:"name"`
		Description string    `json:"description,omitempty"`
		Format      string    `json:"format"`
		DeviceCount int       `json:"device_count"`
		FileSize    int64     `json:"file_size,omitempty"`
		Checksum    string    `json:"checksum,omitempty"`
		Encrypted   bool      `json:"encrypted"`
		Success     bool      `json:"success"`
		Error       string    `json:"error_message,omitempty"`
		CreatedAt   time.Time `json:"created_at"`
		CreatedBy   string    `json:"created_by,omitempty"`
		// WithoutPasswords: the file holds no password, key or token.
		WithoutPasswords bool `json:"without_passwords"`
	}
	backups := make([]BackupItem, 0, len(items))
	for _, it := range items {
		if formatFilter != "" && strings.ToLower(it.Format) != formatFilter {
			continue
		}
		backups = append(backups, BackupItem{
			ID:       it.ID,
			BackupID: it.ExportID,
			Name: func() string {
				if it.Name != "" {
					return it.Name
				}
				return "backup"
			}(),
			Description: it.Description,
			Format:      it.Format,
			DeviceCount: it.RecordCount,
			FileSize:    it.FileSize,
			Encrypted:   false,
			Success:     it.Success,
			Error:       it.ErrorMessage,
			CreatedAt:   it.CreatedAt,
			CreatedBy:   it.RequestedBy,

			WithoutPasswords: it.Success && eh.withoutPasswords(r.Context(), it.ExportID, it.PluginName, it.FilePath),
		})
	}
	builder := apiresp.NewResponseBuilder(eh.logger).WithPagination(page, pageSize, total)
	resp := builder.Success(map[string]interface{}{"backups": backups})
	apiresp.NewResponseWriter(eh.logger).WriteSuccessWithMeta(w, r, resp.Data, resp.Meta)
}

// withoutPasswords reports whether the file of a listed backup says that it holds no passwords. It
// reads the start of what the download gives, and by the same path checks: a file that is not there or
// cannot be read says nothing.
func (eh *SyncHandlers) withoutPasswords(ctx context.Context, id, pluginName, filePath string) bool {
	without, stored, err := eh.syncEngine.StoredWithoutPasswords(ctx, id)
	if err != nil {
		eh.logger.Warn("The stored backup was not read", "export_id", id, "error", err)
		return false
	}
	if stored {
		return without
	}
	// A record with no path names the working directory here, which is no file.
	path, err := filepath.Abs(filePath)
	if err != nil {
		return false
	}
	if _, err = sync.ResolveUnderRoot(eh.downloadRoot(pluginName), path); err != nil {
		return false
	}
	// Opening anything but a file can block.
	if info, statErr := os.Stat(path); statErr != nil || !info.Mode().IsRegular() {
		return false
	}
	without, err = restore.FileHoldsNoPasswords(path)
	return err == nil && without
}

func parseIntDefault(s string, def int) int {
	if s == "" {
		return def
	}
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}

// requesterFrom returns only the explicit, non-secret audit identity headers.
func requesterFrom(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get("X-User-ID")); v != "" {
		return v
	}
	if v := strings.TrimSpace(r.Header.Get("X-User")); v != "" {
		return v
	}
	return "api"
}
