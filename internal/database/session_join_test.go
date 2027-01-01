package database

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// ginsys/shelly-manager#1122: a device that got its Wi-Fi waits to be found, and one server claims it.
func checkJoin(t *testing.T, target upgradeTarget) {
	ctx := context.Background()
	b := newSessionBench(t, target)
	other := NewProvisionerStore(openServer(t, b.cfg).GetDB())
	b.register("a")
	b.start()
	b.poll("a")
	b.scan("a", "shelly-1", "shelly-2")
	first := b.device("a")
	require.NoError(t, b.said("a", first, "A4CF12AABB01"))
	b.status("a", first, "completed")
	b.read()

	joining := func() []ProvisioningSessionDevice {
		t.Helper()
		rows, err := b.store.JoiningDevices(ctx)
		require.NoError(t, err)
		return rows
	}
	// The second device ends without having said what it is: nothing was written to it.
	b.status("a", b.device("a"), "completed")
	b.read()
	require.Len(t, joining(), 1, "only a setup that may have written to its device waits")
	row := joining()[0]
	assert.Equal(t, b.now.UnixMilli(), row.JoinSince)
	template, given, err := b.store.JoinOrigin(ctx, row)
	require.NoError(t, err)
	assert.Equal(t, sessionTemplate.ID, template)
	assert.Equal(t, b.now.Unix(), given.Unix())

	// A claim's time is the database's: claimedAt reads it, age moves it into the past.
	databaseTime := func() time.Time {
		t.Helper()
		now, clockErr := DatabaseTime(b.db.GetDB())
		require.NoError(t, clockErr)
		return now
	}
	claimedAt := func() time.Duration {
		t.Helper()
		return databaseTime().Sub(time.UnixMilli(joining()[0].ClaimedAt))
	}
	age := func(by time.Duration) {
		t.Helper()
		require.NoError(t, b.db.GetDB().Model(&ProvisioningSessionDevice{}).Where("id = ?", row.ID).
			Update("claimed_at", databaseTime().Add(-by).UnixMilli()).Error)
	}

	late, err := b.store.ClaimJoined(ctx, row.ID, row.JoinSince-1, "zero")
	require.NoError(t, err)
	assert.False(t, late, "another wait than the one that was seen")

	got := make([]bool, 2)
	var wg sync.WaitGroup
	for i, store := range []*ProvisionerStore{b.store, other} {
		wg.Go(func() {
			claimed, claimErr := store.ClaimJoined(ctx, row.ID, row.JoinSince, []string{"one", "two"}[i])
			assert.NoError(t, claimErr)
			got[i] = claimed
		})
	}
	wg.Wait()
	assert.ElementsMatch(t, []bool{true, false}, got, "one server has it")
	holder, loser := "one", "two"
	if got[1] {
		holder, loser = "two", "one"
	}

	// Renewals within one second of the database: MySQL counts a row that kept its values as not changed.
	for range 3 {
		renewed, renewErr := b.store.RenewClaim(ctx, row.ID, holder)
		require.NoError(t, renewErr)
		assert.True(t, renewed, "the holder keeps its claim")
	}
	held, err := b.store.RenewClaim(ctx, row.ID, loser)
	require.NoError(t, err)
	assert.False(t, held)
	require.NoError(t, b.store.EndJoined(ctx, row.ID, loser, SessionConfigured, "", 7))
	require.NoError(t, b.store.ReleaseJoined(ctx, row.ID, loser))
	require.NoError(t, b.store.GiveUpJoined(ctx, row.ID, row.JoinSince))
	assert.Equal(t, SessionSending, joining()[0].State, "nobody but the holder ends a claimed row")

	age(SessionClaimLimit - 5*time.Second)
	claimed, err := b.store.ClaimJoined(ctx, row.ID, row.JoinSince, "three")
	require.NoError(t, err)
	assert.False(t, claimed, "the claim holds")
	held, err = b.store.RenewClaim(ctx, row.ID, holder)
	require.NoError(t, err)
	assert.True(t, held)
	assert.Less(t, claimedAt(), 5*time.Second, "renewed, on the database's clock")
	age(SessionClaimLimit + 2*time.Second)
	claimed, err = b.store.ClaimJoined(ctx, row.ID, row.JoinSince, "three")
	require.NoError(t, err)
	assert.True(t, claimed, "a claim that ran out is taken over")
	assert.Less(t, claimedAt(), 5*time.Second)

	require.NoError(t, b.store.ReleaseJoined(ctx, row.ID, "three"))
	assert.Equal(t, SessionDone, joining()[0].State)
	// A wait that is given up takes what was chosen with it, and only then.
	choose := func(value string) {
		t.Helper()
		require.NoError(t, b.db.GetDB().Model(&ProvisioningSessionDevice{}).Where("id = ?", row.ID).
			Update("choice", value).Error)
	}
	chosen := func() string {
		t.Helper()
		var now ProvisioningSessionDevice
		require.NoError(t, b.db.GetDB().First(&now, row.ID).Error)
		return now.Chosen
	}
	choose(`{"ssid":"home"}`)
	require.NoError(t, b.store.GiveUpJoined(ctx, row.ID, row.JoinSince-1))
	require.Len(t, joining(), 1, "a wait that began meanwhile goes on")
	assert.Equal(t, `{"ssid":"home"}`, chosen())
	require.NoError(t, b.store.GiveUpJoined(ctx, row.ID, row.JoinSince))
	assert.Empty(t, joining())
	assert.Equal(t, removedChoice, chosen())
	choose("")
	_, states := b.read()
	assert.Equal(t, SessionNotSeen, states[row.Network])

	require.NoError(t, b.store.StopSession(ctx, b.now))
	require.NoError(t, b.store.LookForSessionDevice(ctx, row.ID, b.now), "also after the session ended")
	assert.ErrorIs(t, b.store.LookForSessionDevice(ctx, row.ID, b.now), ErrSessionDevice)
	claimed, err = b.store.ClaimJoined(ctx, row.ID, row.JoinSince, "four")
	require.NoError(t, err)
	require.True(t, claimed)
	// A dead server's claim also gives the row up once it ran out.
	age(SessionClaimLimit + 2*time.Second)
	// A row from before the column has NULL there.
	require.NoError(t, b.db.GetDB().Exec("UPDATE provisioning_session_devices SET choice = NULL WHERE id = ?", row.ID).Error)
	require.NoError(t, b.store.GiveUpJoined(ctx, row.ID, joining()[0].JoinSince))
	assert.Empty(t, joining())
	assert.Empty(t, chosen(), "nothing was chosen, so nothing was dropped")
	// The empty text as it is, and on SQLite a text and no empty bytes.
	kind := "'text'"
	if b.db.GetDB().Name() == "sqlite" {
		kind = "typeof(choice)"
	}
	var column *string
	var stored string
	require.NoError(t, b.db.GetDB().Raw("SELECT choice, "+kind+" FROM provisioning_session_devices WHERE id = ?",
		row.ID).Row().Scan(&column, &stored))
	require.NotNil(t, column, "the row is left with the empty text, as without a key before")
	assert.Empty(t, *column)
	assert.Equal(t, "text", stored)
	require.NoError(t, b.store.LookForSessionDevice(ctx, row.ID, b.now))
	claimed, err = b.store.ClaimJoined(ctx, row.ID, row.JoinSince, "four")
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, b.store.EndJoined(ctx, row.ID, "four", SessionPartly, "a made-up reason", 7))
	assert.Empty(t, joining())
	_, states = b.read()
	assert.Equal(t, SessionPartly, states[row.Network])
}

// The outcome of an earlier setup can arrive after the device was set up again: it does not start to wait then,
// unless the later setup failed.
func checkLateOutcome(t *testing.T, target upgradeTarget) {
	t.Helper()
	for later, want := range map[string]string{
		SessionDone: SessionPartly, SessionConfigured: SessionPartly, SessionFailed: SessionDone,
		// Here the earlier one waited without a known outcome, and failed: it keeps its own end.
		SessionSettingUp: SessionFailed,
	} {
		t.Run("the later setup is "+later, func(t *testing.T) {
			ctx := context.Background()
			b := newSessionBench(t, target)
			// setUp is a session of its own in which agent takes the one device, without an end yet.
			setUp := func(agent string) (ProvisioningTask, uint) {
				t.Helper()
				b.register(agent)
				b.start()
				b.poll(agent)
				b.scan(agent, "shelly-1")
				task := b.device(agent)
				require.NoError(t, b.said(agent, task, "A4CF12AABB01"))
				require.NoError(t, b.store.StopSession(ctx, b.now))
				var row ProvisioningSessionDevice
				require.NoError(t, b.db.GetDB().Last(&row).Error)
				return task, row.ID
			}
			stored := func(id uint) (row ProvisioningSessionDevice) {
				t.Helper()
				require.NoError(t, b.db.GetDB().First(&row, id).Error)
				return row
			}
			end := func(agent, status string, task ProvisioningTask) {
				t.Helper()
				b.status(agent, task, status)
				require.NoError(t, b.store.SettleSessions(ctx, b.now))
			}

			first, older := setUp("a")
			if later == SessionSettingUp {
				require.NoError(t, b.db.GetDB().Model(&ProvisioningSessionDevice{}).Where("id = ?", older).
					Updates(map[string]any{"state": SessionNotKnown, "join_since": b.now.UnixMilli()}).Error)
			}
			second, newer := setUp("b")
			switch later {
			case SessionFailed:
				end("b", "failed", second)
			case SessionDone, SessionConfigured:
				end("b", "completed", second)
			}
			if later == SessionConfigured {
				claimed, err := b.store.ClaimJoined(ctx, newer, stored(newer).JoinSince, "made-up")
				require.NoError(t, err)
				require.True(t, claimed)
				require.NoError(t, b.store.EndJoined(ctx, newer, "made-up", SessionConfigured, "", 1))
			}

			if want == SessionFailed {
				end("a", "failed", first)
			} else {
				end("a", "completed", first)
			}

			row := stored(older)
			assert.Equal(t, want, row.State, row.Reason)
			if want != SessionFailed {
				assert.Equal(t, want == SessionDone, row.JoinSince > 0)
			}
			if want == SessionPartly {
				assert.Contains(t, row.Reason, "set up again later")
			}
			assert.Equal(t, later, stored(newer).State, "the later setup is left as it was")
		})
	}
}

func TestProvisioningSession_LateOutcome(t *testing.T) {
	checkLateOutcome(t, sqliteUpgradeTargets()[0])
}

func TestProvisioningSessionProviders_LateOutcome(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) { checkLateOutcome(t, target) })
	}
}

func TestProvisioningSession_LaterSetup(t *testing.T) { checkLaterSetup(t, sqliteUpgradeTargets()[0]) }

func TestProvisioningSessionProviders_LaterSetup(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) { checkLaterSetup(t, target) })
	}
}

// Of the setups of one device only the newest that did not fail may lead to a send.
func checkLaterSetup(t *testing.T, target upgradeTarget) {
	t.Helper()
	ctx := context.Background()
	b := newSessionBench(t, target)
	b.register("a")
	stored := func(id uint) ProvisioningSessionDevice {
		t.Helper()
		var row ProvisioningSessionDevice
		require.NoError(t, b.db.GetDB().First(&row, id).Error)
		return row
	}
	// setUp is a session of its own that sets up the one device, and returns its row.
	setUp := func(status string) ProvisioningSessionDevice {
		t.Helper()
		b.start()
		b.poll("a")
		b.scan("a", "shelly-1")
		task := b.device("a")
		require.NoError(t, b.said("a", task, "A4CF12AABB01"))
		b.status("a", task, status)
		b.read()
		require.NoError(t, b.store.StopSession(ctx, b.now))
		var row ProvisioningSessionDevice
		require.NoError(t, b.db.GetDB().Last(&row).Error)
		return row
	}

	first := setUp("completed")
	require.NoError(t, b.store.GiveUpJoined(ctx, first.ID, first.JoinSince))
	second := setUp("completed")
	assert.ErrorIs(t, b.store.LookForSessionDevice(ctx, first.ID, b.now), ErrSessionDevice,
		"a later setup stands in its place")

	third := setUp("completed")
	ended := stored(second.ID)
	assert.Equal(t, SessionPartly, ended.State)
	assert.Contains(t, ended.Reason, "set up again later")
	assert.Zero(t, ended.JoinSince)
	assert.Equal(t, SessionDone, stored(third.ID).State)
	assert.Equal(t, SessionNotSeen, stored(first.ID).State)

	// A later setup that failed does not stand in the way.
	require.NoError(t, b.store.GiveUpJoined(ctx, third.ID, third.JoinSince))
	require.Equal(t, SessionFailed, setUp("failed").State)
	assert.NoError(t, b.store.LookForSessionDevice(ctx, third.ID, b.now))

	// A wait that ends between the read of the older ones and their update keeps its result.
	raced := false
	require.NoError(t, b.db.GetDB().Callback().Query().After("gorm:query").Register("test:ends",
		func(tx *gorm.DB) {
			if raced || !strings.Contains(tx.Statement.SQL.String(), "id < ") {
				return
			}
			raced = true
			require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Model(&ProvisioningSessionDevice{}).
				Where("id = ?", third.ID).
				Updates(map[string]any{"state": SessionConfigured, "join_since": 0}).Error)
		}))
	setUp("completed")
	require.True(t, raced)
	assert.Equal(t, SessionConfigured, stored(third.ID).State, stored(third.ID).Reason)

	// The text of an older failed row stays as it was, also where it holds the time its device joined.
	require.NoError(t, b.db.GetDB().Model(&ProvisioningSessionDevice{}).Where("id = ?", first.ID).
		Updates(map[string]any{"state": SessionFailed, "reason": "made-up reason", "join_since": 1}).Error)
	setUp("completed")
	assert.Equal(t, SessionFailed, stored(first.ID).State)
	assert.Equal(t, "made-up reason", stored(first.ID).Reason)
}

func TestProvisioningSession_Join(t *testing.T) { checkJoin(t, sqliteUpgradeTargets()[0]) }

func TestProvisioningSessionProviders_Join(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) { checkJoin(t, target) })
	}
}
