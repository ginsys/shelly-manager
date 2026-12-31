package configuration

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ginsys/shelly-manager#1112: every send that wrote, or was confirmed, stores its time, so that an
// older reading stops counting. A send that was refused before the time is stored leaves it alone.

var longAgo = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// sendCase is one generation: the service with its desired configuration, and a send to a new
// fake device whose writes call onWrite.
type sendCase struct {
	name string
	new  func(t *testing.T) (*ConfigurationService, *mockRepository, sendFunc)
}

type sendFunc func(onWrite func()) (*ApplyVerifyResult, error)

func sendCases() []sendCase {
	return []sendCase{
		{"gen1", func(t *testing.T) (*ConfigurationService, *mockRepository, sendFunc) {
			svc, repo := newServiceWithDesiredName(t, "tv-office")
			dev := newFakeGen1Device()
			return svc, repo, func(onWrite func()) (*ApplyVerifyResult, error) {
				dev.onWrite = onWrite
				return svc.ApplyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")
			}
		}},
		{"gen2", func(t *testing.T) (*ConfigurationService, *mockRepository, sendFunc) {
			svc, repo := newGen2Service(t, &DeviceConfiguration{
				System: &SystemConfiguration{Device: &TypedDeviceConfig{Name: StringPtr("tv-office")}},
			})
			dev := fakeGen2DeviceWithChannels()
			return svc, repo, func(onWrite func()) (*ApplyVerifyResult, error) {
				dev.onWrite = onWrite
				return svc.ApplyDesiredConfig(context.Background(), 1, dev, "SNSW-001X16EU")
			}
		}},
	}
}

// Without the time of the end of a send, a reading made while it ran would count, so the device
// stays pending.
func TestApplyDesiredConfig_StaysPendingWhenTheEndTimeCannotBeStored(t *testing.T) {
	for _, tc := range sendCases() {
		for _, fails := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s end time fails %t", tc.name, fails), func(t *testing.T) {
				_, repo, send := tc.new(t)
				written := false

				result, err := send(func() {
					written = true
					if fails {
						repo.sentAtErr = errors.New("database is locked")
					}
				})

				require.NoError(t, err)
				require.True(t, written, "nothing was written")
				assert.Equal(t, !fails, result.ConfigApplied)
				assert.Equal(t, !fails, repo.devices[1].ConfigApplied)
				warned := slices.ContainsFunc(result.ApplyResult.Warnings, func(w string) bool {
					return strings.Contains(w, "time of this send")
				})
				assert.Equal(t, fails, warned, result.ApplyResult.Warnings)
			})
		}
	}
}

func TestApplyDesiredConfig_StoresTheTimeOfTheSendBeforeTheFirstWrite(t *testing.T) {
	for _, tc := range sendCases() {
		t.Run(tc.name, func(t *testing.T) {
			_, repo, send := tc.new(t)
			repo.devices[1].ConfigApplied, repo.devices[1].SettingsSentAt = true, &longAgo
			started := time.Now()
			var atFirstWrite time.Time
			var appliedAtFirstWrite bool
			_, err := send(func() {
				if atFirstWrite.IsZero() {
					atFirstWrite, appliedAtFirstWrite = *repo.devices[1].SettingsSentAt, repo.devices[1].ConfigApplied
				}
			})

			require.NoError(t, err)
			require.False(t, atFirstWrite.IsZero(), "nothing was written")
			assert.False(t, appliedAtFirstWrite, "a send that stops here leaves the device pending")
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
