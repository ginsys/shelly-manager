package api

import (
	"context"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/database"
	dhcprouter "github.com/ginsys/shelly-manager/internal/router"
)

// wholeRouter gives the handler a router that answers the five reads of a device's reservation and fails
// the test on any other call. during runs while the router is being read.
func wholeRouter(t *testing.T, h *Handler, reservations string, during func()) *httptest.Server {
	t.Helper()
	stand := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if during != nil {
			during()
		}
		body := map[string]string{
			"/api/kea/dhcpv4/search_subnet":      `{"total":1,"rows":[{"uuid":"net-1","subnet":"192.0.2.0/24","pools":""}]}`,
			"/api/kea/dhcpv4/search_reservation": reservations,
			"/api/kea/dhcpv4/get":                `{"dhcpv4":{"general":{"enabled":"1","manual_config":"0"}}}`,
			"/api/kea/service/status":            `{"status":"running"}`,
			"/api/kea/leases4/search":            `{"total":0,"rows":[]}`,
		}[r.URL.Path]
		if r.Method != http.MethodGet || body == "" {
			t.Errorf("the router got %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, body)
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

// readDeviceReservation asks the route as the server serves it, behind the gate.
func readDeviceReservation(h *Handler, id string) *httptest.ResponseRecorder {
	router := mux.NewRouter()
	api := router.PathPrefix("/api/v1").Subrouter()
	api.Use(h.holdGate)
	registerAPIRoutes(api, h)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/devices/"+id+"/reservation", nil))
	return w
}

func addReservationDevices(t *testing.T, h *Handler) {
	t.Helper()
	for _, d := range []*database.Device{
		{MAC: "020000000001", IP: "192.0.2.10:80", Name: "Lamp", Type: "SHPLG-S", Description: "Hall"},
		{MAC: "020000000002", IP: "192.0.2.11", Name: "Other", Type: "SHSW-1"},
		{IP: "192.0.2.12", Name: "No MAC", Type: "SHSW-1"},
	} {
		require.NoError(t, h.DB.AddDevice(d))
	}
}

func TestDeviceReservationAnswers(t *testing.T) {
	h, _ := captureHandler(t)
	addReservationDevices(t, h)

	w := readDeviceReservation(h, "1")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"configured":false,"blocked":"","reservation":null,"proposal":null,"elsewhere":[],
		"hostname_unusable":false,"device_address":""}`, string(decodeEnvelope(t, w).Data))

	wholeRouter(t, h, `{"total":0,"rows":[]}`, nil)
	w = readDeviceReservation(h, "1")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"configured":true,"blocked":"","reservation":null,
		"proposal":{"ip":"192.0.2.10","hostname":"","description":"Lamp, Hall, SHPLG-S"},"elsewhere":[],
		"hostname_unusable":false,"device_address":"192.0.2.10","range_start":"192.0.2.10",
		"range_end":"192.0.2.50"}`, string(decodeEnvelope(t, w).Data))

	wholeRouter(t, h, `{"total":1,"rows":[{"subnet":"net-1","hw_address":"02:00:00:00:00:01","ip_address":"192.0.2.30",
		"hostname":"lamp","description":"by hand"}]}`, nil)
	w = readDeviceReservation(h, "1")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"configured":true,"blocked":"",
		"reservation":{"ip":"192.0.2.30","hostname":"lamp","description":"by hand"},
		"proposal":{"ip":"192.0.2.30","hostname":"lamp","description":"Lamp, Hall, SHPLG-S"},"elsewhere":[],
		"hostname_unusable":false,"device_address":"192.0.2.10","in_effect":"unknown","used":"no",
		"range_start":"192.0.2.10","range_end":"192.0.2.50"}`, string(decodeEnvelope(t, w).Data))

	w = readDeviceReservation(h, "3")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"blocked":"no_mac"`)

	w = readDeviceReservation(h, "99")
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Equal(t, "DEVICE_NOT_FOUND", decodeEnvelope(t, w).Error.Code)

	w = readDeviceReservation(h, "x")
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

// A put back must not wait for the router: the gate is free while it is read.
func TestDeviceReservationHoldsNoGateWhileTheRouterIsRead(t *testing.T) {
	h, _ := captureHandler(t)
	addReservationDevices(t, h)
	var held error
	wholeRouter(t, h, `{"total":0,"rows":[]}`, func() {
		soon, end := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer end()
		open, err := h.gate.Close(soon)
		if err != nil {
			held = err
			return
		}
		open()
	})
	w := readDeviceReservation(h, "1")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NoError(t, held)

	// While the gate is closed the database is not read, and the router is not reached.
	open, err := h.gate.Close(context.Background())
	require.NoError(t, err)
	defer open()
	w = readDeviceReservation(h, "1")
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
}

func TestDeviceReservationOfARouterThatCannotBeRead(t *testing.T) {
	h, logs := captureHandler(t)
	addReservationDevices(t, h)
	stand := wholeRouter(t, h, `{"total":0,"rows":[]}`, nil)
	stand.Close()

	w := readDeviceReservation(h, "1")
	require.Equal(t, http.StatusBadGateway, w.Code, w.Body.String())
	assert.Equal(t, "ROUTER_NO_ANSWER", decodeEnvelope(t, w).Error.Code)
	for _, hidden := range []string{routerKey, routerSecret} {
		assert.NotContains(t, w.Body.String(), hidden)
		assert.NotContains(t, logs.String(), hidden)
	}
}
