package configuration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/shelly"
	"github.com/ginsys/shelly-manager/internal/shelly/gen1"
	"github.com/ginsys/shelly-manager/internal/shelly/gen2"
)

// simDevice is a made-up first generation device on 127.0.0.1. It counts what it is asked.
type simDevice struct {
	mu       sync.Mutex
	mac      string
	settings string
	actions  string
	asked    map[string]int
	server   *httptest.Server
}

func newSimDevice(t *testing.T, mac, settings string) *simDevice {
	t.Helper()
	d := &simDevice{mac: mac, settings: settings, asked: map[string]int{}}
	d.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.asked[r.URL.Path]++
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/shelly":
			_, _ = fmt.Fprintf(w, `{"type":"SHSW-1","mac":%q,"auth":false,"fw":"1.14.0"}`, strings.ReplaceAll(d.mac, ":", ""))
		case "/settings":
			_, _ = fmt.Fprint(w, d.settings)
		case "/settings/actions":
			_, _ = fmt.Fprint(w, d.actions)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(d.server.Close)
	return d
}

func (d *simDevice) count(path string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.asked[path]
}

// simFleet is a scheduler over the scheduler fixture's devices, each with a simulated device of its
// own behind the address, read through the scheduler's own client builder.
type simFleet struct {
	*schedFixture
	repo *mockRepository
	sims map[uint]*simDevice
}

// newSimFleet: device 1 is in sync, 2 is drifted, 3 does not answer, 4 has no saved settings.
func newSimFleet(t *testing.T) *simFleet {
	t.Helper()
	fx := newSchedFixture(t)
	fleet := &simFleet{schedFixture: fx, repo: fx.svc.ConfigurationSvc.repo.(*mockRepository), sims: map[uint]*simDevice{}}
	createTestDevice(t, fx.db, 4, "Attic light", "SHSW-1")
	fleet.repo.devices[4] = &ServiceDevice{ID: 4, MAC: driftTestMAC}

	for id, live := range map[uint]string{1: "tv-office", 2: "desk-old", 3: "tv-office", 4: "attic"} {
		mac := fmt.Sprintf("02:00:00:00:00:0%d", id)
		sim := newSimDevice(t, mac, fmt.Sprintf(`{"name":%q}`, live))
		fleet.sims[id] = sim
		fleet.repo.devices[id].MAC = mac
		require.NoError(t, fx.db.Exec("UPDATE devices SET ip = ?, mac = ?, settings = ? WHERE id = ?",
			strings.TrimPrefix(sim.server.URL, "http://"), mac, `{"gen":1}`, id).Error)
	}

	silent := new(mockShellyClient)
	silent.On("GetInfo", mock.Anything).Return(nil, fmt.Errorf("asking: %w", context.DeadlineExceeded))
	silent.On("GetGeneration").Return(1).Maybe()
	silent.On("GetIP").Return("127.0.0.1").Maybe()
	fx.s = NewScheduler(fx.db, fx.svc, fx.svc.logger)
	builder := fx.s.clientFor
	fx.s.clientFor = func(id uint) (shelly.Client, error) {
		if id == 3 {
			return silent, nil
		}
		return builder(id)
	}
	return fleet
}

// run makes one run of a schedule over ids and gives its row.
func (f *simFleet) run(ids ...uint) DriftDetectionRun {
	f.t.Helper()
	// The check reads every device there is: the case has these.
	require.NoError(f.t, f.db.Exec("DELETE FROM devices WHERE id NOT IN ?", ids).Error)
	next := at(0)
	schedule := f.add("*/5 * * * *", &next, "")
	f.s.tick(context.Background(), at(0))
	runs := f.runs(schedule)
	require.Len(f.t, runs, 1)
	require.Equal(f.t, DriftRunCompleted, runs[0].Status, runs[0].Error)
	return runs[0]
}

// storedResults are the device results of a run as stored, by device.
func storedResults(t *testing.T, run DriftDetectionRun) map[uint]map[string]any {
	t.Helper()
	var doc struct {
		Results []map[string]any `json:"results"`
	}
	require.NoError(t, json.Unmarshal(run.Results, &doc))
	byID := map[uint]map[string]any{}
	for _, r := range doc.Results {
		byID[uint(r["device_id"].(float64))] = r
	}
	return byID
}

func TestDriftRunResult_TheListSaysWhatEachRunFound(t *testing.T) {
	fleet := newSimFleet(t)
	run := fleet.run(1, 2, 3, 4)

	listed, err := fleet.svc.ListDriftScheduleRuns(run.ScheduleID, 20)
	require.NoError(t, err)
	raw, err := json.Marshal(listed)
	require.NoError(t, err)
	var got []map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))

	require.Len(t, got, 1)
	assert.Equal(t, map[string]any{
		"total": 4.0, "in_sync": 1.0, "drifted": 1.0, "errors": 1.0, "no_settings": 1.0, "left_out": 0.0,
	}, got[0]["counts"])
	assert.NotContains(t, got[0], "results")
}

func TestDriftRunResult_AFailedDeviceCarriesTheCodeOfItsError(t *testing.T) {
	cases := []struct {
		name  string
		err   error
		login bool
		want  string
	}{
		{"no answer", fmt.Errorf("asking: %w", context.DeadlineExceeded), false, "no_answer"},
		{"a login is asked for and none is saved", shelly.ErrAuthRequired, false, "login_needed"},
		{"the saved login is refused", shelly.ErrAuthFailed, true, "stored_login_refused"},
		{"anything else", errors.New("the device said something odd"), false, "read_failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fx := newSchedFixture(t)
			client := new(mockShellyClient)
			client.On("GetInfo", mock.Anything).Return(nil, c.err)
			client.On("GetGeneration").Return(1).Maybe()
			client.On("GetIP").Return("127.0.0.1").Maybe()
			fx.clients[1] = client
			if c.login {
				require.NoError(t, fx.db.Exec("UPDATE devices SET settings = ? WHERE id = 1",
					`{"gen":1,"auth_user":"admin","auth_pass":"made-up"}`).Error)
			}
			next := at(0)
			id := fx.add("*/5 * * * *", &next, "", 1)

			fx.s.tick(context.Background(), at(0))

			assert.Equal(t, c.want, storedResults(t, fx.runs(id)[0])[1]["reason"])
		})
	}
}

func TestDriftRunResult_AnotherDeviceAndARemovedOneHaveTheirOwnCodes(t *testing.T) {
	fx := newSchedFixture(t)
	fx.clients[1] = driftClient("tv-office", "02:00:00:00:00:99")
	next := at(0)
	id := fx.add("*/5 * * * *", &next, "")
	// The record of device 3 goes between the run's list of devices and its check.
	clientFor := fx.s.clientFor
	fx.s.clientFor = func(device uint) (shelly.Client, error) {
		require.NoError(t, fx.db.Exec("DELETE FROM devices WHERE id = 3").Error)
		return clientFor(device)
	}

	fx.s.tick(context.Background(), at(0))

	results := storedResults(t, fx.runs(id)[0])
	assert.Equal(t, "other_device", results[1]["reason"])
	assert.Equal(t, "device_removed", results[3]["reason"])
	// The record can also go between the run's own read of it and the comparison.
	_, err := fx.svc.DetectDriftContext(context.Background(), 9, fx.clients[1])
	assert.Equal(t, FailureDeviceRemoved, failureReason(err, ""))
}

func TestDriftRunResult_ADeviceWithoutAnAddressSaysSo(t *testing.T) {
	fx := newSchedFixture(t)
	require.NoError(t, fx.db.Exec("UPDATE devices SET ip = NULL WHERE id = 1").Error)
	// The client builder of a running server, for this device alone: the others have addresses.
	fake := fx.s.clientFor
	fx.s.clientFor = func(device uint) (shelly.Client, error) {
		if device == 1 {
			return fx.svc.createClientForDevice(device)
		}
		return fake(device)
	}
	next := at(0)
	id := fx.add("*/5 * * * *", &next, "")

	fx.s.tick(context.Background(), at(0))

	assert.Equal(t, "no_address", storedResults(t, fx.runs(id)[0])[1]["reason"])
}

// lockedRepository is a configuration store whose read of a device fails.
type lockedRepository struct{ *mockRepository }

func (lockedRepository) GetDevice(uint) (*ServiceDevice, error) {
	return nil, errors.New("database is locked")
}

func TestDriftRunResult_AFailedReadOfTheRecordDoesNotSayItWasRemoved(t *testing.T) {
	fx := newSchedFixture(t)
	fx.svc.ConfigurationSvc.repo = lockedRepository{fx.svc.ConfigurationSvc.repo.(*mockRepository)}

	_, err := fx.svc.DetectDriftContext(context.Background(), 1, driftClient("tv-office", driftTestMAC))

	require.Error(t, err)
	assert.Equal(t, FailureReadFailed, failureReason(err, ""))
}

func TestMaskDifference_HidesALoginInFrontOfTheBrokerAddress(t *testing.T) {
	for name, d := range map[string]ConfigDifference{
		"the server": {Path: "mqtt.server", Expected: "someone:made-up@broker.lan:1883", Actual: "other@broker.lan"},
		"the whole section": {Path: "mqtt", Expected: map[string]any{"enable": true,
			"server": "someone:made-up@broker.lan:1883"}},
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := json.Marshal(MaskDifference(d))
			require.NoError(t, err)
			assert.NotContains(t, string(raw), "someone")
			assert.NotContains(t, string(raw), "other@")
			assert.Contains(t, string(raw), "broker.lan", "the address stays")
		})
	}
}

func TestDriftRunResult_AScheduledRunStoresWhatItReadFromOneRead(t *testing.T) {
	fleet := newSimFleet(t)
	notified := map[uint]int{}
	fleet.svc.SetDriftNotifier(func(_ context.Context, id uint, _ string, _ int) { notified[id]++ })
	old := time.Now().Add(-time.Hour)
	require.NoError(t, fleet.db.Create(&DeviceConfig{DeviceID: 1, Config: json.RawMessage(`{"name":"as-before"}`),
		LastSynced: &old, SyncStatus: "synced"}).Error)
	before := time.Now()

	fleet.run(1, 2, 3, 4)

	for id, name := range map[uint]string{1: "tv-office", 2: "desk-old"} {
		var kept DeviceConfig
		require.NoError(t, fleet.db.Where("device_id = ?", id).First(&kept).Error, "device %d", id)
		assert.Contains(t, string(kept.Config), name)
		assert.Equal(t, "synced", kept.SyncStatus)
		assert.True(t, kept.LastSynced.After(before), "the reading is the one of this run")
		assert.Equal(t, 1, fleet.sims[id].count("/shelly"), "device %d", id)
		assert.Equal(t, 1, fleet.sims[id].count("/settings"), "device %d", id)
	}
	// What the device list and the differences page compare.
	found, _, err := fleet.svc.KeptDifferences([]ListedDevice{{ID: 2, Type: "SHPLG-S", Settings: `{"gen":1}`,
		DesiredConfig: desiredNamed(t, "tv-office")}})
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Equal(t, 1, found[0].Differs)
	assert.Equal(t, map[uint]int{2: 1}, notified)
	var stored int64
	require.NoError(t, fleet.db.Model(&DeviceConfig{}).Where("device_id IN ?", []uint{3, 4}).Count(&stored).Error)
	assert.Zero(t, stored, "a device that did not answer or was not checked keeps no reading")
}

// The comparison tells what a device can do by the methods of its client, so reading once hides none.
func TestDriftRunResult_ReadingOnceKeepsWhatTheClientCanDo(t *testing.T) {
	_, ok := readOnce(gen1.NewClient("127.0.0.1:1")).(ActionSettingsClient)
	assert.True(t, ok, "a first generation device has actions")
	_, ok = readOnce(gen2.NewClient("127.0.0.1:1")).(Gen2ConfigClient)
	assert.True(t, ok, "a second generation device is set by its own calls")
}

// The path of a difference counts channels by their place in the saved settings, not by number.
func TestDriftRunResult_ADifferenceOfAChannelKeepsItsNumber(t *testing.T) {
	fleet := newSimFleet(t)
	fleet.sims[1].settings = `{"name":"tv-office","relays":[{"name":"one"},{"name":"two as it was"}]}`
	fleet.repo.devices[1].DesiredConfig = `{"relay":{"relays":[{"id":1,"name":"two"}]}}`
	run := fleet.run(1)

	detail, err := fleet.svc.GetDriftScheduleRun(run.ScheduleID, run.ID)

	require.NoError(t, err)
	require.Len(t, detail.Drifted, 1)
	require.Len(t, detail.Drifted[0].Lines, 1)
	line := detail.Drifted[0].Lines[0]
	assert.Equal(t, "relay.relays.0.name", line.Path)
	require.NotNil(t, line.Item, "the line belongs to a channel")
	assert.Equal(t, 1, *line.Item)
	assert.Equal(t, "two", line.Set)
	assert.Equal(t, "two as it was", line.Device)
}

// A Shelly 2.5 keeps the model-wide limit on each relay, so the comparison has a relay that the saved
// list does not name.
func TestDriftRunResult_ARelayThatOnlyTheComparisonAddsKeepsItsNumber(t *testing.T) {
	fleet := newSimFleet(t)
	require.NoError(t, fleet.db.Exec("UPDATE devices SET type = 'SHSW-25' WHERE id = 1").Error)
	fleet.sims[1].settings = `{"mode":"relay","relays":[{"max_power":500},{"max_power":1000}]}`
	fleet.repo.devices[1].DesiredConfig = `{"relay":{"relays":[{"id":1}]},"power_metering":{"max_power":1000}}`
	run := fleet.run(1)

	detail, err := fleet.svc.GetDriftScheduleRun(run.ScheduleID, run.ID)

	require.NoError(t, err)
	require.Len(t, detail.Drifted, 1)
	require.Len(t, detail.Drifted[0].Lines, 1)
	line := detail.Drifted[0].Lines[0]
	assert.Equal(t, "relay.relays.1.max_power", line.Path)
	require.NotNil(t, line.Item, "the line belongs to a relay")
	assert.Equal(t, 0, *line.Item)
}

// The answer holds no action address, only the mask on each side that has one.
func TestDriftRunResult_AnActionAddressStandsOnTheSideThatHasIt(t *testing.T) {
	lines := runLines(DriftResult{Drift: &ConfigDrift{Differences: []ConfigDifference{
		{Path: "actions.0.secret_urls.0", Actual: "http://device.lan/on"},
		{Path: "actions.0.secret_urls.1", Expected: "http://saved.lan/on"},
		{Path: "actions.0.secret_urls.2", Expected: "http://saved.lan/off", Actual: "http://device.lan/off"},
		{Path: "actions.0.secret_urls.3", Expected: "http://saved.lan/on", Actual: ""},
		{Path: "actions.0.secret_urls.4", Expected: "", Actual: "http://device.lan/on"},
		{Path: "actions.0.secret_urls.5", Actual: ""},
	}}}).Lines

	require.Len(t, lines, 6)
	for i, want := range []struct{ set, device any }{
		{nil, "********"}, {"********", nil}, {"********", "********"},
		{"********", ""}, {"", "********"}, {nil, ""},
	} {
		assert.True(t, lines[i].Secret, lines[i].Path)
		assert.Equal(t, want.set, lines[i].Set, lines[i].Path)
		assert.Equal(t, want.device, lines[i].Device, lines[i].Path)
	}
}

// A running run has no result and a damaged one cannot be read: both stay in the list.
func listsRunsWithoutAReadableResult(t *testing.T, svc *Service, db *gorm.DB) {
	t.Helper()
	sc := DriftDetectionSchedule{Name: "nightly", CronSpec: "*/5 * * * *"}
	require.NoError(t, db.Create(&sc).Error)
	result, err := json.Marshal(BulkDriftResult{Total: 1, InSync: 1})
	require.NoError(t, err)
	add := func(status string, results json.RawMessage) uint {
		run := DriftDetectionRun{ScheduleID: sc.ID, Status: status, StartedAt: at(0), Results: results}
		require.NoError(t, db.Create(&run).Error)
		return run.ID
	}
	finished := add("completed", result)
	running := add(DriftRunRunning, nil)
	damaged := add("completed", result)
	require.NoError(t, db.Model(&DriftDetectionRun{}).Where("id = ?", damaged).
		UpdateColumn("results", gorm.Expr("?", "{damaged")).Error)

	runs, err := svc.ListDriftScheduleRuns(sc.ID, 10)

	require.NoError(t, err)
	counted := map[uint]bool{}
	for _, run := range runs {
		counted[run.ID] = run.Counts != nil
	}
	assert.Equal(t, map[uint]bool{finished: true, running: false, damaged: false}, counted)
}

func TestDriftRunResult_ARunWithoutAReadableResultLeavesTheListReadable(t *testing.T) {
	fx := newSchedFixture(t)
	listsRunsWithoutAReadableResult(t, fx.svc, fx.db)
}

// Named for the database job of the CI, which has the two database servers.
func TestDriftSchedulerProviders_ARunWithoutAReadableResultLeavesTheListReadable(t *testing.T) {
	for _, srv := range lockServers(t) {
		t.Run(srv.name, func(t *testing.T) {
			s, _, db := openSchedulerReplicas(t, srv)
			listsRunsWithoutAReadableResult(t, s.svc, db)
		})
	}
}

func TestDriftRunResult_AReadingThatCannotBeStoredDoesNotFailTheCheck(t *testing.T) {
	fleet := newSimFleet(t)
	tried := 0
	require.NoError(t, fleet.db.Callback().Create().Before("gorm:create").Register("test:no-reading", func(tx *gorm.DB) {
		if tx.Statement.Table == "device_configs" {
			tried++
			_ = tx.AddError(errors.New("the disk is full"))
		}
	}))

	results := storedResults(t, fleet.run(1, 2))

	assert.Equal(t, 2, tried, "the run tries to store what it read")
	assert.Equal(t, "synced", results[1]["status"])
	assert.Equal(t, "drift", results[2]["status"])
}
