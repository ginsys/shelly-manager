package database

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
)

// The switch: a database gets its key table by an upgrade step, and the first start with a key encrypts
// what is stored.

const (
	changingSaid = "Changing the stored passwords. Nothing is changed until this has finished; " +
		"a start that is interrupted begins again."
	readableSaid = "Passwords are stored readable: no encryption key is set."
)

func TestSwitch(t *testing.T) { testSwitch(t, sqliteUpgradeTargets()) }

func TestSwitchProviders(t *testing.T) { testSwitch(t, serverUpgradeTargets()) }

func testSwitch(t *testing.T, targets []upgradeTarget) {
	keyA := passKey(t, 'a')
	for _, target := range targets {
		t.Run(target.name+"/a database of v0.7.0-beta.0", func(t *testing.T) {
			cfg := target.open(t)
			releaseWithAWord(t, cfg)

			logged := started(t, cfg)
			assert.Contains(t, logged, readableSaid)
			assert.NotContains(t, logged, changingSaid)
			assert.Nil(t, keyRow(t, cfg))
			db := openTarget(t, cfg)
			assert.Equal(t, widest(t, db), sealedTypes(t, db))
			assert.Equal(t, wordSettings, storedSettings(t, db), "without a key the value is as it was")
			var oldest int
			require.NoError(t, db.Raw("SELECT oldest_step FROM server_requirement WHERE id = 1").Scan(&oldest).Error)
			assert.Equal(t, keyStep, oldest, "a server without the step does not join")
			for _, id := range []string{"made-up-1", "made-up-2"} {
				require.NoError(t, db.Create(&ExportContent{ExportID: id, Filename: id, Content: []byte(sealWord)}).Error)
			}
			closeTarget(t, db)

			logged = started(t, keyed(cfg, keyA, nil, ""))
			for _, said := range []string{changingSaid, "Stored export 1 of 2 done", "Stored export 2 of 2 done",
				encryptedSaid + keyA.ID()} {
				assert.Contains(t, logged, said)
			}
			assert.NotContains(t, logged, readableSaid)
			require.NotNil(t, keyRow(t, cfg))
			assert.Equal(t, keyA.ID(), keyRow(t, cfg).KeyID)
			assert.Zero(t, readableValues(t, cfg))
			assert.NotContains(t, started(t, keyed(cfg, keyA, nil, "")), changingSaid)
			db = openTarget(t, cfg)
			defer closeTarget(t, db)
			assert.Equal(t, wordSettings, string(keyA.OpenText([]byte(storedSettings(t, db)))), "the value is kept")
		})

		// A build from before the step made the sealed columns TEXT on MySQL, which a value of 60 KiB
		// fills but for its last bytes: encrypted it is a third longer.
		t.Run(target.name+"/a database of the build before", func(t *testing.T) {
			cfg := target.open(t)
			require.NoError(t, openServer(t, cfg).Close())
			db := openTarget(t, cfg)
			assert.Equal(t, widest(t, db), sealedTypes(t, db), "a new database")
			beforeTheSwitch(t, db)
			long := json.RawMessage(`{"password":"` + strings.Repeat("x", 60<<10) + `"}`)
			require.NoError(t, db.Create(&ConfigTemplate{Name: "long", Scope: "global", DeviceType: "all",
				Config: long}).Error)
			before := columnKeeps(t, db)
			closeTarget(t, db)

			started(t, keyed(cfg, keyA, nil, ""))
			db = openTarget(t, cfg)
			defer closeTarget(t, db)
			assert.Equal(t, widest(t, db), sealedTypes(t, db))
			assert.Equal(t, before, columnKeeps(t, db), "what a column keeps besides its type")
			var stored string
			require.NoError(t, db.Raw("SELECT config FROM config_templates WHERE name = 'long'").Row().Scan(&stored))
			assert.Equal(t, string(long), string(keyA.OpenText([]byte(stored))))
		})

		if target.name == "sqlite" {
			continue
		}

		// The key row and the first pass are one transaction: no other connection ever sees a key row
		// beside a readable value.
		t.Run(target.name+"/no key row beside a readable value", func(t *testing.T) {
			cfg := target.open(t)
			releaseWithAWord(t, cfg)
			other := openTarget(t, cfg)
			points := map[string]int{}
			upgradeHook = func(point string, _ *gorm.DB) {
				if point != "written" && point != "passing" && point != "committing" {
					return
				}
				points[point]++
				row, err := readEncryptionKey(other)
				assert.NoError(t, err)
				assert.Nil(t, row, "a key row before the commit, at %s", point)
			}
			t.Cleanup(func() { upgradeHook = nil })

			started(t, keyed(cfg, keyA, nil, ""))
			assert.Len(t, points, 3, "a point the pass did not reach")
			assert.NotNil(t, keyRow(t, cfg))
			assert.Zero(t, readableValues(t, cfg))
		})

		t.Run(target.name+"/servers that start together", func(t *testing.T) {
			cfg := target.open(t)
			releaseWithAWord(t, cfg)
			// In this process: the children of startTogether cannot be given a key.
			withKeyA, logger := keyed(cfg, keyA, nil, ""), testLogger(t)
			var servers sync.WaitGroup
			for range 3 {
				servers.Go(func() {
					m, err := NewManagerWithLogger(withKeyA, logger)
					if assert.NoError(t, err) {
						t.Cleanup(func() { _ = m.Close() })
					}
				})
			}
			servers.Wait()
			assertEveryStepRecordedOnce(t, cfg)
			require.NotNil(t, keyRow(t, cfg))
			assert.Equal(t, keyA.ID(), keyRow(t, cfg).KeyID)
			assert.Zero(t, readableValues(t, cfg))
		})

		if target.name == "mysql" {
			// With sql_quote_show_create off, SHOW CREATE TABLE gives the names bare.
			t.Run("mysql/column names shown without quotes", func(t *testing.T) {
				cfg := target.open(t)
				require.NoError(t, openServer(t, cfg).Close())
				db := openTarget(t, cfg)
				beforeTheSwitch(t, db)
				// A column whose name starts like a sealed one, and stands before it.
				require.NoError(t, db.Exec("ALTER TABLE config_templates ADD COLUMN configx int FIRST").Error)
				before := columnKeeps(t, db)
				closeTarget(t, db)

				bare := cfg
				bare.DSN += "&sql_quote_show_create=0"
				started(t, bare)
				db = openTarget(t, cfg)
				defer closeTarget(t, db)
				assert.Equal(t, widest(t, db), sealedTypes(t, db))
				assert.Equal(t, before, columnKeeps(t, db))
				var other string
				require.NoError(t, db.Raw("SELECT column_type FROM information_schema.columns WHERE table_schema = "+
					"DATABASE() AND table_name = 'config_templates' AND column_name = 'configx'").Row().Scan(&other))
				assert.Equal(t, "int", other)
			})

			// A step that cannot see all it has to widen is not recorded: it would never run again.
			for name, missing := range map[string]string{
				"a column": "ALTER TABLE config_templates DROP COLUMN config",
				"a table":  "DROP TABLE config_histories",
			} {
				t.Run("mysql/"+name+" is missing", func(t *testing.T) {
					cfg := target.open(t)
					require.NoError(t, openServer(t, cfg).Close())
					db := openTarget(t, cfg)
					beforeTheSwitch(t, db)
					require.NoError(t, db.Exec(missing).Error)
					closeTarget(t, db)

					_, _, err := start(t, cfg)
					require.Error(t, err)
					db = openTarget(t, cfg)
					defer closeTarget(t, db)
					var recorded int64
					require.NoError(t, db.Table("schema_steps").Where("number = ?", keyStep).Count(&recorded).Error)
					assert.Zero(t, recorded)
				})
			}

			// MySQL commits each ALTER on its own, so a step that is stopped between two runs again.
			t.Run("mysql/stopped between two tables", func(t *testing.T) {
				cfg := target.open(t)
				require.NoError(t, openServer(t, cfg).Close())
				db := openTarget(t, cfg)
				beforeTheSwitch(t, db)
				narrow := sealedTypes(t, db)
				before := columnKeeps(t, db)
				closeTarget(t, db)
				upgradeHook = func(point string, conn *gorm.DB) {
					if point == "widened" {
						_ = conn.Session(&gorm.Session{NewDB: true}).Exec("KILL CONNECTION_ID()").Error
					}
				}
				t.Cleanup(func() { upgradeHook = nil })

				_, _, err := start(t, cfg)
				require.Error(t, err)
				db = openTarget(t, cfg)
				half := sealedTypes(t, db)
				closeTarget(t, db)
				assert.NotEqual(t, narrow, half, "no table was widened")

				upgradeHook = nil
				started(t, cfg)
				db = openTarget(t, cfg)
				defer closeTarget(t, db)
				assert.NotEqual(t, half, sealedTypes(t, db), "no table was left to widen")
				assert.Equal(t, widest(t, db), sealedTypes(t, db))
				assert.Equal(t, before, columnKeeps(t, db))
				assertEveryStepRecordedOnce(t, cfg)
			})
		}
	}
}

// wordSettings is the settings of a device that hold the made-up word as a password.
const wordSettings = `{"wifi":{"password":"` + sealWord + `"}}`

// releaseWithAWord is a database of v0.7.0-beta.0 with the made-up word as a password of a device.
func releaseWithAWord(t *testing.T, cfg provider.DatabaseConfig) {
	t.Helper()
	makeReleaseDatabase(t, cfg)
	db := openTarget(t, cfg)
	defer closeTarget(t, db)
	require.NoError(t, db.Exec("UPDATE devices SET settings = ? WHERE id = 1", wordSettings).Error)
}

// storedSettings is what the row of that device holds.
func storedSettings(t *testing.T, db *gorm.DB) (stored string) {
	t.Helper()
	require.NoError(t, db.Raw("SELECT settings FROM devices WHERE id = 1").Row().Scan(&stored))
	return stored
}

// A start that cannot encrypt must not first shut out the server that holds the SQLite file.
func TestSwitch_AnotherProgramHoldsTheFile(t *testing.T) {
	keyA := passKey(t, 'a')
	// held is a database that another program has open.
	held := func(t *testing.T, cfg provider.DatabaseConfig) {
		t.Helper()
		release, err := restore.Lock(cfg.DSN, false)
		require.NoError(t, err)
		t.Cleanup(release)
	}
	before := func(t *testing.T) provider.DatabaseConfig {
		t.Helper()
		cfg := sqliteUpgradeTargets()[0].open(t)
		releaseWithAWord(t, cfg)
		held(t, cfg)
		return cfg
	}

	t.Run("a server with a key changes nothing", func(t *testing.T) {
		cfg := before(t)
		_, _, err := start(t, keyed(cfg, keyA, nil, ""))
		assert.ErrorContains(t, err, "Another program has this database open")
		db := openTarget(t, cfg)
		defer closeTarget(t, db)
		assert.False(t, db.Migrator().HasTable("server_requirement"), "a step ran")
		assert.False(t, db.Migrator().HasTable("encryption_key"))
	})
	t.Run("a server without a key starts", func(t *testing.T) {
		assertEveryStepRecordedOnce(t, func() provider.DatabaseConfig {
			cfg := before(t)
			started(t, cfg)
			return cfg
		}())
	})
	t.Run("a command with a key runs", func(t *testing.T) {
		cfg := before(t)
		m, err := NewManagerKeepingRestore(keyed(cfg, keyA, nil, ""), testLogger(t))
		require.NoError(t, err)
		require.NoError(t, m.Close())
		assertEveryStepRecordedOnce(t, cfg)
	})
	t.Run("a server of an up-to-date database starts", func(t *testing.T) {
		cfg := sqliteUpgradeTargets()[0].open(t)
		releaseWithAWord(t, cfg)
		started(t, keyed(cfg, keyA, nil, ""))
		held(t, cfg)
		started(t, keyed(cfg, keyA, nil, ""))
	})
}

// readableValues counts the sealed columns and stored files that hold the made-up word.
func readableValues(t *testing.T, cfg provider.DatabaseConfig) (found int64) {
	t.Helper()
	db := openTarget(t, cfg)
	defer closeTarget(t, db)
	columns, err := sealedColumns(db)
	require.NoError(t, err)
	for _, column := range append(columns, secretColumn{table: "export_contents", name: "content"}) {
		var values []string
		require.NoError(t, db.Raw("SELECT "+column.name+" FROM "+column.table+
			" WHERE "+column.name+" IS NOT NULL").Scan(&values).Error)
		for _, value := range values {
			if strings.Contains(value, sealWord) {
				found++
			}
		}
	}
	return found
}

// perColumn reads one text about each sealed column from the database's own catalog.
func perColumn(t *testing.T, db *gorm.DB, query string) map[string]string {
	t.Helper()
	columns, err := sealedColumns(db)
	require.NoError(t, err)
	read := map[string]string{}
	for _, column := range columns {
		var text string
		require.NoError(t, db.Raw(query, column.table, column.name).Row().Scan(&text))
		read[column.table+"."+column.name] = text
	}
	return read
}

// sealedTypes is the type of each sealed column.
func sealedTypes(t *testing.T, db *gorm.DB) map[string]string {
	t.Helper()
	switch db.Name() {
	case "sqlite":
		return perColumn(t, db, "SELECT lower(type) FROM pragma_table_info(?) WHERE name = ?")
	case "mysql":
		return perColumn(t, db, "SELECT column_type FROM information_schema.columns "+
			"WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?")
	}
	return perColumn(t, db, "SELECT data_type FROM information_schema.columns "+
		"WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?")
}

// widest is the type without a limit of its own, for each sealed column.
func widest(t *testing.T, db *gorm.DB) map[string]string {
	t.Helper()
	types := sealedTypes(t, db)
	for column := range types {
		types[column] = "text"
		if db.Name() == "mysql" {
			types[column] = "longtext"
		}
	}
	return types
}

// columnKeeps is what a MySQL column holds besides its type; the others have nothing a step could lose.
func columnKeeps(t *testing.T, db *gorm.DB) map[string]string {
	t.Helper()
	if db.Name() != "mysql" {
		return nil
	}
	return perColumn(t, db, "SELECT CONCAT_WS('|', is_nullable, IFNULL(column_default, '-'), collation_name, column_comment) "+
		"FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?")
}

// beforeTheSwitch gives db a shape from before the step: no key table, no record of the step, and on
// MySQL every sealed column of type TEXT, one of them with a collation, a default and a comment of its own.
func beforeTheSwitch(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Exec("DELETE FROM schema_steps WHERE number = ?", keyStep).Error)
	require.NoError(t, db.Exec("DROP TABLE IF EXISTS encryption_key").Error)
	if db.Name() != "mysql" {
		return
	}
	keeps, types := columnKeeps(t, db), sealedTypes(t, db)
	for column, kept := range keeps {
		table, name, _ := strings.Cut(column, ".")
		if types[column] != "longtext" {
			continue
		}
		parts := strings.Split(kept, "|")
		null := ""
		if parts[0] == "NO" {
			null = " NOT NULL"
		}
		require.NoError(t, db.Exec("ALTER TABLE "+table+" MODIFY "+name+" TEXT COLLATE "+parts[2]+null).Error)
	}
	// A TEXT column takes a default only as an expression.
	require.NoError(t, db.Exec("ALTER TABLE config_templates MODIFY config TEXT COLLATE utf8mb4_bin NOT NULL "+
		"DEFAULT ('{}') COMMENT 'made up'").Error)
}
