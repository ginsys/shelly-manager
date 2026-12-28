package configuration

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ginsys/shelly-manager#1112: every send that wrote, or was confirmed, stores its time, so that an
// older reading stops counting. A send that stopped before its first write leaves the time alone.

var longAgo = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// sendCase is one generation: the service with its desired configuration, and a send to a new
// fake device whose writes call onWrite.
type sendCase struct {
	name string
	new  func(t *testing.T) (*ConfigurationService, *mockRepository, func(onWrite func()) error)
}

func sendCases() []sendCase {
	return []sendCase{
		{"gen1", func(t *testing.T) (*ConfigurationService, *mockRepository, func(func()) error) {
			svc, repo := newServiceWithDesiredName(t, "tv-office")
			dev := newFakeGen1Device()
			return svc, repo, func(onWrite func()) error {
				dev.onWrite = onWrite
				_, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")
				return err
			}
		}},
		{"gen2", func(t *testing.T) (*ConfigurationService, *mockRepository, func(func()) error) {
			svc, repo := newGen2Service(t, &DeviceConfiguration{
				System: &SystemConfiguration{Device: &TypedDeviceConfig{Name: StringPtr("tv-office")}},
			})
			dev := fakeGen2DeviceWithChannels()
			return svc, repo, func(onWrite func()) error {
				dev.onWrite = onWrite
				_, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SNSW-001X16EU")
				return err
			}
		}},
	}
}

func TestApplyDesiredConfig_StoresTheTimeOfTheSendBeforeTheFirstWrite(t *testing.T) {
	for _, tc := range sendCases() {
		t.Run(tc.name, func(t *testing.T) {
			_, repo, send := tc.new(t)
			repo.devices[1].SettingsSentAt = &longAgo
			started := time.Now()
			var atFirstWrite time.Time
			require.NoError(t, send(func() {
				if atFirstWrite.IsZero() {
					atFirstWrite = *repo.devices[1].SettingsSentAt
				}
			}))

			require.False(t, atFirstWrite.IsZero(), "nothing was written")
			assert.False(t, atFirstWrite.Before(started), "a send that stops here leaves the old reading standing")
			assert.True(t, repo.devices[1].SettingsSentAt.After(atFirstWrite), "the end of the send stores its time too")
		})
	}
}

// A send that writes nothing and finds the device as wanted has a time all the same: without one, no
// reading would ever count.
func TestApplyDesiredConfig_AConfirmedSendThatWroteNothingStoresTheTime(t *testing.T) {
	svc, repo := newServiceWithDesiredName(t, "tv-office")
	setDesired(t, repo, &DeviceConfiguration{})
	dev := newFakeGen1Device()

	result, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")

	require.NoError(t, err)
	require.True(t, result.ConfigApplied)
	require.Zero(t, dev.setCalls)
	assert.NotNil(t, repo.devices[1].SettingsSentAt)
}

func TestApplyDesiredConfig_WritesNothingWhenTheTimeCannotBeStored(t *testing.T) {
	svc, repo := newServiceWithDesiredName(t, "tv-office")
	repo.sentAtErr = errors.New("database is locked")
	dev := newFakeGen1Device()

	_, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")

	require.ErrorContains(t, err, "database is locked")
	assert.Zero(t, dev.setCalls)
}

// A refused send is refused before the first write, so the device keeps its earlier time and a
// drifted reading still counts.
func TestApplyDesiredConfig_ARefusedSendKeepsTheTime(t *testing.T) {
	t.Run("gen1", func(t *testing.T) {
		svc, repo := newServiceWithDesiredName(t, "plug")
		setDesired(t, repo, &DeviceConfiguration{WiFi: &WiFiConfiguration{SSID: StringPtr("guest")}})
		repo.devices[1].ConfigApplied, repo.devices[1].SettingsSentAt = true, &longAgo

		_, err := svc.ApplyDesiredConfig(context.Background(), 1, newFakeWiFiDevice(), "SHSW-1")

		require.Error(t, err)
		assert.Equal(t, longAgo, *repo.devices[1].SettingsSentAt)
	})
	t.Run("gen2", func(t *testing.T) {
		svc, repo := newGen2Service(t, &DeviceConfiguration{Input: &InputConfig{Inputs: []SingleInputConfig{
			{ID: 0, Type: StringPtr("switch"), Mode: StringPtr("flip")},
			{ID: 1, Name: StringPtr("door")},
		}}})
		repo.devices[1].ConfigApplied, repo.devices[1].SettingsSentAt = true, &longAgo
		dev := fakeGen2DeviceWithChannels()
		dev.doc["switch:0"].(map[string]interface{})["input_id"] = 1.0

		_, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SNSW-001X16EU")

		require.ErrorIs(t, err, ErrUnsupportedSettings)
		assert.Equal(t, longAgo, *repo.devices[1].SettingsSentAt)
	})
}
