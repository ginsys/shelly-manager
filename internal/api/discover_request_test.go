package api

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/discovery"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// ginsys/shelly-manager#986: the discovery call offered import_config, and a request could not turn
// the import off. The setting is gone. A caller that still sends it gets the answer it got before:
// the named network is scanned and the configuration of each device found is imported.
func TestDiscoverHandler_HasNoImportSetting(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	svc := testShellyService(t, db)
	var scanned []string
	svc.SetDiscoverFunc(func(_ context.Context, networks []string, _ time.Duration) ([]discovery.ShellyDevice, error) {
		scanned = append(scanned, networks...)
		return []discovery.ShellyDevice{{
			ID: "shelly1-986", MAC: "68C63A000986", Model: "SHSW-25", Generation: 1, Version: "1.14.0",
			// A closed loopback port refuses the import at once and sends nothing off this host.
			IP: "127.0.0.1:1", Discovered: time.Now(),
		}}, nil
	})

	logFile := filepath.Join(t.TempDir(), "api.log")
	logger, err := logging.New(logging.Config{Level: "info", Format: "json", Output: logFile})
	require.NoError(t, err)
	handler := NewHandlerWithLogger(db, svc, testNotificationHandler(t, db), nil, logger)

	w := httptest.NewRecorder()
	handler.DiscoverHandler(w, httptest.NewRequest("POST", "/api/v1/discover",
		strings.NewReader(`{"network":"192.0.2.0/30","import_config":false}`)))
	handler.WaitBackground()

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"status":"discovery_started"`)
	assert.Equal(t, []string{"192.0.2.0/30"}, scanned)

	started := apiLogLine(t, logFile, "Starting device discovery")
	assert.NotContains(t, started, "import_config")
	// The port refuses, so the attempt to import shows as this warning.
	apiLogLine(t, logFile, "Failed to import config for new device")
}

// apiLogLine returns the one line the API component logged with this message.
func apiLogLine(t *testing.T, path, message string) map[string]any {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()

	var found []map[string]any
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var line map[string]any
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &line), scanner.Text())
		if line["msg"] == message && line["component"] == "api" {
			found = append(found, line)
		}
	}
	require.NoError(t, scanner.Err())
	require.Len(t, found, 1, "lines of the api component with the message %q", message)
	return found[0]
}
