package api

import (
	"context"
	"fmt"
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

// ginsys/shelly-manager#1030: the password of a search is in no answer, no log line and no stored
// record of the search. It goes to the device, and to the device's own stored login when it works.
func TestDeviceSearch_ThePasswordGoesNowhereElse(t *testing.T) {
	const marker = "marker-password-1030"
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()

	// One device takes the password, one refuses it.
	gen1 := func(mac, password string) string {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path != "/shelly" {
				if _, pass, _ := r.BasicAuth(); pass != password {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
			}
			_, _ = fmt.Fprintf(w, `{"type":"SHPLG-S","mac":%q,"auth":true,"fw":"1.14.0"}`, mac)
		}))
		t.Cleanup(server.Close)
		return server.Listener.Addr().String()
	}
	takes, refuses := gen1("68C63A000001", marker), gen1("68C63A000002", "another")

	logFile := filepath.Join(t.TempDir(), "server.log")
	logger, err := logging.New(logging.Config{Level: "debug", Format: "json", Output: logFile})
	require.NoError(t, err)
	defer func() { _ = logger.Close() }()
	previous := logging.GetDefault()
	logging.SetDefault(logger)
	defer logging.SetDefault(previous)

	svc := testShellyService(t, db)
	svc.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
		found := func(id, mac, ip string) discovery.ShellyDevice {
			return discovery.ShellyDevice{
				ID: id, MAC: mac, IP: ip, Model: "SHPLG-S", Generation: 1, AuthEn: true, Discovered: time.Now(),
			}
		}
		return []discovery.ShellyDevice{
			found("takes", "68C63A000001", takes), found("refuses", "68C63A000002", refuses),
		}, nil
	})
	handler := NewHandlerWithLogger(db, svc, testNotificationHandler(t, db), nil, logger)

	var answers []string
	call := func(method, body string, serve http.HandlerFunc) {
		w := httptest.NewRecorder()
		serve(w, httptest.NewRequest(method, "/api/v1/discover", strings.NewReader(body)))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		answers = append(answers, w.Body.String())
	}
	call("GET", "", handler.GetDeviceSearch)
	call("POST", `{"password":"`+marker+`"}`, handler.DiscoverHandler)
	call("GET", "", handler.GetDeviceSearch)
	handler.WaitBackground()
	call("GET", "", handler.GetDeviceSearch)
	call("GET", "", handler.GetDevices)

	assert.Contains(t, answers[0], `"status":"never"`)
	assert.Contains(t, answers[1], `"already_running":false`)
	last := answers[3]
	assert.Contains(t, last, `"status":"done"`)
	assert.Contains(t, last, `"found":2`)
	assert.Contains(t, last, `"read":2`)
	assert.Contains(t, last, `"reason":"login_refused"`)
	for _, answer := range answers {
		assert.NotContains(t, answer, marker)
	}

	// The control of the reads below: the login was used and saved.
	devices, err := db.GetDevices()
	require.NoError(t, err)
	saved := 0
	for _, device := range devices {
		if strings.Contains(device.Settings, marker) {
			saved++
		}
	}
	assert.Equal(t, 1, saved, "the login is saved for the device that accepts it, and for no other")

	var row map[string]any
	require.NoError(t, db.GetDB().Table("device_searches").Take(&row).Error)
	assert.NotEmpty(t, row["run_id"])
	assert.NotContains(t, fmt.Sprintf("%s", row), marker)

	logged, err := os.ReadFile(logFile)
	require.NoError(t, err)
	assert.Contains(t, string(logged), "Saved working credentials to device")
	assert.NotContains(t, string(logged), marker)
}
