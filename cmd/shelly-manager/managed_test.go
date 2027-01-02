package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/testutil"
)

const managedOn = "security:\n  managed_deployment: true\n"

// A refused start ends before the database is opened and names the setting.
func TestServerProcess_RefusesAnUnsafeStart(t *testing.T) {
	binary := buildTestBinary(t)
	for name, c := range map[string]struct {
		config string
		env    []string
		want   string
	}{
		"managed without an admin key": {managedOn, nil, "security.admin_api_key"},
		"managed with a blank key":     {managedOn + "  admin_api_key: \"  \"\n", nil, "security.admin_api_key"},
		"managed in test mode": {managedOn + "  admin_api_key: k\n",
			[]string{"SHELLY_SECURITY_VALIDATION_TEST_MODE=true"}, "SHELLY_SECURITY_VALIDATION_TEST_MODE"},
		"managed without an encryption key": {managedOn + "  admin_api_key: k\n", nil,
			"No encryption key. Set SHELLY_SECURITY_ENCRYPTION_KEY or "},
		"blank metrics key":     {"", []string{"SHELLY_SECURITY_METRICS_API_KEY= "}, "security.metrics_api_key"},
		"half a router section": {"", []string{"SHELLY_ROUTER_URL=https://router.example.test"}, "router.api_key"},
		"a router over plain HTTP": {"router:\n  url: http://router.example.test\n  api_key: k\n  api_secret: s\n" +
			"  ca_file: ca.pem\n  network: 192.0.2.0/24\n  range_start: 192.0.2.10\n  range_end: 192.0.2.50\n",
			nil, "router.url"},
	} {
		t.Run(name, func(t *testing.T) {
			cmd, output := serverCommand(t, binary, freeAddr(t), c.config)
			cmd.Env = append(cmd.Env, c.env...)
			if err := cmd.Start(); err != nil {
				t.Fatalf("start: %v", err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				if err == nil {
					t.Error("the refused start reports success")
				}
			case <-time.After(20 * time.Second):
				_ = cmd.Process.Kill()
				t.Logf("killed: %v", <-done)
				t.Fatalf("the server started:\n%s", output.String())
			}
			if !strings.Contains(output.String(), c.want) {
				t.Errorf("output does not name %s:\n%s", c.want, output.String())
			}
			if _, err := os.Stat(filepath.Join(cmd.Dir, "server.db")); !os.IsNotExist(err) {
				t.Errorf("the database was opened: %v", err)
			}
		})
	}
}

// Both keys from a file start a managed server, open what they should, and appear in no log or answer.
func TestServerProcess_ManagedWithKeysFromFiles(t *testing.T) {
	dir := testutil.TempDir(t)
	admin, scrape := filepath.Join(dir, "admin"), filepath.Join(dir, "scrape")
	writeFile(t, admin, []byte("admin-from-file-7c1f\n"))
	writeFile(t, scrape, []byte("scrape-from-file-93ad\n"))
	encryption := filepath.Join(dir, "encryption")
	writeFile(t, encryption, []byte(encryptionKey+"\n"))

	addr := freeAddr(t)
	cmd, output := serverCommand(t, buildTestBinary(t), addr, managedOn)
	cmd.Env = append(cmd.Env, "SHELLY_SECURITY_ADMIN_API_KEY_FILE="+admin, "SHELLY_SECURITY_METRICS_API_KEY_FILE="+scrape,
		"SHELLY_SECURITY_ENCRYPTION_KEY_FILE="+encryption)
	p := startProcess(t, cmd, output)
	p.waitListens(t, addr, 30*time.Second)
	p.output = nil // a later failure prints no log: the test is that the log holds no key

	var answers strings.Builder
	get := func(path, key string) int {
		req, err := http.NewRequest(http.MethodGet, "http://"+addr+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("User-Agent", "Mozilla/5.0")
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		answers.Write(body)
		return resp.StatusCode
	}
	for _, c := range []struct {
		path, key string
		want      int
	}{
		{"/api/v1/devices", "admin-from-file-7c1f", 200},
		{"/api/v1/devices", "", 401},
		{"/api/v1/metrics/prometheus", "scrape-from-file-93ad", 200},
		{"/api/v1/metrics/prometheus", "admin-from-file-7c1f", 401},
		{"/api/v1/metrics/prometheus", "", 401},
	} {
		if got := get(c.path, c.key); got != c.want {
			t.Errorf("%s with key %q: %d, want %d", c.path, c.key, got, c.want)
		}
	}
	for _, key := range []string{"admin-from-file-7c1f", "scrape-from-file-93ad", encryptionKey} {
		if strings.Contains(answers.String()+output.String(), key) {
			t.Errorf("an answer or the log quotes a key")
		}
	}
}
