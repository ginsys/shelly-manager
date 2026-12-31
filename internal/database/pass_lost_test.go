package database

import (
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

	// An agent reports a status in its own words, and only two say that a task is over. Its lost
	// password reads as lost: it is in no config readable, and no agent is given the mark as a password.
	t.Run("a task with a status of the agent", func(t *testing.T) {
		db := afterLoss(t, target, keyA, keyC, func(db *gorm.DB) {
			require.NoError(t, db.Create(&ProvisionerAgent{AgentID: "made-up-agent", TokenHash: "made-up-hash",
				LastSeen: time.Now(), RegisteredAt: time.Now()}).Error)
			require.NoError(t, db.Exec("UPDATE provisioning_tasks SET status = 'working', agent_id = 'made-up-agent' "+
				"WHERE task_id = 'made-up-waits'").Error)
			// Another spelling of a word that ends a task, in a column that compares without case, and a
			// password that is not at the top of the config.
			if db.Name() == "mysql" {
				require.NoError(t, db.Exec("ALTER TABLE provisioning_tasks MODIFY status varchar(191) "+
					"CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci").Error)
			}
			require.NoError(t, db.Create(&ProvisioningTask{TaskID: "made-up-nested", Type: "setup", Status: "FAILED",
				Config:    map[string]any{"wifi": map[string]any{"password": "made-up", "name": "home"}},
				CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
		})
		var nested ProvisioningTask
		require.NoError(t, db.First(&nested, "task_id = ?", "made-up-nested").Error)
		assert.Equal(t, "failed", nested.Status)
		assert.Equal(t, map[string]any{"wifi": map[string]any{"password": seal.Lost, "name": "home"}, "_error": lostTask},
			nested.Config)

		var task ProvisioningTask
		require.NoError(t, db.First(&task, "task_id = ?", "made-up-waits").Error)
		assert.Equal(t, "failed", task.Status)
		assert.Equal(t, map[string]any{"wifi_password": seal.Lost, "ssid": "home", "_error": lostTask}, task.Config)

		store, agent := NewProvisionerStore(db), ProvisionerActor{TokenHash: "made-up-hash"}
		// A later report of the agent is answered as for every task that ended.
		_, err := store.UpdateTaskStatus(t.Context(), agent, "made-up-waits", "working", nil, time.Now())
		assert.ErrorIs(t, err, ErrTaskEnded)
		// The admin sets it to run again: the hand-out refuses the lost password.
		_, err = store.UpdateTaskStatus(t.Context(), ProvisionerActor{Privileged: true}, "made-up-waits", "pending", nil, time.Now())
		require.NoError(t, err)
		claimed, _, err := store.ClaimWork(t.Context(), agent, "made-up-agent", time.Now(), nil)
		require.NoError(t, err)
		assert.Empty(t, claimed)
		var refused ProvisioningTask
		require.NoError(t, db.First(&refused, "task_id = ?", "made-up-waits").Error)
		assert.Equal(t, "failed", refused.Status)
		assert.Contains(t, refused.Config["_error"], "lost with the old key")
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
