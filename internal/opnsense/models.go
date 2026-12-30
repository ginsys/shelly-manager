package opnsense

import (
	"fmt"
	"time"
)

// SystemStatus represents OPNSense system status information
type SystemStatus struct {
	Version     string    `json:"version"`
	ConfigDate  time.Time `json:"config_date"`
	Uptime      string    `json:"uptime"`
	LoadAverage []float64 `json:"load_average"`
	CPUUsage    float64   `json:"cpu_usage"`
	MemoryUsage struct {
		Used  uint64 `json:"used"`
		Total uint64 `json:"total"`
	} `json:"memory_usage"`
}

// FirewallAlias represents a firewall alias
type FirewallAlias struct {
	UUID        string   `json:"uuid,omitempty"`
	Name        string   `json:"name"`
	Type        string   `json:"type"` // host, network, port, url, etc.
	Content     []string `json:"content"`
	Description string   `json:"description,omitempty"`
	Enabled     bool     `json:"enabled"`
	UpdateFreq  string   `json:"updatefreq,omitempty"`
}

// FirewallAliasResponse represents the response from firewall alias API
type FirewallAliasResponse struct {
	Status      string            `json:"status"`
	Message     string            `json:"message,omitempty"`
	UUID        string            `json:"uuid,omitempty"`
	Validations map[string]string `json:"validations,omitempty"`
}

// FirewallAliasList represents a list of firewall aliases
type FirewallAliasList struct {
	Aliases map[string]FirewallAlias `json:"aliases"`
}

// ConfigurationStatus represents the status of configuration changes
type ConfigurationStatus struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	Changed bool   `json:"changed"`
}

// SyncResult represents the result of a synchronization operation
type SyncResult struct {
	Success        bool          `json:"success"`
	AliasesUpdated int           `json:"aliases_updated"`
	Errors         []string      `json:"errors,omitempty"`
	Warnings       []string      `json:"warnings,omitempty"`
	Duration       time.Duration `json:"duration"`
}

// SyncOptions defines options for synchronization operations
type SyncOptions struct {
	DryRun       bool `json:"dry_run"`
	ApplyChanges bool `json:"apply_changes"`
}

// DeviceMapping represents how a Shelly device should be mapped in OPNSense
type DeviceMapping struct {
	ShellyMAC  string     `json:"shelly_mac"`
	ShellyIP   string     `json:"shelly_ip"`
	ShellyName string     `json:"shelly_name"`
	LastSync   *time.Time `json:"last_sync,omitempty"`
	SyncStatus string     `json:"sync_status"`
}

// APIError represents an error from the OPNSense API
type APIError struct {
	HTTPStatus int               `json:"http_status"`
	Message    string            `json:"message"`
	Details    map[string]string `json:"details,omitempty"`
}

func (e *APIError) Error() string {
	if len(e.Details) > 0 {
		return fmt.Sprintf("OPNSense API error (HTTP %d): %s, details: %+v", e.HTTPStatus, e.Message, e.Details)
	}
	return fmt.Sprintf("OPNSense API error (HTTP %d): %s", e.HTTPStatus, e.Message)
}
