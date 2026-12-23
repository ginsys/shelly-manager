package database_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/notification"
)

// holdAfterQuery stops the next query of table on db after it has run: its transaction then holds the
// table. It stops that one query only.
func holdAfterQuery(t *testing.T, db *gorm.DB, table string) (reached chan struct{}, release func()) {
	t.Helper()
	reached = make(chan struct{})
	held := make(chan struct{})
	var taken, freed atomic.Bool
	release = func() {
		if freed.CompareAndSwap(false, true) {
			close(held)
		}
	}
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:hold_"+table, func(d *gorm.DB) {
		if d.Statement.Table == table && taken.CompareAndSwap(false, true) {
			close(reached)
			<-held
		}
	}))
	t.Cleanup(release)
	return reached, release
}

// waitingFor counts the statements of this database that wait for a lock and whose text matches like.
func waitingFor(t *testing.T, db *gorm.DB, like string, not bool) int64 {
	t.Helper()
	query := "SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND query "
	text := ""
	if db.Name() == "mysql" {
		query = "SELECT COUNT(*) FROM information_schema.processlist WHERE db = DATABASE() AND state = 'Waiting for table metadata lock' AND info "
	}
	if not {
		text = "NOT "
	}
	var count int64
	require.NoError(t, db.Raw(query+text+"LIKE ?", like).Scan(&count).Error)
	return count
}

func requireWaiting(t *testing.T, db *gorm.DB, like string, not bool, atLeast int64, what string) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for waitingFor(t, db, like, not) < atLeast {
		require.True(t, time.Now().Before(deadline), "%s never waited", what)
		time.Sleep(5 * time.Millisecond)
	}
}

func receive[T any](t *testing.T, from chan T, what string) T {
	t.Helper()
	select {
	case v := <-from:
		return v
	case <-time.After(time.Minute):
		t.Fatalf("%s did not end", what)
		var none T
		return none
	}
}

// The owner's condition: a server serves requests and applies settings while an added step alters the
// tables those read and write, and no request fails. Each table of the step is held by a transaction of
// the server, or by one that stands for it, until the step is seen waiting for the table.
func TestUpgradeProviders_ServesWhileAStepAlters(t *testing.T) {
	for _, target := range database.ServerTargets() {
		t.Run(target.Name, func(t *testing.T) {
			database.ShortServerTimes(t)
			cfg := target.Open(t)
			old := startServer(t, cfg)
			db := old.db.GetDB()
			id := addStandIn(t, old, standInDevice(t, nil))
			old.requireServes(t, id, "before")
			pool, err := db.DB()
			require.NoError(t, err)
			pool.SetMaxIdleConns(5) // every connection stays, with what it has prepared
			old.requireReadsDevice(t, id)

			ctx, now := context.Background(), time.Now()
			admin := database.ProvisionerActor{Privileged: true}
			store := database.NewProvisionerStore(db)
			_, _, err = store.RegisterAgent(ctx, admin, database.ProvisionerAgent{
				AgentID: "probe-agent", TokenHash: database.HashAgentToken("probe"), LastSeen: now, RegisteredAt: now,
			}, time.Minute)
			require.NoError(t, err)
			require.NoError(t, store.CreateTask(ctx, &database.ProvisioningTask{
				TaskID: "probe-task", Type: "configure", Status: "pending", AgentID: "probe-agent",
			}))
			logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
			require.NoError(t, err)
			mail := notification.NewService(db, logger, notification.EmailSMTPConfig{})
			channel := notification.NotificationChannel{Name: "probe", Type: "webhook", Config: json.RawMessage(`{}`)}
			require.NoError(t, db.Create(&channel).Error)
			rule := notification.NotificationRule{Name: "probe", ChannelID: channel.ID}
			require.NoError(t, db.Create(&rule).Error)

			claimHeld, releaseClaim := holdAfterQuery(t, db, "provisioning_tasks")
			claimed := make(chan error, 1)
			go func() {
				tasks, claimErr := store.ClaimTasks(ctx, admin, "probe-agent", time.Now())
				if claimErr == nil {
					assert.Len(t, tasks, 1)
				}
				claimed <- claimErr
			}()
			receive(t, claimHeld, "the claim's read")
			deleteHeld, releaseDelete := holdAfterQuery(t, db, "notification_rules")
			deleted := make(chan error, 1)
			go func() { deleted <- mail.DeleteRule(rule.ID) }()
			receive(t, deleteHeld, "the delete's read")
			device, err := old.db.GetDevice(id)
			require.NoError(t, err) // before the step holds the table back
			holder := db.Begin()
			t.Cleanup(func() { holder.Rollback() })
			var name string
			require.NoError(t, holder.Raw("SELECT name FROM devices WHERE id = ?", id).Scan(&name).Error)

			database.AddStep(t, 0, func(db *gorm.DB) error {
				for _, table := range []string{"provisioning_tasks", "notification_rules", "devices"} {
					if db.Migrator().HasColumn(table, "probe") {
						continue
					}
					if err := db.Exec("ALTER TABLE " + table + " ADD COLUMN probe integer").Error; err != nil {
						return err
					}
				}
				return nil
			})
			upgraded := make(chan error, 1)
			go func() {
				newer, err := database.NewManagerWithLogger(cfg, logger)
				if err == nil {
					err = newer.Close()
				}
				upgraded <- err
			}()

			requireWaiting(t, db, "ALTER TABLE provisioning_tasks%", false, 1, "the step for provisioning_tasks")
			releaseClaim()
			assert.NoError(t, receive(t, claimed, "the claim"), "the claim failed")
			requireWaiting(t, db, "ALTER TABLE notification_rules%", false, 1, "the step for notification_rules")
			releaseDelete()
			assert.NoError(t, receive(t, deleted, "the delete"), "the rule's delete failed")

			requireWaiting(t, db, "ALTER TABLE devices%", false, 1, "the step for devices")
			applied, written := make(chan string, 1), make(chan error, 1)
			go func() {
				status, body := old.apply(id, "during")
				if status == http.StatusOK {
					body = "ok"
				}
				applied <- body
			}()
			go func() { written <- old.db.UpdateDeviceSettings(id, device.Settings, device.UpdatedAt) }()
			requireWaiting(t, db, "ALTER TABLE%", true, 2, "the apply and the settings write")
			stopReading := old.keepReadingDevice(t, id) // across the commit that adds the column
			require.NoError(t, holder.Commit().Error)

			assert.Equal(t, "ok", receive(t, applied, "the apply"))
			// The apply may have stored the row first, so this write's version may be old.
			if err := receive(t, written, "the settings write"); err != nil {
				assert.ErrorIs(t, err, database.ErrDeviceVersionChanged)
			}
			require.NoError(t, receive(t, upgraded, "the upgrade"))
			stopReading()
			for _, table := range []string{"provisioning_tasks", "notification_rules", "devices"} {
				assert.True(t, db.Migrator().HasColumn(table, "probe"), table)
			}
			old.requireReadsDevice(t, id) // the first reads after the added column
			old.requireServes(t, id, "after")
		})
	}
}

// keepReadingDevice reads one device over and over, several requests at once, until stop is called.
// The pause and the count keep the whole test below the server's request limit.
func (s testServer) keepReadingDevice(t *testing.T, id uint) (stop func()) {
	t.Helper()
	done := make(chan struct{})
	var readers sync.WaitGroup
	var once sync.Once
	stop = func() { once.Do(func() { close(done); readers.Wait() }) }
	t.Cleanup(stop)
	for range 5 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for range 50 {
				status, body := s.call(http.MethodGet, fmt.Sprintf("/api/v1/devices/%d", id), "")
				if !assert.Equal(t, http.StatusOK, status, body) {
					return
				}
				select {
				case <-done:
					return
				case <-time.After(20 * time.Millisecond):
				}
			}
		}()
	}
	return stop
}

// requireReadsDevice reads one device in many requests at once, so that each connection of the
// server's pool takes some.
func (s testServer) requireReadsDevice(t *testing.T, id uint) {
	t.Helper()
	var readers sync.WaitGroup
	for range 40 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			status, body := s.call(http.MethodGet, fmt.Sprintf("/api/v1/devices/%d", id), "")
			assert.Equal(t, http.StatusOK, status, body)
		}()
	}
	readers.Wait()
}
