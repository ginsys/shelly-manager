package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad_ValidConfig(t *testing.T) {
	// Create temporary config file
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "testing.yaml")

	configContent := `server:
  port: 9090
  host: 0.0.0.0

logging:
  level: "info"
  format: "json"
  output: "stdout"

database:
  path: "/tmp/test.db"

discovery:
  networks:
    - 192.168.1.0/24
    - 10.0.0.0/8
  timeout: 10
  enable_mdns: false

provisioning:
  auth_enabled: true
  auth_user: "testuser"
  auth_password: "testpass"
  provision_interval: 300
`

	err := os.WriteFile(configPath, []byte(configContent), 0644)
	if err != nil {
		t.Fatalf("Failed to write config file: %v", err)
	}

	// Load config
	config, err := Load(configPath)
	if err != nil {
		t.Fatalf("Failed to load config: %v", err)
	}

	// Verify server config
	if config.Server.Port != 9090 {
		t.Errorf("Expected port 9090, got %d", config.Server.Port)
	}
	if config.Server.Host != "0.0.0.0" {
		t.Errorf("Expected host 0.0.0.0, got %s", config.Server.Host)
	}
	// Verify logging config
	if config.Logging.Level != "info" {
		t.Errorf("Expected logging level info, got %s", config.Logging.Level)
	}
	if config.Logging.Format != "json" {
		t.Errorf("Expected logging format json, got %s", config.Logging.Format)
	}
	if config.Logging.Output != "stdout" {
		t.Errorf("Expected logging output stdout, got %s", config.Logging.Output)
	}

	// Verify database config
	if config.Database.Path != "/tmp/test.db" {
		t.Errorf("Expected database path /tmp/test.db, got %s", config.Database.Path)
	}

	// Verify discovery config
	expectedNetworks := []string{"192.168.1.0/24", "10.0.0.0/8"}
	if len(config.Discovery.Networks) != len(expectedNetworks) {
		t.Errorf("Expected %d networks, got %d", len(expectedNetworks), len(config.Discovery.Networks))
	}
	for i, network := range expectedNetworks {
		if config.Discovery.Networks[i] != network {
			t.Errorf("Expected network %s, got %s", network, config.Discovery.Networks[i])
		}
	}
	if config.Discovery.Timeout != 10 {
		t.Errorf("Expected discovery timeout 10, got %d", config.Discovery.Timeout)
	}
	if config.Discovery.EnableMDNS {
		t.Error("Expected mDNS to be disabled")
	}

	// Verify provisioning config
	if !config.Provisioning.AuthEnabled {
		t.Error("Expected provisioning auth to be enabled")
	}
	if config.Provisioning.AuthUser != "testuser" {
		t.Errorf("Expected auth user testuser, got %s", config.Provisioning.AuthUser)
	}
	if config.Provisioning.AuthPassword != "testpass" {
		t.Errorf("Expected auth password testpass, got %s", config.Provisioning.AuthPassword)
	}
	if config.Provisioning.ProvisionInterval != 300 {
		t.Errorf("Expected provision interval 300, got %d", config.Provisioning.ProvisionInterval)
	}
}

func TestEnvOverrides_PrecedenceAndMapping(t *testing.T) {
	// Prepare minimal config file with baseline values
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "env-test.yaml")

	configContent := `server:
  port: 8080
database:
  provider: "sqlite"
  dsn: "data/shelly.db"
`
	if err := os.WriteFile(configPath, []byte(configContent), 0644); err != nil {
		t.Fatalf("Failed to write config file: %v", err)
	}

	// Set environment variable overrides using SHELLY_ prefix and underscore mapping
	t.Setenv("SHELLY_SERVER_PORT", "9091")
	t.Setenv("SHELLY_DATABASE_PROVIDER", "postgresql")
	t.Setenv("SHELLY_DATABASE_DSN", "host=localhost user=app dbname=shelly sslmode=disable")

	cfg, err := Load(configPath)
	if err != nil {
		t.Fatalf("Failed to load config with env overrides: %v", err)
	}

	if cfg.Server.Port != 9091 {
		t.Errorf("Expected env override for server.port = 9091, got %d", cfg.Server.Port)
	}
	if cfg.Database.Provider != "postgresql" {
		t.Errorf("Expected env override for database.provider = postgresql, got %s", cfg.Database.Provider)
	}
	if cfg.Database.DSN != "host=localhost user=app dbname=shelly sslmode=disable" {
		t.Errorf("Expected env override for database.dsn, got %s", cfg.Database.DSN)
	}
}

// The switch of the check is on the Admin page, so a server with nothing set lets the page decide;
// false, in the file or through the environment, keeps the check off (a key is read from the
// environment only if a default registers it).
func TestLoad_DriftSchedulerIsOnUnlessTurnedOff(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "drift.yaml")
	if err := os.WriteFile(configPath, []byte("server:\n  port: 8080\n"), 0644); err != nil {
		t.Fatalf("Failed to write config file: %v", err)
	}

	cfg, err := Load(configPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Drift.SchedulerEnabled {
		t.Error("drift.scheduler_enabled must default to true")
	}

	t.Setenv("SHELLY_DRIFT_SCHEDULER_ENABLED", "false")
	cfg, err = Load(configPath)
	if err != nil {
		t.Fatalf("Load with env: %v", err)
	}
	if cfg.Drift.SchedulerEnabled {
		t.Error("SHELLY_DRIFT_SCHEDULER_ENABLED=false did not turn the scheduler off")
	}
}

func TestLoad_DefaultConfig(t *testing.T) {
	// Create minimal config file
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "minimal-config.yaml")

	configContent := `# Minimal config file
server:
  port: 8080
`

	err := os.WriteFile(configPath, []byte(configContent), 0644)
	if err != nil {
		t.Fatalf("Failed to write config file: %v", err)
	}

	// Load config
	config, err := Load(configPath)
	if err != nil {
		t.Fatalf("Failed to load config: %v", err)
	}

	// Verify defaults are applied
	if config.Server.Port != 8080 {
		t.Errorf("Expected default port 8080, got %d", config.Server.Port)
	}
	if config.Server.Host != "0.0.0.0" {
		t.Errorf("Expected default host 0.0.0.0, got %s", config.Server.Host)
	}
	// Verify logging defaults
	if config.Logging.Level != "info" {
		t.Errorf("Expected default logging level info, got %s", config.Logging.Level)
	}
	if config.Logging.Format != "text" {
		t.Errorf("Expected default logging format text, got %s", config.Logging.Format)
	}
	if config.Logging.Output != "stdout" {
		t.Errorf("Expected default logging output stdout, got %s", config.Logging.Output)
	}

	// Verify database defaults
	if config.Database.Path != "data/shelly.db" {
		t.Errorf("Expected default database path data/shelly.db, got %s", config.Database.Path)
	}

	// Verify discovery defaults
	expectedDefaultNetworks := []string{"192.168.1.0/24"}
	if len(config.Discovery.Networks) != len(expectedDefaultNetworks) {
		t.Errorf("Expected %d default networks, got %d", len(expectedDefaultNetworks), len(config.Discovery.Networks))
	}
	if config.Discovery.Networks[0] != expectedDefaultNetworks[0] {
		t.Errorf("Expected default network %s, got %s", expectedDefaultNetworks[0], config.Discovery.Networks[0])
	}
	if config.Discovery.Timeout != 5 {
		t.Errorf("Expected default discovery timeout 5, got %d", config.Discovery.Timeout)
	}
	if !config.Discovery.EnableMDNS {
		t.Error("Expected mDNS to be enabled by default")
	}
}

func TestLoad_EmptyConfigPath(t *testing.T) {
	// Test loading with empty config path (should use default search paths)
	// This will likely fail since there's no default config file, but we're testing the behavior
	config, err := Load("")

	// The behavior depends on whether a default config file exists
	// In test environments, this usually fails, but it's valid behavior
	if err != nil {
		// Error should mention config file
		if !contains(err.Error(), "config") {
			t.Errorf("Expected error message to mention config file, got: %s", err.Error())
		}
	} else {
		// If it succeeds, it found a default config file somewhere
		t.Log("Load with empty path succeeded (found default config)")

		// Verify the loaded config has reasonable defaults to ensure it parsed correctly
		if config == nil {
			t.Error("Config should not be nil when load succeeds")
		} else {
			// Basic sanity checks to ensure the config parsed correctly
			if config.Server.Port <= 0 || config.Server.Port > 65535 {
				t.Errorf("Invalid server port: %d", config.Server.Port)
			}
			if config.Database.Path == "" {
				t.Error("Database path should not be empty")
			}
		}
	}
}

func TestLoad_InvalidConfigFile(t *testing.T) {
	// Create invalid YAML file
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "invalid-config.yaml")

	invalidContent := `server:
  port: 8080
  invalid_yaml: [
    missing_closing_bracket
`

	err := os.WriteFile(configPath, []byte(invalidContent), 0644)
	if err != nil {
		t.Fatalf("Failed to write invalid config file: %v", err)
	}

	// Load config
	_, err = Load(configPath)
	if err == nil {
		t.Error("Expected error when loading invalid config file")
	}

	// Error should mention config parsing failure
	if err != nil && !contains(err.Error(), "config") {
		t.Errorf("Expected error message to mention config, got: %s", err.Error())
	}
}

func TestLoad_NonexistentConfigFile(t *testing.T) {
	// Test loading nonexistent config file
	_, err := Load("/path/that/does/not/exist/config.yaml")
	if err == nil {
		t.Error("Expected error when loading nonexistent config file")
	}

	// Error should mention file not found
	if err != nil && !contains(err.Error(), "config") {
		t.Errorf("Expected error message to mention config file, got: %s", err.Error())
	}
}

func TestLoad_EmptyConfigFile(t *testing.T) {
	// Create empty config file
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "empty-config.yaml")

	err := os.WriteFile(configPath, []byte(""), 0644)
	if err != nil {
		t.Fatalf("Failed to write empty config file: %v", err)
	}

	// Load config - should work with defaults
	config, err := Load(configPath)
	if err != nil {
		t.Fatalf("Failed to load empty config: %v", err)
	}

	// Verify defaults are applied
	if config.Server.Port != 8080 {
		t.Errorf("Expected default port 8080, got %d", config.Server.Port)
	}
	if config.Database.Path != "data/shelly.db" {
		t.Errorf("Expected default database path, got %s", config.Database.Path)
	}
}

func TestLoad_PartialConfig(t *testing.T) {
	// Create config with only some sections
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "partial-config.yaml")

	configContent := `database:
  path: "/custom/path.db"

discovery:
  networks:
    - 172.16.0.0/12
    - 10.10.10.0/24
  timeout: 15
`

	err := os.WriteFile(configPath, []byte(configContent), 0644)
	if err != nil {
		t.Fatalf("Failed to write partial config file: %v", err)
	}

	// Load config
	config, err := Load(configPath)
	if err != nil {
		t.Fatalf("Failed to load partial config: %v", err)
	}

	// Verify specified values
	if config.Database.Path != "/custom/path.db" {
		t.Errorf("Expected custom database path /custom/path.db, got %s", config.Database.Path)
	}

	expectedNetworks := []string{"172.16.0.0/12", "10.10.10.0/24"}
	if len(config.Discovery.Networks) != len(expectedNetworks) {
		t.Errorf("Expected %d networks, got %d", len(expectedNetworks), len(config.Discovery.Networks))
	}
	for i, network := range expectedNetworks {
		if config.Discovery.Networks[i] != network {
			t.Errorf("Expected network %s, got %s", network, config.Discovery.Networks[i])
		}
	}

	if config.Discovery.Timeout != 15 {
		t.Errorf("Expected custom discovery timeout 15, got %d", config.Discovery.Timeout)
	}

	// Verify defaults for unspecified values
	if config.Server.Port != 8080 {
		t.Errorf("Expected default port 8080, got %d", config.Server.Port)
	}
	if !config.Discovery.EnableMDNS {
		t.Error("Expected mDNS to be enabled by default")
	}
}

func TestSetDefaults(t *testing.T) {
	// Test that setDefaults function sets expected values
	// This is implicitly tested in other tests, but we can verify specific defaults

	// Create minimal config to trigger defaults
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "test-defaults.yaml")

	err := os.WriteFile(configPath, []byte("{}"), 0644)
	if err != nil {
		t.Fatalf("Failed to write minimal config file: %v", err)
	}

	config, err := Load(configPath)
	if err != nil {
		t.Fatalf("Failed to load config: %v", err)
	}

	// Test all default values
	tests := []struct {
		name     string
		actual   interface{}
		expected interface{}
	}{
		{"server.port", config.Server.Port, 8080},
		{"server.host", config.Server.Host, "0.0.0.0"},
		{"logging.level", config.Logging.Level, "info"},
		{"logging.format", config.Logging.Format, "text"},
		{"logging.output", config.Logging.Output, "stdout"},
		{"database.path", config.Database.Path, "data/shelly.db"},
		// registered empty so SHELLY_DATABASE_USERNAME and _PASSWORD unmarshal
		{"database.username", config.Database.Username, ""},
		{"database.password", config.Database.Password, ""},
		// 0 means "the provider's own pool" (GetDatabaseConfig); the key is still registered for env overrides
		{"database.max_open_conns", config.Database.MaxOpenConns, 0},
		{"database.max_idle_conns", config.Database.MaxIdleConns, 0},
		{"discovery.timeout", config.Discovery.Timeout, 5},
		{"discovery.enable_mdns", config.Discovery.EnableMDNS, true},
		{"provisioning.auth_enabled", config.Provisioning.AuthEnabled, false},
		{"provisioning.auth_user", config.Provisioning.AuthUser, "admin"},
		{"provisioning.provision_interval", config.Provisioning.ProvisionInterval, 600},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.actual != test.expected {
				t.Errorf("Expected %s = %v, got %v", test.name, test.expected, test.actual)
			}
		})
	}

	// Test default networks array
	expectedDefaultNetworks := []string{"192.168.1.0/24"}
	if len(config.Discovery.Networks) != len(expectedDefaultNetworks) {
		t.Errorf("Expected %d default networks, got %d", len(expectedDefaultNetworks), len(config.Discovery.Networks))
	}
	for i, network := range expectedDefaultNetworks {
		if config.Discovery.Networks[i] != network {
			t.Errorf("Expected default network %s, got %s", network, config.Discovery.Networks[i])
		}
	}
}

// Helper function to check if string contains substring
func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || (len(s) > len(substr) &&
		(s[:len(substr)] == substr || s[len(s)-len(substr):] == substr ||
			containsAt(s, substr))))
}

func containsAt(s, substr string) bool {
	for i := 1; i < len(s)-len(substr)+1; i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestAgentEnrolment_DefaultsToOpenAndTakesTheEnvironment(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "enrol.yaml")
	if err := os.WriteFile(configPath, []byte("server:\n  port: 8080\n"), 0644); err != nil {
		t.Fatalf("Failed to write config file: %v", err)
	}
	cfg, err := Load(configPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Security.AgentEnrolment != EnrolmentOpen {
		t.Errorf("security.agent_enrolment = %q, want %q by default", cfg.Security.AgentEnrolment, EnrolmentOpen)
	}
	if err = cfg.ValidateAgentEnrolment(); err != nil {
		t.Errorf("the default must start with no admin key: %v", err)
	}

	t.Setenv("SHELLY_SECURITY_AGENT_ENROLMENT", "strict")
	cfg, err = Load(configPath)
	if err != nil {
		t.Fatalf("Load with env: %v", err)
	}
	if cfg.Security.AgentEnrolment != EnrolmentStrict {
		t.Errorf("SHELLY_SECURITY_AGENT_ENROLMENT=strict gave %q", cfg.Security.AgentEnrolment)
	}
}

func TestValidateAgentEnrolment(t *testing.T) {
	cases := []struct {
		name, mode, adminKey string
		wantErr              bool
	}{
		{"open, no admin key", EnrolmentOpen, "", false},
		{"open, admin key", EnrolmentOpen, "k", false},
		{"strict, admin key", EnrolmentStrict, "k", false},
		{"strict, no admin key", EnrolmentStrict, "", true},
		{"empty value", "", "k", true},
		{"another case", "Strict", "k", true},
		{"another word", "closed", "k", true},
	}
	for _, c := range cases {
		var cfg Config
		cfg.Security.AgentEnrolment, cfg.Security.AdminAPIKey = c.mode, c.adminKey
		if err := cfg.ValidateAgentEnrolment(); (err != nil) != c.wantErr {
			t.Errorf("%s: error = %v, want error %v", c.name, err, c.wantErr)
		}
	}
}

// The agent's own settings (ginsys/shelly-manager#638, slice 3): provisioning.enrolment defaults to open,
// and the seed is a secret that only the environment fills.
func TestProvisioningEnrolment_DefaultsToOpenAndTakesTheEnvironment(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "agent.yaml")
	if err := os.WriteFile(configPath, []byte("server:\n  port: 8080\n"), 0644); err != nil {
		t.Fatalf("Failed to write config file: %v", err)
	}
	cfg, err := Load(configPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Provisioning.Enrolment != EnrolmentOpen || cfg.Provisioning.AgentSeed != "" {
		t.Errorf("provisioning.enrolment = %q, agent_seed = %q: want open and no seed by default", cfg.Provisioning.Enrolment, cfg.Provisioning.AgentSeed)
	}

	t.Setenv("SHELLY_PROVISIONING_ENROLMENT", "strict")
	cfg, err = Load(configPath)
	if err != nil {
		t.Fatalf("Load with env: %v", err)
	}
	if cfg.Provisioning.Enrolment != EnrolmentStrict {
		t.Errorf("SHELLY_PROVISIONING_ENROLMENT=strict gave %q", cfg.Provisioning.Enrolment)
	}
}

func TestValidateProvisioningEnrolment(t *testing.T) {
	cases := []struct {
		name, mode, seed string
		wantErr          bool
	}{
		{"open, no seed", EnrolmentOpen, "", false},
		{"open, seed", EnrolmentOpen, "s", false},
		{"strict, seed", EnrolmentStrict, "s", false},
		{"strict, no seed", EnrolmentStrict, "", true},
		{"empty value", "", "s", true},
		{"another case", "Strict", "s", true},
		{"another word", "closed", "s", true},
	}
	for _, c := range cases {
		var cfg Config
		cfg.Provisioning.Enrolment, cfg.Provisioning.AgentSeed = c.mode, c.seed
		err := cfg.ValidateProvisioningEnrolment()
		if (err != nil) != c.wantErr {
			t.Errorf("%s: error = %v, want error %v", c.name, err, c.wantErr)
		}
		if err != nil && strings.Contains(err.Error(), "provisioning.enrolment") == false {
			t.Errorf("%s: the error must name the setting: %v", c.name, err)
		}
	}
}
