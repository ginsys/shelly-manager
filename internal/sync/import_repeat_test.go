package sync

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	syncpkg "sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/provider/locktest"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/service"
)

// PostgreSQL looks for a deadlock after one second (deadlock_timeout). A lock limit no longer than
// that ends one side of a deadlock while the check ends the other, so neither goes on.
const (
	shortLockWait    = 1000  // milliseconds
	outlastsDeadlock = 10000 // milliseconds, for the case that must end in a deadlock check
)

// repeatImport is two servers on one database of the named kind, with devices stored. On PostgreSQL
// server B waits lockWait milliseconds for a row lock, on MySQL one second.
func repeatImport(t *testing.T, name string, lockWait int, macs ...string) (a, b *database.Manager, engine *SyncEngine, ids []uint, cfg provider.DatabaseConfig) {
	t.Helper()
	cfg = providerImportConfig(t, name)
	a = openImportManager(t, cfg)
	short := cfg
	if name == "mysql" {
		short.DSN += "&innodb_lock_wait_timeout=1"
	} else {
		short.DSN += fmt.Sprintf("?lock_timeout=%d", lockWait)
	}
	b = openImportManager(t, short)
	require.NoError(t, a.GetDB().AutoMigrate(&configuration.DeviceConfig{}))
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	for i, mac := range macs {
		device := &database.Device{
			IP: []string{"192.0.2.21", "192.0.2.22"}[i], MAC: mac, Type: "switch", Name: "stored", LastSeen: time.Now(),
			Settings: `{"auth_user":"old","auth_pass":"oldpw"}`,
		}
		require.NoError(t, a.AddDevice(device))
		ids = append(ids, device.ID)
	}
	return a, b, NewSyncEngine(a, logger), ids, cfg
}

func containsForUpdate(d *gorm.DB) bool {
	return strings.Contains(d.Statement.SQL.String(), "FOR UPDATE")
}

// archived is the entry an export of the stored device writes, under another name.
func archived(mac, ip string) DeviceData {
	return DeviceData{
		MAC: mac, IP: ip, Type: "switch", Name: "archived",
		Settings: map[string]interface{}{"auth_user": "old", "auth_pass": RedactedValue},
	}
}

func storedSettings(t *testing.T, db *database.Manager, id uint) map[string]any {
	t.Helper()
	device, err := db.GetDevice(id)
	require.NoError(t, err)
	var settings map[string]any
	require.NoError(t, json.Unmarshal([]byte(device.Settings), &settings))
	return settings
}

// An import whose first try lost against a lock counts what it wrote once, and takes the stored values
// it keeps from the rows as the next try finds them: a login saved between the two tries is kept.
func TestImportRepeatProviders(t *testing.T) {
	forced := ImportOptions{ForceOverwrite: true}

	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			t.Run("a repeated import starts from nothing", func(t *testing.T) {
				a, b, engine, ids, _ := repeatImport(t, name, shortLockWait, "aabbccdd0001")
				other := service.NewService(b, &config.Config{})
				data := &ExportData{Devices: []DeviceData{archived("aabbccdd0001", "192.0.2.21")}}
				commits := locktest.FailCommits(t, a.GetDB(), 1)
				commits.Between = func() { assert.NoError(t, other.UpdateDeviceAuth(ids[0], "new", "newpw")) }

				result, err := engine.ApplyImport(context.Background(), data, forced)

				require.NoError(t, err)
				assert.Equal(t, 1, result.Imported)
				assert.Equal(t, 1, result.Redacted)
				assert.Len(t, result.Changes, 1)
				assert.Equal(t, "newpw", storedSettings(t, a, ids[0])["auth_pass"])
				assert.Equal(t, RedactedValue, data.Devices[0].Settings["auth_pass"], "the import changed its input")
			})

			t.Run("two forced imports in opposite order", func(t *testing.T) {
				a, b, engine, ids, _ := repeatImport(t, name, outlastsDeadlock, "aabbccdd0001", "aabbccdd0002")
				logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
				require.NoError(t, err)
				// Each import waits, holding its first device, until the other holds its own.
				locked := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
				for i, db := range []*database.Manager{a, b} {
					var once syncpkg.Once
					require.NoError(t, db.GetDB().Callback().Query().After("gorm:query").Register("test:meet", func(d *gorm.DB) {
						if d.Statement.Table != "devices" || !containsForUpdate(d) {
							return
						}
						once.Do(func() {
							close(locked[i])
							select {
							case <-locked[1-i]:
							case <-time.After(30 * time.Second):
								t.Error("the other import never held its first device")
							}
						})
					}))
				}
				first, second := archived("aabbccdd0001", "192.0.2.21"), archived("aabbccdd0002", "192.0.2.22")
				imports := []struct {
					engine *SyncEngine
					data   *ExportData
				}{
					{engine, &ExportData{Devices: []DeviceData{first, second}}},
					{NewSyncEngine(b, logger), &ExportData{Devices: []DeviceData{
						archived("aabbccdd0002", "192.0.2.22"), archived("aabbccdd0001", "192.0.2.21"),
					}}},
				}
				var wg syncpkg.WaitGroup
				for _, in := range imports {
					wg.Add(1)
					go func() {
						defer wg.Done()
						result, err := in.engine.ApplyImport(context.Background(), in.data, forced)
						if assert.NoError(t, err) {
							assert.Equal(t, 2, result.Imported)
							assert.Equal(t, 2, result.Redacted)
						}
					}()
				}
				wg.Wait()
				for _, id := range ids {
					assert.Equal(t, "oldpw", storedSettings(t, a, id)["auth_pass"])
				}
			})

			t.Run("a login saved during a forced import", func(t *testing.T) {
				a, b, engine, ids, _ := repeatImport(t, name, shortLockWait, "aabbccdd0001")
				other := service.NewService(b, &config.Config{})
				lost, saved := make(chan struct{}), make(chan error, 1)
				var lostOnce, startOnce syncpkg.Once
				require.NoError(t, b.GetDB().Callback().Update().After("gorm:update").Register("test:lost", func(d *gorm.DB) {
					if provider.IsLockTimeout(d.Error) {
						lostOnce.Do(func() { close(lost) })
					}
				}))
				// The import holds the device row when it writes it; the save loses once against that lock.
				require.NoError(t, a.GetDB().Callback().Update().Before("gorm:update").Register("test:save", func(d *gorm.DB) {
					if d.Statement.Table != "devices" {
						return
					}
					startOnce.Do(func() {
						go func() { saved <- other.UpdateDeviceAuth(ids[0], "new", "newpw") }()
						select {
						case <-lost:
						case <-time.After(30 * time.Second):
							t.Error("the save never lost against the import's lock")
						}
					})
				}))

				result, err := engine.ApplyImport(context.Background(), &ExportData{Devices: []DeviceData{
					archived("aabbccdd0001", "192.0.2.21"),
				}}, forced)

				require.NoError(t, err)
				assert.Equal(t, 1, result.Imported)
				select {
				case err := <-saved:
					require.NoError(t, err, "the login save")
				case <-time.After(time.Minute):
					t.Fatal("the login save did not return")
				}
				assert.Equal(t, "newpw", storedSettings(t, a, ids[0])["auth_pass"])
			})

			t.Run("a lock error while reading the old configuration repeats the import", func(t *testing.T) {
				a, _, engine, _, _ := repeatImport(t, name, shortLockWait, "aabbccdd0001")
				failed := false
				require.NoError(t, a.GetDB().Callback().Query().Before("gorm:query").Register("test:deadlock", func(d *gorm.DB) {
					if d.Statement.Table == "device_configs" && !failed {
						failed = true
						_ = d.AddError(&mysql.MySQLError{Number: 1213, Message: "injected by a test"})
					}
				}))
				commits := locktest.FailCommits(t, a.GetDB(), 0)

				result, err := engine.ApplyImport(context.Background(), &ExportData{Devices: []DeviceData{
					archived("aabbccdd0001", "192.0.2.21"),
				}}, forced)

				require.NoError(t, err)
				assert.True(t, failed, "the old configuration was never read")
				assert.Equal(t, 1, result.Imported)
				assert.Equal(t, 2, commits.Began())
			})
		})
	}
}
