package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/service"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

const (
	firmwareMAC     = "68C63A123456"
	firmwareNow     = "20190516-000000/v1.5.0"
	firmwareOffered = "20230913-000000/v1.14.0"
	madeUpPassword  = "made-up-device-password"
)

// firmwareRoutes serves the API with an admin key, one stored first-generation device with a login,
// and the log it writes. refuse makes the device refuse the login to the update request.
func firmwareRoutes(t *testing.T, refuse bool) (call func(method, path, key, body string) (int, string), updates *atomic.Int32, log func() string) {
	t.Helper()
	updates = &atomic.Int32{}
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/shelly":
			_, _ = fmt.Fprintf(w, `{"type":"SHPLG-S","mac":"68C63A123456","auth":true,"fw":%q}`, firmwareNow)
		case r.URL.Path == "/ota" && r.Method == http.MethodPost:
			updates.Add(1)
			if refuse {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = fmt.Fprint(w, `{}`)
		case r.URL.Path == "/ota":
			_, _ = fmt.Fprintf(w, `{"status":"idle","has_update":true,"new_version":%q,"old_version":%q}`,
				firmwareOffered, firmwareNow)
		case r.URL.Path == "/ota/check":
			_, _ = fmt.Fprint(w, `{"status":"ok"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(device.Close)

	file := filepath.Join(t.TempDir(), "api.log")
	logger, err := logging.New(logging.Config{Level: "debug", Format: "text", Output: file})
	require.NoError(t, err)
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	svc := service.NewServiceWithLogger(db, testutil.TestConfig(), logger)
	h := NewHandlerWithLogger(db, svc, testNotificationHandler(t, db), nil, logger)
	h.SetAdminAPIKey("made-up-admin-key")
	record := seedDevice(t, db, device.URL[len("http://"):], "68:C6:3A:12:34:56", "porch")
	record.Settings = fmt.Sprintf(`{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":%q}`, madeUpPassword)
	require.NoError(t, db.GetDB().Save(record).Error)
	router := SetupRoutesWithLogger(h, logger)

	call = func(method, path, key, body string) (int, string) {
		req := httptest.NewRequest(method, fmt.Sprintf("/api/v1/devices/%d/firmware%s", record.ID, path), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "firmware-test")
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	log = func() string {
		written, err := os.ReadFile(file)
		require.NoError(t, err)
		return string(written)
	}
	return call, updates, log
}

func startBody(mac, from, version string) string {
	return fmt.Sprintf(`{"mac":%q,"from":%q,"version":%q}`, mac, from, version)
}

// ginsys/shelly-manager#1109
func TestFirmwareRoutes(t *testing.T) {
	call, updates, log := firmwareRoutes(t, false)
	start := startBody(firmwareMAC, firmwareNow, firmwareOffered)

	for _, route := range []struct{ method, path, body string }{{"GET", "", ""}, {"POST", "/update", start}} {
		// A request with no key is refused before the route; one with a wrong key only by the route.
		for _, key := range []string{"", "not-the-key"} {
			code, _ := call(route.method, route.path, key, route.body)
			assert.Equal(t, http.StatusUnauthorized, code, "%s %s with key %q", route.method, route.path, key)
		}
	}
	assert.Zero(t, updates.Load())

	code, body := call("GET", "?check=true", "made-up-admin-key", "")
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, firmwareNow)
	assert.Contains(t, body, firmwareOffered)
	assert.NotContains(t, body, madeUpPassword)

	code, body = call("POST", "/update", "made-up-admin-key", `{}`)
	assert.Equal(t, http.StatusBadRequest, code, body)
	for _, without := range []string{
		startBody("", firmwareNow, firmwareOffered),
		startBody(firmwareMAC, "", firmwareOffered),
		startBody(firmwareMAC, firmwareNow, ""),
	} {
		code, body = call("POST", "/update", "made-up-admin-key", without)
		assert.Equal(t, http.StatusBadRequest, code, body)
	}
	code, body = call("POST", "/update", "made-up-admin-key",
		startBody("AABBCC000000", firmwareNow, firmwareOffered))
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Contains(t, body, "This entry now belongs to another device. Press Check for update again.")
	code, body = call("POST", "/update", "made-up-admin-key",
		startBody(firmwareMAC, firmwareNow, "20240101-000000/v9"))
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Contains(t, body, "The device no longer offers that version")
	code, body = call("POST", "/update", "made-up-admin-key",
		startBody(firmwareMAC, "20180101-000000/v1.0.0", firmwareOffered))
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Contains(t, body, `"code":"FIRMWARE_CHANGED"`)
	assert.Contains(t, body, fmt.Sprintf(`"details":{"version":%q}`, firmwareNow))
	assert.Zero(t, updates.Load())

	code, body = call("POST", "/update", "made-up-admin-key", start)
	assert.Equal(t, http.StatusOK, code, body)
	assert.NotContains(t, body, madeUpPassword)
	assert.Equal(t, int32(1), updates.Load())
	assert.Contains(t, log(), "Asking the device to update its firmware")
	assert.NotContains(t, log(), madeUpPassword)
}

// from_list takes the version from Shelly's list. An address or a model that the browser names is not read.
func TestFirmwareRoutes_FromTheList(t *testing.T) {
	list := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"isok":true,"data":{"SHPLG-S":{"version":%q,"url":"http://firmware.shelly.cloud/a.zip"}}}`,
			firmwareOffered)
	}))
	t.Cleanup(list.Close)
	was := service.FirmwareListURL
	service.FirmwareListURL = list.URL
	t.Cleanup(func() { service.FirmwareListURL = was })
	call, updates, _ := firmwareRoutes(t, false)
	body := func(version string) string {
		return fmt.Sprintf(`{"mac":%q,"from":%q,"version":%q,"from_list":true,`+
			`"url":"http://example.com/b.zip","model":"SHSW-1"}`, firmwareMAC, firmwareNow, version)
	}

	code, answer := call("POST", "/update", "made-up-admin-key", body("20240101-000000/v9.0.0"))
	assert.Equal(t, http.StatusConflict, code, answer)
	assert.Contains(t, answer,
		"Shelly's list no longer has that version for this device. Press Check for update again.")
	assert.Zero(t, updates.Load())

	code, answer = call("POST", "/update", "made-up-admin-key", body(firmwareOffered))
	assert.Equal(t, http.StatusOK, code, answer)
	assert.Equal(t, int32(1), updates.Load())

	service.FirmwareListURL = list.URL + "\n"
	code, answer = call("POST", "/update", "made-up-admin-key", body(firmwareOffered))
	assert.Equal(t, http.StatusConflict, code, answer)
	assert.Contains(t, answer, "Shelly's list could not be read")
	assert.Equal(t, int32(1), updates.Load())
}

// An address that changes during a start is no error of this API: nothing was sent, and a later start
// reads the record again.
func TestFirmwareRoutes_TheAddressChanged(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	logger := logging.GetDefault()
	svc := service.NewServiceWithLogger(db, testutil.TestConfig(), logger)
	h := NewHandlerWithLogger(db, svc, testNotificationHandler(t, db), nil, logger)
	w := httptest.NewRecorder()

	h.writeFirmwareError(w, httptest.NewRequest(http.MethodPost, "/", nil), 1, service.ErrFirmwareMoved)

	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), "Try again in a moment")
}

func TestFirmwareRoutes_ARefusedLogin(t *testing.T) {
	call, updates, log := firmwareRoutes(t, true)

	code, body := call("POST", "/update", "made-up-admin-key", startBody(firmwareMAC, firmwareNow, firmwareOffered))

	assert.Equal(t, http.StatusBadGateway, code, body)
	assert.Contains(t, body, "The device rejected the stored credentials")
	assert.Equal(t, int32(1), updates.Load())
	assert.NotContains(t, body, madeUpPassword)
	assert.NotContains(t, log(), madeUpPassword)
}
