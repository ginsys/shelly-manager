package configuration

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The send to a device that has just joined never writes the Wi-Fi it joined (ginsys/shelly-manager#1122):
// the write can cut the device off before the login is sent. The read-back still compares the network's
// name and address settings, so a device that is to join another network does not read as applied.
func TestApplyDesiredConfig_KeepStationWritesNoStation(t *testing.T) {
	for name, tc := range map[string]struct {
		ssid    string
		applied bool
	}{"the network it is on": {"office", true}, "another network": {"elsewhere", false}} {
		t.Run(name, func(t *testing.T) {
			svc, repo := newServiceWithDesiredName(t, "tv-office")
			setDesired(t, repo, &DeviceConfiguration{
				System: &SystemConfiguration{Device: &TypedDeviceConfig{Name: StringPtr("tv-office")}},
				WiFi:   &WiFiConfiguration{SSID: StringPtr(tc.ssid), Password: StringPtr("s3cret-pass")},
			})
			dev := newFakeWiFiDevice()

			result, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SHPLG-S", KeepStation())

			require.NoError(t, err)
			assert.Empty(t, dev.staWrites, "the station settings are never written")
			assert.Equal(t, "tv-office", dev.settings["name"], "the other settings are")
			assert.Equal(t, tc.applied, result.ConfigApplied)
		})
	}

	t.Run("a second generation device", func(t *testing.T) {
		svc, repo := newServiceWithDesiredName(t, "tv-office")
		setDesired(t, repo, &DeviceConfiguration{
			System: &SystemConfiguration{Device: &TypedDeviceConfig{Name: StringPtr("tv-office")}},
			WiFi:   &WiFiConfiguration{SSID: StringPtr("home"), Password: StringPtr("s3cret-pass")},
		})
		dev := newFakeGen2Device()

		result, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SNSW-102P16EU", KeepStation())

		require.NoError(t, err)
		for _, call := range dev.calls {
			assert.NotContains(t, call.method, "WiFi", "the station settings are never written")
		}
		assert.True(t, result.ConfigApplied)
	})
}
