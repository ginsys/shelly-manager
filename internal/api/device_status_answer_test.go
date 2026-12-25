package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The device page reads "online" from this answer. The server gives an answer only after the device
// answered, so both of its ways to one say so: the usual read, and the probe of a device recorded as
// offline a moment ago.
func TestGetDeviceStatus_SaysThatTheDeviceIsOnline(t *testing.T) {
	for _, recorded := range []string{"online", "offline"} {
		t.Run("recorded "+recorded, func(t *testing.T) {
			h := settingsReadHandler(t, "")
			device := addStandIn(t, h, standInGen1(t), standInMAC, "pw")
			require.NoError(t, h.DB.RecordDeviceSeen(device.ID, recorded, time.Now()))

			w := serve(h.GetDeviceStatus, "GET", "/api/v1/devices/1/status", idString(device), "")
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var answer struct {
				Data map[string]any `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer))
			assert.Equal(t, true, answer.Data["online"])
		})
	}
}

// The refusal is shown on the device page, so it names what a person does there.
func TestGetDeviceStatus_ARefusedLoginNamesTheLoginCard(t *testing.T) {
	h := settingsReadHandler(t, "")
	device := addStandIn(t, h, standInGen1(t), standInMAC, "wrong")

	w := serve(h.GetDeviceStatus, "GET", "/api/v1/devices/1/status", idString(device), "")
	assert.Equal(t, http.StatusBadGateway, w.Code)
	assert.Contains(t, w.Body.String(), "change them in the Device Login card on the device's page")
}
