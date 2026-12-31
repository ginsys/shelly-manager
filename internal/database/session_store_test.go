package database

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/provisioning/named"
)

// ginsys/shelly-manager#1121: what a session is after a restart, a stop, a silent agent and time.

var sessionTemplate = SessionTemplate{ID: 1, Name: "all", WiFi: "HomeNet", Password: "made-up-password"}

// sessionBench drives one database as servers and agents do. The clock is now; nothing waits.
type sessionBench struct {
	t     *testing.T
	cfg   provider.DatabaseConfig
	db    *Manager
	store *ProvisionerStore
	now   time.Time
}

func newSessionBench(t *testing.T, target upgradeTarget) *sessionBench {
	b := &sessionBench{t: t, cfg: target.open(t), now: time.Now().Truncate(time.Second)}
	b.restart()
	return b
}

// restart is a server that stopped and another that starts on the same database.
func (b *sessionBench) restart() {
	b.t.Helper()
	if b.db != nil {
		require.NoError(b.t, b.db.Close())
	}
	b.db = openServer(b.t, b.cfg)
	b.store = NewProvisionerStore(b.db.GetDB())
}

func (b *sessionBench) actor(agent string) ProvisionerActor {
	return ProvisionerActor{TokenHash: HashAgentToken("token-" + agent)}
}

func (b *sessionBench) register(agent string) {
	b.t.Helper()
	_, _, err := b.store.RegisterAgent(context.Background(), b.actor(agent), ProvisionerAgent{
		AgentID: agent, TokenHash: b.actor(agent).TokenHash, LastSeen: b.now, RegisteredAt: b.now,
		Capabilities: []string{named.CapabilityReportsDevice, named.CapabilitySession},
	}, 5*time.Minute)
	require.NoError(b.t, err)
}

func (b *sessionBench) start() {
	b.t.Helper()
	require.NoError(b.t, b.store.StartSession(context.Background(), sessionTemplate, false, false, b.now))
}

func (b *sessionBench) poll(agent string) ([]ProvisioningTask, *named.SessionWork) {
	b.t.Helper()
	template := b.template()
	tasks, work, err := b.store.ClaimWork(context.Background(), b.actor(agent), agent, b.now, &template)
	require.NoError(b.t, err)
	return tasks, work
}

// template is the template as a server reads it for the running session.
func (b *sessionBench) template() SessionTemplate {
	b.t.Helper()
	out := sessionTemplate
	running, err := b.store.RunningSession(context.Background())
	require.NoError(b.t, err)
	if running != nil {
		out.Session = running.ID
		row, choice, err := b.store.NextChoice(context.Background(), running)
		require.NoError(b.t, err)
		if row.ID != 0 {
			chosen := &ChosenDevice{Read: row.Chosen, WiFi: out.WiFi, Password: out.Password}
			if choice.WiFiName != "" {
				chosen.WiFi = choice.WiFiName
			}
			if choice.WiFiPassword != "" {
				chosen.Password = choice.WiFiPassword
			}
			out.Chosen = chosen
		}
	}
	return out
}

// device polls and requires one setup task, and returns it. The agent is still told to ask again soon.
func (b *sessionBench) device(agent string) ProvisioningTask {
	b.t.Helper()
	tasks, work := b.poll(agent)
	require.Len(b.t, tasks, 1)
	require.NotNil(b.t, work, "the next poll comes soon")
	require.False(b.t, work.Scan)
	require.Positive(b.t, work.PollAfterSeconds)
	return tasks[0]
}

// said is the report of the agent before it writes to the device of its task.
func (b *sessionBench) said(agent string, task ProvisioningTask, mac string) error {
	_, err := b.store.UpdateTaskStatus(context.Background(), b.actor(agent), task.TaskID, "in_progress",
		map[string]interface{}{TaskDeviceReport: map[string]interface{}{"mac": mac}}, b.now)
	return err
}

func (b *sessionBench) scan(agent string, networks ...string) {
	b.t.Helper()
	report := named.ScanReport{WiFiSeen: true}
	for _, network := range networks {
		report.Devices = append(report.Devices, named.ScannedDevice{Network: network})
	}
	skipped, err := b.store.ReportScan(context.Background(), b.actor(agent), agent, report, b.now)
	require.NoError(b.t, err)
	require.Empty(b.t, skipped)
}

func (b *sessionBench) status(agent string, task ProvisioningTask, status string) {
	b.t.Helper()
	_, err := b.store.UpdateTaskStatus(context.Background(), b.actor(agent), task.TaskID, status, nil, b.now)
	require.NoError(b.t, err)
}

func (b *sessionBench) read() (*ProvisioningSession, map[string]string) {
	b.t.Helper()
	session, devices, err := b.store.ReadSession(context.Background(), b.now)
	require.NoError(b.t, err)
	states := map[string]string{}
	for _, d := range devices {
		states[d.Network] = d.State
	}
	return session, states
}

func network(task ProvisioningTask) string {
	name, _ := task.Config[named.DeviceSSIDKey].(string)
	return name
}

// A restarted server and a restarted agent go on with the session, and no device is handed out twice.
func TestProvisioningSession_GoesOnAfterRestarts(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	b.start()
	_, work := b.poll("a")
	require.NotNil(t, work)
	assert.True(t, work.Scan)
	b.scan("a", "shelly-1", "shelly-2", "shelly-3")

	b.restart() // every device waiting
	first := b.device("a")
	assert.Equal(t, "shelly-1", network(first))
	b.restart() // one setting up
	b.status("a", first, "completed")
	b.restart() // one done
	second := b.device("a")
	assert.Equal(t, "shelly-2", network(second))

	// The agent restarts with the device in work and asks again: that one is not known, and not handed again.
	b.register("a")
	third := b.device("a")
	assert.Equal(t, "shelly-3", network(third))
	b.restart()
	b.status("a", third, "failed")
	b.restart()
	b.register("a") // every device ended

	tasks, work := b.poll("a")
	assert.Empty(t, tasks)
	assert.NotNil(t, work)
	b.scan("a", "shelly-1", "shelly-2", "shelly-3") // still on the air
	tasks, _ = b.poll("a")
	assert.Empty(t, tasks)
	_, states := b.read()
	assert.Equal(t, map[string]string{"shelly-1": SessionDone, "shelly-2": SessionNotKnown, "shelly-3": SessionFailed}, states)
	all, err := b.store.ListTasks(context.Background())
	require.NoError(t, err)
	assert.Len(t, all, 3)
}

func TestProvisioningSession_StopWithADeviceInWork(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	b.start()
	b.scan("a", "shelly-1", "shelly-2") // before any agent holds the session: nothing is kept
	_, states := b.read()
	assert.Empty(t, states)
	b.poll("a")
	b.scan("a", "shelly-1", "shelly-2")
	task := b.device("a")

	require.NoError(t, b.store.StopSession(context.Background(), b.now))
	b.status("a", task, "completed")
	session, states := b.read()
	assert.Equal(t, "Stopped", session.EndReason)
	assert.Equal(t, map[string]string{"shelly-1": SessionDone, "shelly-2": SessionWaiting}, states)
	tasks, work := b.poll("a")
	assert.Empty(t, tasks)
	assert.Nil(t, work)
	assert.ErrorIs(t, b.store.StopSession(context.Background(), b.now), ErrNoSession)
}

// A new device and a person's press keep a session going. Devices that only wait do not: without an agent the
// session ends.
func TestProvisioningSession_EndsAfterThirtyMinutesWithNothingToSetUp(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	b.start()
	b.poll("a")
	b.now = b.now.Add(20 * time.Minute)
	b.scan("a", "shelly-1", "shelly-2")
	b.status("a", b.device("a"), "failed")
	_, devices, err := b.store.ReadSession(context.Background(), b.now)
	require.NoError(t, err)

	b.now = b.now.Add(29 * time.Minute)
	session, _ := b.read()
	require.NotNil(t, session.Running, "29 minutes after the last setup ended")
	require.NoError(t, b.store.SetUpSessionDevice(context.Background(), devices[0].ID, b.now))

	b.now = b.now.Add(29 * time.Minute)
	session, states := b.read()
	require.NotNil(t, session.Running, "29 minutes after a person's press")
	assert.Equal(t, map[string]string{"shelly-1": SessionWaiting, "shelly-2": SessionWaiting}, states)

	b.now = b.now.Add(time.Minute)
	session, _ = b.read() // no agent asks any more
	assert.Nil(t, session.Running)
	assert.Equal(t, "Nothing to set up for 30 minutes", session.EndReason)
	assert.ErrorIs(t, b.store.SetUpSessionDevice(context.Background(), devices[0].ID, b.now), ErrNoSession)
	b.start()
}

func TestProvisioningSession_WaitingDevicesAllGetTheirTurn(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	b.start()
	b.poll("a")
	b.scan("a", "shelly-0", "shelly-1", "shelly-2", "shelly-3", "shelly-4", "shelly-5", "shelly-6", "shelly-7")
	for range 8 {
		task := b.device("a")
		b.now = b.now.Add(named.RunLimit)
		b.status("a", task, "completed")
	}
	session, states := b.read()
	assert.NotNil(t, session.Running, "40 minutes after the last new device")
	assert.Len(t, states, 8)
	for name, state := range states {
		assert.Equal(t, SessionDone, state, name)
	}
}

// A device found in the list ends its setup there, and that keeps the session going too.
func TestProvisioningSession_ADeviceInTheListKeepsItGoing(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	require.NoError(t, b.db.AddDevice(&Device{Name: "Porch", Type: "SHSW-1", IP: "192.0.2.10", MAC: "A4CF12AABBCC"}))
	b.register("a")
	b.start()
	b.poll("a")
	b.scan("a", "shelly-1")
	task := b.device("a")
	b.now = b.now.Add(29 * time.Minute)
	_, err := b.store.UpdateTaskStatus(context.Background(), b.actor("a"), task.TaskID, "in_progress",
		map[string]interface{}{TaskDeviceReport: map[string]interface{}{"mac": "A4CF12AABBCC"}}, b.now)
	require.NoError(t, err)
	b.now = b.now.Add(29 * time.Minute)
	session, states := b.read()
	assert.NotNil(t, session.Running)
	assert.Equal(t, map[string]string{"shelly-1": SessionInList}, states)
}

// A result that comes after the session was due to end does not bring it back.
func TestProvisioningSession_ALateResultDoesNotReviveIt(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	b.start()
	b.poll("a")
	b.scan("a", "shelly-1")
	task := b.device("a")
	b.now = b.now.Add(2 * time.Hour)
	b.status("a", task, "completed")
	session, states := b.read()
	assert.Nil(t, session.Running)
	assert.Equal(t, map[string]string{"shelly-1": SessionDone}, states)
	require.NotNil(t, session.EndedAt)
	assert.WithinDuration(t, b.now.Add(-90*time.Minute), *session.EndedAt, time.Second,
		"ended 30 minutes after the start, not when somebody looked")
}

// The press for a listed device is for that device, not for another one under its network name.
func TestProvisioningSession_SetUpAgainIsForThatDeviceOnly(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	require.NoError(t, b.db.AddDevice(&Device{Name: "Porch", Type: "SHSW-1", IP: "192.0.2.10", MAC: "A4CF12AABBCC"}))
	require.NoError(t, b.db.AddDevice(&Device{Name: "Shed", Type: "SHSW-1", IP: "192.0.2.11", MAC: "A4CF12DDEEFF"}))
	b.register("a")
	b.start()
	b.poll("a")
	b.scan("a", "shelly-1")
	require.NoError(t, b.said("a", b.device("a"), "A4CF12AABBCC"))
	_, devices, err := b.store.ReadSession(context.Background(), b.now)
	require.NoError(t, err)
	require.NoError(t, b.store.SetUpSessionDevice(context.Background(), devices[0].ID, b.now))

	require.NoError(t, b.said("a", b.device("a"), "A4CF12DDEEFF"))
	_, states := b.read()
	assert.Equal(t, map[string]string{"shelly-1": SessionInList}, states)
}

func TestProvisioningSession_DevicesPastOneScanGetIn(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	b.start()
	b.poll("a")
	var names []string
	for i := range maxScannedDevices + 1 {
		names = append(names, fmt.Sprintf("shelly-%d", i))
	}
	b.scan("a", names...)
	b.scan("a", names...)
	_, states := b.read()
	assert.Len(t, states, maxScannedDevices+1)
}

func TestProvisioningSession_ShowsTheTemplateAsItIsNow(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	b.start()
	changed := b.template()
	changed.Name, changed.WiFi, changed.Login = "renamed", "OtherNet", true
	_, _, err := b.store.ClaimWork(context.Background(), b.actor("a"), "a", b.now, &changed)
	require.NoError(t, err)
	session, _ := b.read()
	assert.Equal(t, "renamed", session.TemplateName)
	assert.Equal(t, "OtherNet", session.WiFiName)
	assert.True(t, session.LoginSet)
}

// A poll that read the template for one session does nothing to the session that followed it.
func TestProvisioningSession_APollForAnEarlierSessionChangesNothing(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	b.start()
	earlier := b.template()
	earlier.Refusal = "made-up refusal"
	require.NoError(t, b.store.StopSession(context.Background(), b.now))
	b.start()
	_, work, err := b.store.ClaimWork(context.Background(), b.actor("a"), "a", b.now, &earlier)
	require.NoError(t, err)
	assert.Nil(t, work)
	session, _ := b.read()
	assert.NotNil(t, session.Running)
}

// A server from before sessions removes finished tasks without reading the session.
func TestProvisioningSession_ADeviceWhoseTaskIsGoneIsNotKnown(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	b.start()
	b.poll("a")
	b.scan("a", "shelly-1")
	task := b.device("a")
	require.NoError(t, b.db.GetDB().Where("task_id = ?", task.TaskID).Delete(&ProvisioningTask{}).Error)
	_, states := b.read()
	assert.Equal(t, map[string]string{"shelly-1": SessionNotKnown}, states)
}

// One network name the database refuses is left out alone.
func checkRefusedNetworkName(t *testing.T, target upgradeTarget, refused string) {
	b := newSessionBench(t, target)
	b.register("a")
	b.start()
	b.poll("a")
	if refused == "shelly-refused" { // SQLite stores any bytes, so a trigger stands in
		require.NoError(t, b.db.GetDB().Exec(`CREATE TRIGGER refuse_name BEFORE INSERT ON provisioning_session_devices
			WHEN NEW.network = 'shelly-refused' BEGIN SELECT RAISE(ABORT, 'refused'); END`).Error)
	}
	skipped, err := b.store.ReportScan(context.Background(), b.actor("a"), "a", named.ScanReport{WiFiSeen: true,
		Devices: []named.ScannedDevice{{Network: refused}, {Network: "shelly-good"}}}, b.now)
	require.NoError(t, err)
	assert.Len(t, skipped, 1)
	_, states := b.read()
	assert.Equal(t, map[string]string{"shelly-good": SessionWaiting}, states)
}

func TestProvisioningSession_ARefusedNameDoesNotBlockTheOthers(t *testing.T) {
	checkRefusedNetworkName(t, sqliteUpgradeTargets()[0], "shelly-refused")
}

func TestProvisioningSessionProviders_RefusedName(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) { checkRefusedNetworkName(t, target, "shelly-\xff") })
	}
}

func TestProvisioningSession_WaitsForOtherTasks(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	b.start()
	require.NoError(t, b.store.CreateTask(context.Background(), &ProvisioningTask{
		TaskID: "asked", Type: "discover_devices", Status: "pending", CreatedAt: b.now, UpdatedAt: b.now,
	}))
	tasks, work := b.poll("a")
	require.Len(t, tasks, 1)
	assert.Equal(t, "asked", tasks[0].TaskID)
	assert.Nil(t, work)
}

func TestProvisioningSession_AnAgentThatCannotRunItGetsNothing(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	_, _, err := b.store.RegisterAgent(context.Background(), b.actor("old"), ProvisionerAgent{
		AgentID: "old", TokenHash: b.actor("old").TokenHash, LastSeen: b.now, RegisteredAt: b.now,
		Capabilities: []string{named.CapabilityReportsDevice},
	}, 5*time.Minute)
	require.NoError(t, err)
	b.start()
	tasks, work := b.poll("old")
	assert.Empty(t, tasks)
	assert.Nil(t, work)
}

func TestProvisioningSession_AnotherAgentTakesOverOnlyFromASilentOne(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	b.register("b")
	b.start()
	b.poll("a")
	b.scan("a", "shelly-1", "shelly-2")
	first := b.device("a")

	b.now = b.now.Add(2*named.RunLimit - time.Second)
	tasks, work := b.poll("b")
	assert.Empty(t, tasks)
	assert.Nil(t, work)

	b.now = b.now.Add(time.Second)
	second := b.device("b")
	assert.Equal(t, "shelly-2", network(second), "the device in work is not handed again")
	_, states := b.read()
	assert.Equal(t, SessionNotKnown, states["shelly-1"])

	// The former holder may be alive after all: it is refused before it writes, and its task holds no password.
	assert.ErrorIs(t, b.said("a", first, "A4CF12AABBCC"), ErrTaskEnded)
	old, err := b.store.GetTask(context.Background(), first.TaskID)
	require.NoError(t, err)
	assert.NotEqual(t, sessionTemplate.Password, old.Config["password"])

	b.status("a", first, "completed") // a late result still counts
	_, states = b.read()
	assert.Equal(t, SessionDone, states["shelly-1"])
	tasks, work = b.poll("a")
	assert.Empty(t, tasks)
	assert.Nil(t, work)
}

func TestProvisioningSession_CleanUpKeepsTheLastSessionAndTheEndOfEachDevice(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	for range 2 {
		b.start()
		b.poll("a")
		b.scan("a", "shelly-1")
		b.status("a", b.device("a"), "completed")
		require.NoError(t, b.store.StopSession(context.Background(), b.now))
		b.now = b.now.Add(time.Minute)
	}
	// Nothing read the rows since their tasks ended.
	require.NoError(t, b.db.GetDB().Model(&ProvisioningSessionDevice{}).Where("1 = 1").
		Update("state", SessionSettingUp).Error)

	b.now = b.now.Add(48 * time.Hour)
	_, err := b.store.Purge(context.Background(), b.now, 24*time.Hour*365, 24*time.Hour*365, time.Hour)
	require.NoError(t, err)

	var sessions, rows int64
	require.NoError(t, b.db.GetDB().Model(&ProvisioningSession{}).Count(&sessions).Error)
	require.NoError(t, b.db.GetDB().Model(&ProvisioningSessionDevice{}).Count(&rows).Error)
	assert.EqualValues(t, 1, sessions)
	assert.EqualValues(t, 1, rows)
	_, states := b.read()
	assert.Equal(t, map[string]string{"shelly-1": SessionDone}, states, "the row took the end before the task went")
}

func checkTwoStarts(t *testing.T, target upgradeTarget) {
	b := newSessionBench(t, target)
	other := NewProvisionerStore(openServer(t, b.cfg).GetDB())
	for round := range 5 {
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, store := range []*ProvisionerStore{b.store, other} {
			wg.Go(func() { errs[i] = store.StartSession(context.Background(), sessionTemplate, false, false, b.now) })
		}
		wg.Wait()
		assert.ElementsMatch(t, []error{nil, ErrSessionRunning}, errs, "round %d", round)
		require.NoError(t, b.store.StopSession(context.Background(), b.now))
	}
}

func checkTwoPolls(t *testing.T, target upgradeTarget) {
	b := newSessionBench(t, target)
	other := NewProvisionerStore(openServer(t, b.cfg).GetDB())
	b.register("a")
	b.register("b")
	b.start()
	template := b.template()
	var mu sync.Mutex
	handed, scans := 0, 0
	var wg sync.WaitGroup
	for agent, store := range map[string]*ProvisionerStore{"a": b.store, "b": other} {
		wg.Go(func() {
			tasks, work, err := store.ClaimWork(context.Background(), b.actor(agent), agent, b.now, &template)
			assert.NoError(t, err)
			mu.Lock()
			defer mu.Unlock()
			handed += len(tasks)
			if work != nil {
				scans++
			}
		})
	}
	wg.Wait()
	assert.Equal(t, 1, scans, "one agent holds the session")
	assert.Zero(t, handed)
}

func TestProvisioningSession_TwoStarts(t *testing.T) { checkTwoStarts(t, sqliteUpgradeTargets()[0]) }

func TestProvisioningSession_TwoPolls(t *testing.T) { checkTwoPolls(t, sqliteUpgradeTargets()[0]) }

func TestProvisioningSessionProviders_TwoStarts(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) { checkTwoStarts(t, target) })
	}
}

// The holder and another agent that poll at once do not lock each other out, while the holder is handed a
// device. A transaction repeats after a deadlock, so the statements are watched for one.
func TestProvisioningSessionProviders_HolderAndAnother(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			b := newSessionBench(t, target)
			second := openServer(t, b.cfg).GetDB()
			other := NewProvisionerStore(second)
			var locked atomic.Int32
			count := func(tx *gorm.DB) {
				if provider.IsLockTimeout(tx.Error) {
					locked.Add(1)
				}
			}
			for _, db := range []*gorm.DB{b.db.GetDB(), second} {
				require.NoError(t, db.Callback().Query().After("gorm:query").Register("count_locks", count))
				require.NoError(t, db.Callback().Update().After("gorm:update").Register("count_locks", count))
				require.NoError(t, db.Callback().Create().After("gorm:create").Register("count_locks", count))
			}
			b.register("a")
			b.register("b")
			b.start()
			b.poll("a")
			b.scan("a", "shelly1-aabbcc")
			template := b.template()
			var handedOut atomic.Int32
			for round := range 20 {
				// The device waits again, and no task is left of the round before.
				require.NoError(t, b.db.GetDB().Exec("DELETE FROM provisioning_tasks").Error)
				require.NoError(t, b.db.GetDB().Exec(
					"UPDATE provisioning_session_devices SET state = ?, task_id = ''", SessionWaiting).Error)
				var wg sync.WaitGroup
				for agent, store := range map[string]*ProvisionerStore{"a": b.store, "b": other} {
					wg.Go(func() {
						tasks, _, err := store.ClaimWork(context.Background(), b.actor(agent), agent, b.now, &template)
						assert.NoError(t, err, "round %d, agent %s", round, agent)
						handedOut.Add(int32(len(tasks)))
					})
				}
				wg.Wait()
			}
			assert.EqualValues(t, 20, handedOut.Load(), "control: each round hands the device out")
			assert.Zero(t, locked.Load(), "statements that ran into a lock")
		})
	}
}

// An agent that was put back to a version that cannot run a session does not keep one to itself.
func TestProvisioningSession_AHolderThatCannotRunItIsReplaced(t *testing.T) {
	for _, only := range []string{named.CapabilityReportsDevice, named.CapabilitySession} {
		t.Run("only "+only, func(t *testing.T) {
			b := newSessionBench(t, sqliteUpgradeTargets()[0])
			b.register("a")
			b.register("b")
			b.start()
			b.poll("a")
			_, _, err := b.store.RegisterAgent(context.Background(), b.actor("a"), ProvisionerAgent{
				AgentID: "a", TokenHash: HashAgentToken("token-after-restart"), LastSeen: b.now, RegisteredAt: b.now,
				Capabilities: []string{only},
			}, 5*time.Minute)
			require.NoError(t, err)
			_, work := b.poll("b")
			assert.NotNil(t, work)
		})
	}
}

// The task may end between the read that finds it and the lock: it keeps that end.
func TestProvisioningSession_ATaskThatJustEndedIsNotMadeUnknown(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	b.start()
	b.poll("a")
	b.scan("a", "shelly1-aabbcc")
	task := b.device("a")
	ended := false
	require.NoError(t, b.db.GetDB().Callback().Query().After("gorm:query").Register("end_it", func(tx *gorm.DB) {
		if _, found := tx.Statement.Dest.(*[]uint); !found || ended || tx.Statement.Table != provisioningTasksTable {
			return
		}
		ended = true
		require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).
			Exec("UPDATE provisioning_tasks SET status = 'completed' WHERE task_id = ?", task.TaskID).Error)
	}))

	b.poll("a")

	require.True(t, ended, "control: the read was seen")
	var status string
	require.NoError(t, b.db.GetDB().Model(&ProvisioningTask{}).Where("task_id = ?", task.TaskID).
		Select("status").Scan(&status).Error)
	assert.Equal(t, "completed", status)
}

// A setup nobody can end is not known after twice the run limit, however the session stands.
func TestProvisioningSession_ASetupNobodyCanEndIsNotKnown(t *testing.T) {
	const early = 2*named.RunLimit - time.Second
	for name, tc := range map[string]struct {
		wait time.Duration
		stop bool
	}{
		"running": {wait: 2 * named.RunLimit},
		"stopped": {wait: 2 * named.RunLimit, stop: true},
		"over":    {wait: sessionIdleLimit + time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			b := newSessionBench(t, sqliteUpgradeTargets()[0])
			task := b.inWork()
			if tc.stop {
				require.NoError(t, b.store.StopSession(context.Background(), b.now))
			}
			b.now = b.now.Add(early)
			_, states := b.read()
			require.Equal(t, SessionSettingUp, states["shelly-1"], "control: a second before")

			b.now = b.now.Add(tc.wait - early)
			_, states = b.read()

			assert.Equal(t, SessionNotKnown, states["shelly-1"])
			b.endedWithoutPassword(task)
			b.status("a", task, "completed") // a late result still counts
			_, states = b.read()
			assert.Equal(t, SessionDone, states["shelly-1"])
		})
	}
}

// inWork is a session with one device in work.
func (b *sessionBench) inWork() ProvisioningTask {
	b.t.Helper()
	b.register("a")
	b.start()
	b.poll("a")
	b.scan("a", "shelly-1")
	return b.device("a")
}

func (b *sessionBench) endedWithoutPassword(task ProvisioningTask) {
	b.t.Helper()
	got, err := b.store.GetTask(context.Background(), task.TaskID)
	require.NoError(b.t, err)
	assert.Equal(b.t, "failed", got.Status)
	assert.NotEqual(b.t, sessionTemplate.Password, got.Config["password"])
}

// The server's timer ends such a setup too, with nobody reading the session, and several servers may do it at once.
func checkCleanUpEndsASetup(t *testing.T, target upgradeTarget) {
	b := newSessionBench(t, target)
	other := NewProvisionerStore(openServer(t, b.cfg).GetDB())
	task := b.inWork()
	require.NoError(t, b.store.StopSession(context.Background(), b.now))
	b.now = b.now.Add(2 * named.RunLimit)

	var wg sync.WaitGroup
	for _, store := range []*ProvisionerStore{b.store, other} {
		wg.Go(func() { assert.NoError(t, store.SettleSessions(context.Background(), b.now)) })
	}
	wg.Wait()

	b.endedWithoutPassword(task)
	var states []string
	require.NoError(t, b.db.GetDB().Model(&ProvisioningSessionDevice{}).Pluck("state", &states).Error)
	assert.Equal(t, []string{SessionNotKnown}, states)
}

func TestProvisioningSession_TheCleanUpEndsASetupNobodyCanEnd(t *testing.T) {
	checkCleanUpEndsASetup(t, sqliteUpgradeTargets()[0])
}

func TestProvisioningSessionProviders_TheCleanUpEndsASetupNobodyCanEnd(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) { checkCleanUpEndsASetup(t, target) })
	}
}

// Set back to pending, the task would run outside its session: after a stop, and without the look in the list.
func TestProvisioningSession_ATaskOfASessionIsNotSetBackToPending(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	task := b.inWork()

	_, err := b.store.UpdateTaskStatus(context.Background(), ProvisionerActor{Privileged: true}, task.TaskID,
		"pending", nil, b.now)

	assert.ErrorIs(t, err, ErrSessionTask)
	got, err := b.store.GetTask(context.Background(), task.TaskID)
	require.NoError(t, err)
	assert.Equal(t, "assigned", got.Status)
}

// The agent reports a failure after the list ended the setup: the task keeps why.
func TestProvisioningSession_AListedDeviceKeepsItsReason(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	require.NoError(t, b.db.AddDevice(&Device{Name: "Porch", Type: "SHSW-1", IP: "192.0.2.10", MAC: "A4CF12AABBCC"}))
	task := b.inWork()
	require.NoError(t, b.said("a", task, "A4CF12AABBCC"))

	_, err := b.store.UpdateTaskStatus(context.Background(), b.actor("a"), task.TaskID, "failed",
		map[string]interface{}{"_error": "the agent's words"}, b.now)

	require.NoError(t, err)
	got, err := b.store.GetTask(context.Background(), task.TaskID)
	require.NoError(t, err)
	assert.Equal(t, "failed", got.Status)
	assert.Equal(t, alreadyInList, got.Config["_error"])
}

// What the former holder's scans said does not stay on the session.
func TestProvisioningSession_ATakeoverDropsTheFormerScanWarning(t *testing.T) {
	for name, report := range map[string]named.ScanReport{
		"a card problem":  {Failure: "made-up card problem"},
		"a missing Wi-Fi": {},
	} {
		t.Run(name, func(t *testing.T) {
			b := newSessionBench(t, sqliteUpgradeTargets()[0])
			b.register("a")
			b.register("b")
			b.start()
			b.poll("a")
			_, err := b.store.ReportScan(context.Background(), b.actor("a"), "a", report, b.now)
			require.NoError(t, err)

			b.now = b.now.Add(2 * named.RunLimit)
			b.poll("b")

			session, _ := b.read()
			require.Equal(t, "b", session.AgentID, "control: the other agent took over")
			assert.Empty(t, session.ScanProblem)
			assert.Zero(t, session.WiFiMissed)
		})
	}
}

// Each name tried costs a savepoint in the transaction that holds the agent's row.
func TestProvisioningSession_AReportTriesABoundedNumberOfNames(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	b.start()
	b.poll("a")
	require.NoError(t, b.db.GetDB().Exec(`CREATE TRIGGER refuse_name BEFORE INSERT ON provisioning_session_devices
		WHEN NEW.network LIKE 'no-%' BEGIN SELECT RAISE(ABORT, 'refused'); END`).Error)
	var report named.ScanReport
	for i := range 4 * maxScannedDevices {
		report.Devices = append(report.Devices, named.ScannedDevice{Network: fmt.Sprintf("no-%d", i)})
	}
	report.Devices = append(report.Devices, named.ScannedDevice{Network: "shelly-past-the-bound"})
	skipped, err := b.store.ReportScan(context.Background(), b.actor("a"), "a", report, b.now)
	require.NoError(t, err)
	assert.Len(t, skipped, 4*maxScannedDevices)
	_, states := b.read()
	assert.Empty(t, states)
}

func TestProvisioningSession_RefusedNamesDoNotUseUpAScan(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	b.start()
	b.poll("a")
	require.NoError(t, b.db.GetDB().Exec(`CREATE TRIGGER refuse_name BEFORE INSERT ON provisioning_session_devices
		WHEN NEW.network LIKE 'no-%' BEGIN SELECT RAISE(ABORT, 'refused'); END`).Error)
	var report named.ScanReport
	for i := range maxScannedDevices {
		report.Devices = append(report.Devices, named.ScannedDevice{Network: fmt.Sprintf("no-%d", i)})
	}
	report.Devices = append(report.Devices, named.ScannedDevice{Network: "shelly-good"})
	_, err := b.store.ReportScan(context.Background(), b.actor("a"), "a", report, b.now)
	require.NoError(t, err)
	_, states := b.read()
	assert.Equal(t, map[string]string{"shelly-good": SessionWaiting}, states)
}

// A scan that failed says nothing of the Wi-Fi, so the scans without it before and after are not in a row.
func TestProvisioningSession_AFailedScanStartsTheWiFiCountAgain(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	b.start()
	b.poll("a")
	for _, report := range []named.ScanReport{{}, {}, {Failure: "made-up card problem"}} {
		_, err := b.store.ReportScan(context.Background(), b.actor("a"), "a", report, b.now)
		require.NoError(t, err)
	}
	session, _ := b.read()
	assert.Zero(t, session.WiFiMissed)
}

func TestProvisioningSessionProviders_TwoPolls(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) { checkTwoPolls(t, target) })
	}
}

// A task somebody set to running ends with its agent like any task under way, and loses its password.
func checkARunningTaskEnds(t *testing.T, target upgradeTarget) {
	for name, end := range map[string]func(*sessionBench){
		"time rule":       func(b *sessionBench) { b.now = b.now.Add(2 * named.RunLimit); b.read() },
		"restarted agent": func(b *sessionBench) { b.poll("a") },
	} {
		t.Run(name, func(t *testing.T) {
			b := newSessionBench(t, target)
			task := b.inWork()
			b.status("a", task, "running")

			end(b)

			b.endedWithoutPassword(task)
		})
	}
}

// What the time rule ends is not activity: the session ends 30 minutes after the last thing that happened.
func checkATimeRuleEndIsNoActivity(t *testing.T, target upgradeTarget) {
	b := newSessionBench(t, target)
	b.inWork()
	b.now = b.now.Add(2 * named.RunLimit)
	_, states := b.read()
	require.Equal(t, SessionNotKnown, states["shelly-1"], "control: the rule ended it")

	b.now = b.now.Add(sessionIdleLimit - 2*named.RunLimit)
	session, _ := b.read()

	assert.Nil(t, session.Running)
}

// A real result that replaces "not known" is news: it counts from the time it came.
// The late result is one the agent reports: a success, or its own "not known", which reads like the one of the
// time rule and is news all the same.
func checkALateRealResultIsActivity(t *testing.T, target upgradeTarget, status string, report map[string]interface{},
	want string,
) {
	b := newSessionBench(t, target)
	task := b.inWork()
	b.now = b.now.Add(2 * named.RunLimit)
	b.read()
	b.now = b.now.Add(15 * time.Minute)
	_, err := b.store.UpdateTaskStatus(context.Background(), b.actor("a"), task.TaskID, status, report, b.now)
	require.NoError(t, err)
	b.read()

	b.now = b.now.Add(sessionIdleLimit - time.Second)
	session, states := b.read()
	assert.NotNil(t, session.Running)
	assert.Equal(t, want, states["shelly-1"])
}

func checkALateSuccessAndNotKnownAreActivity(t *testing.T, target upgradeTarget) {
	t.Run("success", func(t *testing.T) { checkALateRealResultIsActivity(t, target, "completed", nil, SessionDone) })
	t.Run("not known", func(t *testing.T) {
		report := map[string]interface{}{"_result": named.NotKnownResult(), "_error": "no answer to the Wi-Fi write"}
		checkALateRealResultIsActivity(t, target, "failed", report, SessionNotKnown)
	})
}

// A result an agent sends again keeps the time of the first one; another result takes the present time.
func checkAResultSentAgainKeepsItsTime(t *testing.T, target upgradeTarget) {
	b := newSessionBench(t, target)
	task := b.inWork()
	send := func(message string) time.Time {
		t.Helper()
		_, err := b.store.UpdateTaskStatus(context.Background(), b.actor("a"), task.TaskID, "completed",
			map[string]interface{}{"_result": map[string]interface{}{"message": message}}, b.now)
		require.NoError(t, err)
		got, err := b.store.GetTask(context.Background(), task.TaskID)
		require.NoError(t, err)
		return got.UpdatedAt
	}
	first := b.now
	send("sent")

	b.now = b.now.Add(5 * time.Minute)
	assert.WithinDuration(t, first, send("sent"), time.Second, "the same result")
	assert.WithinDuration(t, b.now, send("other"), time.Second, "another result")
}

func TestProvisioningSession_ATaskSetToRunningEndsToo(t *testing.T) {
	checkARunningTaskEnds(t, sqliteUpgradeTargets()[0])
}

func TestProvisioningSession_ATimeRuleEndIsNoActivity(t *testing.T) {
	checkATimeRuleEndIsNoActivity(t, sqliteUpgradeTargets()[0])
}

func TestProvisioningSession_ALateRealResultIsActivity(t *testing.T) {
	checkALateSuccessAndNotKnownAreActivity(t, sqliteUpgradeTargets()[0])
}

func TestProvisioningSession_AResultSentAgainKeepsItsTime(t *testing.T) {
	checkAResultSentAgainKeepsItsTime(t, sqliteUpgradeTargets()[0])
}

func TestProvisioningSessionProviders_Ends(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		// Each check is a test of its own: one server has one test database, dropped when the test ends.
		t.Run(target.name, func(t *testing.T) {
			t.Run("running task", func(t *testing.T) { checkARunningTaskEnds(t, target) })
			t.Run("time rule activity", func(t *testing.T) { checkATimeRuleEndIsNoActivity(t, target) })
			t.Run("late result", func(t *testing.T) { checkALateSuccessAndNotKnownAreActivity(t, target) })
			t.Run("result sent again", func(t *testing.T) { checkAResultSentAgainKeepsItsTime(t, target) })
		})
	}
}

// After a scan the agent waits longer than after a device, so its requests stay under the server's limit.
func TestProvisioningSession_AnAgentScansLessOftenThanItSetsUp(t *testing.T) {
	b := newSessionBench(t, sqliteUpgradeTargets()[0])
	b.register("a")
	b.start()
	_, work := b.poll("a")
	require.True(t, work.Scan)
	assert.Equal(t, 15, work.PollAfterSeconds)
	b.scan("a", "shelly-1")
	_, work = b.poll("a")
	require.False(t, work.Scan)
	assert.Equal(t, 5, work.PollAfterSeconds)
}

// A database from before the step gets the two tables.
func checkProvisioningSessionStep(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			var before []upgradeStep
			for _, step := range upgradeSteps() {
				if step.number < 10 {
					before = append(before, step)
				}
			}
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), before, time.Minute))
			// Step 1 builds the current models, so the tables of this step are taken away again.
			require.NoError(t, openTarget(t, cfg).Migrator().DropTable(&ProvisioningSessionDevice{}, &ProvisioningSession{}))

			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))

			assertEveryStepRecordedOnce(t, cfg)
			db := openTarget(t, cfg)
			assert.True(t, db.Migrator().HasTable(&ProvisioningSession{}))
			assert.True(t, db.Migrator().HasTable(&ProvisioningSessionDevice{}))
			assert.True(t, db.Migrator().HasIndex(&ProvisioningSessionDevice{}, "idx_session_network"))
		})
	}
}

func TestUpgrade_ProvisioningSessionStep(t *testing.T) {
	checkProvisioningSessionStep(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_ProvisioningSessionStep(t *testing.T) {
	checkProvisioningSessionStep(t, serverUpgradeTargets())
}
