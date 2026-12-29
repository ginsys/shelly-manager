package main

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/security/secrets"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// oldSettings is a configuration file from before ginsys/shelly-manager#986. Every line marked removed
// holds a setting that is gone.
const oldSettings = `server:
  host: 127.0.0.1
  port: PORT
  log_level: debug # removed
logging:
  level: info
  format: text
  output: stderr
database:
  path: DBPATH
discovery:
  enabled: false # removed
  networks: []
  enable_mdns: false
  interval: 60 # removed
  enable_ssdp: false # removed
  concurrent_scans: 1 # removed
provisioning:
  provision_interval: 300
  cloud_enabled: true # removed
  mqtt_enabled: true # removed
  mqtt_server: mqtt.example.com # removed
  device_name_pattern: old # removed
  auto_provision: true # removed
dhcp: # removed
  network: 192.0.2.0/24 # removed
  start_ip: 192.0.2.10 # removed
  end_ip: 192.0.2.20 # removed
  auto_reserve: true # removed
opnsense: # removed
  enabled: true # removed
  host: fw.example.com # removed
  port: 443 # removed
  api_key: old # removed
  api_secret: old # removed
  auto_apply: true # removed
main_app: # removed
  url: http://example.com # removed
  api_key: old # removed
  enabled: true # removed
api:
  url: ""
  timeout: 10 # removed
  retry_attempts: 1 # removed
  retry_delay: 1 # removed
notifications:
  enabled: false # removed
  email:
    smtp_port: 587
    tls: false # removed
  webhooks: # removed
    - url: http://example.com # removed
      secret: old # removed
      headers: {a: b} # removed
  thresholds: # removed
    critical_drift_count: 1 # removed
    warning_drift_count: 1 # removed
    max_per_hour: 1 # removed
resolution: # removed
  auto_fix_enabled: true # removed
  safe_mode: false # removed
  approval_required: false # removed
  auto_fix_categories: [network] # removed
  excluded_paths: [/x] # removed
metrics:
  enabled: false
  prometheus_enabled: false # removed
  prometheus_port: 9090 # removed
  retention_days: 1 # removed
  enable_http_metrics: false # removed
  enable_detailed_timing: true # removed
`

// oldEnvironment is the removed settings as variables. The two secret files do not exist.
func oldEnvironment() []string {
	env := []string{
		"SHELLY_OPNSENSE_API_KEY_FILE=/nonexistent/opnsense_key",
		"SHELLY_OPNSENSE_API_SECRET_FILE=/nonexistent/opnsense_secret",
	}
	for _, name := range strings.Fields(`SERVER_LOG_LEVEL DISCOVERY_ENABLED DISCOVERY_INTERVAL
		DISCOVERY_ENABLE_SSDP DISCOVERY_CONCURRENT_SCANS PROVISIONING_CLOUD_ENABLED PROVISIONING_MQTT_ENABLED
		PROVISIONING_MQTT_SERVER PROVISIONING_DEVICE_NAME_PATTERN PROVISIONING_AUTO_PROVISION DHCP_NETWORK
		DHCP_START_IP DHCP_END_IP DHCP_AUTO_RESERVE OPNSENSE_ENABLED OPNSENSE_HOST OPNSENSE_PORT
		OPNSENSE_AUTO_APPLY MAIN_APP_URL MAIN_APP_API_KEY MAIN_APP_ENABLED API_TIMEOUT API_RETRY_ATTEMPTS
		API_RETRY_DELAY NOTIFICATIONS_ENABLED NOTIFICATIONS_EMAIL_TLS RESOLUTION_AUTO_FIX_ENABLED
		RESOLUTION_SAFE_MODE METRICS_PROMETHEUS_ENABLED METRICS_PROMETHEUS_PORT METRICS_RETENTION_DAYS
		METRICS_ENABLE_HTTP_METRICS METRICS_ENABLE_DETAILED_TIMING`) {
		env = append(env, "SHELLY_"+name+"=1")
	}
	return env
}

// childEnv makes the test binary run the real main() on the arguments after the config path.
const childEnv = "SHELLY_TEST_CHILD_ARGS"

// runAsChild runs main() in a child process of this test binary and reports true in the child.
func runAsChild() bool {
	args := os.Getenv(childEnv)
	if args == "" {
		return false
	}
	os.Args = append([]string{"shelly-manager"}, strings.Split(args, "\n")...)
	_ = os.Unsetenv(childEnv)
	main()
	return true
}

// child is this test binary as the shipped program, with none of the caller's SHELLY_ variables.
func child(t *testing.T, env []string, args ...string) (*exec.Cmd, *lockedBuffer) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Dir = testutil.TempDir(t)
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "SHELLY_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, env...)
	cmd.Env = append(cmd.Env, childEnv+"="+strings.Join(args, "\n"), noSearchByItself)
	output := &lockedBuffer{}
	cmd.Stdout = output
	cmd.Stderr = output
	return cmd, output
}

// writeConfig writes the text with its port and database path filled in.
func writeConfig(t *testing.T, text, port string) string {
	t.Helper()
	dir := testutil.TempDir(t)
	text = strings.ReplaceAll(text, "PORT", port)
	text = strings.ReplaceAll(text, "DBPATH", strconv.Quote(filepath.Join(dir, "server.db")))
	path := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	return path
}

// startAndStop starts the server command, waits for its listener, stops it and returns what it printed.
func startAndStop(t *testing.T, cmd *exec.Cmd, output *lockedBuffer, addr string) string {
	t.Helper()
	require.NoError(t, cmd.Start())
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		if t.Failed() {
			t.Logf("server output:\n%s", output.String())
		}
	})
	deadline := time.Now().Add(30 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			_ = conn.Close()
			break
		}
		select {
		case err := <-done:
			t.Fatalf("the server stopped before it listened: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
		require.True(t, time.Now().Before(deadline), "the server does not listen")
	}
	require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the server does not stop")
	}
	return output.String()
}

// An installation that still holds removed settings, in its file or its environment, starts as before.
func TestRemovedSettingsAreIgnored(t *testing.T) {
	if runAsChild() {
		return
	}
	addr := freeAddr(t)
	_, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)

	var current []string
	for _, line := range strings.Split(oldSettings, "\n") {
		if !strings.HasSuffix(line, "# removed") {
			current = append(current, line)
		}
	}
	old := writeConfig(t, oldSettings, port)
	clean := writeConfig(t, strings.Join(current, "\n"), port)

	load := func(path string) *config.Config {
		loaded, err := config.Load(path)
		require.NoError(t, err)
		require.NoError(t, secrets.ApplyToConfig(loaded))
		loaded.Database.Path = ""
		return loaded
	}
	want := load(clean)
	for _, v := range oldEnvironment() {
		name, value, _ := strings.Cut(v, "=")
		t.Setenv(name, value)
	}
	assert.Equal(t, want, load(old))

	cmd, output := child(t, oldEnvironment(), "--config", old, "server")
	startAndStop(t, cmd, output, addr)
}

const ipv6Settings = `server:
  host: 127.0.0.1
  port: PORT
logging:
  level: info
  format: text
  output: stderr
database:
  path: DBPATH
discovery:
  networks: ["192.0.2.0/30", "2001:db8::/64"]
  enable_mdns: false
metrics:
  enabled: false
`

// A configured IPv6 network does not stop the server; the start says that discovery will refuse it.
func TestServerStartsWithAnIPv6NetworkAndWarns(t *testing.T) {
	if runAsChild() {
		return
	}
	addr := freeAddr(t)
	_, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)

	cmd, output := child(t, nil, "--config", writeConfig(t, ipv6Settings, port), "server")
	printed := startAndStop(t, cmd, output, addr)
	assert.Contains(t, printed, "discovery scans IPv4 only")
	assert.Contains(t, printed, "2001:db8::/64")
	assert.Contains(t, printed, "discovery.networks")
}

// The discover command refuses an IPv6 network, named on the command line or configured.
func TestDiscoverCommandRefusesIPv6(t *testing.T) {
	if runAsChild() {
		return
	}
	path := writeConfig(t, ipv6Settings, "0")
	for name, args := range map[string][]string{
		"named":      {"--config", path, "discover", "2001:db8:1::/64"},
		"configured": {"--config", path, "discover"},
	} {
		t.Run(name, func(t *testing.T) {
			top, _, _ := strings.Cut(t.Name(), "/")
			cmd := exec.Command(os.Args[0], "-test.run=^"+top+"$")
			cmd.Dir = testutil.TempDir(t)
			cmd.Env = append(os.Environ(), childEnv+"="+strings.Join(args, "\n"))
			out, err := cmd.CombinedOutput()
			require.Error(t, err, string(out))
			assert.Contains(t, string(out), "discovery scans IPv4 only")
		})
	}
}
