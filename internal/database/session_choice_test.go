package database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/provisioning/named"
)

// ginsys/shelly-manager#1124: what a person chose for one device is kept in its row until the device has it
// as its own settings, and no longer.

var typed = SessionChoice{
	Name: "Made-up lamp", WiFiName: "OtherNet", WiFiPassword: "other-made-up",
	LoginUser: "admin", LoginPassword: "typed-login",
}

func (b *sessionBench) choose(network string, choice SessionChoice) error {
	return b.store.AllowSessionDeviceWith(context.Background(), b.row(network), choice, b.now)
}

// stored is the choice column of the row, as it is in the database.
func (b *sessionBench) stored(network string) string {
	b.t.Helper()
	var out string
	require.NoError(b.t, b.db.GetDB().Raw("SELECT COALESCE(choice, '') FROM provisioning_session_devices WHERE network = ?",
		network).Scan(&out).Error)
	// With a key the test reads what is in the column, opened.
	if key := seal.KeyOf(b.db.GetDB()); key != nil {
		out = string(key.OpenText([]byte(out)))
	}
	return out
}

func (b *sessionBench) nothingTyped(network string) {
	b.t.Helper()
	assert.NotContains(b.t, b.stored(network), typed.WiFiPassword)
	assert.NotContains(b.t, b.stored(network), typed.LoginPassword)
}

func (b *sessionBench) removed(network string) bool {
	b.t.Helper()
	_, devices, err := b.store.ReadSession(context.Background(), b.now)
	require.NoError(b.t, err)
	for _, d := range devices {
		if d.Network == network {
			return d.ChoiceRemoved()
		}
	}
	return false
}

func checkATypedWiFiGoesToThatDeviceOnly(t *testing.T, target upgradeTarget) {
	b := newSessionBench(t, target)
	b.startAsking("shelly-1", "shelly-2")
	require.NoError(t, b.choose("shelly-1", typed))

	first := b.device("a")
	assert.Equal(t, typed.WiFiName, first.TargetSSID)
	assert.Equal(t, typed.WiFiPassword, first.Config["password"])
	b.status("a", first, "failed")

	require.NoError(t, b.store.AllowSessionDevice(context.Background(), b.row("shelly-2"), b.now))
	second := b.device("a")
	assert.Equal(t, sessionTemplate.WiFi, second.TargetSSID)
	assert.Equal(t, sessionTemplate.Password, second.Config["password"])
}

func TestProvisioningSession_ATypedWiFiGoesToThatDeviceOnly(t *testing.T) {
	checkATypedWiFiGoesToThatDeviceOnly(t, sqliteUpgradeTargets()[0])
}

// The template of a device was read before the poll's transaction; one that cannot be used by then asks again.
func TestProvisioningSession_AChoiceThatCannotBeUsedAsksAgain(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.startAsking("shelly-1")
	require.NoError(t, b.choose("shelly-1", SessionChoice{TemplateID: 7}))
	template := b.template()
	template.Chosen.Refusal = "There is no such template."

	tasks, work, err := b.store.ClaimWork(context.Background(), b.actor("a"), "a", b.now, &template)
	require.NoError(t, err)
	assert.Empty(t, tasks)
	require.NotNil(t, work)
	session, devices, err := b.store.ReadSession(context.Background(), b.now)
	require.NoError(t, err)
	require.NotNil(t, session.Running)
	assert.Equal(t, SessionAsking, devices[0].State)
	assert.Equal(t, "There is no such template.", devices[0].Reason)
	assert.True(t, b.removed("shelly-1"), "the next plain press takes the template, so the row says so")

	require.NoError(t, b.store.AllowSessionDevice(context.Background(), b.row("shelly-1"), b.now))
	assert.False(t, b.removed("shelly-1"))
}

// Another press between the read of a poll and its transaction: what the poll read is not used.
func TestProvisioningSession_AChoiceChangedAfterTheReadWaitsForTheNextPoll(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.startAsking("shelly-1")
	require.NoError(t, b.choose("shelly-1", typed))
	template := b.template()
	require.NoError(t, b.db.GetDB().Exec("UPDATE provisioning_session_devices SET choice = ? WHERE id = ?",
		`{"wifiName":"ThirdNet","wifiPassword":"third-made-up"}`, b.row("shelly-1")).Error)

	tasks, _, err := b.store.ClaimWork(context.Background(), b.actor("a"), "a", b.now, &template)
	require.NoError(t, err)
	assert.Empty(t, tasks)
	assert.Equal(t, "ThirdNet", b.device("a").TargetSSID)
}

// A password typed without a network is for the network that the device was handed, also where the template
// names another one later.
func TestProvisioningSession_ATypedPasswordKeepsItsNetwork(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.startAsking("shelly-1")
	require.NoError(t, b.choose("shelly-1", SessionChoice{WiFiPassword: typed.WiFiPassword}))
	b.device("a")
	assert.Contains(t, b.stored("shelly-1"), `"wifiName":"`+sessionTemplate.WiFi+`"`)
}

// A poll that read no template for the row it comes to hands out no setup of it.
func TestProvisioningSession_AChoiceThatWasNotReadWaitsForTheNextPoll(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.startAsking("shelly-1")
	require.NoError(t, b.choose("shelly-1", typed))
	template := b.template()
	template.Chosen = nil

	tasks, _, err := b.store.ClaimWork(context.Background(), b.actor("a"), "a", b.now, &template)
	require.NoError(t, err)
	assert.Empty(t, tasks)
	assert.Equal(t, typed.WiFiName, b.device("a").TargetSSID)
}

// During an update a server from before the values would set the device up with the template's.
func checkTypedValuesWaitForTheUpdate(t *testing.T, target upgradeTarget) {
	b := newSessionBench(t, target)
	b.startAsking("shelly-1", "shelly-2")
	other := func(renewed string) {
		require.NoError(t, b.db.GetDB().Exec("DELETE FROM running_servers WHERE id = 'older'").Error)
		require.NoError(t, b.db.GetDB().Exec(
			"INSERT INTO running_servers (id, step, version, host, renewed_at) VALUES ('older', 16, 'made-up', 'made-up', "+
				renewed+")").Error)
	}

	other(databaseNow(b.db.GetDB()))
	assert.ErrorIs(t, b.choose("shelly-1", typed), ErrSessionOlderServer)
	assert.Empty(t, b.stored("shelly-1"))
	_, states := b.read()
	assert.Equal(t, SessionAsking, states["shelly-1"])
	require.NoError(t, b.store.AllowSessionDevice(context.Background(), b.row("shelly-2"), b.now),
		"a plain press stays possible")

	other(databaseNow(b.db.GetDB()) + " - 3600")
	require.NoError(t, b.choose("shelly-1", typed))
}

func TestProvisioningSession_TypedValuesWaitForTheUpdate(t *testing.T) {
	checkTypedValuesWaitForTheUpdate(t, sqliteUpgradeTargets()[0])
}

// Every end of a row removes the passwords. Where the device can be set up again, the row says that they are gone.
func checkTypedValuesAreRemovedAtEveryEnd(t *testing.T, target upgradeTarget) {
	const mac = "020000000001"
	ctx := context.Background()
	setUp := func(t *testing.T) (*sessionBench, ProvisioningTask) {
		b := newSessionBench(t, target)
		b.startAsking("shelly-1")
		require.NoError(t, b.choose("shelly-1", typed))
		return b, b.device("a")
	}
	sending := func(t *testing.T) (*sessionBench, ProvisioningSessionDevice) {
		b, task := setUp(t)
		require.NoError(t, b.said("a", task, mac))
		b.status("a", task, "completed")
		_, devices, err := b.store.ReadSession(ctx, b.now)
		require.NoError(t, err)
		require.Equal(t, SessionDone, devices[0].State)
		assert.Contains(t, b.stored("shelly-1"), typed.WiFiPassword, "kept until the device has it")
		return b, devices[0]
	}

	t.Run("failed", func(t *testing.T) {
		b, task := setUp(t)
		b.status("a", task, "failed")
		assert.True(t, b.removed("shelly-1"))
		b.nothingTyped("shelly-1")

		require.NoError(t, b.store.SetUpSessionDevice(ctx, b.row("shelly-1"), b.now))
		assert.False(t, b.removed("shelly-1"))
		assert.Equal(t, sessionTemplate.WiFi, b.device("a").TargetSSID)
	})
	t.Run("not known", func(t *testing.T) {
		b, task := setUp(t)
		_, err := b.store.UpdateTaskStatus(ctx, b.actor("a"), task.TaskID, "failed",
			map[string]interface{}{"_result": map[string]interface{}{"not_known": true}}, b.now)
		require.NoError(t, err)
		assert.True(t, b.removed("shelly-1"))
		b.nothingTyped("shelly-1")
	})
	t.Run("task gone", func(t *testing.T) {
		b, task := setUp(t)
		require.NoError(t, b.db.GetDB().Where("task_id = ?", task.TaskID).Delete(&ProvisioningTask{}).Error)
		assert.True(t, b.removed("shelly-1"))
		b.nothingTyped("shelly-1")
	})
	t.Run("silent", func(t *testing.T) {
		b, task := setUp(t)
		require.NoError(t, b.said("a", task, mac))
		// Not heard of for so long that it is not searched for by itself.
		b.now = b.now.Add(SessionJoinExpiry + time.Minute)
		assert.True(t, b.removed("shelly-1"))
		b.nothingTyped("shelly-1")
	})
	t.Run("taken over by another agent", func(t *testing.T) {
		b, _ := setUp(t)
		b.register("b")
		_, _, err := b.store.RegisterAgent(ctx, b.actor("a"), ProvisionerAgent{
			AgentID: "a", TokenHash: HashAgentToken("restarted-a"), LastSeen: b.now, RegisteredAt: b.now,
			Capabilities: []string{named.CapabilityReportsDevice},
		}, 5*time.Minute)
		require.NoError(t, err)
		b.poll("b")
		b.nothingTyped("shelly-1")
		assert.True(t, b.removed("shelly-1"))
		b.nothingTyped("shelly-1")
	})
	// Only the newest setup of a device leads to a send, so an older one keeps nothing.
	t.Run("a later setup stands for it", func(t *testing.T) {
		b, task := setUp(t)
		require.NoError(t, b.said("a", task, mac))
		require.NoError(t, b.db.GetDB().Create(&ProvisioningSessionDevice{
			SessionID: 999, Network: "later", MAC: mac, State: SessionDone,
		}).Error)
		b.status("a", task, "completed")
		b.read()
		b.nothingTyped("shelly-1")
	})
	t.Run("it stands for an older setup", func(t *testing.T) {
		b := newSessionBench(t, target)
		require.NoError(t, b.db.GetDB().Create(&ProvisioningSessionDevice{
			SessionID: 999, Network: "older", MAC: mac, State: SessionDone, JoinSince: 1,
			Chosen: `{"wifiPassword":"` + typed.WiFiPassword + `"}`,
		}).Error)
		b.startAsking("shelly-1")
		require.NoError(t, b.store.AllowSessionDevice(ctx, b.row("shelly-1"), b.now))
		task := b.device("a")
		require.NoError(t, b.said("a", task, mac))
		b.status("a", task, "completed")
		b.read()
		b.nothingTyped("older")
	})
	t.Run("already in the list", func(t *testing.T) {
		b, task := setUp(t)
		// MySQL refuses a time that is not set.
		require.NoError(t, b.db.GetDB().Create(&Device{MAC: mac, IP: "192.0.2.9", Name: "made-up", Settings: "{}",
			LastSeen: b.now}).Error)
		require.NoError(t, b.said("a", task, mac))
		b.nothingTyped("shelly-1")
	})
	t.Run("not seen", func(t *testing.T) {
		b, row := sending(t)
		require.NoError(t, b.store.GiveUpJoined(ctx, row.ID, row.JoinSince))
		assert.True(t, b.removed("shelly-1"))
		b.nothingTyped("shelly-1")
	})
	t.Run("sent", func(t *testing.T) {
		b, row := sending(t)
		claimed, err := b.store.ClaimJoined(ctx, row.ID, row.JoinSince, "claim")
		require.NoError(t, err)
		require.True(t, claimed)
		require.NoError(t, b.store.EndJoined(ctx, row.ID, "claim", SessionConfigured, "", 3))
		assert.Empty(t, b.stored("shelly-1"))
	})
	t.Run("stopped before the setup", func(t *testing.T) {
		b := newSessionBench(t, target)
		b.startAsking("shelly-1")
		require.NoError(t, b.choose("shelly-1", typed))
		require.NoError(t, b.store.StopSession(ctx, b.now))
		b.nothingTyped("shelly-1")
	})
	t.Run("over by itself", func(t *testing.T) {
		b := newSessionBench(t, target)
		b.startAsking("shelly-1")
		require.NoError(t, b.choose("shelly-1", typed))
		b.now = b.now.Add(2 * time.Hour)
		b.read()
		b.nothingTyped("shelly-1")
	})
	t.Run("over with nobody reading", func(t *testing.T) {
		b := newSessionBench(t, target)
		b.startAsking("shelly-1")
		require.NoError(t, b.choose("shelly-1", typed))
		require.NoError(t, b.store.SettleSessions(ctx, b.now.Add(2*time.Hour)))
		b.nothingTyped("shelly-1")
	})
}

func TestProvisioningSession_TypedValuesAreRemovedAtEveryEnd(t *testing.T) {
	checkTypedValuesAreRemovedAtEveryEnd(t, sqliteUpgradeTargets()[0])
}

// The name is written once: a pass after a server that stopped leaves the name that a person gave meanwhile.
func checkATypedNameIsWrittenOnce(t *testing.T, target upgradeTarget) {
	ctx := context.Background()
	b := newSessionBench(t, target)
	b.startAsking("shelly-1")
	require.NoError(t, b.choose("shelly-1", typed))
	id := b.row("shelly-1")
	require.NoError(t, b.db.GetDB().Exec("UPDATE provisioning_session_devices SET state = ?, claim = 'claim' WHERE id = ?",
		SessionSending, id).Error)
	device := Device{MAC: "020000000001", IP: "192.0.2.9", Name: "shellyplug-s-000001",
		SearchName: "shellyplug-s-000001", Settings: "{}", LastSeen: b.now}
	require.NoError(t, b.db.GetDB().Create(&device).Error)
	row := func() ProvisioningSessionDevice {
		var out ProvisioningSessionDevice
		require.NoError(t, b.db.GetDB().First(&out, id).Error)
		return out
	}
	named := func() (name, search string) {
		require.NoError(t, b.db.GetDB().Raw("SELECT name, search_name FROM devices WHERE id = ?", device.ID).
			Row().Scan(&name, &search))
		return name, search
	}

	require.NoError(t, b.store.NameJoined(ctx, row(), "another claim", device.ID))
	name, _ := named()
	assert.Equal(t, "shellyplug-s-000001", name, "another server has the row")

	readBefore := row()
	require.NoError(t, b.store.NameJoined(ctx, readBefore, "claim", device.ID))
	name, search := named()
	assert.Equal(t, typed.Name, name)
	assert.Empty(t, search, "a person's name: the first host name leaves it")
	after := row()
	chosen, err := after.Choice()
	require.NoError(t, err)
	assert.Empty(t, chosen.Name)
	assert.Equal(t, typed.WiFiPassword, chosen.WiFiPassword, "the rest is kept until the row ends")

	require.NoError(t, b.db.GetDB().Exec("UPDATE devices SET name = 'kitchen' WHERE id = ?", device.ID).Error)
	require.NoError(t, b.store.NameJoined(ctx, row(), "claim", device.ID))
	name, _ = named()
	assert.Equal(t, "kitchen", name)
	// Nor by a server that read the row before the name was written.
	require.NoError(t, b.store.NameJoined(ctx, readBefore, "claim", device.ID))
	name, _ = named()
	assert.Equal(t, "kitchen", name)
}

func TestProvisioningSession_ATypedNameIsWrittenOnce(t *testing.T) {
	checkATypedNameIsWrittenOnce(t, sqliteUpgradeTargets()[0])
}

// A database from before the step gets the column, with every row as one that nothing was chosen for.
func checkChosenForOneDeviceStep(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			var before []upgradeStep
			for _, step := range upgradeSteps() {
				if step.number < 17 {
					before = append(before, step)
				}
			}
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), before, time.Minute))
			db := openTarget(t, cfg)
			// Step 1 builds the current models, so the column is taken away again.
			require.NoError(t, db.Migrator().DropColumn(&ProvisioningSessionDevice{}, "Chosen"))
			require.NoError(t, db.Exec("INSERT INTO provisioning_session_devices (session_id, network, state) "+
				"VALUES (1, 'shelly-1', 'asking')").Error)

			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))

			assertEveryStepRecordedOnce(t, cfg)
			var row ProvisioningSessionDevice
			require.NoError(t, openTarget(t, cfg).First(&row).Error)
			chosen, err := row.Choice()
			require.NoError(t, err)
			assert.Equal(t, SessionChoice{}, chosen)
		})
	}
}

func TestUpgrade_ChosenForOneDeviceStep(t *testing.T) {
	checkChosenForOneDeviceStep(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_ChosenForOneDeviceStep(t *testing.T) {
	checkChosenForOneDeviceStep(t, serverUpgradeTargets())
}

func TestProvisioningSessionProviders_Choice(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			t.Run("typed Wi-Fi", func(t *testing.T) { checkATypedWiFiGoesToThatDeviceOnly(t, target) })
			t.Run("update", func(t *testing.T) { checkTypedValuesWaitForTheUpdate(t, target) })
			t.Run("ends", func(t *testing.T) { checkTypedValuesAreRemovedAtEveryEnd(t, target) })
			t.Run("name", func(t *testing.T) { checkATypedNameIsWrittenOnce(t, target) })
		})
	}
}
