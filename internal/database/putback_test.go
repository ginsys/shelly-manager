package database

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/notification"
	"github.com/ginsys/shelly-manager/internal/provisioning/named"
)

// backupFileOf writes what db holds to a backup file, as the backup plugin does.
func backupFileOf(t *testing.T, db *gorm.DB) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "backup.sqlite")
	copied, err := CopyToSQLite(context.Background(), db, path, testLogger(t))
	require.NoError(t, err)
	require.NoError(t, copied.Close())
	return path
}

func openBackup(t *testing.T, path string) *gorm.DB {
	t.Helper()
	opened, err := OpenBackup(context.Background(), path, t.TempDir(), testLogger(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = opened.Close() })
	return opened.GetDB()
}

func sqliteConfig(t *testing.T) provider.DatabaseConfig {
	return provider.DatabaseConfig{Provider: "sqlite", DSN: filepath.Join(t.TempDir(), "made.db")}
}

// everyTable is the content of the table of every model.
func everyTable(t *testing.T, db *gorm.DB) map[string][]string {
	t.Helper()
	tables := map[string][]string{}
	for _, model := range baseModels() {
		table, rows := tableContent(t, db, model)
		tables[table] = rows
	}
	return tables
}

// changeSeeded makes a seeded database differ from the file that is made from another seeded one.
func changeSeeded(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, statement := range []string{
		"UPDATE devices SET name = 'here' WHERE id = 7",
		"UPDATE export_histories SET export_id = 'here'",
		"UPDATE export_contents SET export_id = 'here'",
		"UPDATE provisioner_agents SET hostname = 'here'",
		"UPDATE provisioning_tasks SET status = 'here'",
		"UPDATE websocket_keys SET hash = 'here'",
		"UPDATE provisioning_sessions SET template_name = 'here'",
		"UPDATE provisioning_session_devices SET network = 'here', choice = 'here'",
		"UPDATE discovered_devices SET model = 'here'",
		"INSERT INTO devices (id, mac, name, created_at, updated_at) VALUES (9, 'AA0000000009', 'only here', '2026-01-01', '2026-01-01')",
	} {
		require.NoError(t, db.Exec(statement).Error, statement)
	}
}

func TestPutBack_EveryTableAndColumn(t *testing.T) {
	for _, target := range copySources() {
		t.Run(target.name, func(t *testing.T) {
			from := openServer(t, sqliteConfig(t)).GetDB()
			seed(t, from)
			file := openBackup(t, backupFileOf(t, from))
			live := openServer(t, target.open(t)).GetDB()
			seed(t, live)
			changeSeeded(t, live)
			// Named here and not asked of keptOnPutBack, which is what is under test.
			kept := map[string]bool{
				"export_histories": true, "export_contents": true, "websocket_keys": true, "provisioner_agents": true,
				"provisioning_tasks": true, "provisioning_sessions": true, "provisioning_session_devices": true,
				"discovered_devices": true,
			}
			// The numbers of a setup are cleared (TestPutBack_ASetupNamesNothingByNumber), and what was chosen for a
			// device (ginsys/shelly-manager#1124).
			require.NoError(t, live.Exec("UPDATE provisioning_sessions SET template_id = 0, ask_template_id = 0").Error)
			require.NoError(t, live.Exec("UPDATE provisioning_session_devices SET device_id = 0, choice = ''").Error)
			// Every table that is put back differs from the file's, so that a skipped one cannot pass.
			for _, model := range slices.Backward(baseModels()) {
				if table, _ := tableContent(t, live, model); !kept[table] && table != "devices" {
					require.NoError(t, live.Exec("DELETE FROM "+table).Error, table)
				}
			}
			before, wanted := everyTable(t, live), everyTable(t, file)

			require.NoError(t, PutBack(context.Background(), live, file))

			after := everyTable(t, live)
			found := 0
			for _, model := range baseModels() {
				table, _ := tableContent(t, live, model)
				assert.NotEqual(t, wanted[table], before[table], "a difference to see: %s", table)
				// Neither kept nor taken from the file: a backup put back sends nothing by itself
				// (ginsys/shelly-manager#1221).
				if table == "device_waits" {
					assert.Empty(t, after[table], "emptied: %s", table)
				} else if kept[table] {
					found++
					assert.Equal(t, before[table], after[table], "kept: %s", table)
				} else {
					assert.Equal(t, wanted[table], after[table], "put back: %s", table)
				}
			}
			assert.Len(t, kept, found, "every name above is a table")
			// The database goes on numbering where the file's rows end.
			added := Device{MAC: "AA0000000010", IP: "192.0.2.10", Name: "added after", LastSeen: time.Now()}
			require.NoError(t, live.Create(&added).Error)
			assert.Greater(t, added.ID, uint(8))
			require.NoError(t, live.Create(&ConfigTemplate{Name: "added after", Scope: "global", DeviceType: "all", Config: []byte(`{}`)}).Error)
			require.NoError(t, live.Create(&configuration.DriftDetectionSchedule{Name: "added after", CronSpec: "0 3 * * *"}).Error)
		})
	}
}

// A setup stays, and its numbers would name other templates and devices than it meant.
func TestPutBack_ASetupNamesNothingByNumber(t *testing.T) {
	for _, target := range copySources() {
		t.Run(target.name, func(t *testing.T) {
			file := openBackup(t, backupFileOf(t, openServer(t, sqliteConfig(t)).GetDB()))
			live := openServer(t, target.open(t)).GetDB()
			// MySQL refuses a time that is not set.
			session := &ProvisioningSession{TemplateID: 3, TemplateName: "made up", StartedAt: time.Now(), LastActivityAt: time.Now()}
			require.NoError(t, live.Create(session).Error)
			asking := &ProvisioningSession{AskTemplateID: 3, StartedAt: time.Now(), LastActivityAt: time.Now()}
			require.NoError(t, live.Create(asking).Error)
			row := &ProvisioningSessionDevice{SessionID: session.ID, Network: "shelly1-123456", DeviceID: 5,
				State: SessionSettingUp, TaskID: "task_typed", Chosen: `{"wifiPassword":"made-up-password"}`}
			require.NoError(t, live.Create(row).Error)
			require.NoError(t, live.Create(&ProvisioningSessionDevice{SessionID: session.ID, Network: "shelly1-654321",
				State: SessionSettingUp, TaskID: "task_plain"}).Error)
			underWay := func(id string) *ProvisioningTask {
				task := &ProvisioningTask{TaskID: id, Type: named.TaskType, Status: "assigned",
					Config:    map[string]interface{}{"password": "made-up-password"},
					CreatedAt: time.Now(), UpdatedAt: time.Now()}
				require.NoError(t, live.Create(task).Error)
				return task
			}
			typedTask, plainTask := underWay("task_typed"), underWay("task_plain")

			require.NoError(t, PutBack(context.Background(), live, file))

			require.NoError(t, live.First(typedTask, typedTask.ID).Error)
			assert.Equal(t, "failed", typedTask.Status, "a setup with typed values writes no more")
			assert.NotEqual(t, "made-up-password", typedTask.Config["password"])
			require.NoError(t, live.First(plainTask, plainTask.ID).Error)
			assert.Equal(t, "assigned", plainTask.Status)
			require.NoError(t, live.First(session, session.ID).Error)
			require.NoError(t, live.First(row, row.ID).Error)
			assert.Zero(t, session.TemplateID)
			assert.Equal(t, "made up", session.TemplateName)
			require.NoError(t, live.First(asking, asking.ID).Error)
			assert.Zero(t, asking.AskTemplateID)
			assert.Zero(t, asking.Template())
			assert.Zero(t, row.DeviceID)
			assert.Empty(t, row.Chosen, "nothing typed before the put back is sent after it")
		})
	}
}

// The file of one server database goes into another.
func TestPutBack_FromPostgreSQLIntoMySQL(t *testing.T) {
	targets := serverUpgradeTargets()
	from := openServer(t, targets[0].open(t)).GetDB()
	seed(t, from)
	file := openBackup(t, backupFileOf(t, from))
	live := openServer(t, targets[1].open(t)).GetDB()

	require.NoError(t, PutBack(context.Background(), live, file))

	wanted, after := everyTable(t, from), everyTable(t, live)
	for _, model := range baseModels() {
		table, _ := tableContent(t, live, model)
		// Emptied, as above (ginsys/shelly-manager#1221).
		if table == "device_waits" {
			assert.Empty(t, after[table], table)
		} else if !keptOnPutBack(model) {
			assert.Equal(t, wanted[table], after[table], table)
		}
	}
}

// A row the database refuses half way leaves everything as it was.
func TestPutBack_ARefusedRowChangesNothing(t *testing.T) {
	refusals := map[string]func(t *testing.T, live, from *gorm.DB){
		"sqlite": func(t *testing.T, live, _ *gorm.DB) {
			require.NoError(t, live.Exec("CREATE TRIGGER refuse BEFORE INSERT ON config_templates BEGIN SELECT RAISE(ABORT, 'no'); END").Error)
		},
		"postgresql": func(t *testing.T, _, from *gorm.DB) {
			require.NoError(t, from.Exec("UPDATE config_templates SET name = 'a' || char(0) || 'b'").Error)
		},
		"mysql": func(t *testing.T, _, from *gorm.DB) {
			require.NoError(t, from.Exec("INSERT INTO config_templates (name, scope, config) VALUES ('Twin', 'global', '{}'), ('twin', 'global', '{}')").Error)
		},
	}
	for _, target := range copySources() {
		t.Run(target.name, func(t *testing.T) {
			from := openServer(t, sqliteConfig(t)).GetDB()
			seed(t, from)
			live := openServer(t, target.open(t)).GetDB()
			seed(t, live)
			changeSeeded(t, live)
			refusals[target.name](t, live, from)
			file := openBackup(t, backupFileOf(t, from))
			before := everyTable(t, live)
			// With one connection, the next read uses the one that PutBack used.
			pool, err := live.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(1)
			mode := func() (value string) {
				if live.Name() == "mysql" {
					require.NoError(t, live.Raw("SELECT @@SESSION.sql_mode").Scan(&value).Error)
				}
				return value
			}
			modeBefore := mode()

			err = PutBack(context.Background(), live, file)

			var refused *RefusedRowError
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, "config_templates", refused.Table)
			assert.Equal(t, before, everyTable(t, live))
			assert.Equal(t, modeBefore, mode(), "the connection keeps the setting it had")
		})
	}
}

// A MySQL server that is not strict cuts a text that is too long and says nothing.
func TestPutBack_ATextThatDoesNotFit(t *testing.T) {
	for _, target := range copySources() {
		if target.name != "mysql" {
			continue
		}
		t.Run(target.name, func(t *testing.T) {
			from := openServer(t, sqliteConfig(t)).GetDB()
			require.NoError(t, from.Exec("INSERT INTO config_templates (name, scope, config) VALUES (?, 'global', '{}')",
				strings.Repeat("a", 2000)).Error)
			file := openBackup(t, backupFileOf(t, from))
			live := openServer(t, target.open(t)).GetDB()
			pool, err := live.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(1)
			require.NoError(t, live.Exec("SET SESSION sql_mode = ''").Error)

			err = PutBack(context.Background(), live, file)

			var refused *RefusedRowError
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, "config_templates", refused.Table)
		})
	}
}

// In two of pgx's modes a value's type comes from its Go type, and a JSON text given as bytes would
// be stored as the hex of a bytea.
func TestPutBack_PostgreSQLTextModes(t *testing.T) {
	for _, target := range copySources() {
		if target.name != "postgresql" {
			continue
		}
		for _, mode := range []string{"exec", "simple_protocol"} {
			t.Run(mode, func(t *testing.T) {
				from := openServer(t, sqliteConfig(t)).GetDB()
				require.NoError(t, from.Create(&notification.NotificationChannel{Name: "made", Type: "webhook", Config: json.RawMessage(`{"a":1}`)}).Error)
				file := openBackup(t, backupFileOf(t, from))
				cfg := target.open(t)
				options := map[string]string{"default_query_exec_mode": mode}
				for key, value := range cfg.Options {
					options[key] = value
				}
				cfg.Options = options
				live := openServer(t, cfg).GetDB()

				require.NoError(t, PutBack(context.Background(), live, file))

				var text string
				require.NoError(t, live.Raw("SELECT config FROM notification_channels WHERE name = 'made'").Row().Scan(&text))
				assert.Equal(t, `{"a":1}`, text)
			})
		}
	}
}

// A connection that keeps the strict setting refuses later writes that the server's setting takes.
func TestPutBack_ASettingThatIsNotPutBack(t *testing.T) {
	for _, target := range copySources() {
		if target.name != "mysql" {
			continue
		}
		t.Run(target.name, func(t *testing.T) {
			from := openServer(t, sqliteConfig(t)).GetDB()
			file := openBackup(t, backupFileOf(t, from))
			// Without a heartbeat, which would read the hook below while it is added.
			opened, err := NewManagerKeepingRestore(target.open(t), testLogger(t))
			require.NoError(t, err)
			t.Cleanup(func() { _ = opened.Close() })
			live := opened.GetDB()
			sets := 0
			failed := errors.New("made to fail")
			require.NoError(t, live.Callback().Raw().Before("gorm:raw").Register("test:mode", func(tx *gorm.DB) {
				if strings.HasPrefix(tx.Statement.SQL.String(), "SET SESSION sql_mode") {
					if sets++; sets == 2 {
						_ = tx.AddError(failed)
					}
				}
			}))

			assert.Error(t, PutBack(context.Background(), live, file))
			assert.Equal(t, 2, sets)
		})
	}
}

// A backup from before the settings of the Admin page holds none, so putting it back leaves none:
// the configuration and the defaults count again (ginsys/shelly-manager#1201).
func TestPutBack_ABackupFromBeforeThePageSettingsLeavesNone(t *testing.T) {
	for _, target := range copySources() {
		t.Run(target.name, func(t *testing.T) {
			from := openServer(t, sqliteConfig(t)).GetDB()
			file := openBackup(t, backupFileOf(t, from))
			require.NoError(t, file.Exec("DROP TABLE page_settings").Error)
			require.NoError(t, file.Exec("DELETE FROM schema_steps WHERE number = 23").Error)
			older := filepath.Join(t.TempDir(), "older.sqlite")
			require.NoError(t, file.Exec("VACUUM INTO ?", older).Error)
			live := openServer(t, target.open(t)).GetDB()
			require.NoError(t, SavePageSetting(live, "logging.level", "debug"))

			require.NoError(t, PutBack(context.Background(), live, openBackup(t, older)))

			stored, err := PageSettings(live)
			require.NoError(t, err)
			assert.Empty(t, stored)
		})
	}
}

// A device added by hand was never seen. MySQL takes no zero time.
func TestPutBack_ADeviceThatWasNeverSeen(t *testing.T) {
	for _, target := range copySources() {
		t.Run(target.name, func(t *testing.T) {
			from := openServer(t, sqliteConfig(t)).GetDB()
			require.NoError(t, from.Create(&Device{MAC: "AA0000000001", IP: "192.0.2.1", Name: "by hand"}).Error)
			file := openBackup(t, backupFileOf(t, from))
			live := openServer(t, target.open(t)).GetDB()

			require.NoError(t, PutBack(context.Background(), live, file))

			var got Device
			require.NoError(t, live.First(&got, "mac = ?", "AA0000000001").Error)
			assert.True(t, got.LastSeen.IsZero(), got.LastSeen)
			assert.Equal(t, "by hand", got.Name)
		})
	}
}

func TestOpenBackup(t *testing.T) {
	db := openServer(t, sqliteConfig(t)).GetDB()
	require.NoError(t, db.Create(&Device{MAC: "AA0000000001", IP: "192.0.2.1", Name: "kitchen"}).Error)

	t.Run("compressed", func(t *testing.T) {
		data, err := os.ReadFile(backupFileOf(t, db))
		require.NoError(t, err)
		path := filepath.Join(t.TempDir(), "backup.sqlite.gz")
		out, err := os.Create(path)
		require.NoError(t, err)
		zip := gzip.NewWriter(out)
		_, err = zip.Write(data)
		require.NoError(t, err)
		require.NoError(t, zip.Close())
		require.NoError(t, out.Close())
		var devices int64
		require.NoError(t, openBackup(t, path).Model(&Device{}).Count(&devices).Error)
		assert.EqualValues(t, 1, devices)
	})

	t.Run("of a newer version", func(t *testing.T) {
		path := backupFileOf(t, db)
		file := openBackup(t, path)
		require.NoError(t, file.Exec("INSERT INTO schema_steps (number, name, finished_at) VALUES (999, 'later', ?)", time.Now()).Error)
		newer := backupFileOf(t, db)
		require.NoError(t, os.Remove(newer))
		require.NoError(t, file.Exec("VACUUM INTO ?", newer).Error)

		_, err := OpenBackup(context.Background(), newer, t.TempDir(), testLogger(t))
		assert.ErrorIs(t, err, ErrNewerDatabase)
	})

	// The driver reads a "?" as the end of a path, and would open another database than the one checked.
	t.Run("into a folder the driver cannot name", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "a?b")
		require.NoError(t, os.Mkdir(dir, 0o700))
		_, err := OpenBackup(context.Background(), backupFileOf(t, db), dir, testLogger(t))
		assert.ErrorContains(t, err, `"?"`)
	})

	// Old rows of failed sends quote the URL they were sent to; the server removes that at a start.
	t.Run("with an old delivery error", func(t *testing.T) {
		old := openServer(t, sqliteConfig(t)).GetDB()
		seed(t, old)
		changed := old.Model(&notification.NotificationHistory{}).Where("1 = 1").
			Update("error", `failed to send webhook: Post "https://hooks.example.invalid/made-up": refused`)
		require.NoError(t, changed.Error)
		require.Positive(t, changed.RowsAffected)

		var row notification.NotificationHistory
		require.NoError(t, openBackup(t, backupFileOf(t, old)).First(&row).Error)

		assert.Equal(t, "failed to send webhook: details removed", row.Error)
	})

	t.Run("no backup", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "backup.sqlite")
		require.NoError(t, os.WriteFile(path, []byte("not a database"), 0o600))
		_, err := OpenBackup(context.Background(), path, t.TempDir(), testLogger(t))
		var check *restore.CheckError
		assert.ErrorAs(t, err, &check)
	})
}

func TestCompareBackup(t *testing.T) {
	from := openServer(t, sqliteConfig(t)).GetDB()
	for i, mac := range []string{"AA0000000001", "AA0000000002", "AA0000000003"} {
		require.NoError(t, from.Create(&Device{MAC: mac, IP: "192.0.2." + strconv.Itoa(i+1), Name: mac}).Error)
	}
	require.NoError(t, from.Create(&ConfigTemplate{Name: "wall", Scope: "global", DeviceType: "all", Config: []byte(`{}`)}).Error)
	file := openBackup(t, backupFileOf(t, from))
	live := openServer(t, sqliteConfig(t)).GetDB()
	for i, mac := range []string{"AA0000000001", "AA0000000009"} {
		require.NoError(t, live.Create(&Device{MAC: mac, IP: "192.0.2." + strconv.Itoa(i+1), Name: mac}).Error)
	}

	content, err := CompareBackup(context.Background(), live, file)

	require.NoError(t, err)
	assert.Equal(t, BackupContent{Devices: 3, Templates: 1, OnlyHere: 1, OnlyInFile: 2}, content)
}
