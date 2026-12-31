package database

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A database from before step 18 gets the table of the waits at its next start
// (ginsys/shelly-manager#1221), also one that has the later step 19 already.
func testDeviceWaitStep(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			db := openServer(t, cfg).GetDB()
			require.NoError(t, db.Migrator().DropTable(&DeviceWait{}))
			require.NoError(t, db.Exec("DELETE FROM schema_steps WHERE number = 18").Error)
			var later int64
			require.NoError(t, db.Raw("SELECT count(*) FROM schema_steps WHERE number = 19").Scan(&later).Error)
			require.Equal(t, int64(1), later, "control: step 19 is recorded")

			again := openServer(t, cfg).GetDB()

			assert.True(t, again.Migrator().HasTable(&DeviceWait{}))
		})
	}
}

func TestUpgrade_DeviceWaitStep(t *testing.T) {
	testDeviceWaitStep(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_DeviceWaitStep(t *testing.T) {
	testDeviceWaitStep(t, serverUpgradeTargets())
}

// waitDB is a new database with the device numbered 1.
func waitDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := openServer(t, sqliteUpgradeTargets()[0].open(t)).GetDB()
	require.NoError(t, db.Create(&Device{ID: 1, IP: "192.0.2.1", MAC: "A4CF12210001"}).Error)
	return db
}

func TestDeviceWait_PressForADeviceThatIsGone(t *testing.T) {
	db := waitDB(t)

	err := PressDeviceWait(db, 2, "run", true, time.UnixMilli(1_000_000), time.Hour)

	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	wait, err := GetDeviceWait(db, 2)
	require.NoError(t, err)
	assert.Nil(t, wait, "a wait with no device")
}

// The MAC at the press says which device a send is for, and the address where there is none.
func TestDeviceWait_SendGoesTo(t *testing.T) {
	db := waitDB(t)
	require.NoError(t, db.Create(&Device{ID: 2, IP: "192.0.2.2"}).Error)
	for id, device := range map[uint][]struct {
		now  Device
		goes bool
	}{
		1: {
			{Device{IP: "192.0.2.1", MAC: "a4:cf:12:21:00:01"}, true},
			{Device{IP: "192.0.2.9", MAC: "A4CF12210001"}, true},
			{Device{IP: "192.0.2.1", MAC: "A4CF12210002"}, false},
			{Device{IP: "192.0.2.1"}, false},
		},
		2: {
			{Device{IP: "192.0.2.2"}, true},
			{Device{IP: "192.0.2.2", MAC: "A4CF12210002"}, true},
			{Device{IP: "192.0.2.9", MAC: "A4CF12210002"}, false},
		},
	} {
		require.NoError(t, PressDeviceWait(db, id, "run", true, time.UnixMilli(1_000_000), time.Hour))
		wait, err := GetDeviceWait(db, id)
		require.NoError(t, err)
		for _, of := range device {
			assert.Equal(t, of.goes, wait.SendGoesTo(&of.now), "device %d as %s %s", id, of.now.IP, of.now.MAC)
		}
	}
}

// MySQL with clientFoundRows reports a row for an insert that found the wait there already, so a
// press must not rest on that count.
func TestDeviceWait_PressWhereTheInsertReportsARow(t *testing.T) {
	db := waitDB(t)
	require.NoError(t, db.Callback().Create().After("gorm:create").
		Register("found_rows", func(tx *gorm.DB) { tx.RowsAffected = 1 }))
	now := time.UnixMilli(1_000_000)
	row := func() *DeviceWait {
		wait, err := GetDeviceWait(db, 1)
		require.NoError(t, err)
		require.NotNil(t, wait)
		return wait
	}

	require.NoError(t, PressDeviceWait(db, 1, "first", false, now, time.Hour))
	require.NoError(t, PressDeviceWait(db, 1, "second", true, now, time.Hour))
	assert.True(t, row().Send, "the send pressed during a wait was lost")
	assert.Equal(t, "first", row().RunID)

	require.NoError(t, StopDeviceWait(db, 1, now))
	require.NoError(t, PressDeviceWait(db, 1, "third", false, now, time.Hour))
	assert.Equal(t, "third", row().RunID, "no new wait after a stop")
	assert.Zero(t, row().EndedAt)
}

// onceMeanwhile runs f, on the same connection, when the callback next runs.
func onceMeanwhile(t *testing.T, register func(string, func(*gorm.DB)) error, f string) {
	t.Helper()
	var once sync.Once
	require.NoError(t, register("meanwhile", func(tx *gorm.DB) {
		once.Do(func() { require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Exec(f).Error) })
	}))
}

// On PostgreSQL a job can end the wait between two statements of a press.
func TestDeviceWait_PressOnAWaitThatEndsMeanwhile(t *testing.T) {
	db := waitDB(t)
	now := time.UnixMilli(1_000_000)
	require.NoError(t, PressDeviceWait(db, 1, "read", false, now, time.Hour))
	onceMeanwhile(t, db.Callback().Create().After("gorm:create").Register,
		"UPDATE device_waits SET ended_at = 1, reason = 'done'")

	require.NoError(t, PressDeviceWait(db, 1, "send", true, now, time.Hour))

	wait, err := GetDeviceWait(db, 1)
	require.NoError(t, err)
	assert.Zero(t, wait.EndedAt, "the send pressed sits on an ended wait, which nothing runs")
	assert.True(t, wait.Send)
}

// Between a claim and its read of the row, a stop and a new press can put another server's wait there.
func TestDeviceWait_AClaimThatIsLostAtOnce(t *testing.T) {
	db := waitDB(t)
	now := time.UnixMilli(1_000_000)
	require.NoError(t, PressDeviceWait(db, 1, "run", true, now, time.Hour))
	listed, err := OpenDeviceWaits(db)
	require.NoError(t, err)
	onceMeanwhile(t, db.Callback().Update().After("gorm:update").Register,
		"UPDATE device_waits SET run_id = 'new', owner = 'other'")

	held, err := HoldDeviceWait(db, &listed[0], "me", now)
	require.NoError(t, err)
	assert.False(t, held, "the other server's wait was taken for this one's")
}

// A server claims from a list that may be old: what it goes on with is the row as it is now.
func TestDeviceWait_AClaimReadsTheRow(t *testing.T) {
	db := waitDB(t)
	now := time.UnixMilli(1_000_000)
	require.NoError(t, PressDeviceWait(db, 1, "run", true, now, time.Hour))
	listed, err := OpenDeviceWaits(db)
	require.NoError(t, err)
	stale := listed[0]
	stale.JobAt = 5 // a job ran when the list was made
	// Since then another server ended its job and gave the wait up.
	require.NoError(t, db.Model(&DeviceWait{}).Where("device_id = ?", 1).
		Updates(map[string]any{"send": false, "answer": "kept"}).Error)

	held, err := HoldDeviceWait(db, &stale, "me", now)
	require.NoError(t, err)
	require.True(t, held)
	assert.False(t, stale.Send)
	assert.Equal(t, "kept", stale.Answer)
	assert.Zero(t, stale.CutAt, "a job that had ended was taken for an unfinished one")
}
