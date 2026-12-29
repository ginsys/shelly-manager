package api

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

// Bulk apply says that the address is missing, not that another device answered.
func TestBulkApplyOutcome_NoAddress(t *testing.T) {
	entry := bulkApplyOutcome(bulkApplyEntry{DeviceID: 1}, nil,
		fmt.Errorf("failed to create client: %w", configuration.ErrNoAddress))

	assert.Equal(t, bulkApplyRefused, entry.Status)
	assert.Equal(t, "the address of this device is not known; "+refusedAfterStoreTag, entry.Reason)
}

// A record without an address answers 409 with the sentence, and can still be renamed or be given an
// address by hand (ginsys/shelly-manager#1153).
func TestDeviceWithoutAddress(t *testing.T) {
	setup := func(t *testing.T) (*Handler, *database.Manager) {
		handler, db := newTestHandler(t)
		require.NoError(t, db.AddDevice(&database.Device{MAC: "020000001153", Name: "porch light", Settings: `{"gen":1}`}))
		return handler, db
	}

	t.Run("a request to the device", func(t *testing.T) {
		handler, _ := setup(t)
		for name, request := range map[string]struct {
			handle http.HandlerFunc
			method string
			body   string
		}{
			"control": {handler.ControlDevice, "POST", `{"action":"on"}`},
			"status":  {handler.GetDeviceStatus, "GET", ""},
			"energy":  {handler.GetDeviceEnergy, "GET", ""},
			"read":    {handler.ImportDeviceConfig, "POST", ""},
		} {
			rec := serve(request.handle, request.method, "/api/v1/devices/1", "1", request.body)
			assert.Equal(t, http.StatusConflict, rec.Code, "%s: %s", name, rec.Body)
			assert.Contains(t, rec.Body.String(), "The address of this device is not known. Search for devices to find it.", name)
		}
	})

	t.Run("a new name", func(t *testing.T) {
		handler, db := setup(t)

		code, body := putDevice(t, handler, map[string]any{"name": "attic"})

		require.Equal(t, http.StatusOK, code, body)
		device, err := db.GetDevice(1)
		require.NoError(t, err)
		assert.Equal(t, "attic", device.Name)
		assert.Empty(t, device.IP)
	})

	t.Run("a typed address", func(t *testing.T) {
		handler, db := setup(t)

		code, body := putDevice(t, handler, map[string]any{"ip": "192.0.2.53"})

		require.Equal(t, http.StatusOK, code, body)
		device, err := db.GetDevice(1)
		require.NoError(t, err)
		assert.Equal(t, "192.0.2.53", device.IP)
	})

	// Only a device that answered takes an address from another record.
	t.Run("a typed address that another record holds", func(t *testing.T) {
		handler, db := setup(t)
		require.NoError(t, db.AddDevice(&database.Device{IP: "192.0.2.53", MAC: "020000001154", Name: "hall plug"}))

		code, body := putDevice(t, handler, map[string]any{"ip": "192.0.2.53"})

		require.Equal(t, http.StatusConflict, code, body)
		holder, err := db.GetDeviceByMAC("020000001154")
		require.NoError(t, err)
		assert.Equal(t, "192.0.2.53", holder.IP)
	})
}
