package api

import (
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/database"
	dhcprouter "github.com/ginsys/shelly-manager/internal/router"
)

const (
	routerKey, routerSecret = "made-up-key-4f1a", "made-up-secret-9c2e"
)

// routerStandIn gives the handler a router that answers with these reservations of its one network.
func routerStandIn(t *testing.T, h *Handler, reservations http.HandlerFunc) *httptest.Server {
	t.Helper()
	stand := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/search_subnet") {
			_, _ = io.WriteString(w, `{"rows":[{"uuid":"net-1","subnet":"192.0.2.0/24","pools":""}]}`)
			return
		}
		reservations(w, r)
	}))
	t.Cleanup(stand.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(ca,
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: stand.Certificate().Raw}), 0o600))
	client, err := dhcprouter.New(config.RouterConfig{
		URL: stand.URL, APIKey: routerKey, APISecret: routerSecret, CAFile: ca,
		Network: "192.0.2.0/24", RangeStart: "192.0.2.10", RangeEnd: "192.0.2.50",
	})
	require.NoError(t, err)
	h.DHCPRouter = client
	return stand
}

func readReservations(h *Handler) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.GetDHCPReservations(w, httptest.NewRequest("GET", "/api/v1/dhcp/reservations", nil))
	return w
}

func TestDHCPReservationsNotSetUp(t *testing.T) {
	h, _ := captureHandler(t)
	w := readReservations(h)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"configured":false,"reservations":[]}`, string(decodeEnvelope(t, w).Data))
}

// Each device is matched by its hardware address, however the router writes it.
func TestDHCPReservationsOfTheDevices(t *testing.T) {
	h, _ := captureHandler(t)
	devices := []struct{ mac, ip, hostname string }{
		{"020000000001", "192.0.2.11", "plug-one"}, // as reserved
		{"020000000002", "192.0.2.99", "plug-two"}, // another address
		{"020000000003", "192.0.2.13", "plug-3"},   // another host name
		{"020000000004", "192.0.2.14:80", ""},      // no host name read yet, the address with a port
		{"020000000005", "plug.example.test", "p"}, // added by name; the router has no host name
		{"020000000006", "192.0.2.16", "six"},      // no reservation
		{"020000000007", "192.0.2.17:80", ""},      // another address, the device's with a port
		{"020000000008", "[2001:db8::8]:80", ""},   // reached over IPv6: nothing to compare with
	}
	for _, device := range devices {
		d := &database.Device{MAC: device.mac, IP: device.ip, Name: device.mac}
		require.NoError(t, h.DB.AddDevice(d))
		require.NoError(t, h.DB.GetDB().Exec("UPDATE devices SET hostname = ? WHERE id = ?", device.hostname, d.ID).Error)
	}
	row := func(mac, ip, hostname string) string {
		return `{"subnet":"net-1","hw_address":"` + mac + `","ip_address":"` + ip + `","hostname":"` + hostname + `"}`
	}
	routerStandIn(t, h, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"rows":[`+strings.Join([]string{
			row("02:00:00:00:00:01", "192.0.2.11", "Plug-One"),
			row("02-00-00-00-00-02", "192.0.2.12", "plug-two"),
			row("02:00:00:00:00:03", "192.0.2.13", "plug-three"),
			row("02:00:00:00:00:04", "192.0.2.14", "plug-four"),
			row("02:00:00:00:00:05", "192.0.2.15", ""),
			row("02:00:00:00:00:07", "192.0.2.18", ""),
			row("02:00:00:00:00:08", "192.0.2.20", ""),
			// A second row for the first device: the router's first one is shown.
			row("02:00:00:00:00:01", "192.0.2.41", "again"),
			row("02:00:00:00:00:09", "192.0.2.19", "no-device"),
		}, ",")+`]}`)
	})

	w := readReservations(h)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"configured":true,"reservations":[
		{"device_id":1,"ip":"192.0.2.11","hostname":"Plug-One","address_differs":false,"hostname_differs":false},
		{"device_id":2,"ip":"192.0.2.12","hostname":"plug-two","address_differs":true,"hostname_differs":false},
		{"device_id":3,"ip":"192.0.2.13","hostname":"plug-three","address_differs":false,"hostname_differs":true},
		{"device_id":4,"ip":"192.0.2.14","hostname":"plug-four","address_differs":false,"hostname_differs":false},
		{"device_id":5,"ip":"192.0.2.15","hostname":"","address_differs":false,"hostname_differs":false},
		{"device_id":7,"ip":"192.0.2.18","hostname":"","address_differs":true,"hostname_differs":false},
		{"device_id":8,"ip":"192.0.2.20","hostname":"","address_differs":false,"hostname_differs":false}
	]}`, string(decodeEnvelope(t, w).Data))
}

// A router that cannot be read is no empty list, and the answer names no address, key or secret. The
// router is read before the database, so its answer stands also where the database does not.
func TestDHCPReservationsOfARouterThatCannotBeRead(t *testing.T) {
	tests := []struct {
		name, code string
		gone       bool
		status     int
	}{
		{"gone", "ROUTER_NO_ANSWER", true, 0},
		{"the key refused", "ROUTER_READ_FAILED", false, http.StatusUnauthorized},
		{"a broken answer", "ROUTER_READ_FAILED", false, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, logs := captureHandler(t)
			stand := routerStandIn(t, h, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tt.status) })
			if tt.gone {
				stand.Close()
			}
			sqlDB, err := h.DB.GetDB().DB()
			require.NoError(t, err)
			require.NoError(t, sqlDB.Close())

			w := readReservations(h)
			require.Equal(t, http.StatusBadGateway, w.Code, w.Body.String())
			env := decodeEnvelope(t, w)
			require.NotNil(t, env.Error, w.Body.String())
			assert.Equal(t, tt.code, env.Error.Code)
			assert.Contains(t, logs.String(), "router")
			for _, hidden := range []string{routerKey, routerSecret} {
				assert.NotContains(t, w.Body.String(), hidden)
				assert.NotContains(t, logs.String(), hidden)
			}
			assert.NotContains(t, w.Body.String(), strings.TrimPrefix(stand.URL, "https://"))
		})
	}
}
