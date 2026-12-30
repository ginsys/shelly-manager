package opnsense

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/opnsense"
	"github.com/ginsys/shelly-manager/internal/sync"
)

// OPNSensePlugin implements the SyncPlugin interface for OPNSense integration
type OPNSensePlugin struct {
	client          *opnsense.Client
	firewallManager *opnsense.FirewallManager
	logger          *logging.Logger
}

// formatFirewallAliases is the one export format of this plugin.
const formatFirewallAliases = "firewall_aliases"

// NewPlugin creates a new OPNSense plugin (for registry)
func NewPlugin() sync.SyncPlugin {
	return &OPNSensePlugin{}
}

// NewOPNSenseExporter creates a new OPNSense exporter (backward compatibility)
func NewOPNSenseExporter() *OPNSensePlugin {
	return &OPNSensePlugin{}
}

// Info returns plugin information
func (o *OPNSensePlugin) Info() sync.PluginInfo {
	return sync.PluginInfo{
		Name:             "opnsense",
		Version:          "1.0.0",
		Description:      "Export Shelly device addresses to an OPNSense firewall alias",
		Author:           "Shelly Manager Team",
		License:          "MIT",
		SupportedFormats: []string{formatFirewallAliases},
		Tags:             []string{"opnsense", "firewall", "networking"},
		Category:         sync.CategoryNetworking,
	}
}

// ConfigSchema returns the configuration schema
func (o *OPNSensePlugin) ConfigSchema() sync.ConfigSchema {
	return sync.ConfigSchema{
		Version: "1.0",
		Properties: map[string]sync.PropertySchema{
			"host": {
				Type:        "string",
				Description: "OPNSense hostname or IP address",
			},
			"port": {
				Type:        "number",
				Description: "OPNSense port number",
				Default:     443,
				Minimum:     func(v float64) *float64 { return &v }(1),
				Maximum:     func(v float64) *float64 { return &v }(65535),
			},
			"use_https": {
				Type:        "boolean",
				Description: "Use HTTPS for API connections",
				Default:     true,
			},
			"api_key": {
				Type:        "string",
				Description: "OPNSense API key. Sent as written: a ${VARIABLE} reference is not expanded.",
				Sensitive:   true,
			},
			"api_secret": {
				Type:        "string",
				Description: "OPNSense API secret. Sent as written: a ${VARIABLE} reference is not expanded.",
				Sensitive:   true,
			},
			"insecure_skip_verify": {
				Type:        "boolean",
				Description: "Skip TLS certificate verification",
				Default:     false,
			},
			"timeout": {
				Type:        "number",
				Description: "API request timeout in seconds",
				Default:     30,
				Minimum:     func(v float64) *float64 { return &v }(1),
				Maximum:     func(v float64) *float64 { return &v }(300),
			},
			"firewall_alias_name": {
				Type:        "string",
				Description: "Name of firewall alias to update with device IPs",
				Default:     "shelly_devices",
			},
			"apply_changes": {
				Type:        "boolean",
				Description: "Automatically apply configuration changes",
				Default:     true,
			},
			"include_discovered": {
				Type:        "boolean",
				Description: "Include recently discovered devices",
				Default:     false,
			},
		},
		Required: []string{"host", "api_key", "api_secret"},
		Examples: []map[string]interface{}{
			{
				"host":                "192.168.1.1",
				"port":                443,
				"use_https":           true,
				"api_key":             "your-api-key",
				"api_secret":          "your-api-secret",
				"firewall_alias_name": "shelly_devices",
				"apply_changes":       true,
			},
		},
	}
}

// ValidateConfig validates the plugin configuration
func (o *OPNSensePlugin) ValidateConfig(config map[string]interface{}) error {
	// Required fields validation
	requiredFields := []string{"host", "api_key", "api_secret"}
	for _, field := range requiredFields {
		if _, exists := config[field]; !exists {
			return fmt.Errorf("required field '%s' is missing", field)
		}
		if value, ok := config[field].(string); !ok || value == "" {
			return fmt.Errorf("field '%s' must be a non-empty string", field)
		}
	}

	// Validate port range
	if port, exists := config["port"]; exists {
		if portNum, ok := port.(float64); ok {
			if portNum < 1 || portNum > 65535 {
				return fmt.Errorf("port must be between 1 and 65535")
			}
		}
	}

	// Validate timeout
	if timeout, exists := config["timeout"]; exists {
		if timeoutNum, ok := timeout.(float64); ok {
			if timeoutNum < 1 || timeoutNum > 300 {
				return fmt.Errorf("timeout must be between 1 and 300 seconds")
			}
		}
	}

	return nil
}

// Export performs the export operation
func (o *OPNSensePlugin) Export(ctx context.Context, data *sync.ExportData, config sync.ExportConfig) (*sync.ExportResult, error) {
	startTime := time.Now()

	o.logger.Info("Starting OPNSense export",
		"format", config.Format,
		"devices", len(data.Devices),
	)

	// Refused before the router is reached.
	if config.Format != formatFirewallAliases {
		return nil, fmt.Errorf("unsupported export format: %s", config.Format)
	}

	// Initialize OPNSense client
	if err := o.initializeClient(config.Config); err != nil {
		return nil, fmt.Errorf("failed to initialize OPNSense client: %w", err)
	}

	// Test connection
	if err := o.client.TestConnection(ctx); err != nil {
		return nil, fmt.Errorf("failed to connect to OPNSense: %w", err)
	}

	// Convert export data to device mappings
	deviceMappings := o.convertToDeviceMappings(data, config.Config)

	result, err := o.exportFirewallAliases(ctx, deviceMappings, config)

	if err != nil {
		return &sync.ExportResult{
			Success:  false,
			Duration: time.Since(startTime),
			Errors:   []string{err.Error()},
		}, err
	}

	// Update result with common fields
	result.Duration = time.Since(startTime)

	o.logger.Info("OPNSense export completed",
		"format", config.Format,
		"success", result.Success,
		"duration", result.Duration,
		"records", result.RecordCount,
	)

	return result, nil
}

// Preview generates a preview of what would be exported
func (o *OPNSensePlugin) Preview(ctx context.Context, data *sync.ExportData, config sync.ExportConfig) (*sync.PreviewResult, error) {
	if config.Format != formatFirewallAliases {
		return nil, fmt.Errorf("unsupported export format: %s", config.Format)
	}

	deviceMappings := o.convertToDeviceMappings(data, config.Config)

	var sampleData strings.Builder
	fmt.Fprintf(&sampleData, "OPNSense Export Preview - Format: %s\n", config.Format)
	fmt.Fprintf(&sampleData, "Total Devices: %d\n\n", len(deviceMappings))

	aliasName := o.getStringConfig(config.Config, "firewall_alias_name", "shelly_devices")
	fmt.Fprintf(&sampleData, "Firewall Alias: %s\n", aliasName)
	sampleData.WriteString("IP Addresses:\n")
	for i, device := range deviceMappings {
		if i >= 10 { // Limit preview to 10 IPs
			sampleData.WriteString("...\n")
			break
		}
		fmt.Fprintf(&sampleData, "- %s\n", device.ShellyIP)
	}

	estimatedSize := int64(len(deviceMappings) * 200) // Rough estimate

	return &sync.PreviewResult{
		Success:       true,
		SampleData:    []byte(sampleData.String()),
		RecordCount:   len(deviceMappings),
		EstimatedSize: estimatedSize,
	}, nil
}

// Import performs OPNSense configuration import
func (o *OPNSensePlugin) Import(ctx context.Context, source sync.ImportSource, config sync.ImportConfig) (*sync.ImportResult, error) {
	// TODO: Implement OPNSense import functionality
	return nil, fmt.Errorf("OPNSense import functionality not yet implemented")
}

// Capabilities returns plugin capabilities
func (o *OPNSensePlugin) Capabilities() sync.PluginCapabilities {
	return sync.PluginCapabilities{
		SupportsIncremental:    true,
		RequiresAuthentication: true,
		SupportedOutputs:       []string{"api"},
		MaxDataSize:            1024 * 1024 * 100, // 100MB
		ConcurrencyLevel:       1,                 // OPNSense API calls should be sequential
	}
}

// Initialize initializes the plugin
func (o *OPNSensePlugin) Initialize(logger *logging.Logger) error {
	o.logger = logger
	o.logger.Info("Initialized OPNSense exporter plugin")
	return nil
}

// Cleanup cleans up plugin resources
func (o *OPNSensePlugin) Cleanup() error {
	if o.client != nil {
		if err := o.client.Close(); err != nil {
			// Log but continue - client is being closed anyway
			_ = err
		}
	}
	o.logger.Info("Cleaning up OPNSense exporter plugin")
	return nil
}

// initializeClient initializes the OPNSense client from configuration
func (o *OPNSensePlugin) initializeClient(config map[string]interface{}) error {
	clientConfig := opnsense.ClientConfig{
		Host:               o.getStringConfig(config, "host", ""),
		Port:               int(o.getFloatConfig(config, "port", 443)),
		UseHTTPS:           o.getBoolConfig(config, "use_https", true),
		APIKey:             o.getStringConfig(config, "api_key", ""),
		APISecret:          o.getStringConfig(config, "api_secret", ""),
		Timeout:            time.Duration(o.getFloatConfig(config, "timeout", 30)) * time.Second,
		InsecureSkipVerify: o.getBoolConfig(config, "insecure_skip_verify", false),
	}

	var err error
	o.client, err = opnsense.NewClient(clientConfig, o.logger)
	if err != nil {
		return err
	}

	o.firewallManager = opnsense.NewFirewallManager(o.client)

	return nil
}

// convertToDeviceMappings converts export data to OPNSense device mappings
func (o *OPNSensePlugin) convertToDeviceMappings(data *sync.ExportData, config map[string]interface{}) []opnsense.DeviceMapping {
	includeDiscovered := o.getBoolConfig(config, "include_discovered", false)

	var mappings []opnsense.DeviceMapping

	// Add configured devices
	for _, device := range data.Devices {
		if device.MAC == "" || device.IP == "" {
			continue
		}

		mapping := opnsense.DeviceMapping{
			ShellyMAC:  configuration.ColonMAC(device.MAC), // OPNsense's form
			ShellyIP:   device.IP,
			ShellyName: device.Name,
			SyncStatus: "pending",
		}
		mappings = append(mappings, mapping)
	}

	// Add discovered devices if requested
	if includeDiscovered {
		for _, device := range data.DiscoveredDevices {
			if device.MAC == "" || device.IP == "" {
				continue
			}

			mapping := opnsense.DeviceMapping{
				ShellyMAC:  configuration.ColonMAC(device.MAC),
				ShellyIP:   device.IP,
				ShellyName: fmt.Sprintf("Discovered %s", device.Model),
				SyncStatus: "discovered",
			}
			mappings = append(mappings, mapping)
		}
	}

	return mappings
}

// Helper functions for configuration access
func (o *OPNSensePlugin) getStringConfig(config map[string]interface{}, key, defaultValue string) string {
	if value, exists := config[key]; exists {
		if str, ok := value.(string); ok {
			return str
		}
	}
	return defaultValue
}

func (o *OPNSensePlugin) getBoolConfig(config map[string]interface{}, key string, defaultValue bool) bool {
	if value, exists := config[key]; exists {
		if b, ok := value.(bool); ok {
			return b
		}
	}
	return defaultValue
}

func (o *OPNSensePlugin) getFloatConfig(config map[string]interface{}, key string, defaultValue float64) float64 {
	if value, exists := config[key]; exists {
		if f, ok := value.(float64); ok {
			return f
		}
	}
	return defaultValue
}

// Export format implementations

// exportFirewallAliases exports devices as firewall aliases
func (o *OPNSensePlugin) exportFirewallAliases(ctx context.Context, devices []opnsense.DeviceMapping, config sync.ExportConfig) (*sync.ExportResult, error) {
	aliasName := o.getStringConfig(config.Config, "firewall_alias_name", "shelly_devices")
	aliasConfigs := map[string][]opnsense.DeviceMapping{
		aliasName: devices,
	}

	syncOptions := opnsense.SyncOptions{
		DryRun:       config.Options.DryRun,
		ApplyChanges: o.getBoolConfig(config.Config, "apply_changes", true),
	}

	result, err := o.firewallManager.SyncShellyDeviceAliases(ctx, aliasConfigs, syncOptions)
	if err != nil {
		return nil, err
	}

	return &sync.ExportResult{
		Success:     result.Success,
		RecordCount: len(devices),
		Errors:      result.Errors,
		Warnings:    result.Warnings,
		Metadata: map[string]interface{}{
			"aliases_updated": result.AliasesUpdated,
			"alias_name":      aliasName,
		},
	}, nil
}
