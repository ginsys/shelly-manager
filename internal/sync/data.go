package sync

import (
	"errors"
	"time"
)

// What a backup request can be refused for.
var (
	ErrInvalidPluginConfig = errors.New("invalid plugin configuration")
	ErrPluginNotFound      = errors.New("plugin not found")
	ErrUnsupportedFormat   = errors.New("unsupported format")
	ErrInvalidExportPath   = errors.New("invalid export path")
)

// ExportData is what the engine hands the plugin with a backup.
type ExportData struct {
	// Devices is the number of devices that the filters of the request name.
	Devices       int
	ExportID      string
	SystemVersion string
	Timestamp     time.Time
}

// ExportRequest represents a request to export data
type ExportRequest struct {
	PluginName string                 `json:"plugin_name"`
	Format     string                 `json:"format"`
	Config     map[string]interface{} `json:"config"`
	Filters    ExportFilters          `json:"filters"`
	Output     OutputConfig           `json:"output"`
	Options    ExportOptions          `json:"options"`

	// Archive provenance is assigned by trusted callers and is never decoded
	// from the request body. Direct engine callers receive the manual/internal
	// defaults.
	CreatedBy  string `json:"-"`
	ExportType string `json:"-"`
	// NoCleanup leaves the older exports to the caller, which cleans up once it knows how it ended.
	NoCleanup bool `json:"-"`
}
