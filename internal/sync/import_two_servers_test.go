package sync

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/service"
)

// A forced import fills a masked login from the stored record. Another server that saves a new
// login between that read and the write must not lose it (ginsys/shelly-manager#957): the archive
// held only a mask. SQLite has no row locks and serialises its writers, so the case runs on the
// servers only.
func TestImportTwoServersProviders(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			shared := providerImportConfig(t, name)
			dbA, dbB := openImportManager(t, shared), openImportManager(t, shared)
			require.NoError(t, dbA.GetDB().AutoMigrate(&configuration.DeviceConfig{}))
			logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
			require.NoError(t, err)

			device := &database.Device{
				IP: "192.0.2.19", MAC: "aabbccdd0957", Type: "switch", Name: "stored", LastSeen: time.Now(),
				Settings: `{"gen":1,"auth_enabled":true,"auth_user":"old","auth_pass":"oldpw"}`,
			}
			require.NoError(t, dbA.AddDevice(device))
			other := service.NewService(dbB, &config.Config{})

			// The row lock is checked in the statement too: what follows shows it only as long as
			// server B writes within the time it is given.
			locked := false
			require.NoError(t, dbA.GetDB().Callback().Query().After("gorm:query").
				Register("test:row-lock", func(tx *gorm.DB) {
					if tx.Statement.Table == "devices" && strings.Contains(tx.Statement.SQL.String(), "FOR UPDATE") {
						locked = true
					}
				}))

			// Right before the import writes the device, server B saves a new login. It either
			// commits at once or waits for the import's row lock. The import goes on only once
			// server B is at its own write, so server B's read is never later than the import's commit.
			done := make(chan error, 1)
			atWrite := make(chan struct{})
			var atWriteOnce sync.Once
			require.NoError(t, dbB.GetDB().Callback().Update().Before("gorm:update").
				Register("test:server-b-writes", func(*gorm.DB) { atWriteOnce.Do(func() { close(atWrite) }) }))
			fired := false
			require.NoError(t, dbA.GetDB().Callback().Update().Before("gorm:update").
				Register("test:login-on-server-b", func(tx *gorm.DB) {
					if fired || tx.Statement.Table != "devices" {
						return
					}
					fired = true
					go func() { done <- other.UpdateDeviceAuth(device.ID, "new", "newpw") }()
					select {
					case <-atWrite:
					case <-time.After(time.Minute):
						t.Error("server B did not reach its write")
					}
					// Without a row lock server B's write lands within this time.
					select {
					case loginErr := <-done:
						done <- loginErr
					case <-time.After(2 * time.Second):
					}
				}))

			_, err = NewSyncEngine(dbA, logger).ApplyImport(context.Background(), &ExportData{Devices: []DeviceData{{
				MAC: device.MAC, IP: device.IP, Type: "switch", Name: "archived",
				Settings: map[string]interface{}{"gen": 1, "auth_enabled": true, "auth_user": "old", "auth_pass": RedactedValue},
			}}}, ImportOptions{ForceOverwrite: true})
			require.NoError(t, err)
			require.True(t, fired, "the import did not write the device")
			assert.True(t, locked, "the import did not read the device with a row lock")

			select {
			case loginErr := <-done:
				require.NoError(t, loginErr, "server B")
			case <-time.After(time.Minute):
				t.Fatal("server B's login write did not return")
			}
			stored, err := dbB.GetDevice(device.ID)
			require.NoError(t, err)
			var settings map[string]any
			require.NoError(t, json.Unmarshal([]byte(stored.Settings), &settings))
			assert.Equal(t, "new", settings["auth_user"])
			assert.Equal(t, "newpw", settings["auth_pass"])
		})
	}
}
