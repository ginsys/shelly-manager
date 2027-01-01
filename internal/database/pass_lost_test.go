package database

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
)

const lostTask = "This task ended because the encryption key was lost. Create the task again."

// removed is a start with key, after the key before it is lost.
func removed(t *testing.T, cfg provider.DatabaseConfig, key, lost *seal.Key) {
	t.Helper()
	_, logged, err := start(t, keyed(cfg, key, nil, lost.ID()))
	require.ErrorContains(t, err, removedSaid)
	assert.NotContains(t, logged+err.Error(), sealWord, "a password in what the start says")
}

// afterLoss is a filled database that had keyA, changed by before, after keyA is lost and keyC took
// its place. It is open with keyC.
func afterLoss(t *testing.T, target upgradeTarget, keyA, keyC *seal.Key, before func(db *gorm.DB)) *gorm.DB {
	t.Helper()
	cfg, _ := filled(t, target)
	started(t, keyed(cfg, keyA, nil, ""))
	db := openTarget(t, cfg)
	require.NoError(t, seal.Use(db, keyA))
	before(db)
	closeTarget(t, db)
	removed(t, cfg, keyC, keyA)
	db = openTarget(t, cfg)
	t.Cleanup(func() { closeTarget(t, db) })
	require.NoError(t, seal.Use(db, keyC))
	return db
}

func testPassLost(t *testing.T, target upgradeTarget, keyA, keyC *seal.Key) {
	// The names that take a list or a map elsewhere are free here, and the column holds texts.
	t.Run("an agent's own names", func(t *testing.T) {
		db := afterLoss(t, target, keyA, keyC, func(db *gorm.DB) {
			require.NoError(t, db.Create(&ProvisionerAgent{AgentID: "made-up-names", LastSeen: time.Now(), RegisteredAt: time.Now(),
				Metadata: map[string]string{"urls": "office", "secret_urls": "desk"}}).Error)
		})
		var agent ProvisionerAgent
		require.NoError(t, db.First(&agent, "agent_id = ?", "made-up-names").Error)
		assert.Equal(t, map[string]string{"urls": seal.Lost, "secret_urls": seal.Lost}, agent.Metadata)
	})

	t.Run("a text that is only a sealed value", func(t *testing.T) {
		db := afterLoss(t, target, keyA, keyC, func(db *gorm.DB) {
			bare := strings.Trim(string(keyA.Seal([]byte("made-up"))), `"`)
			require.NoError(t, db.Exec("UPDATE devices SET settings = ?", bare).Error)
		})
		var settings string
		require.NoError(t, db.Raw("SELECT settings FROM devices").Row().Scan(&settings))
		assert.Equal(t, `"`+seal.Lost+`"`, string(keyC.OpenText([]byte(settings))))
	})

	// An agent reports a status in its own words, and only two say that a task is over. A task that is
	// ended here has the placeholder for each password, as every ended task has.
	t.Run("a task with a status of the agent", func(t *testing.T) {
		db := afterLoss(t, target, keyA, keyC, func(db *gorm.DB) {
			require.NoError(t, db.Create(&ProvisionerAgent{AgentID: "made-up-agent", TokenHash: "made-up-hash",
				LastSeen: time.Now(), RegisteredAt: time.Now()}).Error)
			require.NoError(t, db.Exec("UPDATE provisioning_tasks SET status = 'working', agent_id = 'made-up-agent' "+
				"WHERE task_id = 'made-up-waits'").Error)
			// Another spelling of a word that ends a task, in a column that compares without case, a
			// password that is not at the top of the config, and a row id that no program of ours gives.
			if db.Name() == "mysql" {
				require.NoError(t, db.Exec("ALTER TABLE provisioning_tasks MODIFY status varchar(191) "+
					"CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci").Error)
			}
			require.NoError(t, db.Create(&ProvisioningTask{TaskID: "made-up-nested", Type: "setup", Status: "FAILED",
				Config:    map[string]any{"wifi": map[string]any{"password": "made-up", "name": "home"}},
				CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
			require.NoError(t, db.Exec("UPDATE provisioning_tasks SET id = 0 WHERE task_id = 'made-up-nested'").Error)
		})
		var nested ProvisioningTask
		require.NoError(t, db.First(&nested, "task_id = ?", "made-up-nested").Error)
		assert.Equal(t, "failed", nested.Status)
		assert.Equal(t, map[string]any{"wifi": map[string]any{"password": "********", "name": "home"}, "_error": lostTask},
			nested.Config)

		var task ProvisioningTask
		require.NoError(t, db.First(&task, "task_id = ?", "made-up-waits").Error)
		assert.Equal(t, "failed", task.Status)
		assert.Equal(t, map[string]any{"wifi_password": "********", "ssid": "home", "_error": lostTask}, task.Config)

		// A later report of the agent is answered as for every task that ended.
		_, err := NewProvisionerStore(db).UpdateTaskStatus(t.Context(), ProvisionerActor{TokenHash: "made-up-hash"},
			"made-up-waits", "working", nil, time.Now())
		assert.ErrorIs(t, err, ErrTaskEnded)
	})

	t.Run("more tasks than a page", func(t *testing.T) {
		db := afterLoss(t, target, keyA, keyC, func(db *gorm.DB) {
			tasks := make([]ProvisioningTask, 2*passPage+1)
			for i := range tasks {
				tasks[i] = ProvisioningTask{TaskID: fmt.Sprintf("made-up-%d", i), Type: "setup", Status: "pending",
					Config: map[string]any{"ssid": "home"}, CreatedAt: time.Now(), UpdatedAt: time.Now()}
			}
			require.NoError(t, db.CreateInBatches(tasks, 50).Error)
		})
		var open int64
		require.NoError(t, db.Model(&ProvisioningTask{}).Where("status NOT IN ?", []string{"completed", "failed"}).Count(&open).Error)
		assert.Zero(t, open)
		var last ProvisioningTask
		require.NoError(t, db.First(&last, "task_id = ?", fmt.Sprintf("made-up-%d", 2*passPage)).Error)
		assert.Equal(t, map[string]any{"ssid": "home", "_error": lostTask}, last.Config)
	})

	// The row cannot say which key it was made with, and the key that is set is not a lost one.
	t.Run("a damaged key row under the key that is set", func(t *testing.T) {
		cfg, columns := filled(t, target)
		started(t, keyed(cfg, keyA, nil, ""))
		db := openTarget(t, cfg)
		require.NoError(t, db.Exec("UPDATE encryption_key SET word = ''").Error)
		closeTarget(t, db)
		before := stored(t, cfg, columns)
		_, _, err := start(t, keyed(cfg, keyA, nil, keyA.ID()))
		assert.ErrorContains(t, err, "is damaged")
		assert.Equal(t, before, stored(t, cfg, columns))
		db = openTarget(t, cfg)
		defer closeTarget(t, db)
		var status string
		require.NoError(t, db.Raw("SELECT status FROM provisioning_tasks WHERE task_id = 'made-up-waits'").Row().Scan(&status))
		assert.Equal(t, "pending", status)
	})

	// The word decides which key a row has: a loss would take passwords that the set or the old key opens.
	t.Run("a damaged id under a key that opens the word", func(t *testing.T) {
		cfg, columns := filled(t, target)
		started(t, keyed(cfg, keyA, nil, ""))
		db := openTarget(t, cfg)
		require.NoError(t, db.Exec("UPDATE encryption_key SET key_id = '00000000'").Error)
		closeTarget(t, db)
		before := stored(t, cfg, columns)
		// The loss comes last: a start that takes it changes what the others would read.
		for _, settings := range []provider.DatabaseConfig{
			keyed(cfg, keyA, nil, ""),         // the set key opens the word
			keyed(cfg, keyC, keyA, ""),        // the old key does
			keyed(cfg, keyA, nil, "00000000"), // and lost:<the wrong id>
		} {
			_, _, err := start(t, settings)
			if assert.ErrorContains(t, err, "The encryption key row of this database is damaged. Nothing was changed.") {
				assert.NotContains(t, err.Error(), "lost")
			}
		}
		assert.Equal(t, before, stored(t, cfg, columns))
		assert.Equal(t, "00000000", keyRow(t, cfg).KeyID)
	})

	// A word that is damaged under the id of a key that is there is a damaged row, never a lost key.
	t.Run("a damaged word", func(t *testing.T) {
		keyB := passKey(t, 'b')
		// Of the length of the fixed word, so that only opening it tells it apart.
		other := strings.Trim(string(keyC.Seal([]byte("made-up-word-2"))), `"`)
		foreign := strings.Trim(string(keyB.Seal([]byte("made-up-word-2"))), `"`)
		short := strings.Trim(string(keyB.Seal([]byte("made-up-word"))), `"`)
		for name, c := range map[string]struct {
			word     string
			settings func(cfg provider.DatabaseConfig) provider.DatabaseConfig
		}{
			"the id of the old key": {foreign, func(cfg provider.DatabaseConfig) provider.DatabaseConfig {
				return keyed(cfg, keyC, keyA, "")
			}},
			"a word that no key made": {"enc:v1:AAAA", func(cfg provider.DatabaseConfig) provider.DatabaseConfig {
				return keyed(cfg, keyC, nil, "")
			}},
			"a word cut short": {short, func(cfg provider.DatabaseConfig) provider.DatabaseConfig {
				return keyed(cfg, keyC, nil, "")
			}},
			"no word, and the key of the row is named lost": {"", func(cfg provider.DatabaseConfig) provider.DatabaseConfig {
				return keyed(cfg, keyC, nil, keyA.ID())
			}},
			"the set key opens another text": {other, func(cfg provider.DatabaseConfig) provider.DatabaseConfig {
				return keyed(cfg, keyC, nil, "")
			}},
			"the old key opens another text": {other, func(cfg provider.DatabaseConfig) provider.DatabaseConfig {
				return keyed(cfg, keyB, keyC, "")
			}},
			"and the key of the row is named lost": {other, func(cfg provider.DatabaseConfig) provider.DatabaseConfig {
				return keyed(cfg, keyC, nil, keyA.ID())
			}},
		} {
			t.Run(name, func(t *testing.T) {
				cfg, columns := filled(t, target)
				started(t, keyed(cfg, keyA, nil, ""))
				db := openTarget(t, cfg)
				require.NoError(t, db.Exec("UPDATE encryption_key SET word = ?", c.word).Error)
				closeTarget(t, db)
				before := stored(t, cfg, columns)

				_, _, err := start(t, c.settings(cfg))

				if assert.ErrorContains(t, err, "The encryption key row of this database is damaged. Nothing was changed.") {
					assert.NotContains(t, err.Error(), "lost")
				}
				assert.Equal(t, before, stored(t, cfg, columns))
			})
		}

		// A running server says of such a row what its start says.
		t.Run("under a running server", func(t *testing.T) {
			cfg, _ := filled(t, target)
			started(t, keyed(cfg, keyA, nil, ""))
			db := openTarget(t, cfg)
			defer closeTarget(t, db)
			require.NoError(t, db.Exec("UPDATE encryption_key SET key_id = ?", keyB.ID()).Error)

			why := (&keyWatch{server: true, key: keyC, old: keyA}).atRenewal(context.Background(), db)

			assert.ErrorIs(t, why, errKeyRowDamaged)
		})
	})

	if target.name != "sqlite" {
		t.Run("a server that runs", func(t *testing.T) {
			cfg, columns := filled(t, target)
			started(t, keyed(cfg, keyA, nil, ""))
			openServer(t, keyed(cfg, keyA, nil, ""))
			before := stored(t, cfg, columns)
			passWaitLimit, passRetryEvery = 2*time.Second, 100*time.Millisecond
			t.Cleanup(func() { passWaitLimit, passRetryEvery = upgradeWaitLimit, 2*time.Second })

			_, logged, err := start(t, keyed(cfg, keyC, nil, keyA.ID()))
			require.ErrorContains(t, err, "A server is still running on this database.")
			assert.Contains(t, logged, "Waiting for a running server to stop before the passwords of the lost key are removed")
			assert.Equal(t, before, stored(t, cfg, columns))
		})
	}

	// Two starts saw the loss before either held the lock, and the first was killed after its commit,
	// before it said anything: neither the second nor a later start may serve with the setting.
	t.Run("a second start that finds the passwords removed", func(t *testing.T) {
		cfg, _ := filled(t, target)
		started(t, keyed(cfg, keyA, nil, ""))
		logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
		require.NoError(t, err)
		db := openTarget(t, cfg)
		defer closeTarget(t, db)
		loss := func() *keyWatch { return &keyWatch{server: true, key: keyC, lostID: keyA.ID(), logger: logger} }
		made, err := loss().pass(db, &fileLock{})
		require.NoError(t, err)
		require.NotNil(t, made)
		_, err = loss().pass(db, &fileLock{})
		assert.ErrorContains(t, err, removeOldSaid)
		_, _, err = start(t, keyed(cfg, keyC, nil, keyA.ID()))
		assert.ErrorContains(t, err, removeOldSaid)
	})
}
