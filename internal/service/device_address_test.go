package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

const noAddressSentence = "The address of this device is not known. Search for devices to find it."

// takeAddress is a search that finds another device at address.
func takeAddress(t *testing.T, service *ShellyService, address string) {
	t.Helper()
	_, _, _, err := service.DB.UpsertDeviceFromDiscovery("68C63A000099", database.DiscoveryUpdate{
		IP: address, Status: "online", LastSeen: time.Now(),
	}, "made-up other")
	assert.NoError(t, err)
}

// A client made before the record lost its address is used no more, also by a caller that read the
// record before.
func TestDeviceWithoutAddress_ACachedClientSendsNothing(t *testing.T) {
	dev := &identityDevice{mac: identityReportedMAC}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		dev.handler(w, r)
	}))
	t.Cleanup(server.Close)
	service, device := serviceWithDeviceAt(t, strings.TrimPrefix(server.URL, "http://"), identityStoredMAC, identityNoLogin)
	_, err := service.GetDeviceStatus(device.ID)
	require.NoError(t, err)
	before, err := service.DB.GetDevice(device.ID)
	require.NoError(t, err)
	asked := requests.Load()
	require.NotZero(t, asked)

	takeAddress(t, service, before.IP)
	_, err = service.getClient(before)

	require.ErrorIs(t, err, configuration.ErrNoAddress)
	assert.Equal(t, asked, requests.Load(), "the device at the old address was asked")
}

// The record can lose its address inside one read of the settings: the reason is that, not a read
// that failed.
func TestDeviceWithoutAddress_LostDuringAReadIsTheReason(t *testing.T) {
	service, device := identityFixture(t, &identityDevice{mac: identityReportedMAC}, identityStoredMAC, identityNoLogin)
	service.DB = &repointedAfterFirstRead{DatabaseInterface: service.DB, change: func(d *database.Device) { d.IP = "" }}

	_, reason, err := service.readDeviceSettings(device.ID, nil)

	require.ErrorIs(t, err, configuration.ErrNoAddress)
	assert.Equal(t, database.ProblemNoAddress, reason)
}

// An update started for a device that loses its address before the request says that, not that it
// is worth trying again.
func TestStartFirmwareUpdate_ARecordThatLosesItsAddress(t *testing.T) {
	for _, gen := range []int{1, 2} {
		t.Run(fmt.Sprintf("generation %d", gen), func(t *testing.T) {
			plug := newFirmwarePlug(gen)
			service, id := storedPlug(t, plug)
			record, err := service.DB.GetDevice(id)
			require.NoError(t, err)
			plug.onOffer = func() { takeAddress(t, service, record.IP) }

			err = service.StartFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, newVersion)

			assert.ErrorIs(t, err, configuration.ErrNoAddress)
			updates, _ := plug.counts()
			assert.Zero(t, updates)
		})
	}
}

// A record without an address reaches no device: every way to one says why instead
// (ginsys/shelly-manager#1153).
func TestDeviceWithoutAddress_SaysSoOnEveryPath(t *testing.T) {
	for name, settings := range map[string]string{
		"no login":           `{"gen":1}`,
		"with a saved login": `{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"made-up"}`,
	} {
		t.Run(name, func(t *testing.T) {
			db := createTestDB(t)
			service := NewService(db, createTestConfig())
			device := &database.Device{
				MAC: "68C63A000001", Name: "made-up", Status: "offline", LastSeen: time.Now(),
				Settings: settings, DesiredConfig: `{}`,
			}
			require.NoError(t, db.AddDevice(device))
			ctx := context.Background()

			for path, call := range map[string]func() error{
				"read into the manager": func() error { _, err := service.ImportDeviceConfig(device.ID); return err },
				"read":                  func() error { _, err := service.ReadDeviceConfig(device.ID); return err },
				"send":                  func() error { _, err := service.ApplyDesiredConfig(ctx, device.ID); return err },
				"compare":               func() error { _, err := service.DetectConfigDrift(device.ID); return err },
				"status":                func() error { _, err := service.GetDeviceStatus(device.ID); return err },
				"energy":                func() error { _, err := service.GetDeviceEnergy(device.ID, 0); return err },
				"switch":                func() error { return service.ControlDevice(device.ID, "on", nil) },
				"restart":               func() error { return service.ControlDevice(device.ID, "reboot", nil) },
				"firmware":              func() error { _, err := service.ReadFirmware(ctx, device.ID, true); return err },
				"firmware update": func() error {
					return service.StartFirmwareUpdate(ctx, device.ID, device.MAC, "1.0", "1.1")
				},
			} {
				t.Run(path, func(t *testing.T) {
					err := call()
					require.ErrorIs(t, err, configuration.ErrNoAddress)
					require.ErrorIs(t, err, configuration.ErrDeviceIdentity)
					assert.Contains(t, err.Error(), noAddressSentence)
				})
			}

			t.Run("check of all devices", func(t *testing.T) {
				last := check(t, service)
				require.Len(t, last.Problems, 1)
				assert.Equal(t, database.ProblemNoAddress, last.Problems[0].Reason)
			})
		})
	}
}
