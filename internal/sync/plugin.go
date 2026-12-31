package sync

import (
	"context"
	"time"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// SyncPlugin is what the engine needs from the plugin that makes a backup.
type SyncPlugin interface {
	Info() PluginInfo
	ValidateConfig(config map[string]interface{}) error
	Export(ctx context.Context, data *ExportData, config ExportConfig) (*ExportResult, error)
	Initialize(logger *logging.Logger) error
}

// ExportPlugin defines the interface for all export plugins (backward compatibility)
type ExportPlugin = SyncPlugin

// PathRestrictedPlugin is an optional interface that plugins can implement
// to support base directory restrictions for path validation.
// This prevents path traversal attacks by ensuring all file operations
// are restricted to a configured base directory.
type PathRestrictedPlugin interface {
	SetBaseDir(baseDir string)
}

// ExportPathRestrictedPlugin lets a plugin apply the engine's approved root at its filesystem
// boundary.
type ExportPathRestrictedPlugin interface {
	SetExportBaseDir(baseDir string)
}

// PluginInfo provides metadata about a plugin
type PluginInfo struct {
	Name             string         `json:"name"`
	Version          string         `json:"version"`
	Description      string         `json:"description"`
	Author           string         `json:"author"`
	Website          string         `json:"website,omitempty"`
	License          string         `json:"license"`
	SupportedFormats []string       `json:"supported_formats"`
	Tags             []string       `json:"tags"`
	Category         PluginCategory `json:"category"`
}

// PluginCategory defines the category of a plugin
type PluginCategory string

const (
	CategoryBackup         PluginCategory = "backup"
	CategoryHomeAutomation PluginCategory = "home_automation"
	CategoryNetworking     PluginCategory = "networking"
	CategoryMonitoring     PluginCategory = "monitoring"
	CategoryDocumentation  PluginCategory = "documentation"
	CategoryCustom         PluginCategory = "custom"
)

// ExportConfig holds configuration for an export operation
type ExportConfig struct {
	PluginName string                 `json:"plugin_name"`
	Format     string                 `json:"format"`
	Config     map[string]interface{} `json:"config"`
	Filters    ExportFilters          `json:"filters"`
	Output     OutputConfig           `json:"output"`
	Options    ExportOptions          `json:"options"`
}

// ExportFilters defines what data to include in export
type ExportFilters struct {
	DeviceIDs     []uint     `json:"device_ids,omitempty"`
	DeviceTypes   []string   `json:"device_types,omitempty"`
	DeviceStatus  []string   `json:"device_status,omitempty"`
	LastSeenAfter *time.Time `json:"last_seen_after,omitempty"`
	HasConfig     *bool      `json:"has_config,omitempty"`
	TemplateIDs   []uint     `json:"template_ids,omitempty"`
	Tags          []string   `json:"tags,omitempty"`
}

// OutputConfig defines where and how to output the export
type OutputConfig struct {
	Type        string            `json:"type"`                  // "file", "webhook", "response"
	Destination string            `json:"destination,omitempty"` // file path or webhook URL
	Headers     map[string]string `json:"headers,omitempty"`
	Webhook     *WebhookConfig    `json:"webhook,omitempty"`
	Compression string            `json:"compression,omitempty"` // "gzip", "zip", "none"
}

// WebhookConfig defines webhook delivery configuration
type WebhookConfig struct {
	URL        string            `json:"url"`
	Method     string            `json:"method"`
	Headers    map[string]string `json:"headers"`
	AuthType   string            `json:"auth_type"` // "none", "bearer", "basic", "api_key"
	AuthConfig map[string]string `json:"auth_config"`
	Timeout    time.Duration     `json:"timeout"`
	Retries    int               `json:"retries"`
}

// ExportOptions provides additional export configuration
type ExportOptions struct {
	DryRun          bool `json:"dry_run"`
	IncludeHistory  bool `json:"include_history"`
	ValidateOnly    bool `json:"validate_only"`
	CompactOutput   bool `json:"compact_output"`
	IncludeMetadata bool `json:"include_metadata"`
}

// ExportResult contains the result of an export operation
type ExportResult struct {
	Success     bool                   `json:"success"`
	ExportID    string                 `json:"export_id"`
	PluginName  string                 `json:"plugin_name"`
	Format      string                 `json:"format"`
	OutputPath  string                 `json:"output_path,omitempty"`
	WebhookSent bool                   `json:"webhook_sent,omitempty"`
	RecordCount int                    `json:"record_count"`
	FileSize    int64                  `json:"file_size"`
	Checksum    string                 `json:"checksum"`
	Duration    time.Duration          `json:"duration"`
	Errors      []string               `json:"errors,omitempty"`
	Warnings    []string               `json:"warnings,omitempty"`
	Metadata    map[string]interface{} `json:"metadata,omitempty"`
	CreatedAt   time.Time              `json:"created_at"`
}
