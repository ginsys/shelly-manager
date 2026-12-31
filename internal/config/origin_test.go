package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOrigins(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.yaml")
	text := "server:\n  port: 8099\n  host: 192.0.2.10\nlogging:\n  level: debug\n  format:\n" +
		"notifications:\n  email:\n    smtp_host: \"\"\ndatabase:\n  options:\n    journal_mode: WAL\n    synchronous: FULL\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELLY_LOGGING_LEVEL", "warn")
	t.Setenv("SHELLY_DISCOVERY_NETWORKS", "192.0.2.0/24,198.51.100.0/24")
	t.Setenv("SHELLY_SERVER_HOST", "")
	t.Setenv("SHELLY_DATABASE_OPTIONS_JOURNAL_MODE", "DELETE")
	t.Setenv("SHELLY_DATABASE_OPTIONS_SYNCHRONOUS", "NORMAL")

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]Origin{
		"server.port":        {Kind: FromFile},
		"server.host":        {Kind: FromFile}, // the empty variable is not read
		"logging.level":      {Kind: FromVariable, Variable: "SHELLY_LOGGING_LEVEL"},
		"logging.format":     {Kind: FromDefault}, // written with no value
		"logging.output":     {Kind: FromDefault},
		"discovery.networks": {Kind: FromVariable, Variable: "SHELLY_DISCOVERY_NETWORKS"},

		"notifications.email.smtp_host": {Kind: FromFile}, // "" written is given
		"notifications.email.smtp_port": {Kind: FromDefault},
	} {
		if got := cfg.Origin(key); got != want {
			t.Errorf("Origin(%q) = %+v, want %+v", key, got, want)
		}
	}
	if cfg.SettingsFile() != path {
		t.Errorf("SettingsFile() = %q, want %q", cfg.SettingsFile(), path)
	}
	if got := cfg.Value("server.port"); got != 8099 {
		t.Errorf("Value(server.port) = %v", got)
	}
	if !cfg.Origin("server.port").Fixed() || cfg.Origin("logging.output").Fixed() {
		t.Error("Fixed() is true for a given value and false for a default")
	}

	// Several variables are named together, in the same order at every start.
	want := Origin{Kind: FromVariable, Variable: "SHELLY_DATABASE_OPTIONS_JOURNAL_MODE, SHELLY_DATABASE_OPTIONS_SYNCHRONOUS"}
	for range 50 {
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.Origin("database.options"); got != want {
			t.Fatalf("Origin(database.options) = %+v, want %+v (loaded %v)", got, want, cfg.Database.Options)
		}
	}
}
