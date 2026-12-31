package config

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The options with a default, and for each a value that is not the default.
var optionCases = []struct{ name, normal, other string }{
	{"foreign_keys", "true", "false"},
	{"journal_mode", "WAL", "DELETE"},
	{"synchronous", "NORMAL", "FULL"},
	{"cache_size", "-64000", "-2000"},
	{"busy_timeout", "5000", "100"},
}

// A variable and the file once gave a random winner, so one load proves nothing.
const loads = 200

func defaultOptions() map[string]string {
	options := map[string]string{}
	for _, o := range optionCases {
		options[o.name] = o.normal
	}
	return options
}

func optionVariable(name string) string { return "SHELLY_DATABASE_OPTIONS_" + strings.ToUpper(name) }

func settingsWith(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// checkLoads loads the file n times and wants these options, from this origin, every time.
func checkLoads(t *testing.T, path string, n int, want map[string]string, origin Origin) {
	t.Helper()
	for i := range n {
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(cfg.Database.Options, want) {
			t.Fatalf("load %d: options = %v, want %v", i, cfg.Database.Options, want)
		}
		if got := cfg.Origin("database.options"); got != origin {
			t.Fatalf("load %d: Origin(database.options) = %+v, want %+v", i, got, origin)
		}
	}
}

func TestDatabaseOptionVariableWinsAtEveryLoad(t *testing.T) {
	text := "database:\n  options:\n"
	for _, o := range optionCases {
		text += "    " + o.name + ": \"" + o.normal + "\"\n"
	}
	for _, o := range optionCases {
		t.Run(o.name, func(t *testing.T) {
			t.Setenv(optionVariable(o.name), o.other)
			want := defaultOptions()
			want[o.name] = o.other
			checkLoads(t, settingsWith(t, text), loads, want, Origin{Kind: FromVariable, Variable: optionVariable(o.name)})
		})
	}
}

func TestDatabaseOptionVariableForAnOptionNotInTheFile(t *testing.T) {
	for _, o := range optionCases {
		another := "synchronous: NORMAL"
		if o.name == "synchronous" {
			another = "journal_mode: WAL"
		}
		for file, text := range map[string]string{
			"no options":     "server:\n  port: 8099\n",
			"another option": "database:\n  options:\n    " + another + "\n",
		} {
			t.Run(o.name+", "+file, func(t *testing.T) {
				t.Setenv(optionVariable(o.name), o.other)
				want := defaultOptions()
				want[o.name] = o.other
				checkLoads(t, settingsWith(t, text), 1, want, Origin{Kind: FromVariable, Variable: optionVariable(o.name)})
			})
		}
	}
}

func TestDatabaseOptionsKeepTheOtherDefaults(t *testing.T) {
	t.Run("one option in the file", func(t *testing.T) {
		want := defaultOptions()
		want["synchronous"] = "FULL"
		checkLoads(t, settingsWith(t, "database:\n  options:\n    synchronous: FULL\n"), 1, want, Origin{Kind: FromFile})
	})
	t.Run("no file value and no variable", func(t *testing.T) {
		checkLoads(t, settingsWith(t, "server:\n  port: 8099\n"), 1, defaultOptions(), Origin{Kind: FromDefault})
	})
}

// An option without a default, such as sslmode, is read from a variable only when the file names it.
func TestDatabaseOptionWithoutADefault(t *testing.T) {
	t.Setenv(optionVariable("sslmode"), "disable")
	t.Run("in the file", func(t *testing.T) {
		want := defaultOptions()
		want["sslmode"] = "disable"
		checkLoads(t, settingsWith(t, "database:\n  options:\n    sslmode: require\n"), loads, want,
			Origin{Kind: FromVariable, Variable: optionVariable("sslmode")})
	})
	t.Run("not in the file", func(t *testing.T) {
		checkLoads(t, settingsWith(t, "server:\n  port: 8099\n"), 1, defaultOptions(), Origin{Kind: FromDefault})
	})
}

// "options:" with nothing under it hides the variables of single options from the loader, so none of them may be named
// as the origin.
func TestDatabaseOptionsWrittenEmptyNameNoVariable(t *testing.T) {
	t.Setenv(optionVariable("journal_mode"), "DELETE")
	checkLoads(t, settingsWith(t, "database:\n  options:\n"), 1, defaultOptions(), Origin{Kind: FromDefault})
}

// A dotted key beside a null section is merged in a random order, so a variable can still lose there. The origin
// names it only where its value arrived.
func TestDatabaseOptionsOriginFollowsTheLoadedValue(t *testing.T) {
	t.Setenv(optionVariable("journal_mode"), "DELETE")
	path := settingsWith(t, "database:\n  options: null\n  options.journal_mode: WAL\n")
	for i := range loads {
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		arrived := cfg.Database.Options["journal_mode"] == "DELETE"
		if got := cfg.Origin("database.options"); (got.Kind == FromVariable) != arrived {
			t.Fatalf("load %d: Origin(database.options) = %+v, options = %v", i, got, cfg.Database.Options)
		}
	}
}

// One variable for all options was never read. Ignored, it would drop every option of the file, sslmode included.
func TestDatabaseOptionsInOneVariableAreRefused(t *testing.T) {
	t.Setenv("SHELLY_DATABASE_OPTIONS", "journal_mode=MEMORY")
	for name, text := range map[string]string{
		"options in the file": "database:\n  options:\n    sslmode: verify-full\n",
		"no options":          "server:\n  port: 8099\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(settingsWith(t, text)); !errors.Is(err, errNotValid) {
				t.Fatalf("Load = %v, want the refusal", err)
			}
		})
	}
}
