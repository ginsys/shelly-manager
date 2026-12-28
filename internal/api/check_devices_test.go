package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/netguard"
	"github.com/ginsys/shelly-manager/internal/testutil"
	"github.com/ginsys/shelly-manager/internal/testutil/dialguard"
)

// ginsys/shelly-manager#1112: "Check all devices" reads every device once and writes to none.

// readOnlyDevice is a Shelly on this computer that answers reads and nothing else: a request that
// could change a device fails the test. during runs while the settings are read.
func readOnlyDevice(t *testing.T, gen int, mac, name string, during ...func()) string {
	t.Helper()
	reading := func() {
		for _, fn := range during {
			fn()
		}
	}
	return standIn(t, func(w http.ResponseWriter, r *http.Request) {
		if gen == 1 {
			switch {
			case r.Method != http.MethodGet || r.URL.RawQuery != "":
				t.Errorf("not a read: %s %s", r.Method, r.URL)
			case r.URL.Path == "/shelly":
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "SHPLG-S", "mac": mac, "auth": false, "fw": "1.14.0"})
			case r.URL.Path == "/settings":
				reading()
				_ = json.NewEncoder(w).Encode(map[string]any{"name": name})
			default:
				t.Errorf("unexpected read: %s", r.URL)
			}
			return
		}
		var call struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&call)
		var result map[string]any
		switch call.Method {
		case "Shelly.GetDeviceInfo":
			result = map[string]any{"id": "shellyplus1-" + mac, "mac": mac, "gen": 2, "model": "SNSW-001X16EU", "ver": "1.4.0"}
		case "Shelly.GetConfig":
			reading()
			result = map[string]any{"sys": map[string]any{"device": map[string]any{"name": name}}}
		default:
			t.Errorf("not a read: %s %s %q", r.Method, r.URL, call.Method)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "result": result})
	})
}

// failingDial makes a dial to each of the addresses end as the given failure, without waiting for
// one. Every other dial goes through the dial guard.
func failingDial(t *testing.T, failures map[string]error) {
	t.Helper()
	netguard.Set(func(ctx context.Context, network, addr string) (net.Conn, error) {
		if err, ok := failures[addr]; ok {
			return nil, &net.OpError{Op: "dial", Net: network, Err: err}
		}
		return dialguard.Dial(ctx, network, addr)
	})
	t.Cleanup(func() { netguard.Set(dialguard.Dial) })
}

var (
	silentDial      = os.ErrDeadlineExceeded
	unreachableDial = os.NewSyscallError("connect", syscall.EHOSTUNREACH)
)

type checkedDevice struct {
	ID            uint            `json:"id"`
	LastSeen      time.Time       `json:"last_seen"`
	SettingsCheck json.RawMessage `json:"settings_check"`
	CheckFailed   *struct {
		At     time.Time `json:"at"`
		Reason string    `json:"reason"`
	} `json:"check_failed"`
}

func listed(t *testing.T, handler *Handler) map[uint]checkedDevice {
	t.Helper()
	w := serve(handler.GetDevices, "GET", "/api/v1/devices", "", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Data struct {
			Devices []checkedDevice `json:"devices"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	devices := map[uint]checkedDevice{}
	for _, device := range body.Data.Devices {
		devices[device.ID] = device
	}
	return devices
}

// failedReason is the reason of a listed device's check_failed, or "".
func failedReason(device checkedDevice) string {
	if device.CheckFailed == nil {
		return ""
	}
	return device.CheckFailed.Reason
}

type startAnswer struct {
	AlreadyRunning bool   `json:"already_running"`
	Message        string `json:"message"`
}

func start(t *testing.T, route http.HandlerFunc, path string) startAnswer {
	t.Helper()
	w := serve(route, "POST", path, "", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Data startAnswer `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	return body.Data
}

// checkAll presses "Check all devices" and waits for the check to end.
func checkAll(t *testing.T, handler *Handler) {
	t.Helper()
	require.False(t, start(t, handler.CheckDevicesHandler, "/api/v1/devices/check").AlreadyRunning)
	handler.WaitBackground()
}

func runState(t *testing.T, handler *Handler) deviceSearchState {
	t.Helper()
	w := serve(handler.GetDeviceSearch, "GET", "/api/v1/discover", "", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Data deviceSearchState `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	return body.Data
}

// checkHandler is a handler on an empty database whose dial failures are the given ones.
func checkHandler(t *testing.T) (*Handler, *database.Manager) {
	t.Helper()
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	handler := exportHandler(t, db)
	t.Cleanup(handler.WaitBackground)
	return handler, db
}

// gen2At stores a Gen2 device at address.
func gen2At(t *testing.T, db *database.Manager, address, mac string) *database.Device {
	t.Helper()
	device := deviceAt(t, db, address, mac)
	require.NoError(t, db.GetDB().Exec("UPDATE devices SET settings = ? WHERE id = ?", `{"gen":2}`, device.ID).Error)
	return device
}

func TestCheckDevices_TheListSaysWhatEachDeviceAnswered(t *testing.T) {
	handler, db := checkHandler(t)
	agrees := deviceAt(t, db, readOnlyDevice(t, 1, "020000000021", "bulk-name"), "02:00:00:00:00:21")
	differs := gen2At(t, db, readOnlyDevice(t, 2, "020000000022", "another-name"), "02:00:00:00:00:22")
	drifted := deviceAt(t, db, "127.0.0.1:2", "02:00:00:00:00:23")
	notSent := gen2At(t, db, "127.0.0.1:3", "02:00:00:00:00:24")
	bare := deviceAt(t, db, "127.0.0.1:4", "02:00:00:00:00:25")
	failingDial(t, map[string]error{
		"127.0.0.1:2": silentDial,
		"127.0.0.1:3": unreachableDial,
		"127.0.0.1:4": silentDial,
	})
	sent := time.Now().Add(-48 * time.Hour)
	// The reading of before says the opposite of what a device answers now, so only the check's own
	// read gives the difference asserted below.
	for device, before := range map[*database.Device]string{agrees: "another-name", differs: "bulk-name", drifted: "another-name"} {
		sentAndRead(t, db, device.ID, sent, sent.Add(time.Hour), before)
	}
	require.NoError(t, db.GetDB().Exec("UPDATE devices SET desired_config = ?, config_applied = ? WHERE id = ?",
		`{"system":{"device":{"name":"bulk-name"}}}`, false, notSent.ID).Error)
	seen := time.Now().Add(-72 * time.Hour).UTC().Truncate(time.Second)
	require.NoError(t, db.GetDB().Exec("UPDATE devices SET last_seen = ?", seen).Error)

	checkAll(t, handler)

	got := listed(t, handler)
	assert.Contains(t, string(got[agrees.ID].SettingsCheck), `"differs":0`, "agreeing Gen1 device")
	assert.Contains(t, string(got[differs.ID].SettingsCheck), `"differs":1`, "differing Gen2 device")
	for _, device := range []*database.Device{agrees, differs} {
		assert.Empty(t, failedReason(got[device.ID]))
		assert.True(t, got[device.ID].LastSeen.After(seen), "device %d answered and counts as seen", device.ID)
	}
	for _, device := range []*database.Device{drifted, notSent, bare} {
		assert.Equal(t, database.ProblemNoAnswer, failedReason(got[device.ID]), "device %d", device.ID)
		assert.True(t, got[device.ID].LastSeen.Equal(seen), "device %d did not answer: last seen stays", device.ID)
	}
	assert.Contains(t, string(got[drifted.ID].SettingsCheck), `"differs":1`, "a difference stays shown")

	state := runState(t, handler)
	assert.Equal(t, "check", state.Kind)
	assert.Equal(t, database.SearchDone, state.Status)
	assert.Equal(t, 5, state.Found)
	assert.Equal(t, 5, state.Read)
	assert.Len(t, state.Problems, 3)
}

// The failure stays through a later search, and goes with the next reading of the device.
func TestCheckDevices_NoAnswerLeavesWithANewerReading(t *testing.T) {
	handler, db := checkHandler(t)
	device := deviceAt(t, db, "127.0.0.1:2", "02:00:00:00:00:31")
	failingDial(t, map[string]error{"127.0.0.1:2": silentDial})

	checkAll(t, handler)
	require.Equal(t, database.ProblemNoAnswer, failedReason(listed(t, handler)[device.ID]))

	require.False(t, start(t, handler.DiscoverHandler, "/api/v1/discover").AlreadyRunning)
	handler.WaitBackground()
	require.Equal(t, "search", runState(t, handler).Kind)
	assert.Equal(t, database.ProblemNoAnswer, failedReason(listed(t, handler)[device.ID]), "after a search")

	require.NoError(t, db.GetDB().Exec("UPDATE device_configs SET sync_status = ?, last_synced = ? WHERE device_id = ?",
		"synced", time.Now().Add(time.Second), device.ID).Error)
	assert.Empty(t, failedReason(listed(t, handler)[device.ID]), "after a newer reading")
}

// A read that began before a send ended holds what the device had then, so it does not count.
func TestImportDeviceConfig_AReadBegunBeforeASendEndedDoesNotCount(t *testing.T) {
	handler, db := checkHandler(t)
	var id uint
	address := readOnlyDevice(t, 1, "020000000041", "another-name", func() {
		require.NoError(t, db.GetDB().Exec("UPDATE devices SET settings_sent_at = ? WHERE id = ?", time.Now(), id).Error)
	})
	device := deviceAt(t, db, address, "02:00:00:00:00:41")
	id = device.ID
	sent := time.Now().Add(-48 * time.Hour)
	sentAndRead(t, db, id, sent, sent.Add(time.Hour), "another-name")

	w := serve(handler.ImportDeviceConfig, "POST", "/api/v1/devices/"+idString(device)+"/config/import", idString(device), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	assert.Empty(t, listed(t, handler)[id].SettingsCheck)
}

// A device that answers its settings with nothing could not be read, and its last reading stays.
func TestCheckDevices_AnAnswerWithoutSettingsKeepsTheLastReading(t *testing.T) {
	handler, db := checkHandler(t)
	// Gen1 answers null; Gen2 answers without a result.
	gen1 := deviceAt(t, db, standIn(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/shelly" {
			_, _ = w.Write([]byte(`{"type":"SHPLG-S","mac":"020000000061","auth":false,"fw":"1.14.0"}`))
			return
		}
		_, _ = w.Write([]byte(`null`))
	}), "02:00:00:00:00:61")
	gen2 := gen2At(t, db, standIn(t, func(w http.ResponseWriter, r *http.Request) {
		var call struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&call)
		if call.Method == "Shelly.GetDeviceInfo" {
			_, _ = w.Write([]byte(`{"id":1,"result":{"id":"shellyplus1","mac":"020000000062","gen":2,"model":"SNSW-001X16EU"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":1}`))
	}), "02:00:00:00:00:62")
	sent := time.Now().Add(-48 * time.Hour)
	for _, device := range []*database.Device{gen1, gen2} {
		sentAndRead(t, db, device.ID, sent, sent.Add(time.Hour), "another-name")
	}

	checkAll(t, handler)

	got := listed(t, handler)
	for _, device := range []*database.Device{gen1, gen2} {
		assert.Equal(t, database.ProblemReadFailed, failedReason(got[device.ID]), "device %d", device.ID)
		assert.Contains(t, string(got[device.ID].SettingsCheck), `"differs":1`, "device %d", device.ID)
	}
}

// A search and a check never run at the same moment, and the refusal says which one runs.
func TestCheckDevices_SaysWhatAlreadyRuns(t *testing.T) {
	handler, db := checkHandler(t)

	held, release := make(chan struct{}), make(chan struct{})
	deviceAt(t, db, readOnlyDevice(t, 1, "020000000051", "plug", func() {
		close(held)
		<-release
	}), "02:00:00:00:00:51")
	require.False(t, start(t, handler.CheckDevicesHandler, "/api/v1/devices/check").AlreadyRunning)
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("the check did not read the device")
	}
	again := start(t, handler.CheckDevicesHandler, "/api/v1/devices/check")
	search := start(t, handler.DiscoverHandler, "/api/v1/discover")
	close(release)
	handler.WaitBackground()
	assert.Equal(t, startAnswer{true, "A check was already running."}, again)
	assert.Equal(t, startAnswer{true, "A check of the devices was running, so the search did not start."}, search)

	_, err := handler.Service.StartDeviceSearch("auto", "", "")
	require.NoError(t, err) // claimed and not run: it reads as running
	refused := start(t, handler.CheckDevicesHandler, "/api/v1/devices/check")
	assert.Equal(t, startAnswer{true, "A search for devices was running, so the check did not start."}, refused)
}

func TestCheckDevices_WithNoDevice(t *testing.T) {
	handler, _ := checkHandler(t)

	checkAll(t, handler)

	state := runState(t, handler)
	assert.Equal(t, "check", state.Kind)
	assert.Equal(t, database.SearchDone, state.Status)
	assert.Zero(t, state.Found)
}
