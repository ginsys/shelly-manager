package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/spf13/viper"
)

// ServerConfig is the server section: where it listens and whether it speaks HTTPS.
type ServerConfig struct {
	Port     int    `mapstructure:"port"`
	Host     string `mapstructure:"host"`
	LogLevel string `mapstructure:"log_level"`
	// TLS makes the server speak HTTPS. Both files or neither; a renewed pair is picked up
	// without a restart.
	TLS struct {
		CertFile string `mapstructure:"cert_file"`
		KeyFile  string `mapstructure:"key_file"`
	} `mapstructure:"tls"`
}

// Config represents the application configuration
type Config struct {
	Server  ServerConfig `mapstructure:"server"`
	Logging struct {
		Level  string `mapstructure:"level"`
		Format string `mapstructure:"format"` // json, text
		Output string `mapstructure:"output"` // stdout, stderr, or file path
	} `mapstructure:"logging"`
	Database struct {
		// Legacy field for backward compatibility
		Path string `mapstructure:"path"`

		// New provider-based configuration
		Provider string `mapstructure:"provider"` // "sqlite", "postgresql", "mysql"
		DSN      string `mapstructure:"dsn"`      // Data Source Name
		// Credentials kept out of the DSN (PostgreSQL only; see DatabaseConfig).
		Username        string            `mapstructure:"username"`
		Password        string            `mapstructure:"password"`
		MaxOpenConns    int               `mapstructure:"max_open_conns"`
		MaxIdleConns    int               `mapstructure:"max_idle_conns"`
		ConnMaxLifetime int               `mapstructure:"conn_max_lifetime"`  // seconds
		ConnMaxIdleTime int               `mapstructure:"conn_max_idle_time"` // seconds
		SlowQueryTime   int               `mapstructure:"slow_query_time"`    // milliseconds
		LogLevel        string            `mapstructure:"log_level"`          // "silent", "error", "warn", "info"
		Options         map[string]string `mapstructure:"options"`            // Provider-specific options
	} `mapstructure:"database"`
	Discovery struct {
		Enabled         bool     `mapstructure:"enabled"`
		Networks        []string `mapstructure:"networks"`
		Interval        int      `mapstructure:"interval"`
		Timeout         int      `mapstructure:"timeout"`
		EnableMDNS      bool     `mapstructure:"enable_mdns"`
		EnableSSDP      bool     `mapstructure:"enable_ssdp"`
		ConcurrentScans int      `mapstructure:"concurrent_scans"`
	} `mapstructure:"discovery"`
	Provisioning struct {
		AuthEnabled       bool   `mapstructure:"auth_enabled"`
		AuthUser          string `mapstructure:"auth_user"`
		AuthPassword      string `mapstructure:"auth_password"`
		CloudEnabled      bool   `mapstructure:"cloud_enabled"`
		MQTTEnabled       bool   `mapstructure:"mqtt_enabled"`
		MQTTServer        string `mapstructure:"mqtt_server"`
		DeviceNamePattern string `mapstructure:"device_name_pattern"`
		AutoProvision     bool   `mapstructure:"auto_provision"`
		ProvisionInterval int    `mapstructure:"provision_interval"`
		// AgentSeed is the agent's secret: 64 hex characters that make its signing key (shelly-provisioner seed
		// prints a new one). It is read from SHELLY_PROVISIONING_AGENT_SEED or its _FILE form, never logged,
		// printed or sent. The manager reads it too (one shared secrets table) and uses it nowhere.
		AgentSeed string `mapstructure:"agent_seed"`
		// Enrolment is the agent's side of security.agent_enrolment: EnrolmentOpen (the default) lets an agent
		// with no seed register as before, EnrolmentStrict refuses to start without a seed and refuses a manager
		// that hands out a token without a signed challenge. See ValidateProvisioningEnrolment.
		Enrolment string `mapstructure:"enrolment"`
	} `mapstructure:"provisioning"`
	// Network is the Wi-Fi card that provisioning uses (the agent, and the server's scan-ap and provision).
	Network struct {
		// Interface names the card, for example wlan1. Nothing picks a card when it is empty.
		Interface string `mapstructure:"interface"`
	} `mapstructure:"network"`
	DHCP struct {
		Network     string `mapstructure:"network"`
		StartIP     string `mapstructure:"start_ip"`
		EndIP       string `mapstructure:"end_ip"`
		AutoReserve bool   `mapstructure:"auto_reserve"`
	} `mapstructure:"dhcp"`
	OPNSense struct {
		Enabled   bool   `mapstructure:"enabled"`
		Host      string `mapstructure:"host"`
		Port      int    `mapstructure:"port"`
		APIKey    string `mapstructure:"api_key"`
		APISecret string `mapstructure:"api_secret"`
		AutoApply bool   `mapstructure:"auto_apply"`
	} `mapstructure:"opnsense"`
	MainApp struct {
		URL     string `mapstructure:"url"`
		APIKey  string `mapstructure:"api_key"`
		Enabled bool   `mapstructure:"enabled"`
	} `mapstructure:"main_app"`
	API struct {
		URL           string `mapstructure:"url"`
		Key           string `mapstructure:"key"`
		Timeout       int    `mapstructure:"timeout"`
		RetryAttempts int    `mapstructure:"retry_attempts"`
		RetryDelay    int    `mapstructure:"retry_delay"`
	} `mapstructure:"api"`
	Notifications struct {
		Enabled bool `mapstructure:"enabled"`
		Email   struct {
			SMTPHost     string `mapstructure:"smtp_host"`
			SMTPPort     int    `mapstructure:"smtp_port"`
			SMTPUser     string `mapstructure:"smtp_user"`
			SMTPPassword string `mapstructure:"smtp_password"`
			FromAddress  string `mapstructure:"from_address"`
			TLS          bool   `mapstructure:"tls"`
		} `mapstructure:"email"`
		Webhooks []struct {
			URL     string            `mapstructure:"url"`
			Secret  string            `mapstructure:"secret"`
			Headers map[string]string `mapstructure:"headers"`
		} `mapstructure:"webhooks"`
		Thresholds struct {
			CriticalDriftCount int `mapstructure:"critical_drift_count"`
			WarningDriftCount  int `mapstructure:"warning_drift_count"`
			MaxPerHour         int `mapstructure:"max_per_hour"`
		} `mapstructure:"thresholds"`
	} `mapstructure:"notifications"`
	Resolution struct {
		AutoFixEnabled    bool     `mapstructure:"auto_fix_enabled"`
		SafeMode          bool     `mapstructure:"safe_mode"`
		ApprovalRequired  bool     `mapstructure:"approval_required"`
		AutoFixCategories []string `mapstructure:"auto_fix_categories"`
		ExcludedPaths     []string `mapstructure:"excluded_paths"`
	} `mapstructure:"resolution"`
	Drift struct {
		// SchedulerEnabled runs the stored drift schedules. It reads devices on a timer, so an operator
		// turns it on; with it off schedules are only stored.
		SchedulerEnabled bool `mapstructure:"scheduler_enabled"`
	} `mapstructure:"drift"`
	Metrics struct {
		Enabled              bool `mapstructure:"enabled"`
		PrometheusEnabled    bool `mapstructure:"prometheus_enabled"`
		PrometheusPort       int  `mapstructure:"prometheus_port"`
		CollectionInterval   int  `mapstructure:"collection_interval"`
		RetentionDays        int  `mapstructure:"retention_days"`
		EnableHTTPMetrics    bool `mapstructure:"enable_http_metrics"`
		EnableDetailedTiming bool `mapstructure:"enable_detailed_timing"`
	} `mapstructure:"metrics"`
	Security struct {
		UseProxyHeaders bool     `mapstructure:"use_proxy_headers"`
		TrustedProxies  []string `mapstructure:"trusted_proxies"`
		CORS            struct {
			AllowedOrigins []string `mapstructure:"allowed_origins"`
			AllowedMethods []string `mapstructure:"allowed_methods"`
			AllowedHeaders []string `mapstructure:"allowed_headers"`
			MaxAge         int      `mapstructure:"max_age"`
		} `mapstructure:"cors"`
		// Simple admin API key for protecting sensitive endpoints until full auth is implemented
		AdminAPIKey string `mapstructure:"admin_api_key"`
		// AgentAPIKey is the key the provisioner agents send. It opens the agent routes only, so a
		// compromised agent does not hold the admin key, and rotating the admin key leaves agents working.
		AgentAPIKey string `mapstructure:"agent_api_key"`
		// AgentEnrolment is who may enrol a provisioner agent: EnrolmentOpen (the default) lets the agent key
		// create a keyless agent as before, EnrolmentStrict lets in only an agent the admin key holder approved
		// by its key. See ValidateAgentEnrolment.
		AgentEnrolment string `mapstructure:"agent_enrolment"`
		// ManagedDeployment says the installation is managed from outside: see ValidateManagedDeployment.
		ManagedDeployment bool `mapstructure:"managed_deployment"`
		// MetricsAPIKey opens /api/v1/metrics/prometheus and nothing else.
		MetricsAPIKey string `mapstructure:"metrics_api_key"`
		// Test mode to bypass security validations (for E2E testing)
		ValidationTestMode bool `mapstructure:"validation_test_mode"`
	} `mapstructure:"security"`

	// Export settings
	Export struct {
		// Export directory when sync.export_base_dir is not set (see ExportRoot). Exports are written
		// under it and downloads are served only from it. Default ./data/exports.
		OutputDirectory string `mapstructure:"output_directory"`
	} `mapstructure:"export"`

	// Sync settings (import/export base directories for path traversal protection)
	Sync struct {
		// ImportBaseDir restricts file imports to paths within this directory.
		// If empty, no restriction is applied.
		ImportBaseDir string `mapstructure:"import_base_dir"`
		// ExportBaseDir is the export directory and wins over export.output_directory. Exports
		// are confined to it, downloads are served only from it, and it is the backup directory.
		// If both keys are empty the export directory is ./data/exports.
		ExportBaseDir string `mapstructure:"export_base_dir"`
	} `mapstructure:"sync"`
}

// errNotValid is all a config that does not load may show. Nothing in it comes from the file, the environment or the
// decoders, because they quote the value they refused (ginsys/shelly-manager#872): no line, no setting, no value.
var errNotValid = errors.New("the configuration is not valid (details withheld, they may quote a secret): check the file's syntax with a YAML linter, compare each setting's type with the sample config (a linter finds a syntax error, never a wrong type), and check that each SHELLY_ environment variable holds a value of the setting's type")

// notValid is errNotValid with the path of the file, which is the operator's own (the argument, or the file the search
// found), never read from the decoder's text.
func notValid(path string) error {
	return fmt.Errorf("%s: %w", path, errNotValid)
}

// Load loads configuration from file
func Load(configFile string) (*Config, error) {
	return LoadWithName(configFile, "shelly-manager")
}

// LoadWithName loads configuration from file with a specific config name
func LoadWithName(configFile string, configName string) (*Config, error) {
	// Reset viper state to prevent interference between config loads
	viper.Reset()

	// Environment variable overrides: SHELLY_ prefix, nested keys with underscores
	viper.SetEnvPrefix("SHELLY")
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	viper.AutomaticEnv()

	if configFile != "" {
		viper.SetConfigFile(configFile)
	} else {
		// Default configuration search paths - be more specific to avoid binary files
		viper.SetConfigName(configName)
		viper.SetConfigType("yaml")

		// Only search in specific directories for config files
		viper.AddConfigPath("./configs")             // Project configs directory
		viper.AddConfigPath(".")                     // Current directory
		viper.AddConfigPath("$HOME/.shelly-manager") // User config directory
		viper.AddConfigPath("/etc/shelly-manager")   // System config directory

		// Add current directory based on executable location
		if _, filename, _, ok := runtime.Caller(0); ok {
			configDir := filepath.Dir(filepath.Dir(filepath.Dir(filename))) // Go up to project root
			viper.AddConfigPath(filepath.Join(configDir, "configs"))
		}
	}

	// Set default values
	setDefaults()

	// Read configuration. A file that is missing or cannot be read, or whose extension is not a config type, is reported
	// with viper's own text: a path, the extension of the operator's own path, or the OS's cause, never the file's
	// content. A failure of either decoder is withheld whole (see errNotValid): a file that does not parse, or a value
	// that does not fit its setting, is quoted by the decoder, and that value can be a secret.
	if err := viper.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		var unsupported viper.UnsupportedConfigError
		var pathErr *fs.PathError
		if !errors.As(err, &notFound) && !errors.As(err, &unsupported) && !errors.As(err, &pathErr) {
			return nil, notValid(viper.ConfigFileUsed())
		}
		if configFile != "" {
			return nil, fmt.Errorf("failed to read config file at '%s': %w", configFile, err)
		}
		return nil, fmt.Errorf("failed to read config file (searched paths: %s): %w",
			"./configs, ., $HOME/.shelly-manager, /etc/shelly-manager", err)
	}

	var config Config
	if err := viper.Unmarshal(&config); err != nil {
		return nil, notValid(viper.ConfigFileUsed())
	}

	return &config, nil
}

// The two values of security.agent_enrolment.
const (
	EnrolmentOpen   = "open"
	EnrolmentStrict = "strict"
)

// checkEnrolmentMode is the one check of an enrolment mode, for the manager's setting and the agent's.
func checkEnrolmentMode(key, mode string) error {
	if mode != EnrolmentOpen && mode != EnrolmentStrict {
		return fmt.Errorf("%s is %q: it must be %q or %q", key, mode, EnrolmentOpen, EnrolmentStrict)
	}
	return nil
}

// ValidateAgentEnrolment stops the start on a security.agent_enrolment that is neither "open" nor "strict",
// and on "strict" with no admin key: without an admin key every admin route is open, so anybody could approve
// an agent and the mode would guard nothing. It runs after the secret overrides, which can supply the key.
func (c *Config) ValidateAgentEnrolment() error {
	if err := checkEnrolmentMode("security.agent_enrolment", c.Security.AgentEnrolment); err != nil {
		return err
	}
	if c.Security.AgentEnrolment == EnrolmentStrict && c.Security.AdminAPIKey == "" {
		return fmt.Errorf("security.agent_enrolment is %q, which needs an admin key (security.admin_api_key): with none, every admin route is open and anybody could approve an agent", EnrolmentStrict)
	}
	return nil
}

// ValidateManagedDeployment stops the start on a setting that would leave the Prometheus address, or a
// managed installation, open without anybody seeing it. It runs after the secret overrides, which supply
// the keys. No message quotes a key.
func (c *Config) ValidateManagedDeployment() error {
	s := c.Security
	if key := s.MetricsAPIKey; key != "" {
		switch {
		case strings.TrimSpace(key) == "":
			return errors.New("security.metrics_api_key holds only blanks: set a key, or leave it unset or empty for none")
		case headerCannotCarry(key):
			return errors.New("security.metrics_api_key starts or ends with a blank, or holds a line end or another control character, which a request header cannot carry")
		case key == s.AdminAPIKey:
			return errors.New("security.metrics_api_key and security.admin_api_key are the same: give the metrics address a key of its own")
		case key == s.AgentAPIKey:
			return errors.New("security.metrics_api_key and security.agent_api_key are the same: give the metrics address a key of its own")
		}
	}
	if !s.ManagedDeployment {
		return nil
	}
	if strings.TrimSpace(s.AdminAPIKey) == "" {
		return errors.New("security.managed_deployment is on, which needs an admin key (security.admin_api_key): with none, the whole API is open")
	}
	if headerCannotCarry(s.AdminAPIKey) {
		return errors.New("security.managed_deployment is on, and security.admin_api_key starts or ends with a blank, or holds a line end or another control character: no request could present it")
	}
	// The exact value that selects the test-mode router and the test database settings.
	if os.Getenv("SHELLY_SECURITY_VALIDATION_TEST_MODE") == "true" {
		return errors.New("security.managed_deployment is on and SHELLY_SECURITY_VALIDATION_TEST_MODE is \"true\": test mode drops protections, so unset one of the two")
	}
	return nil
}

// headerCannotCarry tells that no request header could present the key: a header loses blanks at the ends
// and cannot carry a line end. A key file with CRLF keeps the CR, one of two lines the line end between.
func headerCannotCarry(key string) bool {
	return key != strings.TrimSpace(key) || strings.IndexFunc(key, unicode.IsControl) >= 0
}

// ValidateProvisioningEnrolment is the agent's side: provisioning.enrolment must be "open" or "strict", and
// "strict" needs a seed (provisioning.agent_seed), because a strict manager turns a keyless agent away.
func (c *Config) ValidateProvisioningEnrolment() error {
	if err := checkEnrolmentMode("provisioning.enrolment", c.Provisioning.Enrolment); err != nil {
		return err
	}
	if c.Provisioning.Enrolment == EnrolmentStrict && c.Provisioning.AgentSeed == "" {
		return fmt.Errorf("provisioning.enrolment is %q, which needs a seed (provisioning.agent_seed, SHELLY_PROVISIONING_AGENT_SEED or its _FILE form): shelly-provisioner seed makes one", EnrolmentStrict)
	}
	return nil
}

// setDefaults sets default configuration values
func setDefaults() {
	// Server defaults
	viper.SetDefault("server.port", 8080)
	viper.SetDefault("server.host", "0.0.0.0")
	viper.SetDefault("server.log_level", "info")
	viper.SetDefault("server.tls.cert_file", "")
	viper.SetDefault("server.tls.key_file", "")

	// Logging defaults
	viper.SetDefault("logging.level", "info")
	viper.SetDefault("logging.format", "text")
	viper.SetDefault("logging.output", "stdout")

	// Database defaults
	viper.SetDefault("database.path", "data/shelly.db") // SQLite file when dsn is unset
	viper.SetDefault("database.provider", "sqlite")
	// Empty, not a file name: GetDatabaseConfig falls back to database.path only
	// when dsn is empty. The empty default still registers the key, so
	// SHELLY_DATABASE_DSN is unmarshalled even when no config file sets dsn.
	viper.SetDefault("database.dsn", "")
	// Registered for the same reason, so SHELLY_DATABASE_USERNAME and
	// SHELLY_DATABASE_PASSWORD (the Kubernetes Secret's names) unmarshal.
	viper.SetDefault("database.username", "")
	viper.SetDefault("database.password", "")
	// 0 means "the provider's own pool": GetDatabaseConfig fills it (SQLite 1,
	// PostgreSQL and MySQL 25 open / 5 idle). A fixed 1 here hid those values
	// from every deployment that only set provider and dsn. The keys stay
	// registered so SHELLY_DATABASE_MAX_OPEN_CONNS and _MAX_IDLE_CONNS unmarshal.
	viper.SetDefault("database.max_open_conns", 0)
	viper.SetDefault("database.max_idle_conns", 0)
	viper.SetDefault("database.conn_max_lifetime", int(defaultConnMaxLifetime.Seconds()))
	viper.SetDefault("database.conn_max_idle_time", int(defaultConnMaxIdleTime.Seconds()))
	viper.SetDefault("database.slow_query_time", 500) // 500ms
	viper.SetDefault("database.log_level", "warn")
	viper.SetDefault("database.options", map[string]string{
		"foreign_keys": "true",
		"journal_mode": "WAL",
		"synchronous":  "NORMAL",
		"cache_size":   "-64000", // 64MB
		"busy_timeout": "5000",   // 5 seconds
	})

	// Discovery defaults
	viper.SetDefault("discovery.enabled", true)
	viper.SetDefault("discovery.networks", []string{"192.168.1.0/24"})
	viper.SetDefault("discovery.interval", 300)
	viper.SetDefault("discovery.timeout", 5)
	viper.SetDefault("discovery.enable_mdns", true)
	viper.SetDefault("discovery.enable_ssdp", true)
	viper.SetDefault("discovery.concurrent_scans", 20)

	// Provisioning defaults
	viper.SetDefault("provisioning.auth_enabled", false)
	viper.SetDefault("provisioning.auth_user", "admin")
	viper.SetDefault("provisioning.cloud_enabled", false)
	viper.SetDefault("provisioning.mqtt_enabled", false)
	viper.SetDefault("provisioning.device_name_pattern", "shelly_{type}_{mac}")
	viper.SetDefault("provisioning.auto_provision", false)
	viper.SetDefault("provisioning.provision_interval", 600)

	// DHCP defaults
	viper.SetDefault("dhcp.network", "192.168.1.0/24")
	viper.SetDefault("dhcp.start_ip", "192.168.1.100")
	viper.SetDefault("dhcp.end_ip", "192.168.1.199")
	viper.SetDefault("dhcp.auto_reserve", false)

	// OPNSense defaults
	viper.SetDefault("opnsense.enabled", false)
	viper.SetDefault("opnsense.port", 443)
	viper.SetDefault("opnsense.auto_apply", false)

	// Main app defaults
	viper.SetDefault("main_app.url", "http://localhost:8080")
	viper.SetDefault("main_app.enabled", true)

	// API defaults (for provisioner agent mode). Only the provisioner reads api.url, and it needs the
	// manager's real address, so there is no default: agent mode stops when none is set.
	viper.SetDefault("api.url", "")
	viper.SetDefault("api.key", "")
	viper.SetDefault("api.timeout", 30)
	viper.SetDefault("api.retry_attempts", 3)
	viper.SetDefault("api.retry_delay", 5)

	// Metrics defaults
	viper.SetDefault("metrics.enabled", true)
	viper.SetDefault("metrics.prometheus_enabled", true)
	viper.SetDefault("metrics.prometheus_port", 9090)
	viper.SetDefault("metrics.collection_interval", 300)
	viper.SetDefault("metrics.retention_days", 30)
	viper.SetDefault("metrics.enable_http_metrics", true)
	viper.SetDefault("metrics.enable_detailed_timing", false)

	// Notification defaults
	viper.SetDefault("notifications.enabled", true)
	viper.SetDefault("notifications.thresholds.critical_drift_count", 5)
	viper.SetDefault("notifications.thresholds.warning_drift_count", 10)
	viper.SetDefault("notifications.thresholds.max_per_hour", 20)

	// Resolution defaults
	viper.SetDefault("resolution.auto_fix_enabled", false)
	viper.SetDefault("resolution.safe_mode", true)
	viper.SetDefault("resolution.approval_required", true)
	viper.SetDefault("resolution.auto_fix_categories", []string{"network", "time"})
	viper.SetDefault("resolution.excluded_paths", []string{"/debug", "/test"})

	// Drift scheduler: off until an operator turns it on (SHELLY_DRIFT_SCHEDULER_ENABLED)
	viper.SetDefault("drift.scheduler_enabled", false)

	// Security defaults
	viper.SetDefault("security.use_proxy_headers", false)
	viper.SetDefault("security.trusted_proxies", []string{})
	viper.SetDefault("security.cors.allowed_origins", []string{}) // empty => *, or none when managed
	viper.SetDefault("security.cors.allowed_methods", []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"})
	viper.SetDefault("security.cors.allowed_headers", []string{"Content-Type", "Authorization", "X-Requested-With"})
	viper.SetDefault("security.cors.max_age", 86400)
	// Admin API key disabled by default (empty)
	viper.SetDefault("security.admin_api_key", "")
	viper.SetDefault("security.agent_api_key", "")
	viper.SetDefault("security.managed_deployment", false)
	viper.SetDefault("security.metrics_api_key", "")
	viper.SetDefault("security.agent_enrolment", EnrolmentOpen)
	viper.SetDefault("provisioning.enrolment", EnrolmentOpen)
	viper.SetDefault("provisioning.agent_seed", "")
	viper.SetDefault("network.interface", "")
	// Validation test mode disabled by default (security validations enabled)
	viper.SetDefault("security.validation_test_mode", false)
	// Export defaults
	viper.SetDefault("export.output_directory", "")

	// Sync defaults (path restriction disabled by default)
	viper.SetDefault("sync.import_base_dir", "")
	viper.SetDefault("sync.export_base_dir", "")
}
