package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// Devices added by hand without a MAC address do not stand in each other's way
// (ginsys/shelly-manager#1023). The web form leaves mac out; an empty text means the same.
func checkAddWithoutMAC(t *testing.T, handler *Handler) {
	t.Helper()
	withProbe(t, 2, nil)

	for _, body := range []string{
		`{"ip":"192.0.2.51","type":"SHSW-1","name":"First"}`,
		`{"ip":"192.0.2.52","mac":"","type":"SHSW-1","name":"Second"}`,
	} {
		w := serve(handler.AddDevice, "POST", "/api/v1/devices", "", body)
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), `"mac":""`)
	}

	w := serve(handler.GetDevices, "GET", "/api/v1/devices", "", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 2, strings.Count(w.Body.String(), `"mac":""`), w.Body.String())

	// The same address twice stays a conflict.
	w = serve(handler.AddDevice, "POST", "/api/v1/devices", "", `{"ip":"192.0.2.51","type":"SHSW-1","name":"Third"}`)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
}

// put saves the device with the body and returns the status.
func put(t *testing.T, handler *Handler, id uint, body string) int {
	t.Helper()
	number := strconv.FormatUint(uint64(id), 10)
	return serve(handler.UpdateDevice, "PUT", "/api/v1/devices/"+number, number, body).Code
}

// A device without a MAC can be saved, get a MAC and lose it again.
func checkSaveWithoutMAC(t *testing.T, handler *Handler) {
	t.Helper()
	devices, err := handler.DB.GetDevices()
	require.NoError(t, err)
	require.Len(t, devices, 2)
	first, second := devices[0].ID, devices[1].ID

	for _, id := range []uint{first, second} {
		assert.Equal(t, http.StatusOK, put(t, handler, id, `{"name":"Renamed"}`))
		assert.Equal(t, http.StatusOK, put(t, handler, id, `{"mac":""}`))
	}
	assert.Equal(t, http.StatusOK, put(t, handler, first, `{"mac":"AA:BB:CC:DD:EE:10"}`))
	assert.Equal(t, http.StatusConflict, put(t, handler, second, `{"mac":"AA:BB:CC:DD:EE:10"}`))
	assert.Equal(t, http.StatusOK, put(t, handler, first, `{"mac":""}`))

	devices, err = handler.DB.GetDevices()
	require.NoError(t, err)
	for _, device := range devices {
		assert.Empty(t, device.MAC)
	}
	// Stored as NULL, which the unique index lets several rows hold.
	var empty int64
	db := handler.DB.(*database.Manager).GetDB()
	require.NoError(t, db.Model(&database.Device{}).Where("mac IS NULL").Count(&empty).Error)
	assert.Equal(t, int64(2), empty)
}

// A client that read a device before a search filled in its MAC does not save it away again.
func checkStalePUTAfterFillIn(t *testing.T, handler *Handler) {
	t.Helper()
	devices, err := handler.DB.GetDevices()
	require.NoError(t, err)
	// The stored version is ahead of the clock: the fill-in has to move past it, not to the clock.
	db := handler.DB.(*database.Manager).GetDB()
	require.NoError(t, db.Model(&database.Device{}).Where("id = ?", devices[0].ID).
		UpdateColumn("updated_at", time.Now().Add(time.Hour).Truncate(time.Millisecond)).Error)
	read, err := handler.DB.GetDevice(devices[0].ID)
	require.NoError(t, err)
	stale := *read

	_, created, _, err := handler.DB.UpsertDeviceFromDiscovery("68C63A001023", database.DiscoveryUpdate{
		IP: stale.IP, Type: stale.Type, Firmware: stale.Firmware, Status: "online", LastSeen: time.Now(),
	}, "found")
	require.NoError(t, err)
	require.False(t, created)

	body, err := json.Marshal(stale)
	require.NoError(t, err)
	assert.Equal(t, http.StatusConflict, put(t, handler, stale.ID, string(body)))
	stored, err := handler.DB.GetDevice(stale.ID)
	require.NoError(t, err)
	assert.Equal(t, "68C63A001023", stored.MAC)
	assert.True(t, stored.UpdatedAt.After(stale.UpdatedAt), "the version did not move forward")
}

func checkDevicesWithoutMAC(t *testing.T, handler *Handler) {
	t.Helper()
	checkAddWithoutMAC(t, handler)
	checkSaveWithoutMAC(t, handler)
	checkStalePUTAfterFillIn(t, handler)
}

func TestDeviceAdd_WithoutMACSQLite(t *testing.T) {
	handler, cleanup := typedHandler(t)
	defer cleanup()
	checkDevicesWithoutMAC(t, handler)
}

func TestDeviceAddProviders_WithoutMAC(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			logger := logging.GetDefault()
			db, err := database.NewManagerWithLogger(serverExportConfig(t, name), logger)
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })

			checkDevicesWithoutMAC(t, &Handler{
				DB:            db,
				Service:       testShellyService(t, db),
				logger:        logger,
				ConfigService: configuration.NewService(db.GetDB(), logger),
			})
		})
	}
}
