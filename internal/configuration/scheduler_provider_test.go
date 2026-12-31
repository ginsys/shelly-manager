package configuration

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

// Two manager replicas share one database, so the claim on a due schedule is tested against real
// PostgreSQL and MySQL servers, two handles on one database as two replicas have. The cases skip
// unless a server is named in the environment (lockServers), the variables the Database Provider
// Migration job sets; they run in that job and not on a developer host without a server.

func providerScheduler(t *testing.T, db *gorm.DB) *Scheduler {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	svc := NewService(db, logger)
	s := NewScheduler(db, svc, logger)
	s.clientFor = func(uint) (shelly.Client, error) { return nil, errors.New("no device is read in this case") }
	return s
}

func openSchedulerReplicas(t *testing.T, srv lockServer) (*Scheduler, *Scheduler, *gorm.DB) {
	t.Helper()
	a, b := srv.open(t), srv.open(t)
	require.NoError(t, a.AutoMigrate(Models()...))
	require.NoError(t, a.AutoMigrate(&Device{}, &DriftDetectionSchedule{}, &DriftDetectionRun{}, &DriftScheduleDevice{}))
	return providerScheduler(t, a), providerScheduler(t, b), a
}

func TestDriftSchedulerProviders_ClaimRace(t *testing.T) {
	for _, srv := range lockServers(t) {
		t.Run(srv.name, func(t *testing.T) {
			sa, sb, db := openSchedulerReplicas(t, srv)
			sc := DriftDetectionSchedule{Name: "check", CronSpec: "*/5 * * * *", NextRun: ptr(at(0)), TheCheck: true}
			require.NoError(t, db.Create(&sc).Error)

			// Several due instants: in one of them alone the two may not read before either claims.
			for round := 1; round <= 5; round++ {
				due := at(time.Duration(round) * time.Hour)
				require.NoError(t, db.Model(&DriftDetectionSchedule{}).Where("id = ?", sc.ID).Update("next_run", due).Error)
				start := make(chan struct{})
				var wg sync.WaitGroup
				for _, s := range []*Scheduler{sa, sb} {
					wg.Add(1)
					go func(s *Scheduler) {
						defer wg.Done()
						<-start
						s.tick(context.Background(), due.Add(10*time.Second))
					}(s)
				}
				close(start)
				wg.Wait()

				var runs int64
				require.NoError(t, db.Model(&DriftDetectionRun{}).Where("schedule_id = ?", sc.ID).Count(&runs).Error)
				require.Equal(t, int64(round), runs, "two replicas ran one due check")
			}
			var stored DriftDetectionSchedule
			require.NoError(t, db.First(&stored, sc.ID).Error)
			assert.Equal(t, 5, stored.RunCount)
		})
	}
}

// A run another replica started and has not finished makes this replica's due tick a skipped run,
// and the tick is still claimed.
func TestDriftSchedulerProviders_RunningOnAnotherReplicaIsSkipped(t *testing.T) {
	for _, srv := range lockServers(t) {
		t.Run(srv.name, func(t *testing.T) {
			sa, sb, db := openSchedulerReplicas(t, srv)
			sc := DriftDetectionSchedule{Name: "nightly", CronSpec: "*/5 * * * *", NextRun: ptr(at(0)), TheCheck: true}
			require.NoError(t, db.Create(&sc).Error)
			require.NoError(t, db.Create(&DriftDetectionRun{
				ScheduleID: sc.ID, Status: DriftRunRunning, StartedAt: at(-150 * time.Second),
			}).Error)

			sb.tick(context.Background(), at(10*time.Second))
			sa.tick(context.Background(), at(20*time.Second)) // the other replica finds it already claimed

			var runs []DriftDetectionRun
			require.NoError(t, db.Where("schedule_id = ?", sc.ID).Order("id").Find(&runs).Error)
			require.Len(t, runs, 2)
			assert.Equal(t, DriftRunRunning, runs[0].Status)
			assert.Equal(t, DriftRunSkipped, runs[1].Status)
		})
	}
}

// A run left running by a replica that died is marked interrupted by the next tick of any replica.
func TestDriftSchedulerProviders_StaleRunningRunIsInterrupted(t *testing.T) {
	for _, srv := range lockServers(t) {
		t.Run(srv.name, func(t *testing.T) {
			_, sb, db := openSchedulerReplicas(t, srv)
			sc := DriftDetectionSchedule{Name: "nightly", CronSpec: "*/5 * * * *", NextRun: ptr(at(time.Hour)), TheCheck: true}
			require.NoError(t, db.Create(&sc).Error)
			require.NoError(t, db.Create(&DriftDetectionRun{
				ScheduleID: sc.ID, Status: DriftRunRunning, StartedAt: at(-20 * time.Minute),
			}).Error)

			sb.tick(context.Background(), at(10*time.Second))

			var run DriftDetectionRun
			require.NoError(t, db.Where("schedule_id = ?", sc.ID).First(&run).Error)
			assert.Equal(t, DriftRunInterrupted, run.Status)
		})
	}
}

// The write path on the real servers: the first change makes the row, a change that changes nothing is
// not a missing row (MySQL reports 0 rows changed for it), and a row with the text of a device filter
// still reads (PostgreSQL returns a text column as a string, which a plain RawMessage cannot scan).
func TestDriftCheckProviders_TheFirstChangeMakesTheRowAndItReadsBack(t *testing.T) {
	for _, srv := range lockServers(t) {
		t.Run(srv.name, func(t *testing.T) {
			s, _, db := openSchedulerReplicas(t, srv)
			cron := "7 * * * *"
			for range 2 {
				on, err := s.svc.SetDriftCheck(boolPtr(true), &cron)
				require.NoError(t, err)
				assert.True(t, on.Enabled)
				require.NotNil(t, on.NextRun)
				assert.Equal(t, 7, on.NextRun.Minute())
			}
			require.NoError(t, db.Exec(`UPDATE drift_detection_schedules SET device_filter = '{"type":"SHPLG-S"}'`).Error)

			off, err := s.svc.SetDriftCheck(boolPtr(false), nil)

			require.NoError(t, err)
			assert.False(t, off.Enabled)
			assert.Nil(t, off.NextRun)
			var rows int64
			require.NoError(t, db.Model(&DriftDetectionSchedule{}).Count(&rows).Error)
			assert.Equal(t, int64(1), rows)
		})
	}
}

// lockWaiters counts the statements of the test database that wait for a row lock now.
func lockWaiters(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	// Live where innodb_trx is cached for 0.1 s; the join keeps the waits of other databases out.
	q := "SELECT count(*) FROM performance_schema.data_lock_waits w JOIN performance_schema.data_locks l " +
		"ON l.ENGINE_LOCK_ID = w.REQUESTING_ENGINE_LOCK_ID WHERE l.OBJECT_SCHEMA = DATABASE()"
	if db.Name() == "postgres" {
		q = "SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()"
	}
	var n int64
	require.NoError(t, db.Raw(q).Scan(&n).Error)
	return n
}

// afterFirstScheduleRead runs fn once, right after the first read of the schedules table through db,
// and returns when fn has ended or a statement waits for a row lock. A lock held by that read makes
// fn wait, so what the case then sees depends on the lock; the wait is observed on the server, never
// assumed from elapsed time, and a competing statement that does neither fails the case.
func afterFirstScheduleRead(t *testing.T, db *gorm.DB, fn func()) {
	t.Helper()
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:after-schedule-read", onFirstSchedules(t, db, fn)))
}

// onFirstSchedules is the callback of afterFirstScheduleRead, for any statement of the schedules table.
func onFirstSchedules(t *testing.T, db *gorm.DB, fn func()) func(*gorm.DB) {
	fired := false
	return func(tx *gorm.DB) {
		if fired || tx.Statement.Table != "drift_detection_schedules" {
			return
		}
		fired = true
		done := make(chan struct{})
		go func() { defer close(done); fn() }()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			select {
			case <-done:
				return
			default:
			}
			if lockWaiters(t, db) > 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Error("the competing statement neither ended nor waited for a lock")
				return
			}
		}
	}
}

// Two first saves find no row, as after an older server deleted it: the second changes the row of the
// first and makes none of its own. It starts when the first is about to insert. Also where a
// PostgreSQL is configured for repeatable read; MySQL is so by default.
func TestDriftCheckProviders_TwoFirstChangesMakeOneRow(t *testing.T) {
	for _, srv := range lockServers(t) {
		t.Run(srv.name, func(t *testing.T) {
			if srv.name == "postgres" {
				setup := srv.open(t)
				var name, isolation string
				require.NoError(t, setup.Raw("SELECT current_database()").Scan(&name).Error)
				require.NoError(t, setup.Exec(`ALTER DATABASE "`+name+`" SET default_transaction_isolation = 'repeatable read'`).Error)
				require.NoError(t, srv.open(t).Raw("SHOW transaction_isolation").Scan(&isolation).Error)
				require.Equal(t, "repeatable read", isolation, "control: the database default")
			}
			sa, sb, db := openSchedulerReplicas(t, srv)
			other := make(chan struct{})
			var otherErr error
			require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:before-schedule-create",
				onFirstSchedules(t, db, func() {
					defer close(other)
					cron := "7 4 * * *"
					_, otherErr = sb.svc.SetDriftCheck(nil, &cron)
				})))

			_, err := sa.svc.SetDriftCheck(boolPtr(true), nil)
			require.NoError(t, err)
			<-other
			require.NoError(t, otherErr)

			var rows []DriftDetectionSchedule
			require.NoError(t, db.Find(&rows).Error)
			require.Len(t, rows, 1)
			assert.True(t, rows[0].Enabled)
			assert.Equal(t, "7 4 * * *", rows[0].CronSpec)
		})
	}
}

// A switch and a time changed at once: the second change waits for the first and keeps what it wrote,
// so the stored next run belongs to the stored time.
func TestDriftCheckProviders_TwoChangesAtOnceBothStand(t *testing.T) {
	for _, srv := range lockServers(t) {
		t.Run(srv.name, func(t *testing.T) {
			sa, sb, db := openSchedulerReplicas(t, srv)
			require.NoError(t, CreateDriftCheck(db))
			other := make(chan struct{})
			var otherErr error
			afterFirstScheduleRead(t, db, func() {
				defer close(other)
				cron := "7 4 * * *"
				_, otherErr = sb.svc.SetDriftCheck(nil, &cron)
			})

			_, err := sa.svc.SetDriftCheck(boolPtr(true), nil)
			require.NoError(t, err)
			<-other
			require.NoError(t, otherErr)

			var sc DriftDetectionSchedule
			require.NoError(t, db.Where("the_check = ?", true).First(&sc).Error)
			assert.True(t, sc.Enabled)
			assert.Equal(t, "7 4 * * *", sc.CronSpec)
			require.NotNil(t, sc.NextRun)
			assert.Equal(t, 7, sc.NextRun.Minute(), "next run %s does not belong to the stored time", sc.NextRun)
		})
	}
}

// A tick read before the check was switched off and on is not claimed on either server: the claim
// matches the revision those writes bump. A read taken after them is claimed, so the case does not
// pass for a claim that never works.
func TestDriftSchedulerProviders_AClaimReadBeforeAnOffAndOnIsNotWon(t *testing.T) {
	for _, srv := range lockServers(t) {
		t.Run(srv.name, func(t *testing.T) {
			sa, _, db := openSchedulerReplicas(t, srv)
			sc, err := sa.svc.SetDriftCheck(boolPtr(true), nil)
			require.NoError(t, err)
			due := func() DriftDetectionSchedule { // the row as a tick reads it when it is due
				require.NoError(t, db.Model(&DriftDetectionSchedule{}).Where("id = ?", sc.ID).Update("next_run", at(0)).Error)
				var read DriftDetectionSchedule
				require.NoError(t, db.First(&read, sc.ID).Error)
				return read
			}

			read := due()
			for _, on := range []bool{false, true} {
				_, err = sa.svc.SetDriftCheck(boolPtr(on), nil)
				require.NoError(t, err)
			}
			won, err := sa.claim(db, read, at(5*time.Minute))
			require.NoError(t, err)
			assert.False(t, won, "a read from before an off and on")

			won, err = sa.claim(db, due(), at(5*time.Minute))
			require.NoError(t, err)
			assert.True(t, won, "a read taken after them")
		})
	}
}
