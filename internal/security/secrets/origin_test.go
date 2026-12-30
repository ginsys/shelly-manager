package secrets

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ginsys/shelly-manager/internal/config"
)

func TestApplyToConfig_RecordsWhereEachSecretCameFrom(t *testing.T) {
	dir := t.TempDir()
	file := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// A variable, a _FILE, both, an empty file over a value of the settings file, a metrics file of blanks.
	t.Setenv("SHELLY_SECURITY_ADMIN_API_KEY", "made-up-admin")
	t.Setenv("SHELLY_ROUTER_API_KEY_FILE", file("router-key", "made-up-router\n"))
	t.Setenv("SHELLY_ROUTER_API_SECRET", "made-up-direct")
	t.Setenv("SHELLY_ROUTER_API_SECRET_FILE", file("router-secret", "made-up-from-file"))
	t.Setenv("SHELLY_API_KEY_FILE", file("empty", "\n"))
	t.Setenv("SHELLY_SECURITY_METRICS_API_KEY_FILE", file("blank", "  "))

	cfg := &config.Config{}
	cfg.API.Key = "from-the-settings-file"
	cfg.SetOrigin("api.key", config.Origin{Kind: config.FromFile})
	if err := ApplyToConfig(cfg); err != nil {
		t.Fatal(err)
	}
	for setting, want := range map[string]config.Origin{
		"security.admin_api_key":   {Kind: config.FromVariable, Variable: "SHELLY_SECURITY_ADMIN_API_KEY"},
		"router.api_key":           {Kind: config.FromSecretFile, Variable: "SHELLY_ROUTER_API_KEY_FILE"},
		"router.api_secret":        {Kind: config.FromVariable, Variable: "SHELLY_ROUTER_API_SECRET"},
		"api.key":                  {Kind: config.FromFile},
		"security.metrics_api_key": {Kind: config.FromSecretFile, Variable: "SHELLY_SECURITY_METRICS_API_KEY_FILE"},
		"security.agent_api_key":   {Kind: config.FromDefault},
	} {
		if got := cfg.Origin(setting); got != want {
			t.Errorf("Origin(%q) = %+v, want %+v", setting, got, want)
		}
	}
}
