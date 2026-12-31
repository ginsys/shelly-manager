package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	// The pure-Go driver: the released binaries are built without CGO.
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/notification"
)

// RefusedRowError reports a row of Table that the database did not take.
type RefusedRowError struct {
	Table string
	err   error
}

func (e *RefusedRowError) Error() string { return fmt.Sprintf("write %s: %v", e.Table, e.err) }
func (e *RefusedRowError) Unwrap() error { return e.err }

// keptOnPutBack reports the models whose rows stay as they are when a backup is put back:
//   - the list of backups and their files, so that the backup made just before stays at hand;
//   - web_socket_keys, the keys that open the live connection once, for 30 seconds: a file's keys are
//     of no use, and an open page may just have been given one;
//   - the setup of new devices and what its scans found: a removed agent's token stays removed. PutBack
//     clears the setup's template and device numbers, which name other rows afterwards.
func keptOnPutBack(model any) bool {
	switch model.(type) {
	case *ExportHistory, *ExportContent, *WebSocketKey, *DiscoveredDevice,
		*ProvisionerAgent, *ProvisioningTask, *ProvisioningSession, *ProvisioningSessionDevice:
		return true
	}
	return false
}

// OpenBackup opens the database that the backup file at path holds, as a file in dir that is brought
// to this server's version. The caller closes it and removes dir. A backup without passwords keeps its
// mark: the caller fills the passwords in before it puts such a file back.
func OpenBackup(ctx context.Context, path, dir string, logger *logging.Logger) (*Manager, error) {
	return openChecked(ctx, path, dir, logger, nil)
}

// openChecked is OpenBackup with a further check of the unpacked file, before anything writes to it.
func openChecked(ctx context.Context, path, dir string, logger *logging.Logger,
	check func(ctx context.Context, unpacked string) error) (*Manager, error) {
	unpacked := filepath.Join(dir, "backup.db")
	if strings.Contains(unpacked, "?") {
		return nil, fmt.Errorf("the path %s holds a \"?\", which the SQLite driver reads as its end: change TMPDIR", unpacked)
	}
	if err := restore.Unpack(ctx, path, unpacked); err != nil {
		return nil, err
	}
	if err := notNewer(ctx, unpacked); err != nil {
		return nil, err
	}
	if check != nil {
		if err := check(ctx, unpacked); err != nil {
			return nil, err
		}
	}
	opened, err := openBackupFile(provider.DatabaseConfig{Provider: "sqlite", DSN: unpacked, LogLevel: "silent"}, logger)
	if err != nil {
		return nil, err
	}
	// Old rows of failed sends quote a URL, which a server removes only when it starts.
	if _, err = notification.RemoveLegacyDeliveryErrors(opened.GetDB().WithContext(ctx)); err != nil {
		_ = opened.Close()
		return nil, fmt.Errorf("clean the delivery errors: %w", provider.SealOperationError(err))
	}
	return opened, nil
}

// notNewer refuses a file that records an upgrade step this server does not know.
func notNewer(ctx context.Context, path string) error {
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		return fmt.Errorf("open the backup: %w", err)
	}
	if pool, poolErr := db.DB(); poolErr == nil {
		defer func() { _ = pool.Close() }()
	}
	db = db.WithContext(ctx)
	if !db.Migrator().HasTable("schema_steps") {
		return nil // from before the steps were recorded
	}
	var known, unknown []int
	for _, step := range upgradeSteps() {
		known = append(known, step.number)
	}
	// One row is enough, and a file can hold any number of them.
	if err := db.Raw("SELECT number FROM schema_steps WHERE number NOT IN ? LIMIT 1", known).Scan(&unknown).Error; err != nil {
		return fmt.Errorf("read the finished upgrade steps: %w", err)
	}
	if len(unknown) > 0 {
		return ErrNewerDatabase
	}
	return nil
}

// PutBack replaces what the database live holds by what file holds, in one transaction: all of it or
// nothing. The caller keeps every other write away from live.
func PutBack(ctx context.Context, live, file *gorm.DB) error {
	var models []any
	for _, model := range baseModels() {
		if !keptOnPutBack(model) {
			models = append(models, model)
		}
	}
	err := provider.RepeatTransaction(live.WithContext(ctx), func(tx *gorm.DB) (failed error) {
		if tx.Name() == "mysql" {
			restoreMode, err := strictMySQL(tx)
			if err != nil {
				return err
			}
			// Where the connection does not take its old setting back, nothing is kept.
			defer func() { failed = errors.Join(failed, restoreMode()) }()
		}
		// Rows that point to others go first: the models name the others first.
		for _, model := range slices.Backward(models) {
			if err := tx.Session(&gorm.Session{AllowGlobalUpdate: true}).Exec("DELETE FROM ?", tableOf(tx, model)).Error; err != nil {
				return fmt.Errorf("empty the tables: %w", err)
			}
		}
		for _, model := range models {
			// A file's waits are not taken: putting a backup back never starts a send by itself.
			if _, wait := model.(*DeviceWait); wait {
				continue
			}
			nullable, err := nullableOnMySQL(tx, model)
			if err != nil {
				return err
			}
			if err := copyTable(file.WithContext(ctx), tx, model, nullable); err != nil {
				return err
			}
			if err := moveSequence(tx, model); err != nil {
				return err
			}
		}
		// A setup that was handed typed values writes none of them once the backup is in place: its task ends.
		var typed []string
		if err := tx.Model(&ProvisioningSessionDevice{}).Where("state = ? AND choice <> ?", SessionSettingUp, "").
			Pluck("task_id", &typed).Error; err != nil {
			return err
		}
		if err := endNamedTasks(tx, time.Now(), "task_id IN ?", typed); err != nil {
			return err
		}
		// In the same step, so that the rows are never replaced with the numbers left as they were.
		return errors.Join(
			tx.Model(&ProvisioningSession{}).Where("template_id <> 0").Update("template_id", 0).Error,
			tx.Model(&ProvisioningSession{}).Where("ask_template_id <> 0").Update("ask_template_id", 0).Error,
			tx.Model(&ProvisioningSessionDevice{}).Where("device_id <> 0").Update("device_id", 0).Error,
			tx.Model(&ProvisioningSessionDevice{}).Where("choice <> ?", "").Update("choice", "").Error)
	})
	var refused *RefusedRowError
	if errors.As(err, &refused) {
		return &RefusedRowError{Table: refused.Table, err: provider.SealOperationError(refused.err)}
	}
	return provider.SealOperationError(err)
}

func tableOf(db *gorm.DB, model any) any {
	statement := &gorm.Statement{DB: db}
	_ = statement.Parse(model) // copyTable reports a model that cannot be parsed
	return gorm.Expr(statement.Quote(statement.Table))
}

// strictMySQL makes this connection refuse a value that does not fit, where the server's setting
// would cut it short, and returns what puts the setting back.
func strictMySQL(tx *gorm.DB) (func() error, error) {
	var mode sql.NullString
	if err := tx.Raw("SELECT @@SESSION.sql_mode").Scan(&mode).Error; err != nil {
		return nil, fmt.Errorf("read the SQL mode: %w", err)
	}
	strict := strings.TrimPrefix(mode.String+",STRICT_ALL_TABLES", ",")
	if err := tx.Exec("SET SESSION sql_mode = ?", strict).Error; err != nil {
		return nil, fmt.Errorf("set the SQL mode: %w", err)
	}
	return func() error { return tx.Exec("SET SESSION sql_mode = ?", mode.String).Error }, nil
}

// nullableOnMySQL names the columns of the model's table that take NULL, on MySQL only. A zero time
// is written as NULL there, as MySQL takes no zero time.
func nullableOnMySQL(tx *gorm.DB, model any) (map[string]bool, error) {
	if tx.Name() != "mysql" {
		return nil, nil
	}
	statement := &gorm.Statement{DB: tx}
	if err := statement.Parse(model); err != nil {
		return nil, err
	}
	var names []string
	if err := tx.Raw("SELECT column_name FROM information_schema.columns "+
		"WHERE table_schema = DATABASE() AND table_name = ? AND is_nullable = 'YES'", statement.Table).Scan(&names).Error; err != nil {
		return nil, fmt.Errorf("read the columns of %s: %w", statement.Table, err)
	}
	nullable := map[string]bool{}
	for _, name := range names {
		nullable[name] = true
	}
	return nullable, nil
}

// moveSequence moves a PostgreSQL table's number sequence past the ids that were written. It never
// moves it back, so an id that a deleted row had is not given out again.
func moveSequence(tx *gorm.DB, model any) error {
	if tx.Name() != "postgres" {
		return nil
	}
	statement := &gorm.Statement{DB: tx}
	if err := statement.Parse(model); err != nil {
		return err
	}
	if statement.Schema.FieldsByDBName["id"] == nil {
		return nil
	}
	// A column without a sequence gives NULL, and nextval and setval of NULL do nothing.
	err := tx.Exec("SELECT setval(s, GREATEST(nextval(s), (SELECT COALESCE(MAX(id), 1) FROM "+statement.Quote(statement.Table)+
		"))) FROM (SELECT pg_get_serial_sequence(?, 'id')::regclass AS s) AS q", statement.Table).Error
	if err != nil {
		return fmt.Errorf("number the rows of %s: %w", statement.Table, err)
	}
	return nil
}

// BackupContent says what a backup holds against what the database holds now.
type BackupContent struct {
	Devices   int `json:"devices"`
	Templates int `json:"templates"`
	// OnlyHere counts the devices of the database that the backup lacks, OnlyInFile the reverse.
	OnlyHere   int `json:"devices_only_here"`
	OnlyInFile int `json:"devices_only_in_file"`
}

// CompareBackup counts what the opened backup file holds against live.
func CompareBackup(ctx context.Context, live, file *gorm.DB) (BackupContent, error) {
	var content BackupContent
	here, err := deviceKeys(live.WithContext(ctx))
	if err != nil {
		return content, err
	}
	there, err := deviceKeys(file.WithContext(ctx))
	if err != nil {
		return content, err
	}
	for key, count := range there {
		content.Devices += count
		content.OnlyInFile += max(count-here[key], 0)
	}
	for key, count := range here {
		content.OnlyHere += max(count-there[key], 0)
	}
	var templates int64
	if err := file.WithContext(ctx).Model(&ConfigTemplate{}).Count(&templates).Error; err != nil {
		return content, fmt.Errorf("count the templates: %w", err)
	}
	content.Templates = int(templates)
	return content, nil
}

// deviceKeys counts the devices by what tells them apart: the MAC, or without one the address and name.
func deviceKeys(db *gorm.DB) (map[string]int, error) {
	var devices []struct{ MAC, IP, Name sql.NullString }
	if err := db.Raw("SELECT mac, ip, name FROM devices").Scan(&devices).Error; err != nil {
		return nil, provider.SealOperationError(fmt.Errorf("read the devices: %w", err))
	}
	keys := map[string]int{}
	for _, device := range devices {
		key := strings.ToUpper(device.MAC.String)
		if key == "" {
			key = device.IP.String + " " + device.Name.String
		}
		keys[key]++
	}
	return keys, nil
}

// OtherServers is how many servers run on the database beside this one. listed is false where this
// one is not among them: it did not renew its row, and another server may not see it.
func (m *Manager) OtherServers(ctx context.Context) (others int, listed bool, err error) {
	servers, err := runningServers(m.GetDB().WithContext(ctx))
	rest := slices.DeleteFunc(slices.Clone(servers), func(s runningServer) bool { return m.serving != nil && s.ID == m.serving.id })
	return len(rest), len(rest) < len(servers), err
}
