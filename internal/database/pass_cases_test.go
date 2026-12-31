package database

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// The SQL log of a pass holds no bound value, at the most talkative level.
func TestPassProviders_TheLogHoldsNoBoundValue(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			cfg, _ := filled(t, target)
			cfg = keyed(cfg, passKey(t, 'a'), nil, "")
			cfg.LogLevel = "info"
			path := filepath.Join(t.TempDir(), "start.log")
			logger, err := logging.New(logging.Config{Level: "debug", Format: "text", Output: path})
			require.NoError(t, err)
			setHook(t, "passing", func(tx *gorm.DB) {
				assert.Error(t, tx.Exec("SELECT ? FROM no_such_table", sealWord).Error)
			})

			// PostgreSQL ends the transaction at the failed statement, MySQL goes on.
			if m, startErr := NewManagerWithLogger(cfg, logger); startErr == nil {
				require.NoError(t, m.Close())
			}

			log, err := os.ReadFile(path)
			require.NoError(t, err)
			// Control: the statements of the pass are in the log, the failed one too.
			assert.Contains(t, string(log), "no_such_table")
			assert.Contains(t, string(log), "UPDATE ")
			assert.NotContains(t, string(log), "enc:v1:", "a sealed value or the word of the key row")
			assert.NotContains(t, string(log), sealWord, "a password")
		})
	}
}

// The logger of the pass keeps its time limit at another log level, and passes on no bound value
// for a logger that cannot say which to leave out.
func TestPassLogger(t *testing.T) {
	wrapped := answers{Interface: struct{ gormlogger.Interface }{gormlogger.Discard}}

	_, kept := wrapped.LogMode(gormlogger.Info).(answers)
	assert.True(t, kept, "the time limit is lost at another log level")
	var asked any = wrapped
	filter, ok := asked.(gorm.ParamsFilter)
	require.True(t, ok)
	_, values := filter.ParamsFilter(t.Context(), "SELECT ?", sealWord)
	assert.Empty(t, values)
}

// loaded reads the row of every column through its model, on a database with key, which can be nil.
func loaded(t *testing.T, cfg provider.DatabaseConfig, columns []sealedColumn, key *seal.Key) map[string]any {
	t.Helper()
	db := openTarget(t, cfg)
	defer closeTarget(t, db)
	if key != nil {
		require.NoError(t, seal.Use(db, key))
	}
	rows := map[string]any{}
	for _, column := range columns {
		row := reflect.New(reflect.TypeOf(column.model).Elem()).Interface()
		require.NoError(t, db.First(row, column.key+" = ?", column.id).Error, column.name)
		rows[column.name] = row
	}
	return rows
}

var sealedForm = regexp.MustCompile(`enc:v1:[A-Za-z0-9+/_=-]+`)

// nothingOpens reads every column of every table and tries key on each sealed text that stands in it.
func nothingOpens(t *testing.T, cfg provider.DatabaseConfig, key *seal.Key) {
	t.Helper()
	db := openTarget(t, cfg)
	defer closeTarget(t, db)
	tables, err := db.Migrator().GetTables()
	require.NoError(t, err)
	found := 0
	for _, table := range tables {
		rows, err := db.Raw("SELECT * FROM " + db.Statement.Quote(table)).Rows()
		require.NoError(t, err, table)
		names, err := rows.Columns()
		require.NoError(t, err, table)
		values := make([]any, len(names))
		pointers := make([]any, len(names))
		for i := range values {
			pointers[i] = &values[i]
		}
		for rows.Next() {
			require.NoError(t, rows.Scan(pointers...), table)
			for i, value := range values {
				text := fmt.Sprint(value)
				if raw, ok := value.([]byte); ok {
					text = string(raw)
				}
				for _, sealed := range sealedForm.FindAllString(text, -1) {
					found++
					_, openErr := key.Open(sealed)
					assert.Error(t, openErr, "%s.%s holds a value that the old key opens", table, names[i])
				}
			}
		}
		require.NoError(t, rows.Err(), table)
		require.NoError(t, rows.Close())
	}
	assert.Positive(t, found, "no sealed text was read at all")
}

// testPassCopies: a value that somebody copied, and that the old key opens, does not stay one.
func testPassCopies(t *testing.T, target upgradeTarget, keyA, keyB *seal.Key) {
	cfg, _ := filled(t, target)
	started(t, keyed(cfg, keyA, nil, ""))

	// The stored form of one column, as somebody would copy it out of the database.
	copied := string(keyA.Seal([]byte(`"made-up-copy"`)))
	plain := json.RawMessage(`{"note":` + copied + `}`)
	template := ConfigTemplate{Name: "holds-a-copy", Scope: "global", DeviceType: "all", Config: plain}
	// MySQL takes no zero time.
	device := Device{IP: "192.0.2.77", MAC: "AA0000000077", Type: "SHSW-1", Name: "copy", Settings: string(plain), LastSeen: time.Now()}
	db := openTarget(t, cfg)
	require.NoError(t, seal.Use(db, keyA))
	require.NoError(t, db.Create(&template).Error)
	require.NoError(t, db.Create(&device).Error)
	closeTarget(t, db)

	started(t, keyed(cfg, keyB, keyA, ""))
	nothingOpens(t, cfg, keyA)

	db = openTarget(t, cfg)
	defer closeTarget(t, db)
	require.NoError(t, seal.Use(db, keyB))
	var readTemplate ConfigTemplate
	require.NoError(t, db.First(&readTemplate, template.ID).Error)
	assert.JSONEq(t, string(plain), string(readTemplate.Config))
	var readDevice Device
	require.NoError(t, db.First(&readDevice, device.ID).Error)
	assert.JSONEq(t, string(plain), readDevice.Settings)
}

// refusedPass starts a server whose pass has to fail, and asserts that no byte of a column changed.
func refusedPass(t *testing.T, cfg, start_ provider.DatabaseConfig, columns []sealedColumn, want string) {
	t.Helper()
	before := stored(t, cfg, columns)
	_, _, err := start(t, start_)
	assert.ErrorContains(t, err, want)
	assert.Equal(t, before, stored(t, cfg, columns))
	assert.Nil(t, keyRow(t, cfg))
}

// oneIDKeys are two keys whose short ids are the same. An id is 32 bits, so some 80,000 keys hold such a pair.
func oneIDKeys(t *testing.T) (first, second *seal.Key) {
	t.Helper()
	seen := map[string]*seal.Key{}
	for i := range uint64(2_000_000) {
		raw := make([]byte, 32)
		binary.LittleEndian.PutUint64(raw, i)
		key, err := seal.NewKey(raw)
		require.NoError(t, err)
		if other, ok := seen[key.ID()]; ok {
			return other, key
		}
		seen[key.ID()] = key
	}
	t.Fatal("no two keys share an id")
	return nil, nil
}

// testPassMySQLStrict: a server that is not in strict mode cuts a value that does not fit, and says it wrote it.
func testPassMySQLStrict(t *testing.T, target upgradeTarget, keyA *seal.Key) {
	cfg, columns := filled(t, target)
	db := openTarget(t, cfg)
	// The sealed form is a third longer than the text, and no longer fits the column.
	long := `{"password":"` + strings.Repeat("x", 60000) + `"}`
	require.NoError(t, db.Exec("UPDATE devices SET settings = ?", long).Error)
	closeTarget(t, db)

	lax := cfg
	separator := "?"
	if strings.Contains(lax.DSN, "?") {
		separator = "&"
	}
	lax.DSN += separator + "sql_mode=%27%27"
	refusedPass(t, cfg, keyed(lax, keyA, nil, ""), columns, "MySQL error 1406") // data too long

	// Also in strict mode, MySQL cuts spaces at the end of a text and reports the write.
	short := `{"password":"` + sealWord + `"}`
	db = openTarget(t, cfg)
	require.NoError(t, db.Exec("UPDATE devices SET settings = ?", short+strings.Repeat(" ", 65535-len(short))).Error)
	closeTarget(t, db)
	refusedPass(t, cfg, keyed(cfg, keyA, nil, ""), columns, "The column is devices.settings.")

	// With clientFoundRows a row that stays as it was counts as written.
	db = openTarget(t, cfg)
	require.NoError(t, db.Exec("UPDATE devices SET settings = ?", short).Error)
	require.NoError(t, db.Exec("CREATE TRIGGER kept BEFORE UPDATE ON devices FOR EACH ROW SET NEW.settings = OLD.settings").Error)
	closeTarget(t, db)
	found := cfg
	found.DSN += separator + "clientFoundRows=true"
	refusedPass(t, cfg, keyed(found, keyA, nil, ""), columns, "The column is devices.settings.")
}

// A lock that cannot be shared says nothing about the database, so a restore that was applied stays: putting
// it back would write over the file another program has by then.
func TestShareRefusalIsSettled(t *testing.T) {
	live := filepath.Join(t.TempDir(), "shelly.db")
	alone, err := restore.LockAlone(live)
	require.NoError(t, err)
	lock := &fileLock{file: live, alone: alone}
	defer lock.release()

	err = lock.share() // the database file is not there
	require.Error(t, err)
	assert.True(t, errors.As(err, new(settled)), "%v", err)
}

// testPassSQLite: what SQLite lets a person set up that a pass has to stand.
func testPassSQLite(t *testing.T, target upgradeTarget, keyA, keyB *seal.Key) {
	t.Run("two keys with one id", func(t *testing.T) {
		first, second := oneIDKeys(t)
		cfg, columns := filled(t, target)
		started(t, keyed(cfg, first, nil, ""))
		assert.Contains(t, started(t, keyed(cfg, second, first, "")), replacedSaid+second.ID())
		opened(t, cfg, columns, second, first)
	})

	// A write that SQLite reports and does not keep: the value and the key row are read back.
	for name, trigger := range map[string]string{
		"writes no row":       "BEFORE UPDATE ON config_templates BEGIN SELECT RAISE(IGNORE); END",
		"is taken back again": "AFTER UPDATE ON config_templates BEGIN UPDATE config_templates SET config = OLD.config WHERE id = OLD.id; END",
	} {
		t.Run("an update that "+name, func(t *testing.T) {
			cfg, columns := filled(t, target)
			db := openTarget(t, cfg)
			require.NoError(t, db.Exec("CREATE TRIGGER kept "+trigger).Error)
			closeTarget(t, db)
			refusedPass(t, cfg, keyed(cfg, keyA, nil, ""), columns, "The column is config_templates.config.")
		})
	}

	for column, trigger := range map[string]string{
		"status": "BEFORE UPDATE OF status ON provisioning_tasks BEGIN SELECT RAISE(IGNORE); END",
		"config": "AFTER UPDATE OF status ON provisioning_tasks BEGIN UPDATE provisioning_tasks SET config = '{}' WHERE id = NEW.id; END",
	} {
		t.Run("a task whose "+column+" is not written", func(t *testing.T) {
			cfg, columns := filled(t, target)
			started(t, keyed(cfg, keyA, nil, ""))
			db := openTarget(t, cfg)
			require.NoError(t, db.Exec("CREATE TRIGGER kept "+trigger).Error)
			closeTarget(t, db)
			before := stored(t, cfg, columns)
			_, _, err := start(t, keyed(cfg, keyB, nil, keyA.ID()))
			assert.ErrorContains(t, err, "The column is provisioning_tasks."+column+".")
			assert.Equal(t, before, stored(t, cfg, columns))
			assert.Equal(t, keyA.ID(), keyRow(t, cfg).KeyID)
		})
	}

	t.Run("no write after a task is ended can open it again", func(t *testing.T) {
		cfg, _ := filled(t, target)
		started(t, keyed(cfg, keyA, nil, ""))
		db := openTarget(t, cfg)
		require.NoError(t, db.Exec("CREATE TRIGGER kept AFTER UPDATE OF config ON provisioning_tasks "+
			"WHEN OLD.status = 'failed' BEGIN UPDATE provisioning_tasks SET status = 'pending' WHERE id = NEW.id; END").Error)
		closeTarget(t, db)
		removed(t, cfg, keyB, keyA)
		db = openTarget(t, cfg)
		defer closeTarget(t, db)
		var status string
		require.NoError(t, db.Raw("SELECT status FROM provisioning_tasks WHERE task_id = 'made-up-waits'").Row().Scan(&status))
		assert.Equal(t, "failed", status)
	})

	t.Run("a key row that is not written", func(t *testing.T) {
		cfg, columns := filled(t, target)
		started(t, keyed(cfg, keyA, nil, ""))
		db := openTarget(t, cfg)
		require.NoError(t, db.Exec("CREATE TRIGGER kept BEFORE UPDATE ON encryption_key BEGIN SELECT RAISE(IGNORE); END").Error)
		closeTarget(t, db)
		before := stored(t, cfg, columns)
		_, _, err := start(t, keyed(cfg, keyB, keyA, ""))
		assert.ErrorContains(t, err, "The column is encryption_key.word.")
		assert.Equal(t, before, stored(t, cfg, columns))
		assert.Equal(t, keyA.ID(), keyRow(t, cfg).KeyID)
	})

	t.Run("a kept journal that holds a word", func(t *testing.T) {
		cfg, _ := filled(t, target)
		cfg.Options = map[string]string{"journal_mode": "PERSIST"}
		db := openTarget(t, cfg)
		require.NoError(t, db.Exec("UPDATE devices SET name = 'touched'").Error)
		closeTarget(t, db)
		journal, err := os.ReadFile(cfg.DSN + "-journal")
		require.NoError(t, err)
		require.Contains(t, string(journal), sealWord, "the case starts with the word in the journal")

		there := true
		setHook(t, "passed", func(*gorm.DB) {
			_, statErr := os.Stat(cfg.DSN + "-journal")
			there = !os.IsNotExist(statErr)
		})
		started(t, keyed(cfg, keyA, nil, ""))
		assert.False(t, there, "the journal is gone once the mode is switched")
		noWordInFile(t, cfg)
	})

	t.Run("a key row with another number", func(t *testing.T) {
		cfg, columns := filled(t, target)
		started(t, keyed(cfg, keyA, nil, ""))
		db := openTarget(t, cfg)
		require.NoError(t, db.Exec("UPDATE encryption_key SET id = 2").Error)
		closeTarget(t, db)
		started(t, keyed(cfg, keyB, keyA, ""))
		opened(t, cfg, columns, keyB, keyA)
		// One row is left, with the new key: a second one would read as damaged.
		assert.Equal(t, keyB.ID(), keyRow(t, cfg).KeyID)
		started(t, keyed(cfg, keyB, nil, ""))
	})

	// A journal in memory or none leaves a killed pass half done, and one that is kept holds the old text.
	for _, mode := range []string{"persist", "memory", "off"} {
		t.Run("journal mode "+mode, func(t *testing.T) {
			cfg, columns := filled(t, target)
			cfg.Options = map[string]string{"journal_mode": strings.ToUpper(mode)}
			journal := func(db *gorm.DB) string {
				var now string
				require.NoError(t, db.Raw("PRAGMA journal_mode").Scan(&now).Error)
				return now
			}
			before := stored(t, cfg, columns)
			killedStart(t, upgradeChild{Config: cfg, Key: 'a', KillAt: "passing"})
			assert.Equal(t, before, stored(t, cfg, columns))

			during := ""
			setHook(t, "passing", func(db *gorm.DB) { during = journal(db) })
			killedStart(t, upgradeChild{Config: cfg, Key: 'a', KillAt: "passed"})
			m, _, err := start(t, keyed(cfg, keyA, nil, ""))
			require.NoError(t, err)
			assert.Equal(t, mode, journal(m.GetDB()), "the configured mode after the start")
			require.NoError(t, m.Close())
			opened(t, cfg, columns, keyA, nil)

			m, _, err = start(t, keyed(cfg, keyB, keyA, ""))
			require.NoError(t, err)
			assert.Equal(t, "delete", during, "the mode during the pass")
			assert.Equal(t, mode, journal(m.GetDB()), "the configured mode after the pass")
			require.NoError(t, m.Close())
			noWordInFile(t, cfg)
		})
	}
}
