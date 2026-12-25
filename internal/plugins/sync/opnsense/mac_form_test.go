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

// The text a provisioning agent reports is stored unchecked, so a discovered MAC can be shorter than
// the four characters that a hostname takes from it. The agent's own form has colons.
func TestConvertToDeviceMappings_DiscoveredMACSuffix(t *testing.T) {
	mappings := (&OPNSensePlugin{}).convertToDeviceMappings(&sync.ExportData{
		DiscoveredDevices: []sync.DiscoveredDeviceData{
			{MAC: "ab", IP: "192.0.2.27", Model: "SHSW-1"},
			{MAC: "68:C6:3A:00:10:26", IP: "192.0.2.28", Model: "SHSW-1"},
		},
	}, map[string]interface{}{"include_discovered": true, "hostname_template": "{{.Name}}"})

	require.Len(t, mappings, 2)
	assert.Equal(t, "shsw-1-ab", mappings[0].OPNSenseHostname)
	assert.Equal(t, "shsw-1-1026", mappings[1].OPNSenseHostname)
}

// OPNsense gets a MAC with colons, whatever form the database holds (ginsys/shelly-manager#1025).
func TestExport_SendsTheMACWithColons(t *testing.T) {
	var sent []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var reservation struct {
				MAC string `json:"mac"`
			}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&reservation))
			sent = append(sent, reservation.MAC)
		}
		_, _ = w.Write([]byte(`{"status":"ok","reservations":{}}`))
	}))
	t.Cleanup(fake.Close)
	host, portText, err := net.SplitHostPort(fake.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	exporter := NewOPNSenseExporter()
	require.NoError(t, exporter.Initialize(logger))

	result, err := exporter.Export(context.Background(), &sync.ExportData{
		Devices:           []sync.DeviceData{{MAC: "68C63A001025", IP: "192.0.2.25", Type: "Smart Plug", Name: "Plug"}},
		DiscoveredDevices: []sync.DiscoveredDeviceData{{MAC: "68C63A001026", IP: "192.0.2.26", Model: "SHSW-1"}},
	}, sync.ExportConfig{
		Format: "dhcp_reservations",
		Config: map[string]interface{}{
			"host": host, "port": float64(port), "use_https": false, "api_key": "key", "api_secret": "secret",
			"include_discovered": true, "apply_changes": false, "backup_before_changes": false,
		},
	})

	require.NoError(t, err)
	assert.Empty(t, result.Errors)
	assert.Equal(t, []string{"68:C6:3A:00:10:25", "68:C6:3A:00:10:26"}, sent)
}
