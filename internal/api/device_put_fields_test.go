package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
)

// A PUT keeps the stored value of a field that the body leaves out (ginsys/shelly-manager#950).

const filledSettings = `{"model":"SHSW-1","gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"not-a-real-password"}`

func filledDevice(t *testing.T, h *Handler, ip, mac string) *database.Device {
	t.Helper()
	require.NoError(t, h.DB.AddDevice(&database.Device{
		IP: ip, MAC: mac, Type: "SHSW-1", Name: "Before", Firmware: "1.2.3", Status: "online",
		LastSeen: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Settings: filledSettings,
	}))
	devices, err := h.DB.GetDevices()
	require.NoError(t, err)
	for i := range devices {
		if devices[i].MAC == mac {
			return &devices[i]
		}
	}
	t.Fatalf("device %s is not stored", mac)
	return nil
}

// detailPageBody is what the web UI's device detail page sends: the name, the settings as it read
// them (masked), and the version.
func detailPageBody(t *testing.T, h *Handler, device *database.Device) string {
	t.Helper()
	w := serve(h.GetDevice, "GET", "/api/v1/devices/"+idString(device), idString(device), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var read struct {
		Data struct {
			Settings  string `json:"settings"`
			UpdatedAt string `json:"updated_at"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &read))
	body, err := json.Marshal(map[string]string{
		"name": "Renamed", "settings": read.Data.Settings, "updated_at": read.Data.UpdatedAt,
	})
	require.NoError(t, err)
	return string(body)
}

func assertFieldsKept(t *testing.T, h *Handler, before *database.Device) {
	t.Helper()
	after, err := h.DB.GetDevice(before.ID)
	require.NoError(t, err)
	t.Logf("after save: ip=%q mac=%q type=%q firmware=%q status=%q created_at_zero=%v last_seen_zero=%v",
		after.IP, after.MAC, after.Type, after.Firmware, after.Status, after.CreatedAt.IsZero(), after.LastSeen.IsZero())
	assert.Equal(t, "Renamed", after.Name)
	assert.Equal(t, before.IP, after.IP)
	assert.Equal(t, before.MAC, after.MAC)
	assert.Equal(t, before.Type, after.Type)
	assert.Equal(t, before.Firmware, after.Firmware)
	assert.Equal(t, before.Status, after.Status)
	assert.True(t, before.CreatedAt.Equal(after.CreatedAt), "created_at %s, was %s", after.CreatedAt, before.CreatedAt)
	assert.True(t, before.LastSeen.Equal(after.LastSeen), "last_seen %s, was %s", after.LastSeen, before.LastSeen)
	assert.Contains(t, after.Settings, "not-a-real-password", "the stored login")
}

func TestUpdateDevice_TheDetailPageSaveKeepsTheOtherFields(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	first := filledDevice(t, h, "192.0.2.11", "AA:BB:CC:DD:EE:01")
	second := filledDevice(t, h, "192.0.2.12", "AA:BB:CC:DD:EE:02")

	// The second save meets a duplicate key if the first one emptied the address and the MAC.
	for _, device := range []*database.Device{first, second} {
		status, _, answer := putAddress(t, h, device, detailPageBody(t, h, device))

		require.Equal(t, http.StatusOK, status, answer)
		assertFieldsKept(t, h, device)
	}
}

// The edit window of the web UI's device list sends these members, and no settings.
func TestUpdateDevice_TheListPageSaveKeepsTheOtherFields(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	device := filledDevice(t, h, "192.0.2.11", "AA:BB:CC:DD:EE:01")
	body, err := json.Marshal(map[string]any{
		"name": "Renamed", "type": device.Type, "ip": device.IP, "mac": device.MAC, "updated_at": device.UpdatedAt,
	})
	require.NoError(t, err)

	status, _, answer := putAddress(t, h, device, string(body))

	require.Equal(t, http.StatusOK, status, answer)
	assertFieldsKept(t, h, device)
	assert.Equal(t, "SHSW-1", storedSettings(t, h, device.ID)["model"])
}

func TestUpdateDevice_ABodyWithoutSettingsKeepsTheLogin(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	device := filledDevice(t, h, "192.0.2.11", "AA:BB:CC:DD:EE:01")

	status, _, answer := putAddress(t, h, device, `{"name":"Renamed"}`)

	require.Equal(t, http.StatusOK, status, answer)
	assertFieldsKept(t, h, device)
}
