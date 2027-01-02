package database

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/notification"
)

// The database upgrade is one list of numbered steps, run under one database lock. The database
// records each finished step in schema_steps, so an interrupted upgrade continues at the first step
// with no record. A server start is the only thing that changes the schema.
//
// Rules for a step:
//   - It can run again: MySQL commits each schema statement on its own, so a step can stop halfway.
//   - It does nothing where its change is already there: step 1 builds the current models.
//   - A column added later is nullable or has a default: step 1 adds it to a filled database.
//   - A record with a number this server does not know changes nothing: the start goes on.
//   - A step may alter a table: MySQL then ends a running server's transaction that reads and then
//     writes it, and the server runs that again. So a transaction outside the upgrade goes through
//     provider.RepeatTransaction.
//   - A step ends after 15 minutes on PostgreSQL and MySQL. One that can take longer is split into
//     several steps: each finished step is recorded, and a cut one starts again.
//   - A step that a server of an earlier step cannot work with sets needs; it then waits for those
//     servers to stop and shuts them out (gate.go). A step that only adds leaves it 0.
//   - A step that adds a table or a column names it in adds, as "table" for a whole table of a model
//     or as "table.column". An uploaded backup file is asked for what its recorded steps added
//     (upload.go), so TestOpenUpload_EveryStepSaysWhatItAdds fails for a step that does not.
type upgradeStep struct {
	number int
	name   string
	run    func(db *gorm.DB, logger *logging.Logger) error
	// needs is the lowest step a server must know to keep working after this step; 0 for a step
	// that only adds.
	needs int
	adds  []string
}

// upgradeSteps is a variable so that a test can add a step.
var upgradeSteps = func() []upgradeStep {
	return []upgradeStep{
		{number: 1, name: "base schema", run: createBaseSchema},
		{number: 2, name: "export content", run: createExportContent, adds: []string{"export_contents"}},
		{number: provider.ServerListStep, name: "server list", run: createServerList, adds: []string{
			"server_requirement.id", "server_requirement.oldest_step", "running_servers.id",
			"running_servers.step", "running_servers.version", "running_servers.host", "running_servers.renewed_at",
		}},
		// needs stays 0: an older server only leaves the table alone.
		{number: 4, name: "websocket keys", run: createWebSocketKeys, adds: []string{"websocket_keys"}},
		// needs stays 0: an older server reads NULL as "". It can store one "" of its own, which is the
		// limit it always had.
		{number: 5, name: "devices without a MAC", run: allowDevicesWithoutMAC},
		// needs stays 0: an older server reads the rewritten text. One that it stores as typed is
		// found by that text only.
		{number: 6, name: "one form of a MAC address", run: storeMACsInOneForm},
		// needs stays 0: an older server only leaves the table alone.
		{number: 7, name: "last device search", run: createDeviceSearch, adds: []string{"device_searches"}},
		// needs stays 0: an older server leaves the column alone.
		{number: 8, name: "time of the last send", run: createSettingsSentAt, adds: []string{"devices.settings_sent_at"}},
		// needs stays 0: an older server only leaves the table alone. A template it deletes can
		// leave its row behind, which reads as no mark.
		{number: 9, name: "base template", run: createBaseTemplate, adds: []string{"base_templates"}},
		{number: 10, name: "provisioning sessions", run: createProvisioningSessions,
			adds: []string{"provisioning_sessions", "provisioning_session_devices"}},
		// needs stays 0: an older server only leaves the table alone.
		{number: 11, name: "search by itself", run: createSearchSchedule, adds: []string{"search_schedules"}},
		// needs stays 0: an older server reads NULL as "". It can store one "" of its own, which is the
		// limit it always had.
		{number: 12, name: "devices without an address", run: storeNoAddressAsNull},
		// needs stays 0: an older server leaves the columns alone.
		{number: 13, name: "devices that joined", run: createProvisioningSessions, adds: []string{
			"provisioning_session_devices.join_since", "provisioning_session_devices.claim",
			"provisioning_session_devices.claimed_at", "provisioning_session_devices.device_id",
		}},
		// needs stays 0: an older server leaves the columns alone, and each has a default.
		{number: 14, name: "host name and description", run: createHostnameColumns, adds: []string{
			"devices.hostname", "devices.first_hostname", "devices.search_name", "devices.description",
		}},
		// Number 15 is another change's. needs stays 0: an older server leaves the column alone, and a session
		// that uses it has no template for that server, which ends it.
		{number: 16, name: "ask before each device", run: createProvisioningSessions,
			adds: []string{"provisioning_sessions.ask_template_id"}},
		// needs stays 0: an older server leaves the column alone, and values are not taken while one runs.
		{number: 17, name: "chosen for one device", run: createProvisioningSessions,
			adds: []string{"provisioning_session_devices.choice"}},
		// needs stays 0: an older server only leaves the table alone.
		{number: 18, name: "wait for a device to wake", run: createDeviceWaits, adds: []string{"device_waits"}},
		// needs stays 0: an older server leaves the column alone. While one runs, it still runs every
		// schedule that is switched on.
		{number: 19, name: "one check of all devices", run: createDriftCheck,
			adds: []string{"drift_detection_schedules.the_check"}},
		// Number 20 is another change's. needs stays 0: an older server leaves the columns alone, starts no
		// session that reserves, and reserves nothing for a report that it takes.
		{number: reservationStep, name: "an address for each new device", run: createProvisioningSessions, adds: []string{
			"provisioning_sessions.reserve", "provisioning_session_devices.reserve",
			"provisioning_session_devices.reserve_address", "provisioning_session_devices.reserve_why",
			"provisioning_session_devices.reserve_since",
		}},
		{number: keyStep, name: "stored passwords may be encrypted", needs: keyStep, run: createKeyTable,
			adds: []string{"encryption_key.id", "encryption_key.key_id", "encryption_key.word", "encryption_key.cleanup_owed"}},
		// needs stays 0: an older server only leaves the table alone, and runs on its configuration.
		{number: 23, name: "settings changed on the page", run: createPageSettings, adds: []string{"page_settings"}},
	}
}

// createPageSettings is step 23: the table of the settings that a person changed on the Admin page.
// Step 1 builds it on a new database.
func createPageSettings(db *gorm.DB, _ *logging.Logger) error {
	return provider.SealOperationError(db.AutoMigrate(&PageSetting{}))
}

// createDeviceWaits is step 18: the table of the devices that are waited for. Step 1 builds it on a
// new database.
func createDeviceWaits(db *gorm.DB, _ *logging.Logger) error {
	return provider.SealOperationError(db.AutoMigrate(&DeviceWait{}))
}

// createHostnameColumns is step 14: the host name of a device and the description that a person
// types. A device from before the step has no mark of a search, so a name it has stays.
func createHostnameColumns(db *gorm.DB, _ *logging.Logger) error {
	for _, field := range []string{"Hostname", "FirstHostname", "SearchName", "Description"} {
		if db.Migrator().HasColumn(&Device{}, field) {
			continue
		}
		if err := db.Migrator().AddColumn(&Device{}, field); err != nil {
			return provider.SealOperationError(err)
		}
	}
	return nil
}

// createSearchSchedule is step 11: the row of the search that the server starts by itself. It is on
// for a database that holds no device and that no search ran on, so an updated installation has it
// off. Step 1 builds the table on a new database.
func createSearchSchedule(db *gorm.DB, _ *logging.Logger) error {
	if err := db.AutoMigrate(&SearchSchedule{}); err != nil {
		return provider.SealOperationError(err)
	}
	var devices, runs int64
	if err := db.Model(&Device{}).Count(&devices).Error; err != nil {
		return provider.SealOperationError(err)
	}
	if err := db.Model(&DeviceSearch{}).Where("run_id <> ''").Count(&runs).Error; err != nil {
		return provider.SealOperationError(err)
	}
	row := &SearchSchedule{ID: searchScheduleID, Enabled: devices == 0 && runs == 0}
	return provider.SealOperationError(db.Clauses(clause.OnConflict{DoNothing: true}).Create(row).Error)
}

// createBaseTemplate is step 9: the row that names the base template. Step 1 builds its table on a
// new database.
func createBaseTemplate(db *gorm.DB, _ *logging.Logger) error {
	return provider.SealOperationError(db.AutoMigrate(&configuration.BaseTemplateMark{}))
}

// createSettingsSentAt is step 8: the column of the time of the last send. A device that is marked
// applied gets the time of the upgrade, because it may have been sent since its last reading. The
// version of the record stays as it is.
func createSettingsSentAt(db *gorm.DB, _ *logging.Logger) error {
	if !db.Migrator().HasColumn(&Device{}, "settings_sent_at") {
		if err := db.Migrator().AddColumn(&Device{}, "SettingsSentAt"); err != nil {
			return provider.SealOperationError(err)
		}
	}
	return provider.SealOperationError(db.Exec(
		"UPDATE devices SET settings_sent_at = ? WHERE config_applied = ? AND settings_sent_at IS NULL",
		time.Now(), true).Error)
}

// createProvisioningSessions is step 10: a session that sets up new devices, and the devices it saw.
func createProvisioningSessions(db *gorm.DB, _ *logging.Logger) error {
	return provider.SealOperationError(db.AutoMigrate(&ProvisioningSession{}, &ProvisioningSessionDevice{}))
}

// createDeviceSearch is step 7: the row of the last search for devices. Step 1 builds its table on
// a new database.
func createDeviceSearch(db *gorm.DB, _ *logging.Logger) error {
	return provider.SealOperationError(db.AutoMigrate(&DeviceSearch{}))
}

// createExportContent is step 2: the table of its own for what an export produced. Step 1 builds it
// on a new database.
func createExportContent(db *gorm.DB, _ *logging.Logger) error {
	return provider.SealOperationError(db.AutoMigrate(&ExportContent{}))
}

// createWebSocketKeys is step 4: the table of the keys that open the live metrics connection. Step 1
// builds it on a new database.
func createWebSocketKeys(db *gorm.DB, _ *logging.Logger) error {
	return provider.SealOperationError(db.AutoMigrate(&WebSocketKey{}))
}

const createStepsTable = "CREATE TABLE IF NOT EXISTS schema_steps " +
	"(number integer PRIMARY KEY, name varchar(100) NOT NULL, finished_at bigint NOT NULL)"

// recordReadLimit bounds the first read of the step record. A variable for the tests.
var recordReadLimit = 5 * time.Second

// upgradeHook is nil outside tests. They use it to stop or disturb an upgrade at a named point.
var upgradeHook func(point string, db *gorm.DB)

func reached(point string, db *gorm.DB) {
	if upgradeHook != nil {
		upgradeHook(point, db)
	}
}

// createBaseSchema is step 1: the whole upgrade as it was before there were steps.
func createBaseSchema(db *gorm.DB, logger *logging.Logger) error {
	// AutoMigrate cannot add a NOT NULL column to a populated table, so legacy schemas are repaired
	// first (#275).
	if err := runPreMigrationFixups(db, logger); err != nil {
		return fmt.Errorf("failed to prepare database schema for migration: %w", err)
	}
	// AutoMigrate would widen the sealed columns one by one, and drop their collation.
	if db.Name() == "mysql" {
		if err := provider.SealOperationError(widenSealedColumns(db, false)); err != nil {
			return fmt.Errorf("failed to widen the password columns: %w", err)
		}
	}
	// The migrator reads some things from database/sql directly, so its error is sealed here.
	if err := provider.SealOperationError(db.AutoMigrate(baseModels()...)); err != nil {
		return fmt.Errorf("failed to migrate database: %w", err)
	}
	if err := useBinaryCollationMySQL(db); err != nil {
		return fmt.Errorf("failed to prepare the provisioner tables: %w", err)
	}
	return nil
}

// baseModels are the models step 1 builds. A change to one of them needs a step of its own for the
// databases that already have step 1; TestUpgrade_ModelsMatchTheSteps says so.
func baseModels() []any {
	return append([]any{
		&Device{},
		&DiscoveredDevice{},
		&ExportHistory{},
		&ExportContent{},
		&ImportHistory{},
		&notification.NotificationChannel{},
		&notification.NotificationRule{},
		&notification.NotificationHistory{},
		&notification.NotificationTemplate{},
		&configuration.ResolutionPolicy{},
		&configuration.ResolutionRequest{},
		&configuration.ResolutionHistory{},
		&configuration.ResolutionSchedule{},
		&configuration.ResolutionMetrics{},
		&configuration.DriftDetectionSchedule{},
		&configuration.DriftDetectionRun{},
		&configuration.DriftScheduleDevice{},
		&ConfigTemplate{},
		&configuration.DbDeviceTag{},
		&configuration.DesiredConfigHistory{},
		&ProvisionerAgent{},
		&ProvisioningTask{},
		&WebSocketKey{},
		&DeviceSearch{},
		&ProvisioningSession{},
		&ProvisioningSessionDevice{},
		&SearchSchedule{},
		&DeviceWait{},
		&PageSetting{},
	}, configuration.Models()...)
}

// stepsPending says whether a step has no record, or the record cannot be read.
func stepsPending(db *gorm.DB, steps []upgradeStep) bool {
	ctx, cancel := context.WithTimeout(context.Background(), recordReadLimit)
	defer cancel()
	done, err := finishedSteps(db.WithContext(ctx))
	return err != nil || slices.ContainsFunc(steps, func(s upgradeStep) bool { return !done[s.number] })
}

// upgradeDatabase runs every step that has no record. An up-to-date database is only read: it takes
// no lock and its schema is left alone.
func upgradeDatabase(db *gorm.DB, logger *logging.Logger, steps []upgradeStep, limit time.Duration) error {
	// Bounded: a read that hangs on a locked table goes the way of the lock, which waits and says so.
	if !stepsPending(db, steps) {
		return nil
	}
	wait := &upgradeWait{logger: logger, limit: limit}
	return withUpgradeLock(db, wait, func(conn *gorm.DB) error {
		reached("locked", conn)
		create := func(conn *gorm.DB) error { return conn.Exec(createStepsTable).Error }
		if err := wait.retry("the step record", func() error { return asking(conn, create) }); err != nil {
			return fmt.Errorf("failed to create the step record: %w", err)
		}
		for _, step := range steps {
			if done, err := askFinishedSteps(conn); step.needs > 0 && (err != nil || !done[step.number]) {
				if err := shutOutOlderServers(conn, wait, step); err != nil {
					return fmt.Errorf("database upgrade step %d (%s): %w", step.number, step.name, err)
				}
			}
			err := wait.retry(fmt.Sprintf("a lock for upgrade step %d (%s)", step.number, step.name), func() error {
				return runStep(conn, logger, step)
			})
			if err != nil {
				return fmt.Errorf("database upgrade step %d (%s): %w", step.number, step.name, err)
			}
			reached("committed", conn)
		}
		return nil
	})
}

func finishedSteps(db *gorm.DB) (map[int]bool, error) {
	if !db.Migrator().HasTable("schema_steps") {
		return nil, nil
	}
	var numbers []int
	// DISTINCT: an uploaded file can name a step any number of times.
	if err := db.Raw("SELECT DISTINCT number FROM schema_steps").Scan(&numbers).Error; err != nil {
		return nil, fmt.Errorf("failed to read the finished upgrade steps: %w", err)
	}
	done := make(map[int]bool, len(numbers))
	for _, number := range numbers {
		done[number] = true
	}
	return done, nil
}

// askFinishedSteps is finishedSteps on the upgrade's connection, outside a step, with the limit of a
// statement that only asks.
func askFinishedSteps(conn *gorm.DB) (done map[int]bool, err error) {
	err = asking(conn, func(conn *gorm.DB) (err error) {
		done, err = finishedSteps(conn)
		return err
	})
	return done, err
}

// runStep runs one step and records it. PostgreSQL and SQLite do both in one transaction. MySQL
// cannot undo a schema statement, so there an interrupted step runs again.
func runStep(conn *gorm.DB, logger *logging.Logger, step upgradeStep) error {
	run := func(db *gorm.DB) error {
		done, err := finishedSteps(db)
		if err != nil || done[step.number] {
			return err
		}
		reached("before step", db)
		if err := step.run(db, logger); err != nil {
			return err
		}
		reached("after step", db)
		if err := db.Exec("INSERT INTO schema_steps (number, name, finished_at) VALUES (?, ?, ?)",
			step.number, step.name, time.Now().Unix()).Error; err != nil {
			return fmt.Errorf("failed to record the step: %w", err)
		}
		reached("after record", db)
		logger.WithFields(map[string]any{"step": step.number, "name": step.name, "component": "database"}).
			Info("Database upgrade step finished")
		return nil
	}
	// A finished step takes no lock and opens no transaction. run reads the record again under the lock.
	if done, err := askFinishedSteps(conn); err == nil && done[step.number] {
		return nil
	}
	switch conn.Name() {
	case "mysql":
		return bounded(conn, stepLimit, run)
	case "sqlite":
		return runSQLiteStep(conn, logger, run)
	default:
		return bounded(conn, stepLimit, func(conn *gorm.DB) error { return conn.Transaction(run) })
	}
}

// runSQLiteStep holds SQLite's own write lock for the step. SQLite alters a table by building it
// anew and dropping the old one, and with foreign keys on that drop can delete child rows. The
// setting cannot change inside a transaction, so it is switched off before, and the step fails if it
// left a new broken reference. References that were broken before stay as they are.
func runSQLiteStep(conn *gorm.DB, logger *logging.Logger, run func(*gorm.DB) error) (err error) {
	var enabled int
	if readErr := conn.Raw("PRAGMA foreign_keys").Scan(&enabled).Error; readErr != nil {
		return readErr
	}
	if offErr := conn.Exec("PRAGMA foreign_keys = OFF").Error; offErr != nil {
		return offErr
	}
	defer func() {
		// A commit that found the database busy leaves SQLite's transaction open. It is ended here:
		// inside it the setting below does nothing, and a retry would read the step's own record.
		if err != nil {
			_ = conn.Exec("ROLLBACK").Error // fails where no transaction is left
		}
		err = errors.Join(err, conn.Exec(fmt.Sprintf("PRAGMA foreign_keys = %d", enabled)).Error)
	}()
	return conn.Transaction(func(tx *gorm.DB) error {
		// A write that changes nothing takes the lock before the record is read.
		if err := tx.Exec("DELETE FROM schema_steps WHERE 1 = 0").Error; err != nil {
			return err
		}
		before, unchecked, err := brokenReferences(tx)
		if err != nil {
			return err
		}
		if stepErr := run(tx); stepErr != nil {
			return stepErr
		}
		after, failed, err := brokenReferences(tx)
		if err != nil {
			return err
		}
		// A table that could not be checked before or after has nothing to compare with.
		maps.Copy(unchecked, failed)
		for table, checkErr := range unchecked {
			logger.WithFields(map[string]any{"table": table, "error": checkErr.Error(), "component": "database"}).
				Warn("The references of this table were not checked by the database upgrade")
		}
		for tables, count := range after {
			if _, skip := unchecked[tables.child]; !skip && count > before[tables] {
				return fmt.Errorf("the step broke references from %s to %s", tables.child, tables.parent)
			}
		}
		return nil
	})
}

type reference struct{ child, parent string }

// brokenReferences counts the broken references of each table. SQLite refuses to check a table whose
// key is wrong, so each table is asked by itself and the refused ones are returned with the reason.
func brokenReferences(db *gorm.DB) (broken map[reference]int, unchecked map[string]error, err error) {
	var tables []string
	if err := db.Raw("SELECT name FROM sqlite_master WHERE type = 'table'").Scan(&tables).Error; err != nil {
		return nil, nil, err
	}
	broken, unchecked = map[reference]int{}, map[string]error{}
	for _, table := range tables {
		var rows []struct {
			Parent string
			Count  int
		}
		if err := db.Raw("SELECT parent, COUNT(*) AS count FROM pragma_foreign_key_check(?) GROUP BY parent", table).Scan(&rows).Error; err != nil {
			unchecked[table] = err
			continue
		}
		for _, row := range rows {
			broken[reference{table, row.Parent}] = row.Count
		}
	}
	return broken, unchecked, nil
}
