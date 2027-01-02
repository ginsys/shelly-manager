package main

import (
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/deploytest"
	"github.com/ginsys/shelly-manager/internal/security/secrets"
)

// The tests here give the server the settings file and the environment names that deploy/kubernetes
// renders, so a name or a value the server does not read fails.

const settingsFile = "shelly-manager.yaml"

// encryptionKey is a made-up key, the stand-in for the entry "encryption-key": the server takes only a real one.
var encryptionKey = base64.StdEncoding.EncodeToString([]byte("made-up-key-of-32-bytes-for-test"))

// variable is one entry of a container's env, with a stand-in for a Secret value: "test-<secret>-<key>". The
// Secrets of these tests hold no old encryption key, so that entry gives no variable.
func variable(entry deploytest.Object) (string, bool) {
	name, _ := entry.Get("name").(string)
	value, _ := entry.Get("value").(string)
	if secret, ok := entry.Get("valueFrom", "secretKeyRef", "name").(string); ok {
		switch key, _ := entry.Get("valueFrom", "secretKeyRef", "key").(string); key {
		case "encryption-key":
			value = encryptionKey
		case "encryption-key-old":
			return "", false
		default:
			value = "test-" + secret + "-" + key
		}
	}
	return name + "=" + value, true
}

// renderedSettings is the settings file of a rendered installation, and its container's environment.
func renderedSettings(t *testing.T, params map[string]any) (map[string]any, []string) {
	t.Helper()
	r := deploytest.Render(t, params)
	cm := r.Find("ConfigMap", "")
	require.NotNil(t, cm)
	data, _ := cm.Get("data", settingsFile).(string)
	var settings map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(data), &settings))

	dep := r.Find("Deployment", "shelly-manager")
	require.NotNil(t, dep)
	args, _ := dep.Get("spec", "template", "spec", "containers", 0, "args").([]any)
	require.Equal(t, []any{"server", "--config=/etc/shelly-manager/" + settingsFile}, args)

	var env []string
	entries, _ := dep.Get("spec", "template", "spec", "containers", 0, "env").([]any)
	for _, e := range entries {
		if v, ok := variable(deploytest.Object(e.(map[string]any))); ok {
			env = append(env, v)
		}
	}
	return settings, env
}

// section returns a top-level section of the settings file, adding it when it is not there.
func section(settings map[string]any, name string) map[string]any {
	s, ok := settings[name].(map[string]any)
	if !ok {
		s = map[string]any{}
		settings[name] = s
	}
	return s
}

func writeSettings(t *testing.T, dir string, settings map[string]any) string {
	t.Helper()
	data, err := yaml.Marshal(settings)
	require.NoError(t, err)
	path := filepath.Join(dir, settingsFile)
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}

// cleanEnv is the caller's environment without its SHELLY_ variables, then env.
func cleanEnv(env []string) []string {
	var out []string
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "SHELLY_") {
			out = append(out, v)
		}
	}
	return append(append(out, noSearchByItself), env...)
}

func loadRendered(t *testing.T, params map[string]any) *config.Config {
	t.Helper()
	settings, env := renderedSettings(t, params)
	for _, v := range os.Environ() {
		if name, _, _ := strings.Cut(v, "="); strings.HasPrefix(name, "SHELLY_") {
			t.Setenv(name, "")
			require.NoError(t, os.Unsetenv(name))
		}
	}
	for _, v := range env {
		name, value, _ := strings.Cut(v, "=")
		t.Setenv(name, value)
	}
	loaded, err := config.Load(writeSettings(t, t.TempDir(), settings))
	require.NoError(t, err)
	// As the server does after loading (initApp).
	require.NoError(t, secrets.ApplyToConfig(loaded))
	return loaded
}

var kubernetesParams = map[string]any{
	"adminKeySecret":      "keys",
	"encryptionKeySecret": "encryption",
	"hostname":            "shelly.example.org",
	"discovery":           map[string]any{"networks": []any{"192.168.1.0/24", "10.20.0.0/16"}},
	"metrics":             map[string]any{"keySecret": "metrics"},
	"settings": map[string]any{
		"discovery": map[string]any{"timeout": 7},
		"logging":   map[string]any{"level": "debug"},
	},
}

const (
	adminKey   = "test-keys-admin-api-key"
	metricsKey = "test-metrics-metrics-api-key"
)

// The server starts with the rendered SQLite settings, takes the values over, and refuses what a
// managed installation must refuse.
func TestKubernetesSettings_ServerStartsAndRefuses(t *testing.T) {
	settings, env := renderedSettings(t, kubernetesParams)

	// As rendered: what the pod gets.
	assert.Equal(t, []any{"192.168.1.0/24", "10.20.0.0/16"}, section(settings, "discovery")["networks"])
	assert.Equal(t, 7, section(settings, "discovery")["timeout"])
	assert.Equal(t, false, section(settings, "discovery")["enable_mdns"])
	assert.Equal(t, 8080, section(settings, "server")["port"])
	assert.Equal(t, "/data/shelly.db", section(settings, "database")["dsn"])
	assert.Equal(t, "/data/exports", section(settings, "sync")["export_base_dir"])

	// For a test on this computer: loopback, a temporary directory, and no discovery.
	dir := t.TempDir()
	addr := freeAddr(t)
	_, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	number, err := strconv.Atoi(port)
	require.NoError(t, err)
	section(settings, "server")["host"] = "127.0.0.1"
	section(settings, "server")["port"] = number
	section(settings, "database")["dsn"] = filepath.Join(dir, "shelly.db")
	section(settings, "sync")["export_base_dir"] = filepath.Join(dir, "exports")
	discovery := section(settings, "discovery")
	discovery["enable_mdns"], discovery["networks"] = false, []any{}
	path := writeSettings(t, dir, settings)
	binary := buildTestBinary(t)

	command := func(env []string) (*exec.Cmd, *lockedBuffer) {
		cmd := exec.Command(binary, "server", "--config="+path)
		cmd.Dir, cmd.Env = dir, cleanEnv(env)
		output := &lockedBuffer{}
		cmd.Stdout, cmd.Stderr = output, output
		return cmd, output
	}

	t.Run("no admin key", func(t *testing.T) {
		var without []string
		for _, v := range env {
			if !strings.HasPrefix(v, "SHELLY_SECURITY_ADMIN_API_KEY") {
				without = append(without, v)
			}
		}
		require.Less(t, len(without), len(env), "the pod gets no admin key variable")
		cmd, output := command(without)
		require.NoError(t, cmd.Start())
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			require.Error(t, err)
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("the server ran without an admin key: %v", <-done)
		}
		assert.Contains(t, output.String(), "security.admin_api_key")
	})

	cmd, output := command(env)
	startProcess(t, cmd, output).waitListens(t, addr, 30*time.Second)

	client := &http.Client{Timeout: 10 * time.Second}
	call := func(method, url, key, origin string) (int, string, http.Header) {
		t.Helper()
		req, err := http.NewRequest(method, "http://"+addr+url, nil)
		require.NoError(t, err)
		req.Header.Set("User-Agent", "Mozilla/5.0")
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(body), resp.Header
	}

	for _, probe := range []string{"/livez", "/readyz"} {
		status, body, _ := call("GET", probe, "", "")
		assert.Equal(t, http.StatusOK, status, "%s: %s", probe, body)
	}

	status, _, _ := call("GET", "/api/v1/devices", "", "")
	assert.Equal(t, http.StatusUnauthorized, status, "without the admin key")
	status, body, _ := call("GET", "/api/v1/devices", adminKey, "")
	assert.Equal(t, http.StatusOK, status, body)

	for _, url := range []string{"/api/v1/admin/rotate-admin-key", "/api/v1/metrics/disable"} {
		status, body, _ = call("POST", url, adminKey, "")
		assert.Equal(t, http.StatusForbidden, status, "%s: %s", url, body)
		assert.Contains(t, body, "MANAGED_DEPLOYMENT", url)
	}

	for key, want := range map[string]int{"": http.StatusUnauthorized, adminKey: http.StatusUnauthorized, metricsKey: http.StatusOK} {
		status, _, _ = call("GET", "/api/v1/metrics/prometheus", key, "")
		assert.Equal(t, want, status, "Prometheus address with key %q", key)
	}

	_, _, header := call("GET", "/api/v1/devices", adminKey, "https://shelly.example.org")
	assert.Equal(t, "https://shelly.example.org", header.Get("Access-Control-Allow-Origin"))
	_, _, header = call("GET", "/api/v1/devices", adminKey, "https://elsewhere.example.org")
	assert.Empty(t, header.Get("Access-Control-Allow-Origin"), "a foreign origin")

	assert.Contains(t, output.String(), "level=DEBUG", "logging.level debug was not taken over")
}

// Every Secret the pod gets as a variable reaches the setting it is for.
func TestKubernetesSettings_SecretsReachTheServer(t *testing.T) {
	loaded := loadRendered(t, map[string]any{
		"adminKeySecret":      "keys",
		"encryptionKeySecret": "encryption",
		"agentKeySecret":      "agents",
		"smtpSecret":          "mail",
		"metrics":             map[string]any{"keySecret": "metrics"},
		"discovery":           map[string]any{"networks": []any{"192.168.1.0/24"}},
		"routerSecret":        "router",
		"settings": map[string]any{"router": map[string]any{
			// what the server takes besides a plain name: the scheme in capitals, an IPv6 address, a port
			"url": "HTTPS://[2001:db8::1]:8443", "network": "192.0.2.0/24", "range_start": "192.0.2.10", "range_end": "192.0.2.20",
		}},
	})
	assert.Equal(t, config.RouterConfig{
		URL: "HTTPS://[2001:db8::1]:8443", Network: "192.0.2.0/24", RangeStart: "192.0.2.10", RangeEnd: "192.0.2.20",
		APIKey: "test-router-api-key", APISecret: "test-router-api-secret", CAFile: "/etc/shelly-router-ca/ca.crt",
	}, loaded.Router)
	assert.Equal(t, adminKey, loaded.Security.AdminAPIKey)
	assert.Equal(t, "test-agents-agent-api-key", loaded.Security.AgentAPIKey)
	assert.Equal(t, metricsKey, loaded.Security.MetricsAPIKey)
	assert.Equal(t, "test-mail-password", loaded.Notifications.Email.SMTPPassword)
	assert.Equal(t, encryptionKey, loaded.Security.EncryptionKey)
}

// The PostgreSQL and MySQL settings are read by the server's own configuration code; no database runs.
func TestKubernetesSettings_Databases(t *testing.T) {
	params := func(database map[string]any) map[string]any {
		return map[string]any{
			"adminKeySecret":      "keys",
			"encryptionKeySecret": "encryption",
			"discovery":           map[string]any{"networks": []any{"192.168.1.0/24"}},
			"database":            database,
		}
	}
	check := func(t *testing.T, loaded *config.Config) {
		t.Helper()
		assert.True(t, loaded.Security.ManagedDeployment)
		assert.Equal(t, config.EnrolmentStrict, loaded.Security.AgentEnrolment)
		assert.Equal(t, []string{"192.168.1.0/24"}, loaded.Discovery.Networks)
		require.NoError(t, loaded.ValidateManagedDeployment())
		require.NoError(t, loaded.ValidateDatabaseConfig())
	}

	t.Run("external PostgreSQL", func(t *testing.T) {
		p := params(map[string]any{"type": "postgresql", "host": "pg.example.org", "passwordSecret": "pg", "maxOpenConns": 4})
		p["caBundleSecret"] = "pg-ca"
		loaded := loadRendered(t, p)
		check(t, loaded)
		assert.Equal(t, "postgresql", loaded.Database.Provider)
		assert.Equal(t, "postgresql://pg.example.org:5432/shelly", loaded.Database.DSN)
		assert.Equal(t, "shelly", loaded.Database.Username)
		assert.Equal(t, "test-pg-password", loaded.Database.Password)
		assert.Equal(t, 4, loaded.Database.MaxOpenConns)
		assert.Equal(t, "verify-full", loaded.Database.Options["sslmode"])
		assert.Equal(t, "/etc/shelly-database-ca/ca.crt", loaded.Database.Options["sslrootcert"])
	})
	t.Run("created PostgreSQL", func(t *testing.T) {
		loaded := loadRendered(t, params(map[string]any{"type": "postgresql", "provisioning": "in-cluster"}))
		check(t, loaded)
		assert.Equal(t, "postgresql://shelly-manager-db-rw:5432/shelly", loaded.Database.DSN)
		assert.Equal(t, "test-shelly-manager-db-app-username", loaded.Database.Username)
		assert.Equal(t, "test-shelly-manager-db-app-password", loaded.Database.Password)
		assert.Equal(t, 8, loaded.Database.MaxOpenConns)
		assert.Equal(t, "/etc/shelly-database-ca/ca.crt", loaded.Database.Options["sslrootcert"])
	})
	t.Run("MySQL", func(t *testing.T) {
		loaded := loadRendered(t, params(map[string]any{"type": "mysql", "dsnSecret": "mysql"}))
		check(t, loaded)
		assert.Equal(t, "mysql", loaded.Database.Provider)
		assert.Equal(t, "test-mysql-dsn", loaded.Database.DSN)
	})
}
