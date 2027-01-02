package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/ginsys/shelly-manager/internal/api/middleware"
	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/security"
	"github.com/ginsys/shelly-manager/internal/service"
	"github.com/ginsys/shelly-manager/internal/sync"
)

// The settings of the server, by group as the Admin page shows them. A name in shown sends its value; one in
// setOnly sends "set" or "not set", so that a secret never leaves the server. A setting in no list is not sent,
// and TestConfiguration_EverySettingIsInOneList fails for it.
var settingGroups = []struct {
	group          string
	shown, setOnly []string
}{
	{"Server", []string{"server.host", "server.port", "server.agent_port", "server.tls.cert_file", "server.tls.key_file"}, nil},
	{"Database", []string{"database.provider", "database.path", "database.dsn", "database.max_open_conns",
		"database.max_idle_conns", "database.conn_max_lifetime", "database.conn_max_idle_time",
		"database.slow_query_time", "database.log_level"},
		[]string{"database.username", "database.password", "database.options"}},
	{"Discovery and device login", []string{"discovery.networks", "discovery.timeout", "discovery.enable_mdns",
		"discovery.automatic", "provisioning.auth_enabled"},
		[]string{"provisioning.auth_user", "provisioning.auth_password"}},
	{"Router", []string{"router.url", "router.ca_file", "router.network", "router.range_start", "router.range_end"},
		[]string{"router.api_key", "router.api_secret"}},
	// The mail user can be an access key id.
	{"Mail", []string{"notifications.email.smtp_host", "notifications.email.smtp_port", "notifications.email.from_address"},
		[]string{"notifications.email.smtp_user", "notifications.email.smtp_password"}},
	{"Logging", []string{"logging.level", "logging.format", "logging.output"}, nil},
	{"Checks", []string{"drift.scheduler_enabled"}, nil},
	{"Metrics", []string{"metrics.enabled", "metrics.collection_interval"}, nil},
	{"Security", []string{"security.admin_auth", "security.managed_deployment", "security.agent_enrolment",
		"security.use_proxy_headers", "security.trusted_proxies", "security.cors.allowed_origins",
		"security.cors.allowed_methods", "security.cors.allowed_headers", "security.cors.max_age",
		"security.validation_test_mode"},
		[]string{"security.admin_api_key", "security.agent_api_key", "security.metrics_api_key",
			"security.encryption_key", "security.encryption_key_old"}},
	{"Files", []string{"export.output_directory", "sync.export_base_dir"}, nil},
}

// The settings only the Wi-Fi agent and the commands that use its Wi-Fi card read. The running server does not.
var agentOnlySettings = []string{
	"provisioning.provision_interval", "provisioning.agent_seed", "provisioning.enrolment",
	"api.url", "api.key", "network.interface",
}

const notShown = "set, not shown"

// Two origins that only a running server has.
const (
	changedOnPage  config.OriginKind = "changed_on_page"
	changedRunning config.OriginKind = "changed_while_running"
)

type settingRow struct {
	Name     string            `json:"name"`
	Group    string            `json:"group"`
	Value    string            `json:"value"`
	Origin   config.OriginKind `json:"origin"`
	Variable string            `json:"variable,omitempty"`
}

type configurationAnswer struct {
	SettingsFile string       `json:"settings_file"`
	Settings     []settingRow `json:"settings"`
	// PageValuesUnread says that the stored values could not be read: the rows show none of them.
	PageValuesUnread bool `json:"page_values_unread,omitempty"`
}

// storedReadLimit is how long All settings waits for the values set on the page (tests shorten it).
var storedReadLimit = 3 * time.Second

// SetConfiguration notes, once at start, how the server is set up: GetConfiguration answers with it.
func (h *Handler) SetConfiguration(cfg *config.Config) {
	answer := configurationAnswer{SettingsFile: cfg.SettingsFile(), Settings: []settingRow{}}
	for _, g := range settingGroups {
		for _, name := range append(slices.Clone(g.shown), g.setOnly...) {
			origin := cfg.Origin(name)
			value := "not set"
			if slices.Contains(g.shown, name) {
				used := usedValue(cfg, name)
				if !reflect.DeepEqual(used, cfg.Value(name)) {
					origin = config.Origin{Kind: config.FromDefault}
				}
				value = shownValue(cfg, name, used)
				if name == "logging.level" { // a word that the logger does not know counts as info there
					value = logging.LevelName(value)
				}
			} else if reflect.ValueOf(cfg.Value(name)).Len() > 0 { // a text or the database options
				value = "set"
			}
			answer.Settings = append(answer.Settings,
				settingRow{Name: name, Group: g.group, Value: value, Origin: origin.Kind, Variable: origin.Variable})
		}
	}
	h.configuration = answer
}

// GetConfiguration answers how the running server is set up. It changes nothing.
func (h *Handler) GetConfiguration(w http.ResponseWriter, r *http.Request) {
	answer := h.configuration
	answer.Settings = slices.Clone(answer.Settings)
	onPage := map[string]string{} // the values in use that were set on the Admin page
	if h.Service != nil {
		// This card is where a person looks when the database does not answer, so it answers without it.
		ctx, cancel := context.WithTimeout(r.Context(), storedReadLimit)
		defer cancel()
		settings, err := h.Service.PageSettings(ctx)
		if err != nil {
			answer.PageValuesUnread = true
			h.logger.WithFields(map[string]any{"error": err.Error()}).Error("Failed to read the settings of the Admin page")
		}
		for _, setting := range settings {
			if setting.Origin == service.SetOnPage {
				onPage[setting.Name] = setting.Value
			}
		}
	}
	for i := range answer.Settings {
		row := &answer.Settings[i]
		if value, set := onPage[row.Name]; set {
			row.Value, row.Origin, row.Variable = value, service.SetOnPage, ""
		}
		switch {
		case row.Name == "security.admin_api_key" && h.adminKeyChanged.Load():
			row.Value, row.Origin, row.Variable = "set", changedOnPage, ""
		// The metrics routes switch collection off and on while the server runs.
		case row.Name == "metrics.enabled" && h.MetricsHandler != nil && !h.MetricsHandler.Enabled():
			row.Value, row.Origin, row.Variable = "no", changedRunning, ""
		}
	}
	h.responseWriter().WriteSuccess(w, r, answer)
}

// usedValue is what the server takes for a setting. It differs from the configured value where the server puts
// its own there for nothing or a zero. What the connection pool then makes of a value is its own.
func usedValue(cfg *config.Config, name string) any {
	database := cfg.GetDatabaseConfig()
	defaults := middleware.DefaultSecurityConfig()
	cors := cfg.Security.CORS
	switch name {
	case "database.provider":
		return database.Provider
	case "database.path":
		if cfg.Database.DSN == "" && cfg.Database.Path == "" {
			return database.DSN // the server's own file
		}
	case "database.max_open_conns":
		return database.MaxOpenConns
	case "database.max_idle_conns":
		return database.MaxIdleConns
	case "database.conn_max_lifetime":
		return int(database.ConnMaxLifetime.Seconds())
	case "database.conn_max_idle_time":
		return int(database.ConnMaxIdleTime.Seconds())
	case "database.slow_query_time":
		return int(database.SlowQueryThreshold.Milliseconds())
	case "database.log_level":
		return database.LogLevel
	case "discovery.timeout":
		if cfg.Discovery.Timeout <= 0 {
			return 2 // as a search waits then
		}
	case "export.output_directory":
		if cfg.ExportRoot() == "" {
			return sync.DefaultExportRoot
		}
	case "security.cors.allowed_methods":
		if len(cors.AllowedMethods) == 0 {
			return defaults.CORSAllowedMethods
		}
	case "security.cors.allowed_headers":
		if len(cors.AllowedHeaders) == 0 {
			return defaults.CORSAllowedHeaders
		}
	case "security.cors.max_age":
		if cors.MaxAge <= 0 {
			return defaults.CORSMaxAge
		}
	}
	return cfg.Value(name)
}

// shownValue is the used value as the card shows it: without what can hold a secret, and without what another
// setting overrides.
func shownValue(cfg *config.Config, name string, used any) string {
	switch name {
	case "database.path":
		if cfg.Database.DSN == "" {
			return databaseAddress(cfg) // the path is the connection text then
		}
		if cfg.Database.Path != "" {
			return "not used: database.dsn is set"
		}
	case "database.dsn":
		if cfg.Database.DSN != "" {
			return databaseAddress(cfg)
		}
	case "export.output_directory":
		if cfg.Sync.ExportBaseDir != "" && cfg.Export.OutputDirectory != "" {
			return "not used: sync.export_base_dir is set"
		}
	case "router.url":
		return valueText(bareAddress(cfg.Router.URL))
	case "security.trusted_proxies":
		return valueText(each(cfg.Security.TrustedProxies, func(entry string) string {
			if security.InvalidTrustedProxies([]string{entry}) == nil {
				// The middleware drops the zone of an IPv6 address, which can hold any text.
				address, _, _ := strings.Cut(strings.TrimSpace(entry), "%")
				return address
			}
			return notShown
		}))
	case "security.cors.allowed_origins":
		if len(cfg.Security.CORS.AllowedOrigins) == 0 {
			return "not set" // what is allowed then depends on the kind of installation
		}
		return valueText(each(cfg.Security.CORS.AllowedOrigins, func(entry string) string {
			if entry == "*" || bareAddress(entry) == entry {
				return entry
			}
			return notShown
		}))
	}
	return valueText(used)
}

func databaseAddress(cfg *config.Config) string {
	if address, ok := cfg.GetDatabaseConfig().Address(); ok {
		return address
	}
	return notShown
}

// bareAddress is scheme and host of an address, without a login, path or parameter.
func bareAddress(written string) string {
	if written == "" {
		return ""
	}
	parsed, err := url.Parse(written)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return notShown
	}
	return parsed.Scheme + "://" + parsed.Host
}

func each(entries []string, show func(string) string) []string {
	shown := make([]string, len(entries))
	for i, entry := range entries {
		shown[i] = show(entry)
	}
	return shown
}

func valueText(value any) string {
	switch v := value.(type) {
	case bool:
		if v {
			return "yes"
		}
		return "no"
	case []string:
		if len(v) == 0 {
			return "none"
		}
		return strings.Join(v, ", ")
	case string:
		if v == "" {
			return "not set"
		}
		return v
	}
	return fmt.Sprint(value)
}
