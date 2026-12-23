package database

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/agentkey"
	"github.com/ginsys/shelly-manager/internal/database/provider/locktest"
	"github.com/ginsys/shelly-manager/internal/notification"
)

// A write that lost against another connection's lock is repeated, and each try starts from nothing:
// with one failed try the answer is the one of a run without failure.
func TestProvisionerRepeatProviders(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			cfg.LogLevel = "silent"
			manager, err := NewManagerWithLogger(cfg, testLogger(t))
			require.NoError(t, err)
			t.Cleanup(func() { _ = manager.Close() })
			checkRepeatedWrites(t, manager)
		})
	}
}

// A channel and a rule whose "enabled: false" needs a second write: the repeat creates each once.
func TestNotificationRepeatProviders(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			cfg.LogLevel = "silent"
			manager, err := NewManagerWithLogger(cfg, testLogger(t))
			require.NoError(t, err)
			t.Cleanup(func() { _ = manager.Close() })
			db := manager.GetDB()
			mail := notification.NewService(db, testLogger(t), notification.EmailSMTPConfig{})

			commits := locktest.FailCommits(t, db, 1)
			channel := notification.NotificationChannel{Name: "c", Type: "webhook", Config: json.RawMessage(`{"url":"http://192.0.2.1/hook"}`)}
			require.NoError(t, mail.CreateChannel(&channel))
			assert.Equal(t, 2, commits.Tried())

			var channels []notification.NotificationChannel
			require.NoError(t, db.Select("id", "enabled").Find(&channels).Error)
			require.Len(t, channels, 1)
			assert.Equal(t, channel.ID, channels[0].ID)
			assert.False(t, channels[0].Enabled)
			assert.EqualValues(t, 2, channel.ID, "the repeat used the id of the try that was rolled back")

			locktest.FailCommits(t, db, 3)
			failed := notification.NotificationChannel{Name: "f", Type: "webhook", Config: json.RawMessage(`{"url":"http://192.0.2.1/hook"}`)}
			require.Error(t, mail.CreateChannel(&failed))
			assert.Zero(t, failed.ID, "a create that failed reported an id")
			// A rule reads its channel, and PostgreSQL cannot read one back (ginsys/shelly-manager#980).
			if target.name == "postgresql" {
				return
			}

			locktest.FailCommits(t, db, 1)
			rule := notification.NotificationRule{Name: "r", ChannelID: channel.ID}
			require.NoError(t, mail.CreateRule(&rule))
			var rules []notification.NotificationRule
			require.NoError(t, db.Find(&rules).Error)
			require.Len(t, rules, 1)
			assert.Equal(t, rule.ID, rules[0].ID)
			assert.False(t, rules[0].Enabled)
		})
	}
}

func checkRepeatedWrites(t *testing.T, manager *Manager) {
	db := manager.GetDB()
	store := NewProvisionerStore(db)
	ctx := provisionerCtx(t)
	admin := ProvisionerActor{Privileged: true}
	now := time.Now().UTC().Truncate(time.Second)

	register := func(t *testing.T, id string, seen time.Time) {
		t.Helper()
		_, _, err := store.RegisterAgent(ctx, admin, ProvisionerAgent{
			AgentID: id, TokenHash: HashAgentToken(id + "-token"), LastSeen: seen, RegisteredAt: seen,
		}, time.Minute)
		require.NoError(t, err)
	}
	newTask := func(t *testing.T, id, agent string, config map[string]interface{}) {
		t.Helper()
		require.NoError(t, store.CreateTask(ctx, &ProvisioningTask{
			TaskID: id, Type: "configure", Status: "pending", AgentID: agent, Config: config,
		}))
	}
	count := func(t *testing.T, model any, where string, args ...any) int64 {
		t.Helper()
		var n int64
		require.NoError(t, db.Model(model).Where(where, args...).Count(&n).Error)
		return n
	}

	t.Run("register", func(t *testing.T) {
		commits := locktest.FailCommits(t, db, 1)
		agent, created, err := store.RegisterAgent(ctx, admin, ProvisionerAgent{
			AgentID: "repeat-register", TokenHash: HashAgentToken("r"), LastSeen: now, RegisteredAt: now,
		}, time.Minute)
		require.NoError(t, err)
		assert.True(t, created)
		assert.Equal(t, "repeat-register", agent.AgentID)
		assert.Equal(t, 2, commits.Tried())
		assert.EqualValues(t, 1, count(t, &ProvisionerAgent{}, "agent_id = ?", "repeat-register"))
	})

	t.Run("preapprove", func(t *testing.T) {
		fp := agentkey.Fingerprint(keyedPub(keyedSeed(41)))
		locktest.FailCommits(t, db, 1)
		agent, created, err := store.PreapproveFingerprint(ctx, fp, now)
		require.NoError(t, err)
		assert.True(t, created)
		assert.Equal(t, EnrolmentPreapproved, agent.State())
		assert.EqualValues(t, 1, count(t, &ProvisionerAgent{}, "fingerprint = ?", fp))
	})

	t.Run("keyed register", func(t *testing.T) {
		key := keyedSeed(42)
		locktest.FailCommits(t, db, 1)
		res, err := store.RegisterKeyed(ctx, keyedReg(key, nil, "repeat", 10), now)
		require.NoError(t, err)
		assert.Equal(t, OutcomePending, res.Outcome)
		assert.EqualValues(t, 1, count(t, &ProvisionerAgent{}, "agent_id = ?", keyedID(key)))
	})

	t.Run("claim", func(t *testing.T) {
		register(t, "repeat-claim", now)
		newTask(t, "claim-plain", "repeat-claim", nil)
		newTask(t, "claim-secret", "repeat-claim", map[string]interface{}{"password": "secret-value"})
		var held [][]string
		polled := store.OnHeldTasks(func(ids []string) { held = append(held, ids) })
		locktest.FailCommits(t, db, 1)
		claimed, err := polled.ClaimTasks(ctx, admin, "repeat-claim", now)
		require.NoError(t, err)
		require.Len(t, claimed, 1)
		assert.Equal(t, "claim-plain", claimed[0].TaskID)
		assert.Equal(t, [][]string{{"claim-secret"}}, held)
	})

	t.Run("a claim that another agent takes", func(t *testing.T) {
		register(t, "repeat-first", now)
		register(t, "repeat-second", now)
		newTask(t, "claim-shared", "", nil)
		commits := locktest.FailCommits(t, db, 1)
		commits.Between = func() {
			taken, err := store.ClaimTasks(ctx, admin, "repeat-second", now)
			assert.NoError(t, err)
			assert.Len(t, taken, 1)
		}
		claimed, err := store.ClaimTasks(ctx, admin, "repeat-first", now)
		require.NoError(t, err)
		assert.Empty(t, claimed, "a claim that was rolled back")
	})

	t.Run("task status, cancel and create", func(t *testing.T) {
		register(t, "repeat-task", now)
		newTask(t, "status", "repeat-task", nil)
		newTask(t, "cancel", "repeat-task", nil)

		locktest.FailCommits(t, db, 1)
		task, err := store.UpdateTaskStatus(ctx, admin, "status", "completed", map[string]interface{}{"_result": "ok"}, now)
		require.NoError(t, err)
		assert.Equal(t, "completed", task.Status)
		assert.Equal(t, "ok", task.Config["_result"])

		locktest.FailCommits(t, db, 1)
		canceled, err := store.CancelTask(ctx, "cancel", now)
		require.NoError(t, err)
		assert.Equal(t, "failed", canceled.Status)
		assert.Equal(t, "canceled", canceled.Config["_error"])

		created := ProvisioningTask{TaskID: "created", Type: "configure", Status: "pending", AgentID: "repeat-task"}
		locktest.FailCommits(t, db, 1)
		require.NoError(t, store.CreateTask(ctx, &created))
		stored, err := store.GetTask(ctx, "created")
		require.NoError(t, err)
		assert.Equal(t, stored.ID, created.ID)
	})

	device := func(mac string) DiscoveredDevice {
		return DiscoveredDevice{MAC: mac, IP: "192.0.2.1", Discovered: now, ExpiresAt: now.Add(time.Hour)}
	}

	t.Run("discovery report", func(t *testing.T) {
		register(t, "repeat-report", now)
		// The second address is longer than its column, so that device fails on its own.
		devices := []DiscoveredDevice{device("AA0000000101"), device(strings.Repeat("A", 200))}
		locktest.FailCommits(t, db, 1)
		persisted, failures, err := store.ReportDiscovered(ctx, admin, "repeat-report", "", devices, now)
		require.NoError(t, err)
		assert.Equal(t, 1, persisted)
		assert.Len(t, failures, 1)
		assert.EqualValues(t, 1, count(t, &DiscoveredDevice{}, "agent_id = ?", "repeat-report"))
	})

	t.Run("a lock error of one discovered device repeats the report", func(t *testing.T) {
		register(t, "repeat-savepoint", now)
		failed := false
		require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:deadlock", func(d *gorm.DB) {
			if d.Statement.Table == "discovered_devices" && !failed {
				failed = true
				_ = d.AddError(&mysql.MySQLError{Number: 1213, Message: "injected by a test"})
			}
		}))
		t.Cleanup(func() { _ = db.Callback().Create().Remove("test:deadlock") })
		persisted, failures, err := store.ReportDiscovered(ctx, admin, "repeat-savepoint", "",
			[]DiscoveredDevice{device("AA0000000201"), device("AA0000000202")}, now)
		require.NoError(t, err)
		assert.Equal(t, 2, persisted)
		assert.Empty(t, failures)
		assert.EqualValues(t, 2, count(t, &DiscoveredDevice{}, "agent_id = ?", "repeat-savepoint"))
	})

	t.Run("login save", func(t *testing.T) {
		saved := &Device{IP: "192.0.2.20", MAC: "AA0000000301", Name: "login", Type: "SHSW-1", LastSeen: now}
		require.NoError(t, manager.AddDevice(saved))
		read, err := manager.GetDevice(saved.ID)
		require.NoError(t, err)
		commits := locktest.FailCommits(t, db, 1)
		require.NoError(t, manager.UpdateDeviceSettings(saved.ID, `{"auth":true}`, read.UpdatedAt))
		assert.Equal(t, 2, commits.Tried())
		stored, err := manager.GetDevice(saved.ID)
		require.NoError(t, err)
		assert.JSONEq(t, `{"auth":true}`, stored.Settings)
	})

	// The purge cases are last: a purge looks at every agent.
	t.Run("purge", func(t *testing.T) {
		register(t, "repeat-purged", now.Add(-2*time.Hour))
		locktest.FailCommits(t, db, 1)
		res, err := store.Purge(ctx, now, time.Hour, time.Hour, 24*time.Hour)
		require.NoError(t, err)
		assert.EqualValues(t, 1, res.Agents)
	})

	t.Run("a purge of an agent that polls again", func(t *testing.T) {
		register(t, "repeat-back", now.Add(-2*time.Hour))
		commits := locktest.FailCommits(t, db, 1)
		commits.Between = func() {
			assert.NoError(t, db.Model(&ProvisionerAgent{}).Where("agent_id = ?", "repeat-back").
				UpdateColumn("last_seen", now).Error)
		}
		res, err := store.Purge(ctx, now, time.Hour, time.Hour, 24*time.Hour)
		require.NoError(t, err)
		assert.Zero(t, res.Agents, "a removal that was rolled back")
		assert.EqualValues(t, 1, count(t, &ProvisionerAgent{}, "agent_id = ?", "repeat-back"))
	})
}
