package opnsense

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/sync"
)

// The formats that wrote DHCP reservations, and the XML that held nothing else. They are removed
// (ginsys/shelly-manager#1134), and a caller that still asks for one must never read success.
var removedFormats = []string{"dhcp_reservations", "bidirectional_sync", "xml_config"}

// standInRouter is a router on 127.0.0.1 that fails the test on every call it was not told about.
func standInRouter(t *testing.T, answers map[string]string, seen *[]string, bodies map[string][]byte) map[string]interface{} {
	t.Helper()
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := r.Method + " " + r.URL.Path
		*seen = append(*seen, call)
		if r.Method == http.MethodPost && bodies != nil {
			var body json.RawMessage
			if json.NewDecoder(r.Body).Decode(&body) == nil {
				bodies[call] = body
			}
		}
		answer, known := answers[call]
		if !known {
			t.Errorf("unexpected call to the router: %s", call)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(fake.Close)
	host, portText, err := net.SplitHostPort(fake.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	return map[string]interface{}{
		"host": host, "port": float64(port), "use_https": false, "api_key": "key", "api_secret": "secret",
	}
}

func quietLogger(t *testing.T) *logging.Logger {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	return logger
}

func TestRemovedFormatsAreRefused(t *testing.T) {
	engine := sync.NewSyncEngine(nil, quietLogger(t))
	require.NoError(t, engine.RegisterPlugin(NewPlugin()))
	var seen []string
	config := standInRouter(t, nil, &seen, nil)

	for _, format := range removedFormats {
		t.Run(format, func(t *testing.T) {
			err := engine.ValidateExport(sync.ExportRequest{PluginName: "opnsense", Format: format, Config: config})
			assert.ErrorIs(t, err, sync.ErrUnsupportedFormat)

			exporter := NewOPNSenseExporter()
			require.NoError(t, exporter.Initialize(quietLogger(t)))
			result, err := exporter.Export(context.Background(), &sync.ExportData{},
				sync.ExportConfig{Format: format, Config: config})
			assert.Error(t, err)
			assert.Nil(t, result)

			preview, err := exporter.Preview(context.Background(), &sync.ExportData{},
				sync.ExportConfig{Format: format, Config: config})
			assert.Error(t, err)
			assert.Nil(t, preview)
		})
	}
	assert.Empty(t, seen, "a refused format must not reach the router")
}

func TestFirewallAliasExportStillWorks(t *testing.T) {
	var seen []string
	bodies := map[string][]byte{}
	config := standInRouter(t, map[string]string{
		"GET /api/core/system/status":          `{}`,
		"GET /api/firewall/alias/searchItem":   `{"aliases":{}}`,
		"POST /api/firewall/alias/addItem":     `{"status":"ok","uuid":"made-up"}`,
		"POST /api/firewall/alias/reconfigure": `{"status":"ok"}`,
	}, &seen, bodies)
	exporter := NewOPNSenseExporter()
	require.NoError(t, exporter.Initialize(quietLogger(t)))

	result, err := exporter.Export(context.Background(), &sync.ExportData{
		Devices: []sync.DeviceData{{MAC: "020000000001", IP: "192.0.2.25", Name: "Plug"}},
	}, sync.ExportConfig{Format: "firewall_aliases", Config: config})

	require.NoError(t, err)
	assert.True(t, result.Success)
	assert.Empty(t, result.Errors)
	assert.Empty(t, result.Warnings)
	assert.Contains(t, string(bodies["POST /api/firewall/alias/addItem"]), `"content":["192.0.2.25"]`)
	assert.Contains(t, seen, "POST /api/firewall/alias/reconfigure")
}
