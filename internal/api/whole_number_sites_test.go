package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/testutil"
)

// A device's "gen" is read the same way for the capabilities route and for the typed import: a
// fraction is no value, so the generation comes from the firmware as it does when "gen" is missing.
func TestGenerationFromSettings_ReadsAWholeNumberOnly(t *testing.T) {
	assert.Equal(t, 2, generationFromSettings(map[string]interface{}{"gen": float64(2)}, 1))
	assert.Equal(t, 1, generationFromSettings(map[string]interface{}{}, 1), "an absent key keeps the fallback")
	assert.Equal(t, 1, generationFromSettings(nil, 1), "no settings keep the fallback")
	for _, tc := range notWhole {
		assert.Equal(t, 1, generationFromSettings(map[string]interface{}{"gen": tc.value}, 1), tc.name)
	}
}

func TestGetDeviceCapabilities_GenerationReadsAWholeNumberOnly(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()

	next := 0
	caps := func(gen interface{}) []string {
		next++
		device := testutil.TestDevice()
		device.IP = fmt.Sprintf("192.0.2.%d", next)
		device.MAC = fmt.Sprintf("AABBCCDDEE%02X", next)
		device.Firmware = "v1.14.0"
		settings, err := json.Marshal(map[string]interface{}{"model": "SHSW-1", "gen": gen})
		require.NoError(t, err)
		device.Settings = string(settings)
		require.NoError(t, h.DB.AddDevice(device))

		w := serve(h.GetDeviceCapabilities, "GET", "/api/v1/devices/1/capabilities", idString(device), "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var body struct {
			Capabilities []string `json:"capabilities"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		return body.Capabilities
	}

	assert.Contains(t, caps(float64(2)), "ble", "a whole gen of 2 wins over the firmware")
	assert.NotContains(t, caps(2.5), "ble", "a fractional gen is no value: the firmware says Gen1")
}
