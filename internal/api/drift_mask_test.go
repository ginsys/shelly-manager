package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// No route that compares a device with its desired configuration answers with a saved secret
// (ginsys/shelly-manager#1083). The device is a fake server and every value is made up.

func TestCompareRoutes_MaskSavedSecrets(t *testing.T) {
	// The device reports no mqtt section, so the whole desired section, password included, is one
	// difference: the way a saved secret reaches a drift answer.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/shelly":
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "SHPLG-S", "mac": reportedMAC, "auth": false, "fw": "1.14.0"})
		case "/settings":
			_, _ = w.Write([]byte(`{"wifi_sta":{}}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(server.Close)

	handler, db, device := answerTest(t, strings.TrimPrefix(server.URL, "http://"), `{"gen":1}`)
	require.NoError(t, db.GetDB().Model(device).Update("desired_config",
		`{"mqtt":{"server":"broker.example","pass":"made-up-mqtt"}}`).Error)
	id := strconv.FormatUint(uint64(device.ID), 10)

	one := func(method, path string, call func(http.ResponseWriter, *http.Request)) *httptest.ResponseRecorder {
		req := mux.SetURLVars(httptest.NewRequest(method, "/api/v1/devices/"+id+path, nil), map[string]string{"id": id})
		w := httptest.NewRecorder()
		call(w, req)
		return w
	}
	bulk := func(path string, call func(*Handler, http.ResponseWriter, *http.Request)) *httptest.ResponseRecorder {
		return postBulk(handler, call, path, idsBody(device.ID))
	}

	answers := map[string]func() *httptest.ResponseRecorder{
		"drift": func() *httptest.ResponseRecorder { return one("GET", "/config/drift", handler.DetectConfigDrift) },
		"report": func() *httptest.ResponseRecorder {
			return one("POST", "/drift-report", handler.GenerateDeviceDriftReport)
		},
		"bulk": func() *httptest.ResponseRecorder {
			return bulk("/api/v1/config/bulk-drift-detect", (*Handler).BulkDetectConfigDrift)
		},
		"enhanced": func() *httptest.ResponseRecorder {
			return bulk("/api/v1/config/bulk-drift-detect-enhanced", (*Handler).EnhancedBulkDetectConfigDrift)
		},
		"stored reports": func() *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			handler.GetDriftReports(w, httptest.NewRequest("GET", "/api/v1/config/drift-reports", nil))
			return w
		},
		"verify": func() *httptest.ResponseRecorder {
			return one("POST", "/config/new/verify", handler.VerifyDeviceNewConfig)
		},
	}
	// The stored reports are read last, when both report routes have written one.
	for _, name := range []string{"drift", "report", "bulk", "enhanced", "stored reports", "verify"} {
		w := answers[name]()

		require.Less(t, w.Code, http.StatusMultipleChoices, "%s: %s", name, w.Body.String())
		assert.NotContains(t, w.Body.String(), "made-up-mqtt", name)
		assert.Contains(t, w.Body.String(), "broker.example", name)
		assert.Contains(t, w.Body.String(), "********", name)
		assert.NotContains(t, w.Body.String(), "[redacted]", name)
	}

	// The reports are stored masked too.
	var stored []string
	require.NoError(t, db.GetDB().Raw("SELECT devices FROM drift_reports").Scan(&stored).Error)
	require.Len(t, stored, 2)
	for _, devices := range stored {
		assert.NotContains(t, devices, "made-up-mqtt")
	}
}
