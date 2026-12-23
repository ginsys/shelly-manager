package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
)

// The device PUT writes only what the body sends (ginsys/shelly-manager#957). Here another writer
// commits right after the handler's read, which is before the service reads the row again.

// putAfterOtherWriter sends body and runs other right after the handler's read.
func putAfterOtherWriter(t *testing.T, handler *Handler, db *database.Manager, device *database.Device, body map[string]any, other func()) (int, string) {
	t.Helper()
	handler.DB = &readHookDB{DatabaseInterface: db, afterGetDevice: other}
	return putDevice(t, handler, body)
}

func TestUpdateDevice_WritesOnlyTheSentFields(t *testing.T) {
	seen := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	discovered := func(ip, firmware string) func(*testing.T, *database.Manager, uint) {
		return func(t *testing.T, db *database.Manager, id uint) {
			require.NoError(t, db.UpdateDeviceDiscovery(id, database.DiscoveryUpdate{
				IP: ip, Firmware: firmware, Status: "online", LastSeen: seen,
			}))
		}
	}
	cases := map[string]struct {
		other func(*testing.T, *database.Manager, uint)
		// movesVersion says that the other write moves updated_at, so a PUT with one is refused.
		movesVersion bool
		check        func(*testing.T, *database.Device)
	}{
		"a corrected address": {
			other: discovered("192.0.2.50", "1.0.0"), movesVersion: true,
			check: func(t *testing.T, got *database.Device) { assert.Equal(t, "192.0.2.50", got.IP) },
		},
		"a new firmware": {
			other: discovered("127.0.0.1:1", "2.0.0"), movesVersion: true,
			check: func(t *testing.T, got *database.Device) { assert.Equal(t, "2.0.0", got.Firmware) },
		},
		"a newer status": {
			other: func(t *testing.T, db *database.Manager, id uint) {
				require.NoError(t, db.RecordDeviceSeen(id, "offline", seen))
			},
			check: func(t *testing.T, got *database.Device) {
				assert.Equal(t, "offline", got.Status)
				assert.True(t, got.LastSeen.Equal(seen), "last_seen is %v, want %v", got.LastSeen, seen)
			},
		},
	}
	for name, tc := range cases {
		for _, versioned := range []bool{true, false} {
			label := name + ", without updated_at"
			if versioned {
				label = name + ", with updated_at"
			}
			t.Run(label, func(t *testing.T) {
				handler, db, device := loginDeviceHandler(t)
				body := map[string]any{"name": "Renamed"}
				if versioned {
					body["updated_at"] = readForPut(t, handler, device)["updated_at"]
				}

				code, answer := putAfterOtherWriter(t, handler, db, device, body, func() {
					time.Sleep(5 * time.Millisecond)
					tc.other(t, db, device.ID)
				})

				got, err := db.GetDevice(device.ID)
				require.NoError(t, err)
				tc.check(t, got)
				if versioned && tc.movesVersion {
					assert.Equal(t, http.StatusConflict, code, answer)
					assert.Equal(t, "Before", got.Name, "the refused PUT saves nothing")
					return
				}
				assert.Equal(t, http.StatusOK, code, answer)
				assert.Equal(t, "Renamed", got.Name)
			})
		}
	}
}

// A zero last_seen is not written: a status read that lands right before the save stays.
func TestUpdateDevice_AZeroLastSeenDoesNotUndoAStatusRead(t *testing.T) {
	handler, db, device := loginDeviceHandler(t)
	seen := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	fired := false
	require.NoError(t, db.GetDB().Callback().Update().Before("gorm:update").
		Register("test:status-read", func(tx *gorm.DB) {
			if fired || tx.Statement.Table != "devices" {
				return
			}
			fired = true
			// In the save's own transaction: SQLite has one writer at a time.
			assert.NoError(t, tx.Session(&gorm.Session{NewDB: true}).
				Exec("UPDATE devices SET last_seen = ? WHERE id = ?", seen, device.ID).Error)
		}))

	code, answer := putDevice(t, handler, map[string]any{"name": "Renamed", "last_seen": "0001-01-01T00:00:00Z"})

	require.Equal(t, http.StatusOK, code, answer)
	require.True(t, fired, "the save did not write the device")
	got, err := db.GetDevice(device.ID)
	require.NoError(t, err)
	assert.True(t, got.LastSeen.Equal(seen), "last_seen is %v, want %v", got.LastSeen, seen)
}

// Settings that are sent back as they were read are no change, so a setting that another writer
// changed meanwhile stays.
func TestUpdateDevice_SettingsSentBackUnchangedAreNotWritten(t *testing.T) {
	for name, stored := range map[string]string{
		"canonical text":                        loginADevice,
		"another spelling of the same document": `{ "note": "keep", "gen": 1, "auth_enabled": true, "auth_user": "old", "auth_pass": "oldpw" }`,
	} {
		t.Run(name, func(t *testing.T) {
			handler, db, device := loginDeviceHandlerWith(t, stored)
			body := map[string]any{"name": "Renamed", "settings": readForPut(t, handler, device)["settings"]}

			code, answer := putAfterOtherWriter(t, handler, db, device, body, func() {
				time.Sleep(5 * time.Millisecond)
				require.NoError(t, db.GetDB().Model(&database.Device{}).Where("id = ?", device.ID).
					Update("settings", `{"gen":1,"auth_enabled":true,"auth_user":"old","auth_pass":"oldpw","note":"changed"}`).Error)
			})

			require.Equal(t, http.StatusOK, code, answer)
			got, err := db.GetDevice(device.ID)
			require.NoError(t, err)
			assert.Equal(t, "Renamed", got.Name)
			var settings map[string]any
			require.NoError(t, json.Unmarshal([]byte(got.Settings), &settings))
			assert.Equal(t, "changed", settings["note"])
		})
	}
}

// The address is checked against the row that the save replaces: a bad address that the row held at
// the handler's read is a change once another writer corrected it.
func TestUpdateDevice_ABadAddressDoesNotReplaceACorrectedOne(t *testing.T) {
	handler, db, device := loginDeviceHandler(t)
	require.NoError(t, db.GetDB().Model(&database.Device{}).Where("id = ?", device.ID).Update("ip", "not a host!").Error)

	code, answer := putAfterOtherWriter(t, handler, db, device, map[string]any{"ip": "not a host!", "name": "Renamed"}, func() {
		time.Sleep(5 * time.Millisecond)
		require.NoError(t, db.GetDB().Model(&database.Device{}).Where("id = ?", device.ID).Update("ip", "192.0.2.50").Error)
	})

	assert.Equal(t, http.StatusBadRequest, code, answer)
	got, err := db.GetDevice(device.ID)
	require.NoError(t, err)
	assert.Equal(t, "192.0.2.50", got.IP)
	assert.Equal(t, "Before", got.Name, "the refused PUT saves nothing")
}
