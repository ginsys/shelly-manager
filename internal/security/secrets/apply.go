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
// - SHELLY_SECURITY_ENCRYPTION_KEY and SHELLY_SECURITY_ENCRYPTION_KEY_OLD (the key of the stored secrets and the one it replaces)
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
	if err := apply(cfg, ""); err != nil {
		return err
	}
	from, err := applyMetricsKey(&cfg.Security.MetricsAPIKey, "SHELLY_SECURITY_METRICS_API_KEY")
	if from != "" {
		record(cfg, "security.metrics_api_key", "SHELLY_SECURITY_METRICS_API_KEY", from)
	}
	return err
}

// ApplyEncryptionKeys is ApplyToConfig for the two encryption keys alone, for a command that has to
// work where another secret cannot be read.
func ApplyEncryptionKeys(cfg *config.Config) error {
	return apply(cfg, "SHELLY_SECURITY_ENCRYPTION_KEY")
}

// apply overrides the fields whose variable starts with prefix.
func apply(cfg *config.Config, prefix string) error {
	for _, s := range []struct {
		target  *string
		key     string
		setting string
	}{
		{&cfg.Notifications.Email.SMTPPassword, "SHELLY_NOTIFICATIONS_EMAIL_SMTP_PASSWORD", "notifications.email.smtp_password"},
		{&cfg.Security.AdminAPIKey, "SHELLY_SECURITY_ADMIN_API_KEY", "security.admin_api_key"},
		{&cfg.Security.AgentAPIKey, "SHELLY_SECURITY_AGENT_API_KEY", "security.agent_api_key"},
		{&cfg.Security.EncryptionKey, "SHELLY_SECURITY_ENCRYPTION_KEY", "security.encryption_key"},
		{&cfg.Security.EncryptionKeyOld, "SHELLY_SECURITY_ENCRYPTION_KEY_OLD", "security.encryption_key_old"},
		{&cfg.API.Key, "SHELLY_API_KEY", "api.key"},
		{&cfg.Provisioning.AgentSeed, "SHELLY_PROVISIONING_AGENT_SEED", "provisioning.agent_seed"},
		{&cfg.Router.APIKey, "SHELLY_ROUTER_API_KEY", "router.api_key"},
		{&cfg.Router.APISecret, "SHELLY_ROUTER_API_SECRET", "router.api_secret"},
	} {
		if !strings.HasPrefix(s.key, prefix) {
			continue
		}
		v, from, err := lookup(s.key)
		if err != nil {
			return err
		}
		if from != "" {
			*s.target = v
			record(cfg, s.setting, s.key, from)
		}
	}
	return nil
}

// record notes on the config which variable gave a secret: envKey itself or its _FILE form.
func record(cfg *config.Config, setting, envKey, from string) {
	kind := config.FromVariable
	if from != envKey {
		kind = config.FromSecretFile
	}
	cfg.SetOrigin(setting, config.Origin{Kind: kind, Variable: from})
}

// applyMetricsKey resolves the metrics key from its variable or its file. Unlike Get, it does not read a
// file of blanks or line ends as not set, which could leave the address open: the content is kept, over a
// key from the config file too, and config.ValidateManagedDeployment refuses it. The file is read once, so
// that a change under the reader cannot split the decision. An empty file is no key. from is the variable
// that gave the key, or "".
func applyMetricsKey(target *string, envKey string) (from string, err error) {
	if v := os.Getenv(envKey); v != "" {
		*target = v
		return envKey, nil
	}
	path := os.Getenv(envKey + "_FILE")
	if path == "" {
		return "", nil
	}
	content, err := os.ReadFile(path) // #nosec G304 -- the operator names the file
	if err != nil {
		return "", fmt.Errorf("%s_FILE: %w", envKey, err)
	}
	key := strings.TrimRight(string(content), "\n") // as Get trims a key file
	if strings.TrimSpace(key) == "" {
		key = string(content)
	}
	if key == "" {
		return "", nil
	}
	*target = key
	return envKey + "_FILE", nil
}
