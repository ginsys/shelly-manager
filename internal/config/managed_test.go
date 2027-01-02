package config

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func managedConfig(managed bool, admin, agent, metrics string) *Config {
	c := &Config{}
	c.Security.ManagedDeployment = managed
	c.Security.AdminAPIKey = admin
	c.Security.AgentAPIKey = agent
	c.Security.MetricsAPIKey = metrics
	c.Security.EncryptionKey = base64.StdEncoding.EncodeToString([]byte("made-up-key-of-32-bytes-for-test"))
	return c
}

func withoutEncryptionKey(c *Config, key string) *Config {
	c.Security.EncryptionKey = key
	return c
}

func withoutAdminAuth(c *Config) *Config {
	c.Security.AdminAuth = AdminAuthNone
	return c
}

// The whole message: a person who mislaid their key must not read only "make a new one".
const noEncryptionKey = "No encryption key. Set SHELLY_SECURITY_ENCRYPTION_KEY or SHELLY_SECURITY_ENCRYPTION_KEY_FILE. " +
	"If this server had a key before, set that one. If not, make a new one (openssl rand -base64 32) and keep a copy of it outside this server."

func TestValidateManagedDeployment(t *testing.T) {
	for name, c := range map[string]struct {
		config   *Config
		testMode string
		want     []string // empty: the start goes on
	}{
		"not managed, no key":            {config: managedConfig(false, "", "", "")},
		"not managed, test mode":         {config: managedConfig(false, "", "", ""), testMode: "true"},
		"managed with a key":             {config: managedConfig(true, "admin", "agent", "scrape")},
		"managed without metrics key":    {config: managedConfig(true, "admin", "", "")},
		"managed without admin key":      {config: managedConfig(true, "", "", ""), want: []string{"security.managed_deployment", "security.admin_api_key"}},
		"managed with a blank admin key": {config: managedConfig(true, " \n", "", ""), want: []string{"security.managed_deployment", "security.admin_api_key"}},
		"managed admin key with a carriage return": {config: managedConfig(true, "k3y-admin\r", "", ""),
			want: []string{"security.managed_deployment", "security.admin_api_key"}},
		"managed admin key of two lines": {config: managedConfig(true, "k3y-first\nk3y-second", "", ""),
			want: []string{"security.managed_deployment", "security.admin_api_key"}},
		"not managed, admin key with a carriage return": {config: managedConfig(false, "k3y-admin\r", "", "")},
		"managed in test mode": {config: managedConfig(true, "admin", "", ""), testMode: "true",
			want: []string{"security.managed_deployment", "SHELLY_SECURITY_VALIDATION_TEST_MODE"}},
		"blank metrics key":                  {config: managedConfig(false, "", "", " \n"), want: []string{"security.metrics_api_key"}},
		"blank metrics key, managed":         {config: managedConfig(true, "admin", "", "  "), want: []string{"security.metrics_api_key"}},
		"metrics key with a carriage return": {config: managedConfig(false, "", "", "k3y-scrape\r"), want: []string{"security.metrics_api_key"}},
		"metrics key with a leading blank":   {config: managedConfig(false, "", "", " k3y-scrape"), want: []string{"security.metrics_api_key"}},
		"metrics key of two lines":           {config: managedConfig(false, "", "", "k3y-first\nk3y-second"), want: []string{"security.metrics_api_key"}},
		"metrics key is the admin key":       {config: managedConfig(false, "k3y-shared", "", "k3y-shared"), want: []string{"security.metrics_api_key", "security.admin_api_key"}},
		"metrics key is the agent key":       {config: managedConfig(false, "k3y-admin", "k3y-shared", "k3y-shared"), want: []string{"security.metrics_api_key", "security.agent_api_key"}},
		"no metrics key and no agent key":    {config: managedConfig(false, "admin", "", "")},
		"metrics key without any other key":  {config: managedConfig(false, "", "", "scrape")},
		"admin equals agent, as it did work": {config: managedConfig(false, "same", "same", "")},
		"managed without an encryption key": {config: withoutEncryptionKey(managedConfig(true, "admin", "", ""), ""),
			want: []string{noEncryptionKey}},
		"managed with a blank encryption key": {config: withoutEncryptionKey(managedConfig(true, "admin", "", ""), " \n"),
			want: []string{noEncryptionKey}},
		"managed without any key, no admin auth": {config: withoutAdminAuth(withoutEncryptionKey(managedConfig(true, "", "", ""), "")),
			want: []string{noEncryptionKey}},
		"not managed, no encryption key": {config: withoutEncryptionKey(managedConfig(false, "admin", "", ""), "")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SHELLY_SECURITY_VALIDATION_TEST_MODE", c.testMode)
			err := c.config.ValidateManagedDeployment()
			checkRefusal(t, err, c.want, "k3y-")
		})
	}
}

// checkRefusal wants no error when want is empty, else an error that names each of want and none of never.
func checkRefusal(t *testing.T, err error, want []string, never ...string) {
	t.Helper()
	if len(want) == 0 {
		if err != nil {
			t.Fatalf("refused: %v", err)
		}
		return
	}
	if err == nil {
		t.Fatalf("accepted, want a refusal that names %v", want)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error %q does not name %q", err, w)
		}
	}
	for _, n := range never {
		if strings.Contains(err.Error(), n) {
			t.Errorf("error %q quotes a key", err)
		}
	}
}

func TestLoad_ManagedDeploymentFromTheEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shelly-manager.yaml")
	if err := os.WriteFile(path, []byte("server:\n  port: 8080\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for value, want := range map[string]bool{"": false, "false": false, "true": true} {
		t.Setenv("SHELLY_SECURITY_MANAGED_DEPLOYMENT", value)
		t.Setenv("SHELLY_SECURITY_METRICS_API_KEY", "scrape")
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("%q: %v", value, err)
		}
		if cfg.Security.ManagedDeployment != want || cfg.Security.MetricsAPIKey != "scrape" {
			t.Errorf("%q: managed=%t metrics key=%q", value, cfg.Security.ManagedDeployment, cfg.Security.MetricsAPIKey)
		}
	}

	// A value that is no bool never reads as off.
	t.Setenv("SHELLY_SECURITY_MANAGED_DEPLOYMENT", "yes")
	if _, err := Load(path); err == nil {
		t.Error(`"yes" loaded`)
	}
}

func TestGetDatabaseConfig_ManagedRequiresSupportedMySQL(t *testing.T) {
	for _, managed := range []bool{false, true} {
		if got := managedConfig(managed, "", "", "").GetDatabaseConfig().RequireSupportedMySQL; got != managed {
			t.Errorf("managed=%t: RequireSupportedMySQL=%t", managed, got)
		}
	}
}
