package secrets

import (
	"fmt"
	"os"
	"strings"

	"github.com/ginsys/shelly-manager/internal/config"
)

// ApplyToConfig overrides sensitive config fields using env/file-based secrets.
// This preserves existing config values unless a corresponding env or *_FILE
// variable is provided.
//
// It returns the first error and stops: a *_FILE variable that names a file the
// process cannot read. The config may then be partly updated, so the caller must
// not run on it (an empty admin key leaves every guarded route open).
//
// Supported keys (env or env_FILE):
// - SHELLY_NOTIFICATIONS_EMAIL_SMTP_PASSWORD
// - SHELLY_SECURITY_ADMIN_API_KEY (protects sensitive endpoints and WS)
// - SHELLY_SECURITY_AGENT_API_KEY (the manager's key for the provisioner agent routes)
// - SHELLY_SECURITY_METRICS_API_KEY (opens the Prometheus address, nothing else)
// - SHELLY_API_KEY (used by provisioner agent config)
// - SHELLY_PROVISIONING_AGENT_SEED (the provisioner agent's signing seed; the manager reads it and uses it nowhere)
// - SHELLY_ROUTER_API_KEY and SHELLY_ROUTER_API_SECRET (the OPNsense router whose reservations are read)
//
// Note: Viper already supports direct env overrides (SHELLY_*). This function
// adds the common *_FILE convention and centralizes sensitive-field handling.
func ApplyToConfig(cfg *config.Config) error {
	if cfg == nil {
		return nil
	}

	for _, s := range []struct {
		target *string
		key    string
	}{
		{&cfg.Notifications.Email.SMTPPassword, "SHELLY_NOTIFICATIONS_EMAIL_SMTP_PASSWORD"},
		{&cfg.Security.AdminAPIKey, "SHELLY_SECURITY_ADMIN_API_KEY"},
		{&cfg.Security.AgentAPIKey, "SHELLY_SECURITY_AGENT_API_KEY"},
		{&cfg.API.Key, "SHELLY_API_KEY"},
		{&cfg.Provisioning.AgentSeed, "SHELLY_PROVISIONING_AGENT_SEED"},
		{&cfg.Router.APIKey, "SHELLY_ROUTER_API_KEY"},
		{&cfg.Router.APISecret, "SHELLY_ROUTER_API_SECRET"},
	} {
		v, err := OverrideIfPresent(*s.target, s.key)
		if err != nil {
			return err
		}
		*s.target = v
	}
	return applyMetricsKey(&cfg.Security.MetricsAPIKey, "SHELLY_SECURITY_METRICS_API_KEY")
}

// applyMetricsKey resolves the metrics key from its variable or its file. Unlike Get, it does not read a
// file of blanks or line ends as not set, which could leave the address open: the content is kept, over a
// key from the config file too, and config.ValidateManagedDeployment refuses it. The file is read once, so
// that a change under the reader cannot split the decision. An empty file is no key.
func applyMetricsKey(target *string, envKey string) error {
	if v := os.Getenv(envKey); v != "" {
		*target = v
		return nil
	}
	path := os.Getenv(envKey + "_FILE")
	if path == "" {
		return nil
	}
	content, err := os.ReadFile(path) // #nosec G304 -- the operator names the file
	if err != nil {
		return fmt.Errorf("%s_FILE: %w", envKey, err)
	}
	key := strings.TrimRight(string(content), "\n") // as Get trims a key file
	if strings.TrimSpace(key) == "" {
		key = string(content)
	}
	if key != "" {
		*target = key
	}
	return nil
}
