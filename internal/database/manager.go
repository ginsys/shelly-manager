package database

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// Manager is the database manager that uses the provider abstraction layer
type Manager struct {
	provider provider.DatabaseProvider
	factory  *provider.Factory
	logger   *logging.Logger
	// step is the highest upgrade step this program knows; serving is nil for a command.
	step    int
	serving *serving
	// unlock releases the lock on a SQLite file; nil where there is none.
	unlock func()
	// key is nil for a backup file that was opened: its key is not this server's to compare.
	key *keyWatch
}

// NewManager creates a new database manager using provider abstraction
func NewManager(config provider.DatabaseConfig) (*Manager, error) {
	return NewManagerWithLogger(config, logging.GetDefault())
}

// NewManagerWithLogger creates a new database manager with custom logger. A restore staged before
// the last stop is applied first.
func NewManagerWithLogger(config provider.DatabaseConfig, logger *logging.Logger) (*Manager, error) {
	return newManager(config, logger, true, true)
}

// NewManagerKeepingRestore opens the database as NewManagerWithLogger does but leaves a staged
// restore alone. A short-lived command uses it: it may run while the server owns the database, and
// only the server's own start may swap the file.
func NewManagerKeepingRestore(config provider.DatabaseConfig, logger *logging.Logger) (*Manager, error) {
	return newManager(config, logger, false, true)
}

// openBackupFile opens the database of a backup, or makes one. Its key row is left unread.
func openBackupFile(config provider.DatabaseConfig, logger *logging.Logger) (*Manager, error) {
	return newManager(config, logger, false, false)
}

// newManager opens the database. server: this is a server start. checkKey: the key has to fit it.
func newManager(config provider.DatabaseConfig, logger *logging.Logger, server, checkKey bool) (*Manager, error) {
	if logger == nil {
		logger = logging.GetDefault()
	}

	// Create provider factory
	factory := provider.NewFactory(logger)

	// Validate configuration
	if err := factory.ValidateConfig(config.Provider, config); err != nil {
		return nil, fmt.Errorf("invalid database configuration: %w", err)
	}

	// A restore staged before the last stop is swapped in now, before anything opens the file. If the
	// restored database then cannot be opened or migrated, the previous one is put back and opened.
	livePath, restorable := RestoreTarget(config)
	// A server with a key does not start where it cannot take the lock.
	takeLock := func() (*fileLock, error) {
		if file, ok := lockTarget(config); ok {
			return lockDatabase(file, server && config.Key != nil, logger)
		}
		return &fileLock{}, nil
	}
	lock, err := takeLock()
	if err != nil {
		return nil, err
	}
	applied := server && restorable && restore.ApplyPending(livePath, logger)
	// Only a server start applies a restore, and only a server is entered in the server list.
	m, err := openManager(factory, config, logger, server, checkKey, lock)
	// The old key counts only beside a current one: alone it starts neither database.
	old := config.OldKey
	if config.Key == nil {
		old = nil
	}
	if err != nil && applied && !errors.As(err, new(settled)) && !keyFitsNeither(livePath, config.Key, old) &&
		restore.Rollback(livePath, err, logger) {
		lock.release()
		if lock, err = takeLock(); err != nil {
			return nil, err
		}
		m, err = openManager(factory, config, logger, server, checkKey, lock)
	}
	// Before anything can make a backup: a file without passwords put in place by hand is live now.
	if err == nil && server {
		if err = forgetNoPasswords(m.GetDB()); err != nil {
			_ = m.Close()
		}
	}
	if err != nil {
		lock.release()
		return nil, err
	}
	m.unlock = lock.release
	return m, nil
}

// lockDatabase holds the lock that shuts out the restore command, for as long as the database is open.
// A server with a key takes it exclusively where no other program holds it: its pass may need that.
func lockDatabase(live string, required bool, logger *logging.Logger) (*fileLock, error) {
	// The first start makes the directory later, when it connects; the lock needs it now.
	_ = os.MkdirAll(filepath.Dir(live), 0o755) // #nosec G301 -- the mode the SQLite provider uses
	if required {
		if alone, err := restore.LockAlone(live); err == nil {
			return &fileLock{file: live, alone: alone}, nil
		}
	}
	release, err := restore.Lock(live, false)
	switch {
	case errors.Is(err, restore.ErrLocked):
		return nil, errChangeElsewhere
	case err != nil && required:
		return nil, fmt.Errorf("the lock file %s cannot be taken, and a server with an encryption key does not start without it: %w",
			restore.LockPath(live), err)
	case err != nil:
		logger.WithFields(map[string]any{"file": restore.LockPath(live), "error": err.Error(), "component": "database"}).
			Warn("The database lock cannot be taken, so the restore command does not see this program")
		return &fileLock{}, nil
	}
	return &fileLock{file: live, shared: release}, nil
}

// RestoreTarget returns the SQLite file a restore replaces for this configuration, or false when the
// provider is not SQLite or its DSN is not a plain file path.
func RestoreTarget(config provider.DatabaseConfig) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(config.Provider)) {
	case "sqlite", "sqlite3":
		return restore.LivePath(config.DSN)
	}
	return "", false
}

// lockTarget is the SQLite file that is locked: also one named with a file: address, which a restore
// refuses to replace.
func lockTarget(config provider.DatabaseConfig) (string, bool) {
	address, isAddress := strings.CutPrefix(config.DSN, "file:")
	if !isAddress {
		return RestoreTarget(config)
	}
	// SQLite reads nothing after a '#' of a URI.
	address, _, _ = strings.Cut(address, "#")
	_, query, _ := strings.Cut(address, "?")
	if options, _ := url.ParseQuery(query); options.Get("mode") == "memory" {
		return "", false
	}
	config.DSN = address
	path, ok := RestoreTarget(config)
	// SQLite reads the address as a URI and decodes its escapes.
	if decoded, err := url.PathUnescape(path); err == nil {
		path = decoded
	}
	// A database in memory has no file, also where its name is escaped.
	return path, ok && path != ":memory:"
}

// openManager creates the provider, connects, and upgrades the database.
func openManager(factory *provider.Factory, config provider.DatabaseConfig, logger *logging.Logger, server, checkKey bool,
	lock *fileLock) (m *Manager, err error) {
	steps := upgradeSteps()
	config.ServerStep = steps[len(steps)-1].number

	// Create provider instance
	dbProvider, err := factory.Create(config.Provider)
	if err != nil {
		return nil, fmt.Errorf("failed to create database provider: %w", err)
	}

	// Connect to database
	if err = dbProvider.Connect(config); err != nil {
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	manager := &Manager{provider: dbProvider, factory: factory, logger: logger, step: config.ServerStep}
	defer func() {
		if err != nil {
			if closeErr := manager.Close(); closeErr != nil {
				logger.WithFields(map[string]any{"closeError": closeErr}).Error("Failed to close database provider after a failed start")
			}
		}
	}()

	// Before anything changes the database: a refused server is left as it was.
	if err = requireSupportedMySQL(config.RequireSupportedMySQL, dbProvider.GetDB()); err != nil {
		return nil, err
	}

	// PostgreSQL and MySQL check each new connection as well; SQLite is checked here only.
	if err = checkServerStep(context.Background(), dbProvider.GetDB(), manager.step); err != nil {
		return nil, err
	}

	// Before the first write: a server whose key does not fit the database changes nothing.
	if checkKey {
		manager.key = &keyWatch{key: config.Key, logger: logger, lost: make(chan struct{})}
		if server {
			manager.key.server, manager.key.old, manager.key.lostID = true, config.OldKey, config.LostKeyID
		}
		var state keyState
		if state, err = manager.key.beforeStart(dbProvider.GetDB()); err != nil {
			return nil, err
		}
		switch {
		case state.due && !lock.exclusive():
			return nil, lock.busy()
		// The step that makes the table shuts older servers out: it does not run where the pass cannot.
		case server && config.Key != nil && !state.table && !lock.exclusive() &&
			stepsPending(dbProvider.GetDB(), []upgradeStep{{number: keyStep}}):
			return nil, lock.busy()
		// Without the table an upgrade step can still make it, and the pass is then due.
		case !state.due && !state.owed && (state.table || !stepsPending(dbProvider.GetDB(), steps)):
			if err = lock.share(); err != nil {
				return nil, err
			}
		}
	}

	if err = upgradeDatabase(dbProvider.GetDB(), logger, steps, upgradeWaitLimit); err != nil {
		return nil, err
	}

	// A server is listed before it writes anything else, but for the pass, which wants none listed.
	if server {
		if err = manager.key.changeKey(dbProvider.GetDB(), lock); err != nil {
			return nil, err
		}
		if err = lock.share(); err != nil {
			return nil, err
		}
		if manager.serving, err = startServing(dbProvider.GetDB(), logger, manager.step, manager.key); err != nil {
			return nil, err
		}
	}
	if server && manager.key != nil && config.Key == nil {
		logger.WithFields(map[string]any{"component": "database"}).
			Warn("Passwords are stored readable: no encryption key is set.")
	}

	if err = afterOpen(dbProvider.GetDB()); err != nil {
		return nil, err
	}

	warnFoldedCollationMySQL(dbProvider.GetDB(), logger)

	// The enrolment columns were added as nullable; rows from before them become legacy.
	if err := backfillEnrolmentState(dbProvider.GetDB()); err != nil {
		return nil, err
	}

	logger.WithFields(map[string]any{
		"provider": config.Provider,
		"version":  dbProvider.Version(),
	}).Info("Database connection established and schema migrated successfully")

	return manager, nil
}

// afterOpen runs on each database that a manager opened. Only a test build replaces it (sealtests.go).
var afterOpen = func(*gorm.DB) error { return nil }

// GetDB returns the underlying GORM database instance
func (m *Manager) GetDB() *gorm.DB {
	return m.provider.GetDB()
}

// Close takes this server off the server list and closes the database connection. Call it only once
// the server writes nothing any more.
func (m *Manager) Close() error {
	if m.serving != nil {
		if err := m.serving.stop(m.provider.GetDB()); err != nil {
			m.logger.WithFields(map[string]any{"error": err.Error(), "component": "database"}).
				Warn("Failed to remove this server from the server list; its row expires by itself")
		}
		m.serving = nil
	}
	err := m.provider.Close()
	if m.unlock != nil {
		m.unlock()
	}
	return err
}

// Ping checks the database connection
func (m *Manager) Ping() error {
	return m.provider.Ping()
}

// KeyLost is closed when the key no longer fits the database while this server runs: it then stops.
// It is nil, and never closed, where no database was checked.
func (m *Manager) KeyLost() <-chan struct{} {
	if m.key == nil {
		return nil
	}
	return m.key.lost
}

// KeyRefusal is why the key no longer fits, or nil.
func (m *Manager) KeyRefusal() error {
	if m.key == nil {
		return nil
	}
	if why := m.key.refused.Load(); why != nil {
		return *why
	}
	return nil
}

// Ready says why this server may not serve from the database, or nil: its key no longer fits, the
// database does not answer, or it needs a newer server.
func (m *Manager) Ready(ctx context.Context) error {
	if why := m.KeyRefusal(); why != nil {
		return why
	}
	return checkServerStep(ctx, m.GetDB(), m.step)
}

// checkServerStep is provider.CheckServerStep on db, bounded: a locked table ends the check instead
// of hanging it.
func checkServerStep(ctx context.Context, db *gorm.DB, step int) error {
	limited, done := context.WithTimeout(ctx, serverRenewLimit)
	defer done()
	return provider.CheckServerStep(step, readInt(db.WithContext(limited)))
}

// Migrate performs database migration
func (m *Manager) Migrate(models ...interface{}) error {
	return m.provider.Migrate(models...)
}

// DropTables drops the specified tables
func (m *Manager) DropTables(models ...interface{}) error {
	return m.provider.DropTables(models...)
}

// BeginTransaction starts a new database transaction
func (m *Manager) BeginTransaction() (provider.Transaction, error) {
	return m.provider.BeginTransaction()
}

// GetStats returns database performance statistics
func (m *Manager) GetStats() provider.DatabaseStats {
	return m.provider.GetStats()
}

// GetProvider returns the database provider instance
func (m *Manager) GetProvider() provider.DatabaseProvider {
	return m.provider
}

// GetProviderInfo returns information about the current database provider
func (m *Manager) GetProviderInfo() (string, string) {
	return m.provider.Name(), m.provider.Version()
}

// GetSupportedProviders returns a list of supported database providers
func (m *Manager) GetSupportedProviders() []string {
	return m.factory.ListSupportedProviders()
}

// GetProviderDetails returns detailed information about a provider
func (m *Manager) GetProviderDetails(providerType string) (*provider.ProviderInfo, error) {
	return m.factory.GetProviderInfo(providerType)
}

// MigrateProvider helps migrate from one database provider to another
func (m *Manager) MigrateProvider(targetConfig provider.DatabaseConfig) error {
	// This would be implemented as part of the migration system
	// For now, return an error indicating the feature is planned
	return fmt.Errorf("provider migration not yet implemented - coming in Phase 6.4")
}

// Legacy compatibility methods to maintain existing API

// AddDevice adds a device to the database (legacy compatibility)
func (m *Manager) AddDevice(device *Device) error {
	db := m.GetDB()

	// Note: Device settings validation can be added here if needed

	// Log the operation
	start := time.Now()
	result := db.Create(device)
	duration := time.Since(start)

	if result.Error != nil {
		m.logger.WithFields(map[string]any{
			"device_ip":  device.IP,
			"device_mac": device.MAC,
			"error":      result.Error.Error(),
			"duration":   duration,
			"operation":  "create",
			"table":      "devices",
			"component":  "database",
		}).Error("Database operation failed")
		return result.Error
	}

	m.logger.WithFields(map[string]any{
		"device_id":  device.ID,
		"device_ip":  device.IP,
		"device_mac": device.MAC,
		"duration":   duration,
		"operation":  "create",
		"table":      "devices",
		"component":  "database",
	}).Info("Device added successfully")

	return nil
}

// GetDevices retrieves all devices (legacy compatibility)
func (m *Manager) GetDevices() ([]Device, error) {
	var devices []Device

	start := time.Now()
	result := m.GetDB().Find(&devices)
	duration := time.Since(start)

	if result.Error != nil {
		m.logger.WithFields(map[string]any{
			"error":     result.Error.Error(),
			"duration":  duration,
			"operation": "select",
			"table":     "devices",
			"component": "database",
		}).Error("Database operation failed")
		return nil, result.Error
	}

	m.logger.WithFields(map[string]any{
		"count":     len(devices),
		"duration":  duration,
		"operation": "select",
		"table":     "devices",
		"component": "database",
	}).Debug("Retrieved devices successfully")

	return devices, nil
}

// GetDevice retrieves a device by ID (legacy compatibility)
func (m *Manager) GetDevice(id uint) (*Device, error) {
	var device Device

	start := time.Now()
	result := m.GetDB().First(&device, id)
	duration := time.Since(start)

	if result.Error != nil {
		m.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     result.Error.Error(),
			"duration":  duration,
			"operation": "select",
			"table":     "devices",
			"component": "database",
		}).Error("Database operation failed")
		return nil, result.Error
	}

	return &device, nil
}

// keepStoredTimes gives a device with a zero created_at or last_seen the values that are stored
// for it, so that a whole-row save never writes a zero time (ginsys/shelly-manager#515). A request
// body that leaves them out decodes to zero times. MySQL rejects a zero datetime with error 1292,
// and SQLite and PostgreSQL would store it. A device that has no stored row is left as it is.
func (m *Manager) keepStoredTimes(device *Device) error {
	if device.ID == 0 || (!device.CreatedAt.IsZero() && !device.LastSeen.IsZero()) {
		return nil
	}
	var stored Device
	err := m.GetDB().Select("created_at", "last_seen").Where("id = ?", device.ID).Take(&stored).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if device.CreatedAt.IsZero() {
		device.CreatedAt = stored.CreatedAt
	}
	if device.LastSeen.IsZero() {
		device.LastSeen = stored.LastSeen
	}
	return nil
}

// ErrDeviceVersionChanged means a conditional save found no row with that id and that updated_at:
// another writer saved the device after the caller read it (ginsys/shelly-manager#509).
var ErrDeviceVersionChanged = errors.New("the device row changed since it was read")

// deviceConfigColumns are the columns of the device row that other writers own: the template and
// overrides routes, the derivation of the desired configuration and the apply
// (ginsys/shelly-manager#572). The device PUT never writes them. pending_reboot is read-only on the
// model and needs no entry.
var deviceConfigColumns = []string{"template_ids", "overrides", "desired_config", "config_applied"}

// NextDeviceVersion is configuration.NextDeviceVersion for the writers here and above.
func NextDeviceVersion(stored time.Time) time.Time {
	return configuration.NextDeviceVersion(stored)
}

// UpdateDeviceIfVersion is the save of the device PUT. It writes the columns of the device that the
// PUT owns, which is all of them except deviceConfigColumns and the ones named in omit (the fields
// the request did not send, ginsys/shelly-manager#957), but only where the stored updated_at is
// still version. Check and save are one UPDATE, so no writer can commit between them.
// It returns ErrDeviceVersionChanged when the row exists with another updated_at, and
// gorm.ErrRecordNotFound when no device has that id. version must be a value read from the
// database, so that it survives the timestamp round trip of the driver.
func (m *Manager) UpdateDeviceIfVersion(device *Device, version time.Time, omit ...string) error {
	if err := m.keepStoredTimes(device); err != nil {
		return err
	}
	// GORM stamps updated_at from its own clock on an update, so that clock is the one to set.
	next := NextDeviceVersion(version)
	device.UpdatedAt = next
	db := m.GetDB().Session(&gorm.Session{NowFunc: func() time.Time { return next }})
	omitted := append(append([]string{}, deviceConfigColumns...), omit...)
	var saved int64
	err := provider.RepeatTransaction(db, func(tx *gorm.DB) error {
		result := tx.Model(device).Where("updated_at = ?", version).Select("*").Omit(omitted...).Updates(device)
		saved = result.RowsAffected
		if result.Error != nil || saved == 0 || slices.Contains(omit, "name") {
			return result.Error
		}
		// A name that the caller sends is a person's, also where it is the one a search gave.
		return tx.Table("devices").Where("id = ?", device.ID).UpdateColumn("search_name", "").Error
	})
	if err != nil {
		m.logger.WithFields(map[string]any{
			"device_id": device.ID,
			"error":     err.Error(),
			"operation": "update-if-version",
			"table":     "devices",
			"component": "database",
		}).Error("Database operation failed")
		return err
	}
	if saved > 0 {
		return nil
	}
	// The UPDATE always sets a new updated_at, so a matched row counts as changed on every driver.
	// Zero rows therefore means no match.
	return missingOrChanged(m.GetDB(), device.ID)
}

// missingOrChanged says why a write that named a version matched no row: gorm.ErrRecordNotFound
// when no device has that id, else ErrDeviceVersionChanged.
func missingOrChanged(db *gorm.DB, id uint) error {
	var found int64
	if err := db.Model(&Device{}).Where("id = ?", id).Count(&found).Error; err != nil {
		return err
	}
	if found == 0 {
		return gorm.ErrRecordNotFound
	}
	return ErrDeviceVersionChanged
}

// RecordDeviceSeen stores what a status read observed: the status and the last seen time. It is
// one UPDATE of those two columns and it does not move updated_at. updated_at is the version of
// the device that a client edits (ginsys/shelly-manager#502), and an observation is not an edit.
// It reports gorm.ErrRecordNotFound when no device has that id.
func (m *Manager) RecordDeviceSeen(id uint, status string, lastSeen time.Time) error {
	return m.updateDeviceColumns(id, "record-seen", map[string]any{"status": status, "last_seen": lastSeen}, false)
}

// UpdateDeviceSettings stores the settings text of a device and no other column
// (ginsys/shelly-manager#565), but only where the stored updated_at is still version: the one of the
// row the caller built the text from. Check and save are one UPDATE, so no writer, on this server or
// another, can commit between the caller's read and the save without being noticed
// (ginsys/shelly-manager#957). It moves updated_at, so every other writer that read the old settings
// notices too. It returns ErrDeviceVersionChanged when the row exists with another updated_at, and
// gorm.ErrRecordNotFound when no device has that id.
func (m *Manager) UpdateDeviceSettings(id uint, settings string, version time.Time) error {
	// The save of a login a device already has is tried again: the device cannot be asked for it later.
	var saved int64
	err := provider.Repeat(context.Background(), func() error {
		result := m.GetDB().Model(&Device{}).Where("id = ? AND updated_at = ?", id, version).
			UpdateColumns(map[string]any{"settings": settings, "updated_at": NextDeviceVersion(version)})
		saved = result.RowsAffected
		return result.Error
	})
	if err != nil {
		m.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
			"operation": "update-settings",
			"table":     "devices",
			"component": "database",
		}).Error("Database operation failed")
		return err
	}
	if saved > 0 {
		return nil
	}
	return missingOrChanged(m.GetDB(), id)
}

// UpdateDeviceDiscovery stores what a discovery found again about a known device (address, type,
// firmware, status and last seen time) and no other column (ginsys/shelly-manager#572). Only tests
// call it: the discovery upsert writes the same way, over the row that it locked. An empty
// update.Type means the discovery could not name the model, and the stored type stays. It moves
// updated_at only when the address, the type or the firmware changed, because those are fields a
// client edits; otherwise it writes the status and the last seen time as RecordDeviceSeen does, and
// no other column (ginsys/shelly-manager#583). It reports gorm.ErrRecordNotFound when no device has
// that id.
func (m *Manager) UpdateDeviceDiscovery(id uint, update DiscoveryUpdate) error {
	err := writeDiscovery(m.GetDB(), id, update)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) && !errors.Is(err, ErrDeviceVersionChanged) {
		m.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
			"operation": "update-discovery",
			"table":     "devices",
			"component": "database",
		}).Error("Database operation failed")
	}
	return err
}

// writeDiscovery is UpdateDeviceDiscovery on the handle given, which can be a transaction.
func writeDiscovery(db *gorm.DB, id uint, update DiscoveryUpdate) error {
	var stored Device
	if err := db.Select("ip", "type", "firmware").Where("id = ?", id).First(&stored).Error; err != nil {
		return err
	}
	return writeDiscoveryOver(db, id, stored, update)
}

// writeDiscoveryOver writes the discovery over stored, which holds what the row holds now.
func writeDiscoveryOver(db *gorm.DB, id uint, stored Device, update DiscoveryUpdate) error {
	columns := map[string]any{"status": update.Status, "last_seen": update.LastSeen}
	edited := stored.IP != update.IP || stored.Firmware != update.Firmware ||
		(update.Type != "" && stored.Type != update.Type)
	if edited {
		columns["ip"], columns["firmware"] = update.IP, update.Firmware
		if update.IP == "" {
			// NULL itself: a write by column map passes no serializer.
			columns["ip"] = nil
		}
		if update.Type != "" {
			columns["type"] = update.Type
		}
	}
	return writeDeviceColumns(db, id, columns, edited)
}

// UpdateDeviceFirmware stores the firmware version that a reading of a device holds, and no other
// column: a change made to the record while the device was read stays. An equal version writes
// nothing, so updated_at, the version of the record that a client edits, moves only with the
// firmware: the write names the version it compared with, and compares again when another writer
// moved it first. It reports gorm.ErrRecordNotFound when no device has that id and
// ErrDeviceVersionChanged when every attempt lost to another writer.
func (m *Manager) UpdateDeviceFirmware(id uint, firmware string) error {
	for range deviceColumnsAttempts {
		var stored Device
		err := m.GetDB().Select("firmware", "updated_at").Where("id = ?", id).First(&stored).Error
		if err != nil || stored.Firmware == firmware {
			return err
		}
		result := m.GetDB().Model(&Device{}).Where("id = ? AND updated_at = ?", id, stored.UpdatedAt).
			UpdateColumns(map[string]any{"firmware": firmware, "updated_at": NextDeviceVersion(stored.UpdatedAt)})
		if result.Error != nil || result.RowsAffected > 0 {
			return result.Error
		}
	}
	return ErrDeviceVersionChanged
}

// deviceColumnsAttempts bounds the retries of a versioned column write that keeps meeting another
// writer that moved updated_at between its read and its write.
const deviceColumnsAttempts = 5

// updateDeviceColumns is one UPDATE of the named columns of one device. UpdateColumns runs no
// hooks, so BeforeSave cannot seed a column that this call does not name. An edit also moves
// updated_at, the version of the device PUT, to a value past the stored one: MySQL keeps
// milliseconds, so the clock alone can land on the stored value inside one millisecond and leave
// a PUT that read the older row passing its version check. The write names the version it read,
// as UpdateDeviceIfVersion does, and reads again when another writer moved it first. A missing
// device is the only error that is not the driver's.
func (m *Manager) updateDeviceColumns(id uint, operation string, columns map[string]any, moveVersion bool) error {
	err := writeDeviceColumns(m.GetDB(), id, columns, moveVersion)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) && !errors.Is(err, ErrDeviceVersionChanged) {
		m.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
			"operation": operation,
			"table":     "devices",
			"component": "database",
		}).Error("Database operation failed")
	}
	return err
}

func writeDeviceColumns(db *gorm.DB, id uint, columns map[string]any, moveVersion bool) error {
	for attempt := 0; attempt < deviceColumnsAttempts; attempt++ {
		query := db.Model(&Device{}).Where("id = ?", id)
		if moveVersion {
			var stored Device
			// FOR UPDATE reads the latest committed row. Inside a REPEATABLE READ transaction (the
			// MySQL default) a plain read keeps the snapshot of the first read, so every retry
			// would see the old version. SQLite has no row locks and ignores the clause.
			if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Select("updated_at").Where("id = ?", id).First(&stored).Error; err != nil {
				return err
			}
			columns["updated_at"] = NextDeviceVersion(stored.UpdatedAt)
			query = query.Where("updated_at = ?", stored.UpdatedAt)
		}
		result := query.UpdateColumns(columns)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected > 0 {
			return nil
		}
		if moveVersion {
			// The new updated_at differs from the stored one, so zero rows means the version moved
			// or the row is gone: the next read tells which.
			continue
		}
		// MySQL counts changed rows, not matched rows, so a write equal to the stored one
		// affects none. Only a missing device is an error.
		var found int64
		if err := db.Model(&Device{}).Where("id = ?", id).Count(&found).Error; err != nil {
			return err
		}
		if found == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	}
	// Every attempt lost to another writer, or the row went after the last read: tell them apart.
	return missingOrChanged(db, id)
}

// DeleteDevice deletes a device (legacy compatibility)
func (m *Manager) DeleteDevice(id uint) error {
	start := time.Now()
	// The device goes first and its history rows after, in one transaction: a recompute that holds the
	// device row commits its row before the delete reaches the device, and the delete below takes it.
	var deleted int64
	err := provider.RepeatTransaction(m.GetDB(), func(tx *gorm.DB) error {
		result := tx.Delete(&Device{}, id)
		if result.Error != nil {
			return result.Error
		}
		if deleted = result.RowsAffected; deleted == 0 {
			return nil
		}
		if err := tx.Where("device_id = ?", id).Delete(&DeviceWait{}).Error; err != nil {
			return err
		}
		return tx.Where("device_id = ?", id).Delete(&configuration.DesiredConfigHistory{}).Error
	})
	duration := time.Since(start)

	if err != nil {
		m.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
			"duration":  duration,
			"operation": "delete",
			"table":     "devices",
			"component": "database",
		}).Error("Database operation failed")
		return err
	}

	if deleted == 0 {
		m.logger.WithFields(map[string]any{
			"device_id": id,
			"duration":  duration,
			"operation": "delete",
			"table":     "devices",
			"component": "database",
		}).Warn("Device not found for deletion")
		return gorm.ErrRecordNotFound
	}

	m.logger.WithFields(map[string]any{
		"device_id": id,
		"duration":  duration,
		"operation": "delete",
		"table":     "devices",
		"component": "database",
	}).Info("Device deleted successfully")

	return nil
}

// GetDeviceByMAC retrieves a device by MAC address (legacy compatibility). An empty MAC names no
// device: several may have none.
func (m *Manager) GetDeviceByMAC(mac string) (*Device, error) {
	if mac == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var device Device
	start := time.Now()
	err := FirstDeviceByMAC(m.GetDB(), &device, mac)
	duration := time.Since(start)

	if err != nil {
		m.logger.WithFields(map[string]any{
			"mac":       mac,
			"error":     err.Error(),
			"duration":  duration,
			"operation": "select",
			"table":     "devices",
			"component": "database",
		}).Error("Database operation failed")
		return nil, err
	}

	m.logger.WithFields(map[string]any{
		"mac":       mac,
		"device_id": device.ID,
		"duration":  duration,
		"operation": "select",
		"table":     "devices",
		"component": "database",
	}).Debug("Retrieved device by MAC successfully")

	return &device, nil
}

// UpsertDeviceFromDiscovery updates or creates a device from discovery data (legacy compatibility).
// created is true when this call stored a new row and false when the device was already known.
// released are the records that held the address and have none now (releaseAddress).
func (m *Manager) UpsertDeviceFromDiscovery(mac string, update DiscoveryUpdate, initialName string) (
	device *Device, created bool, released []ReleasedDevice, err error,
) {
	start := time.Now()

	db := m.GetDB()
	if db == nil {
		return nil, false, nil, fmt.Errorf("database connection is nil")
	}

	var filled bool
	try := func() error {
		return provider.RepeatTransaction(db, func(tx *gorm.DB) (err error) {
			device, created, filled, released, err = upsertDiscovered(tx, mac, update, initialName)
			return err
		})
	}
	err = try()
	if errors.Is(err, gorm.ErrDuplicatedKey) || errors.Is(err, gorm.ErrRecordNotFound) {
		// Another writer came first, so what it stored is looked up.
		err = try()
	}

	fields := map[string]any{
		"mac":       mac,
		"ip":        update.IP,
		"duration":  time.Since(start),
		"operation": "upsert",
		"table":     "devices",
		"component": "database",
	}
	if err != nil {
		fields["error"] = err.Error()
		m.logger.WithFields(fields).Error("Database operation failed")
		return nil, false, nil, err
	}
	for _, lost := range released {
		m.logger.WithFields(map[string]any{
			"device_id": lost.ID,
			"mac":       mac,
			"ip":        lost.IP,
			"component": "database",
		}).Info("A device took the address of another record. That record's address is not known now")
	}
	switch {
	case created:
		m.logger.WithFields(map[string]any{"mac": mac, "ip": update.IP, "component": "database"}).
			Info("Created new device from discovery")
	case filled:
		m.logger.WithFields(map[string]any{
			"device_id": device.ID,
			"mac":       mac,
			"ip":        update.IP,
			"component": "database",
		}).Info("A discovery filled in the MAC of a device that had none")
	}
	m.logger.WithFields(fields).Debug("Device upsert from discovery completed")
	return device, created, released, nil
}

// upsertDiscovered is one try of UpsertDeviceFromDiscovery, in one transaction: the device found
// takes its address, and the record that held it loses it, or neither. filled is true when a device
// without a MAC got this one.
func upsertDiscovered(tx *gorm.DB, mac string, update DiscoveryUpdate, initialName string) (
	device *Device, created, filled bool, released []ReleasedDevice, err error,
) {
	var stored Device
	err = FirstDeviceByMAC(tx, &stored, mac)
	switch {
	case err == nil:
		// Update existing device: the discovery columns and no other, so a column that another
		// writer committed after the read above is not written back (ginsys/shelly-manager#572).
		// The row is locked and read once, and that read alone decides. A server database shows a
		// plain read what the transaction saw first, though another writer moved the address or the
		// MAC since. Two devices that swap addresses lock their own row and then wait for the
		// other's: the database ends one of the two transactions, which is then repeated.
		var target Device
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "mac", "ip", "type", "firmware").
			Where("id = ?", stored.ID).Take(&target).Error
		if err == nil && target.MAC != stored.MAC {
			err = gorm.ErrRecordNotFound // the second try looks the MAC up again
		}
		if err == nil {
			released, err = releaseAddress(tx, update.IP, stored.ID)
		}
		if err == nil {
			err = writeDiscoveryOver(tx, stored.ID, target, update)
		}
	case errors.Is(err, gorm.ErrRecordNotFound):
		// A device added by hand without a MAC at this address is the one that was found
		// (ginsys/shelly-manager#1023).
		err = tx.Select("id").Where("ip = ? AND "+deviceWithoutMAC, update.IP).First(&stored).Error
		switch {
		case err == nil:
			filled, err = true, fillInDevice(tx, stored.ID, mac, update)
		case errors.Is(err, gorm.ErrRecordNotFound):
			if released, err = releaseAddress(tx, update.IP, 0); err != nil {
				break
			}
			stored = Device{
				MAC:      mac,
				IP:       update.IP,
				Type:     update.Type,
				Name:     initialName,
				Firmware: update.Firmware,
				Status:   update.Status,
				LastSeen: update.LastSeen,
				Settings: "{}",
			}
			// The column holds 255 characters. A longer name is kept as a name, without the mark.
			if update.NamedBySearch && utf8.RuneCountInString(initialName) <= 255 {
				stored.SearchName = initialName
			}
			created, err = true, tx.Create(&stored).Error
		}
	}
	// The row that is returned is read again, so it carries the stored values.
	if err == nil && !created {
		err = tx.First(&stored, stored.ID).Error
	}
	if err != nil {
		return nil, false, false, nil, err
	}
	return &stored, created, filled, released, nil
}

// fillInDevice gives a device without a MAC the one found at its address, in one write with what the
// discovery found. The MAC is a field a client edits, so the write moves updated_at. It reports
// gorm.ErrRecordNotFound when the device has a MAC or another address by now.
func fillInDevice(db *gorm.DB, id uint, mac string, update DiscoveryUpdate) error {
	columns := map[string]any{
		// A column write runs no hook, so the stored form is given here.
		"mac": configuration.StoredMAC(mac), "status": update.Status, "last_seen": update.LastSeen, "firmware": update.Firmware,
	}
	if update.Type != "" {
		columns["type"] = update.Type
	}
	// writeDeviceColumns runs several statements on the handle: each gets this condition once.
	still := db.Where("ip = ? AND "+deviceWithoutMAC, update.IP).Session(&gorm.Session{})
	return writeDeviceColumns(still, id, columns, true)
}

// AddDiscoveredDevice adds a new discovered device (legacy compatibility)
func (m *Manager) AddDiscoveredDevice(device *DiscoveredDevice) error {
	start := time.Now()
	err := m.GetDB().Create(device).Error
	duration := time.Since(start)

	if err != nil {
		m.logger.WithFields(map[string]any{
			"device_mac": device.MAC,
			"agent_id":   device.AgentID,
			"error":      err.Error(),
			"duration":   duration,
			"operation":  "insert",
			"table":      "discovered_devices",
			"component":  "database",
		}).Error("Database operation failed")
		return err
	}

	m.logger.WithFields(map[string]any{
		"device_id":  device.ID,
		"device_mac": device.MAC,
		"agent_id":   device.AgentID,
		"duration":   duration,
		"operation":  "insert",
		"table":      "discovered_devices",
		"component":  "database",
	}).Debug("Discovered device added successfully")

	return nil
}

// GetDiscoveredDevices retrieves discovered devices, optionally filtered by agent ID (legacy compatibility)
func (m *Manager) GetDiscoveredDevices(agentID string) ([]DiscoveredDevice, error) {
	start := time.Now()
	var devices []DiscoveredDevice

	query := m.GetDB().Where("expires_at > ?", time.Now())
	if agentID != "" {
		query = query.Where("agent_id = ?", agentID)
	}

	err := query.Order("discovered DESC").Find(&devices).Error
	duration := time.Since(start)

	if err != nil {
		m.logger.WithFields(map[string]any{
			"agent_id":  agentID,
			"error":     err.Error(),
			"duration":  duration,
			"operation": "select",
			"table":     "discovered_devices",
			"component": "database",
		}).Error("Database operation failed")
		return nil, err
	}

	m.logger.WithFields(map[string]any{
		"agent_id":  agentID,
		"count":     len(devices),
		"duration":  duration,
		"operation": "select",
		"table":     "discovered_devices",
		"component": "database",
	}).Debug("Retrieved discovered devices successfully")

	return devices, nil
}

// UpsertDiscoveredDevice creates or updates a discovered device (legacy compatibility)
func (m *Manager) UpsertDiscoveredDevice(device *DiscoveredDevice) error {
	start := time.Now()
	created, err := upsertDiscoveredDevice(m.GetDB(), device)
	if err != nil {
		m.logger.WithFields(map[string]any{
			"mac":       device.MAC,
			"agent_id":  device.AgentID,
			"error":     err.Error(),
			"duration":  time.Since(start),
			"operation": "upsert",
			"table":     "discovered_devices",
			"component": "database",
		}).Error("Database operation failed")
		return err
	}

	operation, message := "update", "Updated existing discovered device"
	if created {
		operation, message = "create", "Created new discovered device"
	}
	m.logger.WithFields(map[string]any{
		"mac":       device.MAC,
		"agent_id":  device.AgentID,
		"model":     device.Model,
		"operation": operation,
		"duration":  time.Since(start),
		"component": "database",
	}).Info(message)

	return nil
}

// upsertDiscoveredDevice creates the discovered device, or updates the row with the same MAC and agent,
// on db. db may be a transaction: the provisioner store reports devices inside one.
func upsertDiscoveredDevice(db *gorm.DB, device *DiscoveredDevice) (created bool, err error) {
	var existing DiscoveredDevice
	err = db.Where("mac = ? AND agent_id = ?", device.MAC, device.AgentID).First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true, db.Create(device).Error
	}
	if err != nil {
		return false, err
	}
	device.ID = existing.ID
	device.CreatedAt = existing.CreatedAt
	return false, db.Save(device).Error
}

// CleanupExpiredDiscoveredDevices removes expired discovered devices (legacy compatibility)
func (m *Manager) CleanupExpiredDiscoveredDevices() (int64, error) {
	start := time.Now()
	result := m.GetDB().Where("expires_at <= ?", time.Now()).Delete(&DiscoveredDevice{})
	duration := time.Since(start)

	if result.Error != nil {
		m.logger.WithFields(map[string]any{
			"error":     result.Error.Error(),
			"duration":  duration,
			"operation": "delete",
			"table":     "discovered_devices",
			"component": "database",
		}).Error("Database operation failed")
		return 0, result.Error
	}

	if result.RowsAffected > 0 {
		m.logger.WithFields(map[string]any{
			"deleted":   result.RowsAffected,
			"duration":  duration,
			"operation": "delete",
			"table":     "discovered_devices",
			"component": "database",
		}).Info("Cleaned up expired discovered devices")
	} else {
		m.logger.WithFields(map[string]any{
			"duration":  duration,
			"operation": "delete",
			"table":     "discovered_devices",
			"component": "database",
		}).Debug("No expired discovered devices to clean up")
	}

	return result.RowsAffected, nil
}

// Configuration-based constructors

// NewManagerFromPath creates Manager from database path (for tests and simple use)
func NewManagerFromPath(dbPath string) (*Manager, error) {
	return NewManagerFromPathWithLogger(dbPath, logging.GetDefault())
}

// NewManagerFromPathWithLogger creates Manager from database path with custom logger
func NewManagerFromPathWithLogger(dbPath string, logger *logging.Logger) (*Manager, error) {
	config := provider.DatabaseConfig{
		Provider: "sqlite",
		DSN:      dbPath,
		// SQLite defaults optimized for Shelly Manager. The pool is not set here: the SQLite provider
		// always runs one connection.
		SlowQueryThreshold: 500 * time.Millisecond,
		LogLevel:           "warn",
		Options: map[string]string{
			"foreign_keys": "true",
			"journal_mode": "WAL",
			"synchronous":  "NORMAL",
			"cache_size":   "-64000", // 64MB
			"busy_timeout": "5000",   // 5 seconds
		},
	}
	return NewManagerWithLogger(config, logger)
}

// NewManagerFromConfig creates Manager from application config
func NewManagerFromConfig(cfg *config.Config) (*Manager, error) {
	return NewManagerFromConfigWithLogger(cfg, logging.GetDefault())
}

// NewManagerFromConfigWithLogger creates Manager from application config with custom logger
func NewManagerFromConfigWithLogger(cfg *config.Config, logger *logging.Logger) (*Manager, error) {
	dbConfig := cfg.GetDatabaseConfig()
	return NewManagerWithLogger(dbConfig, logger)
}

// Test optimization functions for E2E testing performance improvements

// FastMigrate performs optimized database migration for test environments
// Reduces migration time by 50-70% through batch operations and minimal validation
func (m *Manager) FastMigrate(models ...interface{}) error {
	isTestMode := os.Getenv("SHELLY_SECURITY_VALIDATION_TEST_MODE") == "true"
	if !isTestMode {
		// Use standard migration for non-test environments
		return m.Migrate(models...)
	}

	db := m.GetDB()
	if db == nil {
		return fmt.Errorf("database connection is nil")
	}

	start := time.Now()

	// Use session with optimized config for migration
	testSession := db.Session(&gorm.Session{
		Logger:                 logger.Discard,
		SkipDefaultTransaction: true,
		PrepareStmt:            false, // Disable for DDL operations
	})

	// Perform migration with test optimizations
	err := testSession.AutoMigrate(models...)
	if err != nil {
		m.logger.WithFields(map[string]any{
			"error":     err.Error(),
			"duration":  time.Since(start),
			"operation": "fast_migrate",
			"mode":      "test",
			"component": "database",
		}).Error("Fast migration failed")
		return fmt.Errorf("fast migration failed: %w", err)
	}

	duration := time.Since(start)
	m.logger.WithFields(map[string]any{
		"duration":    duration,
		"model_count": len(models),
		"operation":   "fast_migrate",
		"mode":        "test",
		"component":   "database",
	}).Info("Fast migration completed successfully")

	return nil
}
