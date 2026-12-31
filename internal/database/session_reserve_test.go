package database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// During an update a server from before the step lets the agent go on while another one still saves.
func checkReservationWaitsForTheUpdate(t *testing.T, target upgradeTarget) {
	ctx := context.Background()
	b := newSessionBench(t, target)
	other := func(renewed string) {
		require.NoError(t, b.db.GetDB().Exec("DELETE FROM running_servers WHERE id = 'older'").Error)
		require.NoError(t, b.db.GetDB().Exec(
			"INSERT INTO running_servers (id, step, version, host, renewed_at) VALUES ('older', 20, 'made-up', 'made-up', "+
				renewed+")").Error)
	}

	other(databaseNow(b.db.GetDB()))
	assert.ErrorIs(t, b.store.StartSession(ctx, sessionTemplate, false, true, b.now), ErrSessionOlderServerReserve)
	require.NoError(t, b.store.StartSession(ctx, sessionTemplate, false, false, b.now), "without reserve")
	require.NoError(t, b.store.StopSession(ctx, b.now))

	other(databaseNow(b.db.GetDB()) + " - 3600")
	require.NoError(t, b.store.StartSession(ctx, sessionTemplate, false, true, b.now))
}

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

	// A report that was held up saw the row as it no longer is.
	for name, change := range map[string]func(*ProvisioningSessionDevice){
		"another task":   func(d *ProvisioningSessionDevice) { d.TaskID = "task-before" },
		"another device": func(d *ProvisioningSessionDevice) { d.MAC = "020000000009" },
		"another state":  func(d *ProvisioningSessionDevice) { d.State = SessionWaiting },
	} {
		stale := *row
		change(&stale)
		claimed, claimErr := b.store.ClaimReservation(ctx, stale, since)
		require.NoError(t, claimErr)
		assert.False(t, claimed, name)
	}

	claimed, err := b.store.ClaimReservation(ctx, *row, since)
	require.NoError(t, err)
	require.True(t, claimed)
	claimed, err = other.ClaimReservation(ctx, *row, since+1)
	require.NoError(t, err)
	assert.False(t, claimed, "a second server does not take it")
	for of, want := range map[int64]bool{since: true, since + 1: false} {
		held, heldErr := other.ReservationClaimed(ctx, row.ID, of)
		require.NoError(t, heldErr)
		assert.Equal(t, want, held, "claimed at %d", of-since)
	}
	require.NoError(t, other.LateReservation(ctx, row.ID, since+1))
	assert.Equal(t, ReserveRunning, read().Reserve, "a waiter of another claim")

	// The work of another claim writes nothing.
	require.NoError(t, other.EndReservation(ctx, row.ID, since+1, Reservation{State: ReserveDone, Address: "192.0.2.9"}))
	assert.Equal(t, ReserveRunning, read().Reserve)

	require.NoError(t, other.LateReservation(ctx, row.ID, since))
	assert.Equal(t, ReserveLate, read().Reserve)
	require.NoError(t, b.store.EndReservation(ctx, row.ID, since, Reservation{State: ReserveDone, Address: "192.0.2.10"}))
	got := read()
	assert.Equal(t, ReserveRestart, got.Reserve, "the agent was told to go on first")
	assert.Equal(t, "192.0.2.10", got.ReserveAddress)

	// Ended work is not turned late, and not ended again.
	require.NoError(t, b.store.LateReservation(ctx, row.ID, since))
	require.NoError(t, b.store.EndReservation(ctx, row.ID, since, Reservation{State: ReserveNone, Why: "x"}))
	assert.Equal(t, ReserveRestart, read().Reserve)
	held, err := b.store.ReservationClaimed(ctx, row.ID, since)
	require.NoError(t, err)
	assert.False(t, held, "ended work has no claim")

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

	// Another device under the same network name is not the one the running work is for.
	task = b.device("a")
	require.NoError(t, b.said("a", task, "020000000001"))
	require.NoError(t, b.db.GetDB().Model(&ProvisioningSessionDevice{}).Where("id = ?", row.ID).
		Updates(map[string]any{"reserve": ReserveRunning, "reserve_since": since, "reserve_address": "192.0.2.10"}).Error)
	b.status("a", task, "failed")
	b.read()
	require.NoError(t, b.store.SetUpSessionDevice(ctx, row.ID, b.now))
	task = b.device("a")
	require.NoError(t, b.said("a", task, "020000000002"))
	got = read()
	assert.Empty(t, got.Reserve)
	assert.Empty(t, got.ReserveAddress)
	assert.Zero(t, got.ReserveSince)
	claimed, err = b.store.ClaimReservation(ctx, got, since+10)
	require.NoError(t, err)
	require.True(t, claimed, "the new device gets its own")
	require.NoError(t, b.store.EndReservation(ctx, row.ID, since+10,
		Reservation{State: ReserveDone, Address: "192.0.2.11"}))
	require.NoError(t, b.store.EndReservation(ctx, row.ID, since,
		Reservation{State: ReserveDone, Address: "192.0.2.10"}), "the earlier work ends last")
	assert.Equal(t, "192.0.2.11", read().ReserveAddress)
}

func TestProvisioningSessionProviders_Reserve(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		// Each in a test of its own: the connections of one end before the other makes its database.
		t.Run(target.name, func(t *testing.T) {
			t.Run("rows", func(t *testing.T) { checkReservationRows(t, target) })
			t.Run("older server", func(t *testing.T) { checkReservationWaitsForTheUpdate(t, target) })
		})
	}
}

func TestProvisioningSession_Reserve(t *testing.T) {
	checkReservationRows(t, sqliteUpgradeTargets()[0])
}

func TestProvisioningSession_ReserveAndAnOlderServer(t *testing.T) {
	checkReservationWaitsForTheUpdate(t, sqliteUpgradeTargets()[0])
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
			require.NoError(t, db.Exec("INSERT INTO provisioning_session_devices (session_id, network, state, task_id, mac) "+
				"VALUES (1, 'shelly1-AABBCC', 'waiting', '', '020000000001')").Error)
			var row ProvisioningSessionDevice
			require.NoError(t, db.First(&row).Error)
			assert.Empty(t, row.Reserve)
			claimed, err := NewProvisionerStore(db).ClaimReservation(ctx, row, 1)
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
