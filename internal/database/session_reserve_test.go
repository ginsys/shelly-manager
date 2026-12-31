package database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ginsys/shelly-manager#1131: one server takes a row, the agent can be told to go on before the work ends,
// and only a new setup of the device forgets how it ended.
func checkReservationRows(t *testing.T, target upgradeTarget) {
	ctx := context.Background()
	b := newSessionBench(t, target)
	other := NewProvisionerStore(openServer(t, b.cfg).GetDB())
	b.register("a")
	require.NoError(t, b.store.StartSession(ctx, sessionTemplate, false, true, b.now))
	b.poll("a")
	b.scan("a", "shelly-1")
	task := b.device("a")

	row, err := b.store.ReservationRow(ctx, task.TaskID)
	require.NoError(t, err)
	require.Nil(t, row, "before the device said what it is")
	require.NoError(t, b.said("a", task, "020000000001"))
	row, err = b.store.ReservationRow(ctx, task.TaskID)
	require.NoError(t, err)
	require.NotNil(t, row)

	read := func() ProvisioningSessionDevice {
		t.Helper()
		got, readErr := b.store.ReadReservation(ctx, row.ID)
		require.NoError(t, readErr)
		return got
	}
	before, err := ReservationTime(b.db.GetDB())
	require.NoError(t, err)
	assert.InDelta(t, time.Now().UnixMilli(), before.UnixMilli(), 5000, "milliseconds, not seconds")
	since := before.UnixMilli()

	claimed, err := b.store.ClaimReservation(ctx, row.ID, since)
	require.NoError(t, err)
	require.True(t, claimed)
	claimed, err = other.ClaimReservation(ctx, row.ID, since+1)
	require.NoError(t, err)
	assert.False(t, claimed, "a second server does not take it")

	// The work of another claim writes nothing.
	require.NoError(t, other.EndReservation(ctx, row.ID, since+1, Reservation{State: ReserveDone, Address: "192.0.2.9"}))
	assert.Equal(t, ReserveRunning, read().Reserve)

	require.NoError(t, other.LateReservation(ctx, row.ID))
	assert.Equal(t, ReserveLate, read().Reserve)
	require.NoError(t, b.store.EndReservation(ctx, row.ID, since, Reservation{State: ReserveDone, Address: "192.0.2.10"}))
	got := read()
	assert.Equal(t, ReserveRestart, got.Reserve, "the agent was told to go on first")
	assert.Equal(t, "192.0.2.10", got.ReserveAddress)

	// Ended work is not turned late, and not ended again.
	require.NoError(t, b.store.LateReservation(ctx, row.ID))
	require.NoError(t, b.store.EndReservation(ctx, row.ID, since, Reservation{State: ReserveNone, Why: "x"}))
	assert.Equal(t, ReserveRestart, read().Reserve)

	// A setup that fails and is run again reserves again.
	b.status("a", task, "failed")
	b.read()
	require.NoError(t, b.store.SetUpSessionDevice(ctx, row.ID, b.now))
	got = read()
	assert.Empty(t, got.Reserve)
	assert.Empty(t, got.ReserveAddress)

	// Work that still counts as under way stays, and an old claim does not.
	for name, c := range map[string]struct {
		since int64
		want  string
	}{
		"under way": {since: since, want: ReserveRunning},
		"too old":   {since: since - ReserveClaimLimit.Milliseconds(), want: ""},
	} {
		task = b.device("a")
		require.NoError(t, b.said("a", task, "020000000001"))
		require.NoError(t, b.db.GetDB().Model(&ProvisioningSessionDevice{}).Where("id = ?", row.ID).
			Updates(map[string]any{"reserve": ReserveRunning, "reserve_since": c.since}).Error)
		b.status("a", task, "failed")
		b.read()
		require.NoError(t, b.store.SetUpSessionDevice(ctx, row.ID, b.now))
		assert.Equal(t, c.want, read().Reserve, name)
	}
}

func TestProvisioningSessionProviders_Reserve(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) { checkReservationRows(t, target) })
	}
}

func TestProvisioningSession_Reserve(t *testing.T) {
	checkReservationRows(t, sqliteUpgradeTargets()[0])
}

// A database from before the step gets the columns. A row that an older server writes afterwards, without
// them, reserves nothing until it is claimed.
func checkReservationStep(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			ctx := context.Background()
			cfg := target.open(t)
			var before []upgradeStep
			for _, step := range upgradeSteps() {
				if step.number < 21 {
					before = append(before, step)
				}
			}
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), before, time.Minute))
			db := openTarget(t, cfg)
			// Step 1 builds the current models, so the columns are taken away again.
			require.NoError(t, db.Migrator().DropColumn(&ProvisioningSession{}, "Reserve"))
			for _, column := range []string{"Reserve", "ReserveAddress", "ReserveWhy", "ReserveSince"} {
				require.NoError(t, db.Migrator().DropColumn(&ProvisioningSessionDevice{}, column), column)
			}

			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
			assertEveryStepRecordedOnce(t, cfg)

			db = openTarget(t, cfg)
			require.NoError(t, db.Exec("INSERT INTO provisioning_session_devices (session_id, network, state, task_id) "+
				"VALUES (1, 'shelly1-AABBCC', 'waiting', '')").Error)
			var row ProvisioningSessionDevice
			require.NoError(t, db.First(&row).Error)
			assert.Empty(t, row.Reserve)
			claimed, err := NewProvisionerStore(db).ClaimReservation(ctx, row.ID, 1)
			require.NoError(t, err)
			assert.True(t, claimed)
		})
	}
}

func TestUpgrade_ReservationStep(t *testing.T) {
	checkReservationStep(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_ReservationStep(t *testing.T) {
	checkReservationStep(t, serverUpgradeTargets())
}
