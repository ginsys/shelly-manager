package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// A Gen1 device with no meter for a channel is a normal answer of the energy read, not a failure of
// the manager (ginsys/shelly-manager#1031).

// plugWithMeter is a Gen1 plug with one meter, whose /status answers with status.
func plugWithMeter(t *testing.T, status int) (addr string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/shelly":
			_, _ = w.Write([]byte(`{"type":"SHPLG-S","mac":"` + storedMAC + `","auth":false,"fw":"1.14.0"}`))
		case "/status":
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"meters":[{"power":15.32,"is_valid":true,"counters":[0,0,0],"total":74040}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://")
}

// readEnergy asks the energy route for one channel of a device at addr and returns what was logged.
func readEnergy(t *testing.T, addr string, channel int) (*httptest.ResponseRecorder, string) {
	t.Helper()
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	logFile := filepath.Join(t.TempDir(), "log")
	logger, err := logging.New(logging.Config{Level: "debug", Format: "json", Output: logFile})
	require.NoError(t, err)
	t.Cleanup(func() { _ = logger.Close() })
	handler := NewHandlerWithLogger(db, testShellyService(t, db), testNotificationHandler(t, db), nil, logger)
	device := deviceAt(t, db, addr, storedMAC)
	path := "/api/v1/devices/" + strconv.Itoa(int(device.ID)) + "/energy?channel=" + strconv.Itoa(channel)

	w := getDeviceRoute(handler, (*Handler).GetDeviceEnergy, path, device.ID)

	logged, err := os.ReadFile(logFile)
	require.NoError(t, err)
	return w, string(logged)
}

func TestGetDeviceEnergy_NoMeterIsA404AndNoError(t *testing.T) {
	w, logged := readEnergy(t, plugWithMeter(t, http.StatusOK), 1)

	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	code, message := errorOf(t, w)
	assert.Equal(t, "NOT_FOUND", code)
	assert.Equal(t, "The device gives no power reading on channel 1.", message)
	assert.Contains(t, logged, "no power reading")
	assert.NotContains(t, logged, `"level":"ERROR"`)
}

func TestGetDeviceEnergy_ANegativeChannelIsTheSame404(t *testing.T) {
	w, logged := readEnergy(t, plugWithMeter(t, http.StatusOK), -1)

	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	code, message := errorOf(t, w)
	assert.Equal(t, "NOT_FOUND", code)
	assert.Equal(t, "The device gives no power reading on channel -1.", message)
	assert.NotContains(t, logged, `"level":"ERROR"`)
}

func TestGetDeviceEnergy_SendsOnlyWhatTheDeviceReports(t *testing.T) {
	w, _ := readEnergy(t, plugWithMeter(t, http.StatusOK), 0)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.InDelta(t, 1.234, body.Data["total"], 1e-9)
	for _, name := range []string{"voltage", "current", "pf", "total_returned"} {
		assert.NotContains(t, body.Data, name)
	}
}

func TestGetDeviceEnergy_ADeviceFaultStaysA500AndAnError(t *testing.T) {
	w, logged := readEnergy(t, plugWithMeter(t, http.StatusInternalServerError), 0)

	require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.Contains(t, logged, `"level":"ERROR"`)
}
