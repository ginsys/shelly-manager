package database

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

	got := make([]bool, 2)
	var wg sync.WaitGroup
	for i, store := range []*ProvisionerStore{b.store, other} {
		wg.Go(func() {
			claimed, claimErr := store.ClaimJoined(ctx, row.ID, []string{"one", "two"}[i], b.now)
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

	held, err := b.store.RenewClaim(ctx, row.ID, loser, b.now)
	require.NoError(t, err)
	assert.False(t, held)
	require.NoError(t, b.store.EndJoined(ctx, row.ID, loser, SessionConfigured, "", 7))
	require.NoError(t, b.store.ReleaseJoined(ctx, row.ID, loser))
	require.NoError(t, b.store.GiveUpJoined(ctx, row.ID, row.JoinSince, b.now))
	assert.Equal(t, SessionSending, joining()[0].State, "nobody but the holder ends a claimed row")

	later := b.now.Add(SessionClaimLimit - time.Second)
	claimed, err := b.store.ClaimJoined(ctx, row.ID, "three", later)
	require.NoError(t, err)
	assert.False(t, claimed, "the claim holds")
	held, err = b.store.RenewClaim(ctx, row.ID, holder, later)
	require.NoError(t, err)
	assert.True(t, held)
	claimed, err = b.store.ClaimJoined(ctx, row.ID, "three", later.Add(SessionClaimLimit+time.Second))
	require.NoError(t, err)
	assert.True(t, claimed, "a claim that ran out is taken over")

	require.NoError(t, b.store.ReleaseJoined(ctx, row.ID, "three"))
	assert.Equal(t, SessionDone, joining()[0].State)
	require.NoError(t, b.store.GiveUpJoined(ctx, row.ID, row.JoinSince-1, b.now))
	require.Len(t, joining(), 1, "a wait that began meanwhile goes on")
	require.NoError(t, b.store.GiveUpJoined(ctx, row.ID, row.JoinSince, b.now))
	assert.Empty(t, joining())
	_, states := b.read()
	assert.Equal(t, SessionNotSeen, states[row.Network])

	require.NoError(t, b.store.StopSession(ctx, b.now))
	require.NoError(t, b.store.LookForSessionDevice(ctx, row.ID, b.now), "also after the session ended")
	assert.ErrorIs(t, b.store.LookForSessionDevice(ctx, row.ID, b.now), ErrSessionDevice)
	claimed, err = b.store.ClaimJoined(ctx, row.ID, "four", b.now)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, b.store.EndJoined(ctx, row.ID, "four", SessionPartly, "a made-up reason", 7))
	assert.Empty(t, joining())
	_, states = b.read()
	assert.Equal(t, SessionPartly, states[row.Network])
}

func TestProvisioningSession_Join(t *testing.T) { checkJoin(t, sqliteUpgradeTargets()[0]) }

func TestProvisioningSessionProviders_Join(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) { checkJoin(t, target) })
	}
}
