package config

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/spf13/viper"

	"github.com/ginsys/shelly-manager/internal/database/seal"
)

// ServerConfig is the server section: where it listens and whether it speaks HTTPS.
type ServerConfig struct {
	Port int    `mapstructure:"port"`
	Host string `mapstructure:"host"`
	// AgentPort is a second port that answers the provisioner agent's requests and nothing else; 0 is none.
	// See ValidateAgentPort.
	AgentPort int `mapstructure:"agent_port"`
	// TLS makes the server speak HTTPS. Both files or neither; a renewed pair is picked up
	// without a restart.
	TLS struct {
		CertFile string `mapstructure:"cert_file"`
		KeyFile  string `mapstructure:"key_file"`
	} `mapstructure:"tls"`
}

// RouterConfig is the OPNsense router whose Kea reservations the server reads. All of it is set, or none
// of it: see router.New, which refuses the rest.
type RouterConfig struct {
	URL       string `mapstructure:"url"`
	APIKey    string `mapstructure:"api_key"`
	APISecret string `mapstructure:"api_secret"`
	// CAFile holds the certificate, in PEM, that the router's certificate is checked against.
	CAFile string `mapstructure:"ca_file"`
	// Network is the Kea subnet, such as 192.0.2.0/24, and RangeStart to RangeEnd the addresses in it that
	// reservations are chosen from.
	Network    string `mapstructure:"network"`
	RangeStart string `mapstructure:"range_start"`
	RangeEnd   string `mapstructure:"range_end"`
}

// Config represents the application configuration
type Config struct {
	Server  ServerConfig `mapstructure:"server"`
	Router  RouterConfig `mapstructure:"router"`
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
		Networks   []string `mapstructure:"networks"`
		Timeout    int      `mapstructure:"timeout"`
		EnableMDNS bool     `mapstructure:"enable_mdns"`
		// Automatic lets this server search by itself, where the switch of the Devices page is on.
		Automatic bool `mapstructure:"automatic"`
	} `mapstructure:"discovery"`
	Provisioning struct {
		AuthEnabled       bool   `mapstructure:"auth_enabled"`
		AuthUser          string `mapstructure:"auth_user"`
		AuthPassword      string `mapstructure:"auth_password"`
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
	API struct {
		URL string `mapstructure:"url"`
		Key string `mapstructure:"key"`
	} `mapstructure:"api"`
	Notifications struct {
		Email struct {
			SMTPHost     string `mapstructure:"smtp_host"`
			SMTPPort     int    `mapstructure:"smtp_port"`
			SMTPUser     string `mapstructure:"smtp_user"`
			SMTPPassword string `mapstructure:"smtp_password"`
			FromAddress  string `mapstructure:"from_address"`
		} `mapstructure:"email"`
	} `mapstructure:"notifications"`
	Drift struct {
		// SchedulerEnabled lets the check of all devices run by itself; whether it does is set on the
		// Admin page. With it off this server never runs the check.
		SchedulerEnabled bool `mapstructure:"scheduler_enabled"`
	} `mapstructure:"drift"`
	Metrics struct {
		Enabled            bool `mapstructure:"enabled"`
		CollectionInterval int  `mapstructure:"collection_interval"`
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
		// AdminAuth is AdminAuthKey (the default) or AdminAuthNone: see ValidateAdminAuth.
		AdminAuth string `mapstructure:"admin_auth"`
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
		// EncryptionKey is the key of the secrets in the database, 32 bytes in base64. EncryptionKeyOld is
		// the key it replaces, or "lost:<id>". See ValidateEncryptionKeys.
		EncryptionKey    string `mapstructure:"encryption_key"`
		EncryptionKeyOld string `mapstructure:"encryption_key_old"`
		// Test mode to bypass security validations (for E2E testing)
		ValidationTestMode bool `mapstructure:"validation_test_mode"`
	} `mapstructure:"security"`

	// Export settings
	Export struct {
		// Export directory when sync.export_base_dir is not set (see ExportRoot). Exports are written
		// under it and downloads are served only from it. Default ./data/exports.
		OutputDirectory string `mapstructure:"output_directory"`
	} `mapstructure:"export"`

	// Sync settings (the export base directory for path traversal protection)
	Sync struct {
		// ExportBaseDir is the export directory and wins over export.output_directory. Exports
		// are confined to it, downloads are served only from it, and it is the backup directory.
		// If both keys are empty the export directory is ./data/exports.
		ExportBaseDir string `mapstructure:"export_base_dir"`
	} `mapstructure:"sync"`

	// Where each value came from, and the settings file that was read: see origin.go.
	origins map[string]Origin
	file    string

	// encryptionKey is Security.EncryptionKey read, set by ValidateEncryptionKeys, and oldKey and
	// lostKeyID are what Security.EncryptionKeyOld gives: a key, or the id of a lost one.
	encryptionKey, oldKey *seal.Key
	lostKeyID             string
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

	// No one variable holds all database options. viper would take it for the whole set and give none, so the file's
	// sslmode would be dropped without a word.
	if os.Getenv("SHELLY_DATABASE_OPTIONS") != "" {
		return nil, notValid(viper.ConfigFileUsed())
	}

	var config Config
	if err := viper.Unmarshal(&config); err != nil {
		return nil, notValid(viper.ConfigFileUsed())
	}
	// Unmarshal cuts a fraction off, and the server would answer on a port nobody wrote.
	for _, key := range []string{"server.port", "server.agent_port"} {
		if port, ok := viper.Get(key).(float64); ok && port != math.Trunc(port) {
			return nil, fmt.Errorf("%s must be a whole number", key)
		}
	}

	config.recordOrigins()
	return &config, nil
}

// The two values of security.agent_enrolment.
const (
	EnrolmentOpen   = "open"
	EnrolmentStrict = "strict"
)

// checkEnrolmentMode is the one check of an enrolment mode, for the manager's setting and the agent's. The
// message does not quote the written value: it can be a key in the wrong place.
func checkEnrolmentMode(key, mode string) error {
	if mode != EnrolmentOpen && mode != EnrolmentStrict {
		return fmt.Errorf("%s must be %q or %q", key, EnrolmentOpen, EnrolmentStrict)
	}
	return nil
}

// The values of security.admin_auth.
const (
	AdminAuthKey  = "key"
	AdminAuthNone = "none"
)

// ValidateAdminAuth stops the start on a security.admin_auth that would not mean what its owner wrote:
// an unknown word, or "none" beside a setting that contradicts it or would undo the protection against other
// websites. It runs after the secret overrides, which can supply the key, and before the other two checks,
// which "none" lets pass without a key. No message quotes a written value: it can be a key in the wrong place.
func (c *Config) ValidateAdminAuth() error {
	s := c.Security
	switch s.AdminAuth {
	case AdminAuthKey:
		return nil
	case AdminAuthNone:
	default:
		return fmt.Errorf("security.admin_auth must be %q or %q", AdminAuthKey, AdminAuthNone)
	}
	if s.AdminAPIKey != "" {
		return errors.New(`security.admin_auth is "none", but an admin key is set (security.admin_api_key): remove one of the two`)
	}
	// The test-mode router has no check against other websites.
	if os.Getenv("SHELLY_SECURITY_VALIDATION_TEST_MODE") == "true" {
		return errors.New(`security.admin_auth is "none" and SHELLY_SECURITY_VALIDATION_TEST_MODE is "true": unset one of the two`)
	}
	for i, origin := range s.CORS.AllowedOrigins {
		if err := http.NewCrossOriginProtection().AddTrustedOrigin(origin); err != nil {
			return fmt.Errorf(`security.admin_auth is "none": security.cors.allowed_origins entry %d is not one origin such as "https://shelly.example.org"`, i+1)
		}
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
	// With security.admin_auth "none" the agent routes are closed, so nobody can approve an agent, unless the
	// agent has its own port: then ValidateAgentPort demands "strict".
	if c.Security.AgentEnrolment == EnrolmentStrict && c.Security.AdminAPIKey == "" && c.Security.AdminAuth != AdminAuthNone {
		return fmt.Errorf("security.agent_enrolment is %q, which needs an admin key (security.admin_api_key): with no key, every admin route is open and anybody could approve an agent. Set a key, or write security.admin_auth %q, which closes the agent routes unless server.agent_port is set", EnrolmentStrict, AdminAuthNone)
	}
	return nil
}

// ValidateManagedDeployment stops the start on a setting that would leave the Prometheus address, or a
// managed installation, open without anybody seeing it, and on a managed installation that would store
// passwords readable. It runs after the secret overrides, which supply the keys. No message quotes a key.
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
	if strings.TrimSpace(s.AdminAPIKey) == "" && s.AdminAuth != AdminAuthNone {
		return fmt.Errorf("security.managed_deployment is on, which needs an admin key (security.admin_api_key): with no key, the whole API is open. Set a key, or write security.admin_auth %q to run without one", AdminAuthNone)
	}
	if headerCannotCarry(s.AdminAPIKey) {
		return errors.New("security.managed_deployment is on, and security.admin_api_key starts or ends with a blank, or holds a line end or another control character: no request could present it")
	}
	// The exact value that selects the test-mode router and the test database settings.
	if os.Getenv("SHELLY_SECURITY_VALIDATION_TEST_MODE") == "true" {
		return errors.New("security.managed_deployment is on and SHELLY_SECURITY_VALIDATION_TEST_MODE is \"true\": test mode drops protections, so unset one of the two")
	}
	// It reaches also a person whose key line got lost, who must not make a new key.
	if strings.TrimSpace(s.EncryptionKey) == "" {
		return errors.New("No encryption key. Set SHELLY_SECURITY_ENCRYPTION_KEY or SHELLY_SECURITY_ENCRYPTION_KEY_FILE. " + //nolint:staticcheck // a person reads it as written
			"If this server had a key before, set that one. If not, make a new one (openssl rand -base64 32) and keep a copy of it outside this server.")
	}
	return nil
}

// ValidateAgentPort stops the start on an agent port that would not guard the agent's requests: without a port
// nothing is checked. It runs after the secret overrides, which supply the keys. No message quotes a key.
func (c *Config) ValidateAgentPort() error {
	port, s := c.Server.AgentPort, c.Security
	switch {
	case port == 0:
		return nil
	case port < 0 || port > 65535:
		return errors.New("server.agent_port must be 0 (none) or a port from 1 to 65535")
	case port == c.Server.Port:
		return errors.New("server.agent_port and server.port are the same: give the agent a port of its own")
	case strings.TrimSpace(s.AgentAPIKey) == "":
		return errors.New("server.agent_port is set, which needs an agent key (security.agent_api_key)")
	case headerCannotCarry(s.AgentAPIKey):
		return errors.New("server.agent_port is set, and security.agent_api_key starts or ends with a blank, or holds a line end or another control character: the agent could not present it")
	case s.AgentAPIKey == s.AdminAPIKey:
		return errors.New("server.agent_port is set, and security.agent_api_key and security.admin_api_key are the same: give the agent a key of its own")
	case s.AdminAuth == AdminAuthNone && s.AgentEnrolment != EnrolmentStrict:
		return fmt.Errorf("server.agent_port is set with security.admin_auth %q, which needs security.agent_enrolment %q: in %q anybody who holds the agent key could register an agent", AdminAuthNone, EnrolmentStrict, EnrolmentOpen)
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
	viper.SetDefault("server.agent_port", 0)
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
	// One default for each option, never one map: viper would hold the map and each option's own key, and merge
	// them in an order that differs from start to start, so a variable lost to the file at some starts.
	viper.SetDefault("database.options.foreign_keys", "true")
	viper.SetDefault("database.options.journal_mode", "WAL")
	viper.SetDefault("database.options.synchronous", "NORMAL")
	viper.SetDefault("database.options.cache_size", "-64000") // 64MB
	viper.SetDefault("database.options.busy_timeout", "5000") // 5 seconds

	// Discovery defaults
	viper.SetDefault("discovery.networks", []string{"192.168.1.0/24"})
	viper.SetDefault("discovery.timeout", 5)
	viper.SetDefault("discovery.enable_mdns", true)
	viper.SetDefault("discovery.automatic", true)

	// Provisioning defaults
	viper.SetDefault("provisioning.auth_enabled", false)
	viper.SetDefault("provisioning.auth_user", "admin")
	viper.SetDefault("provisioning.auth_password", "")
	viper.SetDefault("provisioning.provision_interval", 600)

	// Mail: all empty. A key needs a default for its SHELLY_ variable to be read when the file
	// does not name it.
	viper.SetDefault("notifications.email.smtp_host", "")
	viper.SetDefault("notifications.email.smtp_port", 0)
	viper.SetDefault("notifications.email.smtp_user", "")
	viper.SetDefault("notifications.email.smtp_password", "")
	viper.SetDefault("notifications.email.from_address", "")

	// API defaults (for provisioner agent mode). Only the provisioner reads api.url, and it needs the
	// manager's real address, so there is no default: agent mode stops when none is set.
	viper.SetDefault("api.url", "")
	viper.SetDefault("api.key", "")

	// Metrics defaults
	viper.SetDefault("metrics.enabled", true)
	viper.SetDefault("metrics.collection_interval", 300)

	// Drift scheduler: the timer runs and the switch of the Admin page decides; false
	// (SHELLY_DRIFT_SCHEDULER_ENABLED) keeps the check off
	viper.SetDefault("drift.scheduler_enabled", true)

	// Security defaults
	viper.SetDefault("security.use_proxy_headers", false)
	viper.SetDefault("security.trusted_proxies", []string{})
	viper.SetDefault("security.cors.allowed_origins", []string{}) // empty => *, or none when managed or keyless
	viper.SetDefault("security.admin_auth", AdminAuthKey)
	viper.SetDefault("security.cors.allowed_methods", []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"})
	viper.SetDefault("security.cors.allowed_headers", []string{"Content-Type", "Authorization", "X-Requested-With"})
	viper.SetDefault("security.cors.max_age", 86400)
	// Admin API key disabled by default (empty)
	viper.SetDefault("security.admin_api_key", "")
	viper.SetDefault("security.encryption_key", "")
	viper.SetDefault("security.encryption_key_old", "")
	viper.SetDefault("security.agent_api_key", "")
	viper.SetDefault("security.managed_deployment", false)
	viper.SetDefault("security.metrics_api_key", "")
	viper.SetDefault("security.agent_enrolment", EnrolmentOpen)
	viper.SetDefault("provisioning.enrolment", EnrolmentOpen)
	viper.SetDefault("provisioning.agent_seed", "")
	viper.SetDefault("network.interface", "")
	// The router: none. A default for each name lets its SHELLY_ROUTER_ variable set it.
	for _, name := range []string{"url", "api_key", "api_secret", "ca_file", "network", "range_start", "range_end"} {
		viper.SetDefault("router."+name, "")
	}
	// Validation test mode disabled by default (security validations enabled)
	viper.SetDefault("security.validation_test_mode", false)
	// Export defaults
	viper.SetDefault("export.output_directory", "")

	// Sync defaults (path restriction disabled by default)
	viper.SetDefault("sync.export_base_dir", "")
}
