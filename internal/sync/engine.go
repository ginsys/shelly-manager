package sync

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/version"
)

// DatabaseManagerInterface defines what we need from database.Manager
type DatabaseManagerInterface interface {
	GetProvider() provider.DatabaseProvider
	GetDB() *gorm.DB
	Close() error
}

// SyncEngine makes backups with its plugin and keeps their records, and it writes and reads the
// file with devices and templates.
type SyncEngine struct {
	plugins   map[string]SyncPlugin
	dbManager DatabaseManagerInterface
	logger    *logging.Logger
	mutex     sync.RWMutex

	// Bounds of the exports the database keeps (see export_store.go); tests lower them.
	storeLimit int64
	keepCount  int
	keepAge    time.Duration

	// exportBaseDir is the directory that backups and exports stay in.
	exportBaseDir string
}

// ExportEngine provides backward compatibility
type ExportEngine = SyncEngine

// NewSyncEngine creates a new sync engine
func NewSyncEngine(dbManager DatabaseManagerInterface, logger *logging.Logger) *SyncEngine {
	return &SyncEngine{
		plugins:    make(map[string]SyncPlugin),
		dbManager:  dbManager,
		logger:     logger,
		storeLimit: maxStoredExport,
		keepCount:  keptExports,
		keepAge:    keptExportAge,
	}
}

// SetExportBaseDir sets the base directory for export path validation.
// If set, file-based exports are restricted to paths within this directory.
func (e *SyncEngine) SetExportBaseDir(dir string) {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	e.exportBaseDir = dir
	for _, plugin := range e.plugins {
		if restricted, ok := plugin.(ExportPathRestrictedPlugin); ok {
			restricted.SetExportBaseDir(dir)
		}
	}
}

// FindExportResult returns the result of an export as its history record describes it, so every
// server on the database answers the same. A record holds fewer fields than the answer to the export
// did, so the fields it lacks stay empty. It returns nil and no error for an unknown id.
func (e *SyncEngine) FindExportResult(ctx context.Context, id string) (*ExportResult, error) {
	rec, err := e.GetExportHistory(ctx, id)
	if err != nil || rec == nil {
		return nil, err
	}
	return &ExportResult{
		Success:     rec.Success,
		ExportID:    rec.ExportID,
		PluginName:  rec.PluginName,
		Format:      rec.Format,
		OutputPath:  rec.FilePath,
		RecordCount: rec.RecordCount,
		FileSize:    rec.FileSize,
		Duration:    time.Duration(rec.DurationMs) * time.Millisecond,
		Errors:      recordedErrors(rec.ErrorMessage),
		CreatedAt:   rec.CreatedAt,
	}, nil
}

// recordedErrors turns the one error message a history record keeps into the list a result has.
func recordedErrors(message string) []string {
	if message == "" {
		return nil
	}
	return []string{message}
}

// NewExportEngine creates a new export engine (backward compatibility)
func NewExportEngine(dbManager DatabaseManagerInterface, logger *logging.Logger) *ExportEngine {
	return (*ExportEngine)(NewSyncEngine(dbManager, logger))
}

// RegisterPlugin registers a new sync plugin
func (e *SyncEngine) RegisterPlugin(plugin SyncPlugin) error {
	e.mutex.Lock()
	defer e.mutex.Unlock()

	info := plugin.Info()
	if info.Name == "" {
		return fmt.Errorf("plugin name cannot be empty")
	}

	// Check if plugin is already registered
	if _, exists := e.plugins[info.Name]; exists {
		return fmt.Errorf("plugin %s is already registered", info.Name)
	}

	// Initialize the plugin
	if err := plugin.Initialize(e.logger); err != nil {
		return fmt.Errorf("failed to initialize plugin %s: %w", info.Name, err)
	}

	// Give the plugin the root it must enforce at the filesystem boundary.
	if restricted, ok := plugin.(ExportPathRestrictedPlugin); ok {
		restricted.SetExportBaseDir(e.exportBaseDir)
	} else if restricted, ok := plugin.(PathRestrictedPlugin); ok {
		restricted.SetBaseDir(e.exportBaseDir)
	}

	e.plugins[info.Name] = plugin
	e.logger.Info("Registered export plugin",
		"name", info.Name,
		"version", info.Version,
		"category", info.Category,
	)

	return nil
}

// GetPlugin returns a specific plugin by name
func (e *SyncEngine) GetPlugin(name string) (SyncPlugin, error) {
	e.mutex.RLock()
	defer e.mutex.RUnlock()

	plugin, exists := e.plugins[name]
	if !exists {
		return nil, fmt.Errorf("%w: %s", ErrPluginNotFound, name)
	}

	return plugin, nil
}

// Export performs an export operation using the specified plugin
func (e *SyncEngine) Export(ctx context.Context, request ExportRequest) (*ExportResult, error) {
	startTime := time.Now()

	// Generate unique export ID
	exportID := uuid.New().String()

	e.logger.Info("Starting export operation",
		"export_id", exportID,
		"plugin", request.PluginName,
		"format", request.Format,
	)

	plugin, err := e.validateRequest(&request, true)
	if err != nil {
		return failedExportResult(exportID, request, startTime, err), err
	}

	// The count is what the result of a backup reports. The backup copies the database itself, so a
	// failed count does not stop it.
	devices, err := e.countDevices(ctx, request.Filters)
	if err != nil {
		e.logger.Warn("Failed to count the devices of a backup", "export_id", exportID, "error", err)
	}
	data := &ExportData{
		Devices:       devices,
		ExportID:      exportID,
		SystemVersion: version.Version,
		Timestamp:     time.Now(),
	}

	// Create export config
	config := exportConfigFromRequest(request)

	// Perform the export
	result, err := plugin.Export(ctx, data, config)
	if err != nil {
		e.logger.Error("Export operation failed",
			"export_id", exportID,
			"plugin", request.PluginName,
			"error", err,
		)
		return failedExportResult(exportID, request, startTime, err), err
	}

	// Update result with common fields
	result.ExportID = exportID
	result.PluginName = request.PluginName
	result.Format = request.Format
	result.Duration = time.Since(startTime)
	result.CreatedAt = time.Now()

	e.logger.Info("Export operation completed",
		"export_id", exportID,
		"plugin", request.PluginName,
		"success", result.Success,
		"duration", result.Duration,
		"records", result.RecordCount,
	)

	return result, nil
}

func failedExportResult(exportID string, request ExportRequest, started time.Time, err error) *ExportResult {
	return &ExportResult{
		Success:    false,
		ExportID:   exportID,
		PluginName: request.PluginName,
		Format:     request.Format,
		Errors:     []string{err.Error()},
		Duration:   time.Since(started),
		CreatedAt:  time.Now(),
	}
}

func exportConfigFromRequest(request ExportRequest) ExportConfig {
	return ExportConfig{
		PluginName: request.PluginName,
		Format:     request.Format,
		Config:     request.Config,
		Filters:    request.Filters,
		Output:     request.Output,
		Options:    request.Options,
	}
}

func validatePluginFormat(plugin SyncPlugin, format string) error {
	for _, supported := range plugin.Info().SupportedFormats {
		if supported == format {
			return nil
		}
	}
	return fmt.Errorf("%w: plugin %s does not support %q", ErrUnsupportedFormat, plugin.Info().Name, format)
}

// validateRequest preserves the public validation precedence: registry lookup,
// format, plugin configuration, then engine-owned path checks.
func (e *SyncEngine) validateRequest(request *ExportRequest, normalizePaths bool) (SyncPlugin, error) {
	plugin, err := e.GetPlugin(request.PluginName)
	if err != nil {
		return nil, err
	}
	if err := validatePluginFormat(plugin, request.Format); err != nil {
		return nil, err
	}
	if err := plugin.ValidateConfig(request.Config); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPluginConfig, err)
	}
	// The backup plugin confines its own output_path to its own directory (see its resolveOutputDir).
	if outputPath, ok := request.Config["output_path"].(string); ok && outputPath != "" && plugin.Info().Category != CategoryBackup {
		validated, err := e.validateOutputPath(outputPath)
		if err != nil {
			return nil, fmt.Errorf("%w: output_path: %v", ErrInvalidExportPath, err)
		}
		if normalizePaths {
			request.Config["output_path"] = validated
		}
	}
	if request.Output.Destination != "" {
		validated, err := e.validateExportPath(request.Output.Destination)
		if err != nil {
			return nil, fmt.Errorf("%w: output destination: %v", ErrInvalidExportPath, err)
		}
		if normalizePaths {
			request.Output.Destination = validated
		}
	}
	return plugin, nil
}

// SaveExportHistory persists an export operation record for audit/history purposes.
func (e *SyncEngine) SaveExportHistory(ctx context.Context, request ExportRequest, result *ExportResult, requestedBy string) error {
	db := e.dbManager.GetDB()
	if db == nil || result == nil {
		return nil
	}
	if err := db.WithContext(ctx).Create(exportRecord(request, result, requestedBy)).Error; err != nil {
		e.logger.WithFields(map[string]any{"error": err.Error(), "component": "sync_engine"}).Warn("Failed to save export history")
		return err
	}
	return nil
}

// exportRecord is the history record of an export result.
func exportRecord(request ExportRequest, result *ExportResult, requestedBy string) *database.ExportHistory {
	var fileSize int64
	if result.OutputPath != "" {
		if fi, err := os.Stat(result.OutputPath); err == nil {
			fileSize = fi.Size()
			if fi.IsDir() {
				// A directory entry's own size says nothing about what is in it; the plugin
				// counted the files.
				fileSize = result.FileSize
			}
		}
	}
	return &database.ExportHistory{
		ExportID:   result.ExportID,
		PluginName: request.PluginName,
		Format:     request.Format,
		Name: func() string {
			if request.Config != nil {
				if v, ok := request.Config["name"].(string); ok {
					return v
				}
			}
			return ""
		}(),
		Description: func() string {
			if request.Config != nil {
				if v, ok := request.Config["description"].(string); ok {
					return v
				}
			}
			return ""
		}(),
		RequestedBy: requestedBy,
		Success:     result.Success,
		RecordCount: result.RecordCount,
		FileSize:    fileSize,
		FilePath:    result.OutputPath,
		DurationMs:  result.Duration.Milliseconds(),
		ErrorMessage: func() string {
			if len(result.Errors) > 0 {
				return result.Errors[0]
			}
			return ""
		}(),
		CreatedAt: time.Now(),
	}
}

// ListExportHistory returns paginated export history with optional filters.
func (e *SyncEngine) ListExportHistory(ctx context.Context, page, pageSize int, plugin string, success *bool) ([]database.ExportHistory, int, error) {
	db := e.dbManager.GetDB()
	if db == nil {
		return []database.ExportHistory{}, 0, nil
	}
	var items []database.ExportHistory
	q := db.WithContext(ctx).Model(&database.ExportHistory{})
	if plugin != "" {
		q = q.Where("plugin_name = ?", plugin)
	}
	if success != nil {
		q = q.Where("success = ?", *success)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if err := q.Order("created_at desc").Limit(pageSize).Offset((page - 1) * pageSize).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, int(total), nil
}

// GetExportHistory fetches a single export history record by export ID.
func (e *SyncEngine) GetExportHistory(ctx context.Context, exportID string) (*database.ExportHistory, error) {
	db := e.dbManager.GetDB()
	if db == nil {
		return nil, nil
	}
	var rec database.ExportHistory
	if err := db.WithContext(ctx).Where("export_id = ?", exportID).First(&rec).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &rec, nil
}

// countDevices counts the devices that the filters name. A device is configured when it holds a
// desired configuration or a device_configs row. No stored value is parsed.
func (e *SyncEngine) countDevices(ctx context.Context, filters ExportFilters) (int, error) {
	db := e.dbManager.GetDB()
	if db == nil {
		return 0, nil
	}
	db = db.WithContext(ctx)
	query := db.Model(&database.Device{})
	if len(filters.DeviceIDs) > 0 {
		query = query.Where("id IN ?", filters.DeviceIDs)
	}
	if len(filters.DeviceTypes) > 0 {
		query = query.Where("type IN ?", filters.DeviceTypes)
	}
	if len(filters.DeviceStatus) > 0 {
		query = query.Where("status IN ?", filters.DeviceStatus)
	}
	if filters.LastSeenAfter != nil {
		query = query.Where("last_seen > ?", *filters.LastSeenAfter)
	}
	if filters.HasConfig == nil {
		var count int64
		err := query.Count(&count).Error
		return int(count), err
	}
	// Only these two columns are read. The rule for a configuration trims every kind of white space,
	// which TRIM of a database does not, so it is applied here.
	var devices []database.Device
	if err := query.Select("id", "desired_config").Find(&devices).Error; err != nil {
		return 0, err
	}
	stored := map[uint]bool{}
	if db.Migrator().HasTable(&configuration.DeviceConfig{}) {
		var ids []uint
		// Only rows of devices: a row made by hand can hold a number that is none.
		if err := db.Model(&configuration.DeviceConfig{}).
			Where("device_id IN (?)", db.Model(&database.Device{}).Select("id")).Pluck("device_id", &ids).Error; err != nil {
			return 0, err
		}
		for _, id := range ids {
			stored[id] = true
		}
	}
	count := 0
	for _, device := range devices {
		desired := strings.TrimSpace(device.DesiredConfig)
		if (stored[device.ID] || (desired != "" && desired != "{}" && desired != "null")) == *filters.HasConfig {
			count++
		}
	}
	return count, nil
}

// validateExportPath validates a file path for export operations: it must lie inside the export root
// (sync.DefaultExportRoot when none is set). Returns the validated absolute path or an error.
func (e *SyncEngine) validateExportPath(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("export path cannot be empty")
	}
	return ResolveUnderRoot(e.exportBaseDir, path)
}

// validateOutputPath validates output_path from plugin config the same way. An empty path is left to the plugin.
func (e *SyncEngine) validateOutputPath(outputPath string) (string, error) {
	if outputPath == "" {
		return "", nil
	}
	return ResolveUnderRoot(e.exportBaseDir, outputPath)
}
