package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/sync"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

func setupRouterForAPI(t *testing.T) (*Handler, *httptest.Server, func()) {
	t.Helper()
	// Isolate Prometheus registrations per test to avoid duplicate collector panics
	prometheus.DefaultRegisterer = prometheus.NewRegistry()
	db, cleanup := testutil.TestDatabase(t)
	logger := logging.GetDefault()
	h := NewHandlerWithLogger(db, nil, nil, nil, logger)

	// Use security middleware stack with default configs
	// Isolate Prometheus registry before building router to avoid duplicate metrics
	prometheus.DefaultRegisterer = prometheus.NewRegistry()
	// Build a minimal router with only export/import routes to avoid Prometheus duplication
	r := mux.NewRouter()
	api := r.PathPrefix("/api/v1").Subrouter()
	h.ExportHandlers.AddExportRoutes(api)
	h.ImportHandlers.AddImportRoutes(api)
	srv := httptest.NewServer(r)
	return h, srv, func() { srv.Close(); cleanup() }
}

func TestDevicesListPaginationMeta(t *testing.T) {
	// Call handler directly to assert pagination meta
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	logger := logging.GetDefault()
	h := NewHandlerWithLogger(db, nil, nil, nil, logger)

	devs := []*database.Device{
		{IP: "192.0.2.10", MAC: "00:00:00:00:00:01", Type: "t", Name: "d1"},
		{IP: "192.0.2.11", MAC: "00:00:00:00:00:02", Type: "t", Name: "d2"},
		{IP: "192.0.2.12", MAC: "00:00:00:00:00:03", Type: "t", Name: "d3"},
	}
	for _, d := range devs {
		require.NoError(t, h.DB.AddDevice(d))
	}

	req := httptest.NewRequest("GET", "/api/v1/devices?page_size=2&page=2", nil)
	w := httptest.NewRecorder()
	h.GetDevices(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var wrap map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&wrap))
	require.Equal(t, true, wrap["success"])
	data := wrap["data"].(map[string]any)
	devices := data["devices"].([]any)
	require.Equal(t, 1, len(devices))
	meta := wrap["meta"].(map[string]any)
	pag := meta["pagination"].(map[string]any)
	require.Equal(t, float64(2), pag["page"])
	require.Equal(t, float64(2), pag["page_size"])
	require.Equal(t, float64(2), pag["total_pages"])
	require.Equal(t, false, pag["has_next"])
	require.Equal(t, true, pag["has_previous"])
	require.Equal(t, float64(1), meta["count"])
	require.Equal(t, float64(3), meta["total_count"])
}

// Content-Type validation is already covered in middleware/validation_test.go

func TestMethodNotAllowed_Returns404(t *testing.T) {
	// Gorilla mux without MethodNotAllowed handler returns 404 for wrong methods
	_, srv, done := setupRouterForAPI(t)
	defer done()

	req, _ := http.NewRequest("PATCH", srv.URL+"/api/v1/devices", nil)
	req.Header.Set("User-Agent", "TestAgent/1.0")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestBackupListPaginationMeta(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	logger, _ := logging.New(logging.Config{Level: "error", Format: "text"})

	engine := sync.NewSyncEngine(db, logger)

	h := NewHandlerWithLogger(db, nil, nil, nil, logger)
	exp := NewSyncHandlers(engine, logger)
	imp := NewImportHandlers(engine, logger)
	h.ExportHandlers = exp
	h.ImportHandlers = imp
	// Set admin key and use it on requests
	admin := "k"
	h.SetAdminAPIKey(admin)
	exp.SetAdminAPIKey(admin)
	imp.SetAdminAPIKey(admin)

	// Minimal router: only export/import routes (avoids Prometheus duplication)
	r := mux.NewRouter()
	api := r.PathPrefix("/api/v1").Subrouter()
	h.ExportHandlers.AddExportRoutes(api)
	h.ImportHandlers.AddImportRoutes(api)
	srv := httptest.NewServer(r)
	defer srv.Close()

	// Create two history records directly via engine
	for _, id := range []string{"exp-1", "exp-2"} {
		require.NoError(t, engine.SaveExportHistory(context.Background(), sync.ExportRequest{PluginName: "backup", Format: "sqlite"},
			&sync.ExportResult{Success: true, ExportID: id}, "tester"))
	}

	// Query the list with page_size=1&page=2
	req, _ := http.NewRequest("GET", srv.URL+"/api/v1/export/backups?page_size=1&page=2", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	req.Header.Set("User-Agent", "TestAgent/1.0")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var wrap map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&wrap))
	require.Equal(t, true, wrap["success"])
	data := wrap["data"].(map[string]any)
	require.Len(t, data["backups"], 1)
	meta := wrap["meta"].(map[string]any)
	pag := meta["pagination"].(map[string]any)
	require.Equal(t, float64(2), pag["page"])
	require.Equal(t, float64(1), pag["page_size"])
	require.Equal(t, float64(2), pag["total_pages"])
	require.Equal(t, false, pag["has_next"])
	require.Equal(t, true, pag["has_previous"])
}

func TestDevicesPaginationBeyondTotalAndZeroPageSize(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	h := NewHandlerWithLogger(db, nil, nil, nil, logging.GetDefault())

	// Seed 2 devices
	_ = h.DB.AddDevice(&database.Device{IP: "192.0.2.21", MAC: "00:00:00:00:10:01", Name: "d1"})
	_ = h.DB.AddDevice(&database.Device{IP: "192.0.2.22", MAC: "00:00:00:00:10:02", Name: "d2"})

	// page way beyond total
	req := httptest.NewRequest("GET", "/api/v1/devices?page_size=1&page=99", nil)
	w := httptest.NewRecorder()
	h.GetDevices(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var wrap map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&wrap))
	data := wrap["data"].(map[string]any)
	devs := data["devices"].([]any)
	require.Equal(t, 0, len(devs))
	meta := wrap["meta"].(map[string]any)
	require.Equal(t, "v1", meta["version"]) // meta version present

	// page_size omitted or zero => single page with all items
	req2 := httptest.NewRequest("GET", "/api/v1/devices?page_size=0", nil)
	w2 := httptest.NewRecorder()
	h.GetDevices(w2, req2)
	require.Equal(t, http.StatusOK, w2.Code)
	wrap = map[string]any{}
	require.NoError(t, json.NewDecoder(w2.Body).Decode(&wrap))
	data = wrap["data"].(map[string]any)
	devs = data["devices"].([]any)
	require.Equal(t, 2, len(devs))
	meta = wrap["meta"].(map[string]any)
	pag := meta["pagination"].(map[string]any)
	require.Equal(t, float64(1), pag["page"])
	require.Equal(t, float64(2), pag["page_size"]) // equals total
	require.Equal(t, false, pag["has_next"])
}

func TestDevicesNonIntegerPageDefaults(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	h := NewHandlerWithLogger(db, nil, nil, nil, logging.GetDefault())
	_ = h.DB.AddDevice(&database.Device{IP: "192.0.2.31", MAC: "00:00:00:00:20:01", Name: "d1"})
	_ = h.DB.AddDevice(&database.Device{IP: "192.0.2.32", MAC: "00:00:00:00:20:02", Name: "d2"})
	_ = h.DB.AddDevice(&database.Device{IP: "192.0.2.33", MAC: "00:00:00:00:20:03", Name: "d3"})

	req := httptest.NewRequest("GET", "/api/v1/devices?page=abc&page_size=xyz", nil)
	w := httptest.NewRecorder()
	h.GetDevices(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var wrap map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&wrap))
	meta := wrap["meta"].(map[string]any)
	pag := meta["pagination"].(map[string]any)
	require.Equal(t, float64(1), pag["page"])      // default
	require.Equal(t, float64(3), pag["page_size"]) // total
}
