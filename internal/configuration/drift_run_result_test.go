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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/shelly"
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
	next := at(0)
	schedule := f.add("*/5 * * * *", &next, "", ids...)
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
		"total": 4.0, "in_sync": 1.0, "drifted": 1.0, "errors": 1.0, "no_settings": 1.0, "time_limit": 0.0,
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
	id := fx.add("*/5 * * * *", &next, "", 1, 9) // 9 is no stored device

	fx.s.tick(context.Background(), at(0))

	results := storedResults(t, fx.runs(id)[0])
	assert.Equal(t, "other_device", results[1]["reason"])
	assert.Equal(t, "device_removed", results[9]["reason"])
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
