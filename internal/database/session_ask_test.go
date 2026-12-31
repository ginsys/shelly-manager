package database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ginsys/shelly-manager#1124: a session that asks before each device sets up none without a press.

// startAsking starts a session that asks, held by agent a, that saw the networks.
func (b *sessionBench) startAsking(networks ...string) {
	b.t.Helper()
	b.register("a")
	require.NoError(b.t, b.store.StartSession(context.Background(), sessionTemplate, true, false, b.now))
	b.poll("a")
	b.scan("a", networks...)
}

// row is the id of the row of the network.
func (b *sessionBench) row(network string) uint {
	b.t.Helper()
	_, devices, err := b.store.ReadSession(context.Background(), b.now)
	require.NoError(b.t, err)
	for _, d := range devices {
		if d.Network == network {
			return d.ID
		}
	}
	b.t.Fatalf("no row for %s", network)
	return 0
}

func (b *sessionBench) nothingToSetUp() {
	b.t.Helper()
	tasks, work := b.poll("a")
	assert.Empty(b.t, tasks)
	require.NotNil(b.t, work)
	assert.True(b.t, work.Scan, "the agent goes on looking")
}

func checkOnlyAPressedDeviceIsSetUp(t *testing.T, target upgradeTarget) {
	b := newSessionBench(t, target)
	b.startAsking("shelly-1", "shelly-2")

	b.nothingToSetUp()
	_, states := b.read()
	assert.Equal(t, map[string]string{"shelly-1": SessionAsking, "shelly-2": SessionAsking}, states)

	require.NoError(t, b.store.AllowSessionDevice(context.Background(), b.row("shelly-2"), b.now))
	assert.Equal(t, "shelly-2", network(b.device("a")), "the pressed one goes on while the other waits")
	_, states = b.read()
	assert.Equal(t, map[string]string{"shelly-1": SessionAsking, "shelly-2": SessionSettingUp}, states)
}

func TestProvisioningSession_OnlyAPressedDeviceIsSetUp(t *testing.T) {
	checkOnlyAPressedDeviceIsSetUp(t, sqliteUpgradeTargets()[0])
}

func checkASkippedDeviceIsLeftAlone(t *testing.T, target upgradeTarget) {
	b := newSessionBench(t, target)
	b.startAsking("shelly-1")
	id := b.row("shelly-1")

	require.NoError(t, b.store.SkipSessionDevice(context.Background(), id, b.now))
	b.scan("a", "shelly-1") // still on the air
	b.nothingToSetUp()
	_, states := b.read()
	assert.Equal(t, map[string]string{"shelly-1": SessionSkipped}, states)
	assert.ErrorIs(t, b.store.SkipSessionDevice(context.Background(), id, b.now), ErrSessionNotAsking)

	require.NoError(t, b.store.AllowSessionDevice(context.Background(), id, b.now))
	assert.Equal(t, "shelly-1", network(b.device("a")))
	assert.ErrorIs(t, b.store.AllowSessionDevice(context.Background(), id, b.now), ErrSessionNotAsking,
		"a device in work is not pressed again")
	assert.ErrorIs(t, b.store.SkipSessionDevice(context.Background(), id, b.now), ErrSessionNotAsking)
}

func TestProvisioningSession_ASkippedDeviceIsLeftAlone(t *testing.T) {
	checkASkippedDeviceIsLeftAlone(t, sqliteUpgradeTargets()[0])
}

// During a rolling update a server from before the option can take the scan report, and it files a new device as
// waiting. In a session that asks that is no press.
func checkAnOlderServersWaitingRowIsNoPress(t *testing.T, target upgradeTarget) {
	b := newSessionBench(t, target)
	b.startAsking()
	session, _ := b.read()
	require.NoError(t, b.db.GetDB().Create(&ProvisioningSessionDevice{
		SessionID: session.ID, Network: "shelly-1", State: SessionWaiting,
	}).Error)

	b.nothingToSetUp()
	_, states := b.read()
	assert.Equal(t, map[string]string{"shelly-1": SessionAsking}, states)

	require.NoError(t, b.store.AllowSessionDevice(context.Background(), b.row("shelly-1"), b.now))
	assert.Equal(t, "shelly-1", network(b.device("a")))
}

func TestProvisioningSession_AnOlderServersWaitingRowIsNoPress(t *testing.T) {
	checkAnOlderServersWaitingRowIsNoPress(t, sqliteUpgradeTargets()[0])
}

// Try again is a press of its own.
func TestProvisioningSession_TryAgainOfAnAskingSessionNeedsOnePress(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.startAsking("shelly-1")
	id := b.row("shelly-1")
	require.NoError(t, b.store.AllowSessionDevice(context.Background(), id, b.now))
	b.status("a", b.device("a"), "failed")

	require.NoError(t, b.store.SetUpSessionDevice(context.Background(), id, b.now))
	assert.Equal(t, "shelly-1", network(b.device("a")))
}

// A press keeps the session going, a device that waits for one does not. After the end no press counts.
func TestProvisioningSession_APressKeepsAnAskingSessionGoing(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.startAsking("shelly-1", "shelly-2")
	first, second := b.row("shelly-1"), b.row("shelly-2")

	b.now = b.now.Add(29 * time.Minute)
	require.NoError(t, b.store.SkipSessionDevice(context.Background(), first, b.now))
	b.now = b.now.Add(29 * time.Minute)
	require.NoError(t, b.store.AllowSessionDevice(context.Background(), first, b.now))
	b.device("a")

	b.now = b.now.Add(2 * time.Hour)
	assert.ErrorIs(t, b.store.AllowSessionDevice(context.Background(), second, b.now), ErrNoSession)
	assert.ErrorIs(t, b.store.SkipSessionDevice(context.Background(), second, b.now), ErrNoSession)
	session, states := b.read()
	assert.Nil(t, session.Running)
	assert.Equal(t, SessionAsking, states["shelly-2"])
}

// A server from before the option reads template_id alone. An asking session keeps none there, so that server
// ends the session for want of a template and sets nothing up.
func TestProvisioningSession_AnAskingSessionHasNoTemplateForAnOlderServer(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.startAsking("shelly-1")

	var stored struct {
		TemplateID    uint
		AskTemplateID uint
	}
	require.NoError(t, b.db.GetDB().Raw("SELECT template_id, ask_template_id FROM provisioning_sessions").
		Scan(&stored).Error)
	assert.Zero(t, stored.TemplateID)
	assert.Equal(t, sessionTemplate.ID, stored.AskTemplateID)

	running, err := b.store.RunningSession(context.Background())
	require.NoError(t, err)
	assert.Equal(t, sessionTemplate.ID, running.Template())
}

// A database from before the step gets the column, with every session as one that does not ask.
func checkAskBeforeEachDeviceStep(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			var before []upgradeStep
			for _, step := range upgradeSteps() {
				if step.number < 15 {
					before = append(before, step)
				}
			}
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), before, time.Minute))
			db := openTarget(t, cfg)
			// Step 1 builds the current models, so the column is taken away again.
			require.NoError(t, db.Migrator().DropColumn(&ProvisioningSession{}, "AskTemplateID"))
			require.NoError(t, db.Exec("INSERT INTO provisioning_sessions (template_id, started_at, last_activity_at) "+
				"VALUES (3, ?, ?)", time.Now(), time.Now()).Error)

			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))

			assertEveryStepRecordedOnce(t, cfg)
			assert.True(t, openTarget(t, cfg).Migrator().HasColumn(&ProvisioningSession{}, "AskTemplateID"))
			var session ProvisioningSession
			require.NoError(t, openTarget(t, cfg).First(&session).Error)
			assert.Equal(t, uint(3), session.Template())
		})
	}
}

func TestUpgrade_AskBeforeEachDeviceStep(t *testing.T) {
	checkAskBeforeEachDeviceStep(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_AskBeforeEachDeviceStep(t *testing.T) {
	checkAskBeforeEachDeviceStep(t, serverUpgradeTargets())
}

func TestProvisioningSessionProviders_Ask(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			// A test of its own for each: the database of the one before is closed when it ends.
			t.Run("press", func(t *testing.T) { checkOnlyAPressedDeviceIsSetUp(t, target) })
			t.Run("skip", func(t *testing.T) { checkASkippedDeviceIsLeftAlone(t, target) })
			t.Run("older server", func(t *testing.T) { checkAnOlderServersWaitingRowIsNoPress(t, target) })
		})
	}
}
