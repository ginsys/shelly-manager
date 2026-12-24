package service

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// Two servers on one database never write an older device record over a newer one
// (ginsys/shelly-manager#957). Each server here is its own Manager and service, so clientMu of one
// does not hold the other back. Server B writes right after server A read the record.

// twoServers are two servers on one database and the device they share.
type twoServers struct {
	a, b *ShellyService
}

const sharedSettings = `{"gen":1,"auth_enabled":true,"auth_user":"old","auth_pass":"oldpw","note":"keep"}`

// device stores a fresh device and returns it as server A reads it.
func (s twoServers) device(t *testing.T) *database.Device {
	t.Helper()
	db := s.a.DB.(*database.Manager)
	if err := db.GetDB().Where("1 = 1").Delete(&database.Device{}).Error; err != nil {
		t.Fatal(err)
	}
	device := &database.Device{
		IP: "192.0.2.10", MAC: "68C63A123456", Type: "SHSW-25", Name: "Test Device", Firmware: "1.14.0",
		LastSeen: time.Now(), Settings: sharedSettings,
	}
	if err := db.AddDevice(device); err != nil {
		t.Fatal(err)
	}
	read, err := db.GetDevice(device.ID)
	if err != nil {
		t.Fatal(err)
	}
	return read
}

// hookedDB runs hook after GetDevice returns: once, or after every read with every set. It counts
// the reads.
type hookedDB struct {
	database.DatabaseInterface
	hook  func()
	every bool
	reads int
}

func (h *hookedDB) GetDevice(id uint) (*database.Device, error) {
	device, err := h.DatabaseInterface.GetDevice(id)
	h.reads++
	if h.hook != nil && (h.every || h.reads == 1) {
		h.hook()
	}
	return device, err
}

// afterRead puts hook right after server A's next read of the device, and returns the server A
// that does so.
func (s twoServers) afterRead(hook func()) *ShellyService {
	a := NewService(&hookedDB{DatabaseInterface: s.a.DB, hook: hook}, createTestConfig())
	return a
}

func storedDocument(t *testing.T, s *ShellyService, id uint) map[string]any {
	t.Helper()
	stored, err := s.DB.GetDevice(id)
	if err != nil {
		t.Fatal(err)
	}
	document := map[string]any{}
	if err := json.Unmarshal([]byte(stored.Settings), &document); err != nil {
		t.Fatalf("stored settings are not JSON: %v", err)
	}
	return document
}

func wantSettings(t *testing.T, s *ShellyService, id uint, want map[string]any) {
	t.Helper()
	document := storedDocument(t, s, id)
	for key, value := range want {
		if document[key] != value {
			t.Errorf("stored %s is %v, want %v", key, document[key], value)
		}
	}
}

func checkTwoServerWrites(t *testing.T, open func(t *testing.T) (*database.Manager, *database.Manager)) {
	t.Helper()
	dbA, dbB := open(t)
	servers := twoServers{a: NewService(dbA, createTestConfig()), b: NewService(dbB, createTestConfig())}

	// saveLoginOnB is the login a user types on server B.
	saveLoginOnB := func(t *testing.T, id uint) func() {
		return func() {
			if err := servers.b.UpdateDeviceAuth(id, "new", "newpw"); err != nil {
				t.Errorf("server B: UpdateDeviceAuth: %v", err)
			}
		}
	}
	// backfillOnB changes a key of the settings that is no login.
	backfillOnB := func(t *testing.T, device *database.Device) func() {
		return func() {
			mine := *device
			if err := servers.b.backfillDiscoverySettings(&mine, "SHSW-NEW", 1, true); err != nil {
				t.Errorf("server B: backfill: %v", err)
			}
		}
	}

	t.Run("a refused login is not cleared over a newer one", func(t *testing.T) {
		device := servers.device(t)
		a := servers.afterRead(saveLoginOnB(t, device.ID))

		if !a.clearRejectedLogin(device, "old", "oldpw") {
			t.Error("clearRejectedLogin said not to retry")
		}

		wantSettings(t, servers.b, device.ID, map[string]any{"auth_user": "new", "auth_pass": "newpw"})
	})

	t.Run("clearing a refused login keeps another server's setting", func(t *testing.T) {
		device := servers.device(t)
		a := servers.afterRead(backfillOnB(t, device))

		if !a.clearRejectedLogin(device, "old", "oldpw") {
			t.Error("clearRejectedLogin said not to retry")
		}

		wantSettings(t, servers.b, device.ID, map[string]any{"auth_user": nil, "auth_pass": nil, "model": "SHSW-NEW"})
	})

	t.Run("saving a working login keeps another server's setting", func(t *testing.T) {
		device := servers.device(t)
		a := servers.afterRead(backfillOnB(t, device))

		a.clientMu.Lock()
		err := a.saveWorkingLoginLocked(device, "prov", "provpw")
		a.clientMu.Unlock()
		if err != nil {
			t.Fatalf("saveWorkingLoginLocked: %v", err)
		}

		wantSettings(t, servers.b, device.ID, map[string]any{"auth_user": "prov", "auth_pass": "provpw", "model": "SHSW-NEW"})
	})

	t.Run("saving a working login keeps a login that changed", func(t *testing.T) {
		device := servers.device(t)
		a := servers.afterRead(saveLoginOnB(t, device.ID))

		a.clientMu.Lock()
		err := a.saveWorkingLoginLocked(device, "prov", "provpw")
		a.clientMu.Unlock()
		if err != nil {
			t.Fatalf("saveWorkingLoginLocked: %v", err)
		}

		wantSettings(t, servers.b, device.ID, map[string]any{"auth_user": "new", "auth_pass": "newpw"})
	})

	t.Run("a discovery backfill keeps another server's login", func(t *testing.T) {
		device := servers.device(t)
		a := servers.afterRead(saveLoginOnB(t, device.ID))

		if err := a.backfillDiscoverySettings(device, "SHSW-NEW", 1, true); err != nil {
			t.Fatalf("backfill: %v", err)
		}

		wantSettings(t, servers.b, device.ID, map[string]any{"auth_user": "new", "auth_pass": "newpw", "model": "SHSW-NEW"})
	})

	t.Run("a typed login wins and keeps another server's setting", func(t *testing.T) {
		device := servers.device(t)
		a := servers.afterRead(backfillOnB(t, device))

		if err := a.UpdateDeviceAuth(device.ID, "typed", "typedpw"); err != nil {
			t.Fatalf("UpdateDeviceAuth: %v", err)
		}

		wantSettings(t, servers.b, device.ID, map[string]any{"auth_user": "typed", "auth_pass": "typedpw", "model": "SHSW-NEW"})
	})

	t.Run("a login that loses every try is an error", func(t *testing.T) {
		device := servers.device(t)
		writes := 0
		db := &hookedDB{DatabaseInterface: dbA, every: true, hook: func() {
			writes++
			time.Sleep(5 * time.Millisecond) // MySQL keeps milliseconds
			err := dbB.GetDB().Model(&database.Device{}).Where("id = ?", device.ID).
				Update("name", fmt.Sprintf("write %d", writes)).Error
			if err != nil {
				t.Error(err)
			}
		}}

		err := NewService(db, createTestConfig()).UpdateDeviceAuth(device.ID, "typed", "typedpw")

		if err == nil {
			t.Error("UpdateDeviceAuth reported success without its login")
		}
		if db.reads != 5 {
			t.Errorf("the record was read %d times, want 5 tries", db.reads)
		}
		wantSettings(t, servers.b, device.ID, map[string]any{"auth_user": "old", "auth_pass": "oldpw"})
	})
}

func TestDeviceWrite_TwoServersSQLite(t *testing.T) {
	checkTwoServerWrites(t, func(t *testing.T) (*database.Manager, *database.Manager) {
		path := filepath.Join(t.TempDir(), "shared.db")
		open := func() *database.Manager {
			db, err := database.NewManagerFromPathWithLogger(path, createTestLogger(t))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			return db
		}
		return open(), open()
	})
}

// The same cases on a PostgreSQL and a MySQL server. Each subtest skips when its server is not
// configured; the Database Provider Migration job of the CI supplies both.
func TestDeviceWriteProviders_TwoServers(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			checkTwoServerWrites(t, func(t *testing.T) (*database.Manager, *database.Manager) {
				config := sharedServerConfig(t, name)
				open := func() *database.Manager {
					db, err := database.NewManagerWithLogger(config, createTestLogger(t))
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = db.Close() })
					return db
				}
				return open(), open()
			})
		})
	}
}

// sharedServerConfig makes an empty database on the named server and drops it after the test.
func sharedServerConfig(t *testing.T, name string) provider.DatabaseConfig {
	t.Helper()
	const dbName = "shelly_device_writes_test"
	env := func(key, fallback string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return fallback
	}
	var driver, adminDSN string
	var config provider.DatabaseConfig
	switch name {
	case "postgresql":
		host := os.Getenv("POSTGRES_TEST_HOST")
		if host == "" {
			t.Skip("PostgreSQL case requires POSTGRES_TEST_HOST")
		}
		at := fmt.Sprintf("%s:%s@%s:%s", env("POSTGRES_TEST_USER", "postgres"), env("POSTGRES_TEST_PASSWORD", "postgres"), host, env("POSTGRES_TEST_PORT", "5432"))
		driver, adminDSN = "pgx", "postgres://"+at+"/postgres?sslmode=disable"
		config = provider.DatabaseConfig{Provider: "postgresql", DSN: "postgres://" + at + "/" + dbName, Options: map[string]string{"sslmode": "disable"}}
	default:
		host := os.Getenv("MYSQL_TEST_HOST")
		if host == "" {
			t.Skip("MySQL case requires MYSQL_TEST_HOST")
		}
		at := fmt.Sprintf("%s:%s@tcp(%s:%s)", env("MYSQL_TEST_USER", "root"), env("MYSQL_TEST_PASSWORD", "root"), host, env("MYSQL_TEST_PORT", "3306"))
		driver, adminDSN = "mysql", at+"/"
		// No parseTime in the DSN, as the documents write it: the provider adds it.
		config = provider.DatabaseConfig{Provider: "mysql", DSN: at + "/" + dbName, Options: map[string]string{"tls": "false"}}
	}
	config.MaxOpenConns, config.MaxIdleConns, config.LogLevel = 5, 2, "error"

	admin, err := sql.Open(driver, adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	if err := admin.Ping(); err != nil {
		t.Fatalf("%s is configured but not reachable: %v", name, err)
	}
	_, _ = admin.Exec("DROP DATABASE IF EXISTS " + dbName)
	if _, err := admin.Exec("CREATE DATABASE " + dbName); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec("DROP DATABASE IF EXISTS " + dbName) })
	return config
}
