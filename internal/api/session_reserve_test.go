package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/gate"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// ginsys/shelly-manager#1131: a session reserves an address on the router for each new device, before the
// agent writes the Wi-Fi to it.

const newMAC = "02000000AA01"

type reserveRun struct {
	*baseHarness
	kea      *fakeKea
	template string
	headers  map[string]string
}

// newReserveRun is a server with a router and an agent, and a running session.
func newReserveRun(t *testing.T, reserve bool) *reserveRun {
	t.Helper()
	b := newSessionHarness(t, nil)
	r := &reserveRun{baseHarness: b, kea: newKea(t, b.h), headers: map[string]string{
		"Content-Type": "application/json", "User-Agent": "made-up-agent", "X-API-Key": "agent-secret"}}
	t.Cleanup(b.h.WaitBackground)
	out := r.agent(http.MethodPost, "/agents/register",
		`{"id":"agent-1","hostname":"h","capabilities":["report-device-first","provisioning-session"]}`,
		http.StatusCreated)
	var registered struct {
		Data struct {
			Token string `json:"agent_token"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &registered))
	r.headers["X-Agent-Token"] = registered.Data.Token
	r.template = b.adminTemplate("all", "global", wifiConfig)
	r.start(reserve)
	return r
}

func (r *reserveRun) start(reserve bool) {
	r.t.Helper()
	code, out := r.admin(http.MethodPost, sessionRoute,
		fmt.Sprintf(`{"templateId":%s,"reserve":%t}`, r.template, reserve))
	require.Equal(r.t, http.StatusCreated, code, out)
}

func (r *reserveRun) agent(method, path, body string, want int) string {
	r.t.Helper()
	w := call(r.router, method, "/api/v1/provisioner"+path, body, r.headers)
	require.Equal(r.t, want, w.Code, w.Body.String())
	return w.Body.String()
}

// task lets the agent see one new network and returns the task it gets for it.
func (r *reserveRun) task(network string) string {
	r.t.Helper()
	r.agent(http.MethodGet, "/agents/agent-1/tasks", "", http.StatusOK)
	r.agent(http.MethodPost, "/agents/agent-1/session-scan",
		`{"devices":[{"network":"`+network+`","model":"SHSW-1"}],"wifi_seen":true}`, http.StatusOK)
	var polled struct {
		Data struct {
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		} `json:"data"`
	}
	require.NoError(r.t, json.Unmarshal(
		[]byte(r.agent(http.MethodGet, "/agents/agent-1/tasks", "", http.StatusOK)), &polled))
	require.Len(r.t, polled.Data.Tasks, 1)
	return polled.Data.Tasks[0].ID
}

// report is what the agent sends before it writes to the device.
func (r *reserveRun) report(task, mac string) (int, string) {
	w := call(r.router, http.MethodPut, "/api/v1/provisioner/tasks/"+task+"/status",
		`{"status":"in_progress","result":{"device":{"mac":"`+mac+`","model":"SHSW-1","generation":1}}}`, r.headers)
	return w.Code, w.Body.String()
}

func (r *reserveRun) goesOn(task, mac string) {
	r.t.Helper()
	code, out := r.report(task, mac)
	require.Equal(r.t, http.StatusOK, code, out)
	require.Contains(r.t, out, `"status":"in_progress"`)
}

// row is what the page says of the address of the one row, or of the last of them.
func (r *reserveRun) row() string {
	r.t.Helper()
	text, _ := r.rowSays()
	return text
}

// rowSays is the sentence of that row, and whether the answer says that DHCP can be down.
func (r *reserveRun) rowSays() (string, bool) {
	r.t.Helper()
	code, out := r.admin(http.MethodGet, sessionRoute, "")
	require.Equal(r.t, http.StatusOK, code, out)
	for _, secret := range []string{routerKey, routerSecret, "127.0.0.1"} {
		assert.NotContains(r.t, out, secret)
	}
	var answer struct {
		Data struct {
			Session struct {
				Devices []struct {
					Reservation string `json:"reservation"`
					DHCPDown    bool   `json:"dhcpDown"`
				} `json:"devices"`
			} `json:"session"`
		} `json:"data"`
	}
	require.NoError(r.t, json.Unmarshal([]byte(out), &answer))
	require.NotEmpty(r.t, answer.Data.Session.Devices)
	last := answer.Data.Session.Devices[len(answer.Data.Session.Devices)-1]
	return last.Reservation, last.DHCPDown
}

func (r *reserveRun) writes() []string {
	r.kea.mu.Lock()
	defer r.kea.mu.Unlock()
	var paths []string
	for _, write := range r.kea.writes {
		path, _, _ := strings.Cut(write, " ")
		paths = append(paths, path)
	}
	return paths
}

// held returns a hook of the router that waits for release, with the router free for other calls. entered
// gets a value when the first call waits.
func (r *reserveRun) held() (wait func(), entered chan struct{}, release func()) {
	entered, open := make(chan struct{}, 8), make(chan struct{})
	release = sync.OnceFunc(func() { close(open) })
	r.t.Cleanup(release)
	return func() {
		entered <- struct{}{}
		r.kea.mu.Unlock()
		<-open
		r.kea.mu.Lock()
	}, entered, release
}

func reached(t *testing.T, entered chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the router was not called")
	}
}

// reserveClock is a clock that moves only when a wait of the server or the test moves it.
type reserveClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *reserveClock) now() (time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at, nil
}

func (c *reserveClock) pause(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
	time.Sleep(time.Millisecond)
}

// set puts the clock at the seconds after start.
func (c *reserveClock) set(start time.Time, seconds int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = start.Add(time.Duration(seconds) * time.Second)
}

func TestSessionReserve_NewDevice(t *testing.T) {
	r := newReserveRun(t, true)
	task := r.task("shelly1-AA01")

	r.goesOn(task, newMAC)

	require.Equal(t, []string{"add_reservation", "reconfigure"}, r.writes(), "saved and in effect before the agent goes on")
	_, body, _ := strings.Cut(r.kea.writes[0], " ")
	assert.JSONEq(t, `{"reservation":{"subnet":"net-1","hw_address":"02:00:00:00:aa:01",
		"ip_address":"192.0.2.10","hostname":"","description":"SHSW-1"}}`, body)
	assert.Equal(t, "Reserved address: 192.0.2.10.", r.row())
}

func TestSessionReserve_NoRouterCallWithoutTheOption(t *testing.T) {
	r := newReserveRun(t, false)
	r.kea.onRead = func() { t.Error("the router was read") }

	r.goesOn(r.task("shelly1-AA01"), newMAC)

	r.h.WaitBackground()
	assert.Empty(t, r.writes())
	assert.Empty(t, r.row())
}

// A session can have been started on a server with a router and be served by one without.
func TestSessionReserve_AServerWithoutARouter(t *testing.T) {
	r := newReserveRun(t, true)
	r.h.DHCPRouter = nil

	r.goesOn(r.task("shelly1-AA01"), newMAC)

	r.h.WaitBackground()
	assert.Equal(t, "No address reserved: this server has no router.", r.row())
	assert.Empty(t, r.writes())
}

func TestSessionReserve_NoneForADeviceOfTheList(t *testing.T) {
	r := newReserveRun(t, true)
	r.kea.onRead = func() { t.Error("the router was read") }
	require.NoError(t, r.h.DB.AddDevice(&database.Device{MAC: newMAC, IP: "192.0.2.20", Name: "Lamp", Type: "SHSW-1"}))

	code, out := r.report(r.task("shelly1-AA01"), newMAC)

	require.Equal(t, http.StatusOK, code, out)
	assert.Contains(t, out, `"status":"failed"`)
	r.h.WaitBackground()
	assert.Empty(t, r.writes())
}

// added is the body of the first write.
func (r *reserveRun) added() string {
	r.t.Helper()
	require.NotEmpty(r.t, r.writes())
	_, body, _ := strings.Cut(r.kea.writes[0], " ")
	return body
}

func TestSessionReserve_TheTypedName(t *testing.T) {
	r := newReserveRun(t, true)
	task := r.task("shelly1-AA01")
	require.NoError(t, r.h.DB.GetDB().Model(&database.ProvisioningSessionDevice{}).Where("task_id = ?", task).
		Update("choice", `{"name":"Hall lamp"}`).Error)

	r.goesOn(task, newMAC)

	assert.Contains(t, r.added(), `"description":"Hall lamp, SHSW-1"`)
	assert.Contains(t, r.added(), `"hostname":""`)
}

// Set up again for a device of the list reserves from its entry, with an address that no other entry has.
func TestSessionReserve_ADeviceOfTheListSetUpAgain(t *testing.T) {
	r := newReserveRun(t, true)
	require.NoError(t, r.h.DB.AddDevice(&database.Device{MAC: newMAC, IP: "", Name: "Lamp", Type: "SHSW-1"}))
	require.NoError(t, r.h.DB.AddDevice(&database.Device{MAC: "02000000AA02", IP: "192.0.2.10", Name: "Plug", Type: "SHSW-1"}))
	code, out := r.report(r.task("shelly1-AA01"), newMAC)
	require.Contains(t, out, `"status":"failed"`, code)
	var row database.ProvisioningSessionDevice
	require.NoError(t, r.h.DB.GetDB().First(&row).Error)
	code, out = r.admin(http.MethodPost, sessionRoute+"/devices/"+fmt.Sprint(row.ID)+"/set-up-again", "")
	require.Equal(t, http.StatusOK, code, out)

	var polled struct {
		Data struct {
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(
		[]byte(r.agent(http.MethodGet, "/agents/agent-1/tasks", "", http.StatusOK)), &polled))
	require.Len(t, polled.Data.Tasks, 1)
	r.goesOn(polled.Data.Tasks[0].ID, newMAC)

	assert.Contains(t, r.added(), `"description":"Lamp, SHSW-1"`)
	assert.Contains(t, r.added(), `"ip_address":"192.0.2.11"`)
}

func TestSessionReserve_Start(t *testing.T) {
	r := newReserveRun(t, true)
	code, out := r.admin(http.MethodGet, sessionRoute, "")
	require.Equal(t, http.StatusOK, code, out)
	assert.Contains(t, out, `"canReserve":true`)
	assert.Contains(t, out, `"reserve":true`)
	code, out = r.admin(http.MethodPost, sessionRoute+"/stop", "")
	require.Equal(t, http.StatusOK, code, out)

	r.h.DHCPRouter = nil
	code, out = r.admin(http.MethodPost, sessionRoute, `{"templateId":`+r.template+`,"reserve":true}`)
	assert.Equal(t, http.StatusBadRequest, code, out)
	assert.Contains(t, out, "The server has no router")
	code, out = r.admin(http.MethodGet, sessionRoute, "")
	require.Equal(t, http.StatusOK, code, out)
	assert.Contains(t, out, `"canReserve":false`)
}

func TestSessionReserve_AnExistingReservationIsNotWritten(t *testing.T) {
	r := newReserveRun(t, true)
	r.kea.rows = []map[string]string{{"uuid": "row-1", "subnet": "net-1", "hw_address": "02:00:00:00:aa:01",
		"ip_address": "192.0.2.30", "hostname": "x", "description": "by hand"}}

	r.goesOn(r.task("shelly1-AA01"), newMAC)

	assert.Empty(t, r.writes())
	assert.Equal(t, "Reserved already: 192.0.2.30. Nothing was changed. Where the device gets another address, "+
		"use Put into effect on its page.", r.row())
}

func saveAnswer(w http.ResponseWriter, answer string) { _, _ = io.WriteString(w, answer) }

func TestSessionReserve_Outcomes(t *testing.T) {
	const (
		refused  = `{"result":"failed","validations":{"reservation.ip_address":"Not that one."}}`
		unknown  = "Not known whether an address was reserved: look on the page of the device."
		notLive  = "Reserved address: 192.0.2.10, but it is not in effect: use Put into effect on the page of the device, then restart it."
		down     = "DHCP can be down for the whole network: start Kea on the router (Services, Kea DHCP). "
		dhcpDown = down + "The address 192.0.2.10 is reserved but not in effect: when Kea runs again, use Put into " +
			"effect on the page of the device, then restart the device."
		already = down + "Reserved already: 192.0.2.30. Nothing was changed. Where the device gets another address, " +
			"use Put into effect on its page."
	)
	for name, c := range map[string]struct {
		setup  func(k *fakeKea)
		says   string
		writes []string
	}{
		"Kea does not run": {setup: func(k *fakeKea) { k.status = "stopped" },
			says: down + "No address reserved: Kea does not run."},
		"a reservation without an address while Kea does not run": {setup: func(k *fakeKea) {
			k.status = "stopped"
			k.rows = []map[string]string{{"uuid": "row-1", "subnet": "net-1", "hw_address": "02:00:00:00:aa:01",
				"ip_address": "", "hostname": "x", "description": "by hand"}}
		}, says: down + "No address reserved: the reservation on the router has no address."},
		"a reservation while Kea does not run": {setup: func(k *fakeKea) {
			k.status = "stopped"
			k.rows = []map[string]string{{"uuid": "row-1", "subnet": "net-1", "hw_address": "02:00:00:00:aa:01",
				"ip_address": "192.0.2.30", "hostname": "x", "description": "by hand"}}
		}, says: already},
		"Kea is switched off": {setup: func(k *fakeKea) { k.general = `{"enabled":"0","manual_config":"0"}` },
			says: "No address reserved: Kea is switched off."},
		"a range that meets a pool": {setup: func(k *fakeKea) { k.pools = "192.0.2.10-192.0.2.20" },
			says: "No address reserved: the address range leaves the network or meets a pool."},
		"an unreadable list": {setup: func(k *fakeKea) { k.cut = true },
			says: "No address reserved: the router could not be read, see Test under Admin."},
		"an unreadable list while Kea does not run": {setup: func(k *fakeKea) { k.status, k.cut = "stopped", true },
			says: down + "No address reserved: the router could not be read, see Test under Admin."},
		"no answer": {setup: func(k *fakeKea) { k.stand.Close() },
			says: "No address reserved: the router does not answer."},
		"refused": {setup: func(k *fakeKea) {
			k.onWrite = func(w http.ResponseWriter, _ map[string]string) bool { saveAnswer(w, refused); return true }
		}, says: "No address reserved: the router refused it: Not that one.", writes: []string{"add_reservation"}},
		"taken in between": {setup: func(k *fakeKea) {
			k.onWrite = func(w http.ResponseWriter, row map[string]string) bool {
				if row["ip_address"] != "192.0.2.10" {
					return false
				}
				k.rows = append(k.rows, map[string]string{"uuid": "row-2", "subnet": "net-1",
					"hw_address": "02:00:00:00:00:09", "ip_address": "192.0.2.10"})
				saveAnswer(w, refused)
				return true
			}
		}, says: "Reserved address: 192.0.2.11.", writes: []string{"add_reservation", "add_reservation", "reconfigure"}},
		"taken three times": {setup: func(k *fakeKea) {
			k.onWrite = func(w http.ResponseWriter, row map[string]string) bool {
				k.rows = append(k.rows, map[string]string{"uuid": "r" + row["ip_address"], "subnet": "net-1",
					"hw_address": "02:00:00:00:00:09", "ip_address": row["ip_address"]})
				saveAnswer(w, refused)
				return true
			}
		}, says: "No address reserved: the router refused it: Not that one.",
			writes: []string{"add_reservation", "add_reservation", "add_reservation"}},
		"a save without an answer that did not arrive": {setup: func(k *fakeKea) {
			k.onWrite = func(w http.ResponseWriter, _ map[string]string) bool { saveAnswer(w, "?"); return true }
		}, says: unknown, writes: []string{"add_reservation"}},
		"a save without an answer that arrived": {setup: func(k *fakeKea) {
			k.onWrite = func(w http.ResponseWriter, row map[string]string) bool {
				k.store("", row)
				saveAnswer(w, "?")
				return true
			}
		}, says: "Reserved address: 192.0.2.10.", writes: []string{"add_reservation", "reconfigure"}},
		"the apply fails": {setup: func(k *fakeKea) {
			k.onApply = func(w http.ResponseWriter) { saveAnswer(w, `{"status":"failed"}`) }
		}, says: notLive, writes: []string{"add_reservation", "reconfigure"}},
		"the apply gets no answer": {setup: func(k *fakeKea) {
			k.onApply = func(w http.ResponseWriter) { saveAnswer(w, "?") }
		}, says: "Reserved address: 192.0.2.10. It is not known whether it is in effect: restart the device. " +
			"Where it then gets another address, use Put into effect on its page.",
			writes: []string{"add_reservation", "reconfigure"}},
		// The router takes one reservation for a device: a save beside this one is refused, then found.
		"saved by another writer in between": {setup: func(k *fakeKea) {
			k.onWrite = func(w http.ResponseWriter, _ map[string]string) bool {
				k.rows = append(k.rows, map[string]string{"uuid": "row-2", "subnet": "net-1",
					"hw_address": "02:00:00:00:aa:01", "ip_address": "192.0.2.40"})
				saveAnswer(w, refused)
				return true
			}
		}, says: "Reserved already: 192.0.2.40. Nothing was changed. Where the device gets another address, " +
			"use Put into effect on its page.", writes: []string{"add_reservation"}},
		"saved by another writer before the last try": {setup: func(k *fakeKea) {
			tries := 0
			k.onWrite = func(w http.ResponseWriter, row map[string]string) bool {
				tries++
				taken := map[string]string{"uuid": "r" + row["ip_address"], "subnet": "net-1",
					"hw_address": "02:00:00:00:00:09", "ip_address": row["ip_address"]}
				if tries == 3 {
					taken["hw_address"], taken["ip_address"] = "02:00:00:00:aa:01", "192.0.2.40"
				}
				k.rows = append(k.rows, taken)
				saveAnswer(w, refused)
				return true
			}
		}, says: "Reserved already: 192.0.2.40. Nothing was changed. Where the device gets another address, " +
			"use Put into effect on its page.",
			writes: []string{"add_reservation", "add_reservation", "add_reservation"}},
		"the apply gets no answer and Kea does not run": {setup: func(k *fakeKea) {
			k.onApply = func(w http.ResponseWriter) { k.status = "stopped"; saveAnswer(w, "?") }
		}, says: down + "The address 192.0.2.10 is reserved. It is not known whether it is in effect: when Kea " +
			"runs, restart the device. Where it then gets another address, use Put into effect on its page.",
			writes: []string{"add_reservation", "reconfigure"}},
		"the apply leaves DHCP stopped": {setup: func(k *fakeKea) {
			k.onApply = func(w http.ResponseWriter) { k.status = "stopped"; saveAnswer(w, `{"status":"failed"}`) }
		}, says: dhcpDown, writes: []string{"add_reservation", "reconfigure"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReserveRun(t, true)
			c.setup(r.kea)

			r.goesOn(r.task("shelly1-AA01"), newMAC)

			says, dhcpIsDown := r.rowSays()
			assert.Equal(t, c.says, says)
			// The page shows such a row as a warning, and takes that from this field.
			assert.Equal(t, strings.HasPrefix(c.says, down), dhcpIsDown)
			assert.Equal(t, c.writes, r.writes())
		})
	}
}

// The agent tries for 4 s, waits 2 s, tries for 4 s, waits 4 s and tries for 4 s: its tries begin at 0, 6 and
// 14 s at the latest, or at 0, 5 and 12 s where the server answers each after 3 s.
// A try at -1 does not get to the server. Where no try is told to go on, the agent gives up and sends the
// device nothing; the reservation is made all the same, and the next setup finds it.
func TestSessionReserve_SlowRouter(t *testing.T) {
	const restart = "Reserved address: 192.0.2.10, but the router was not ready in time: restart the device to get it."
	for name, at := range map[string]struct{ first, second, third int }{
		"every try arrives":          {first: 0, second: 5, third: 12},
		"the first try does not get": {first: -1, second: 6, third: 13},
		"the third try does not get": {first: 0, second: 5, third: -1},
		"two tries do not get":       {first: -1, second: -1, third: 13},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReserveRun(t, true)
			start := time.Now()
			clock := &reserveClock{at: start}
			r.h.reserving.now, r.h.reserving.pause = clock.now, clock.pause
			wait, entered, release := r.held()
			r.kea.onApply = func(w http.ResponseWriter) {
				wait()
				saveAnswer(w, `{"status":"ok"}`)
			}
			task := r.task("shelly1-AA01")
			busy := func(seconds int) {
				t.Helper()
				clock.set(start, seconds)
				code, out := r.report(task, newMAC)
				require.Equal(t, http.StatusServiceUnavailable, code, out)
			}
			if at.first >= 0 {
				busy(at.first)
			}
			if at.second >= 0 {
				busy(at.second)
			}
			wentOn := at.first >= 0 && at.third >= 0 || at.second >= 0 && at.third >= 0
			switch {
			case wentOn:
				reached(t, entered)
				clock.set(start, at.third)
				r.goesOn(task, newMAC)
			case at.third >= 0:
				busy(at.third)
				reached(t, entered)
			default:
				reached(t, entered)
			}

			assert.Equal(t, "Reserving an address.", r.row())
			release()
			r.h.WaitBackground()
			says := restart
			if !wentOn {
				says = "Reserved address: 192.0.2.10."
			}
			assert.Equal(t, says, r.row())
			assert.Equal(t, []string{"add_reservation", "reconfigure"}, r.writes(), "one reservation")
		})
	}
}

// Another apply of this server is waited for, and followed by one that holds this save.
func TestSessionReserve_AnApplyRunsAlready(t *testing.T) {
	r := newReserveRun(t, true)
	wait, entered, release := r.held()
	var once sync.Once
	r.kea.onApply = func(w http.ResponseWriter) {
		once.Do(wait)
		saveAnswer(w, `{"status":"ok"}`)
	}
	other := make(chan struct{})
	go func() {
		defer close(other)
		_, _, err := r.h.DHCPRouter.Apply(t.Context())
		assert.NoError(t, err)
	}()
	reached(t, entered)
	task := r.task("shelly1-AA01")
	done := make(chan string)
	go func() {
		_, out := r.report(task, newMAC)
		done <- out
	}()
	require.Eventually(t, func() bool { return len(r.writes()) == 2 }, 5*time.Second, 10*time.Millisecond)

	release()
	<-other
	<-done
	r.h.WaitBackground()

	assert.Equal(t, []string{"reconfigure", "add_reservation", "reconfigure"}, r.writes())
	assert.Equal(t, "Reserved address: 192.0.2.10.", r.row())
}

// The work runs inside the server's gate, so that no upload of a backup and no stop runs beside it.
func TestSessionReserve_HoldsTheGate(t *testing.T) {
	r := newReserveRun(t, true)
	r.h.gate = &gate.Gate{} // the harness builds its handler without one
	wait, entered, release := r.held()
	r.kea.onApply = func(w http.ResponseWriter) {
		wait()
		saveAnswer(w, `{"status":"ok"}`)
	}
	code, out := r.report(r.task("shelly1-AA01"), newMAC)
	require.Equal(t, http.StatusServiceUnavailable, code, out)
	reached(t, entered)
	closes := func() bool {
		soon, end := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer end()
		open, err := r.h.gate.Close(soon)
		if err != nil {
			return false
		}
		open()
		return true
	}

	assert.False(t, closes(), "the gate closed beside a reservation")

	release()
	r.h.WaitBackground()
	assert.True(t, closes(), "the gate stayed held")
}

// Two servers on one database: the second takes no row that the first works on.
func TestSessionReserve_TwoServers(t *testing.T) {
	r := newReserveRun(t, true)
	wait, entered, release := r.held()
	r.kea.onApply = func(w http.ResponseWriter) {
		wait()
		saveAnswer(w, `{"status":"ok"}`)
	}
	task := r.task("shelly1-AA01")
	code, out := r.report(task, newMAC)
	require.Equal(t, http.StatusServiceUnavailable, code, out)
	reached(t, entered)

	second := &Handler{DB: r.h.DB, Service: r.h.Service, logger: r.h.logger, ConfigService: r.h.ConfigService,
		DHCPRouter: r.h.DHCPRouter}
	second.SetAdminAPIKey("admin-secret")
	second.SetAgentAPIKey("agent-secret")
	b := &reserveRun{baseHarness: &baseHarness{t: t, h: second, router: SetupRoutes(second)}, kea: r.kea,
		headers: r.headers}
	code, out = b.report(task, newMAC)
	assert.Equal(t, http.StatusServiceUnavailable, code, out)

	release()
	r.h.WaitBackground()
	b.goesOn(task, newMAC)
	assert.Equal(t, []string{"add_reservation", "reconfigure"}, r.writes())
}

// One device can have two rows. The second job reads the router only after the first saved.
func TestSessionReserve_OneJobAtATime(t *testing.T) {
	r := newReserveRun(t, true)
	wait, entered, release := r.held()
	r.kea.onWrite = func(http.ResponseWriter, map[string]string) bool {
		wait()
		return false
	}
	first := r.task("shelly1-AA01")
	code, out := r.report(first, newMAC)
	require.Equal(t, http.StatusServiceUnavailable, code, out)
	reached(t, entered)
	code, out = r.admin(http.MethodPost, sessionRoute+"/stop", "")
	require.Equal(t, http.StatusOK, code, out)
	r.start(true)
	second := r.task("shelly1-AA01")

	code, out = r.report(second, newMAC)
	assert.Equal(t, http.StatusServiceUnavailable, code, out)
	release()
	r.h.WaitBackground()

	var adds int
	for _, path := range r.writes() {
		if path == "add_reservation" {
			adds++
		}
	}
	assert.Equal(t, 1, adds)
	assert.Contains(t, r.row(), "Reserved already: 192.0.2.10.")
}

// A server that stopped leaves a claim that nobody works on: the agent goes on, and the row does not hang.
func TestSessionReserve_AServerThatStopped(t *testing.T) {
	r := newReserveRun(t, true)
	r.kea.onRead = func() { t.Error("the router was read") }
	start := time.Now()
	clock := &reserveClock{at: start}
	r.h.reserving.now, r.h.reserving.pause = clock.now, clock.pause
	task := r.task("shelly1-AA01")
	store := r.h.provisionerStore()
	_, err := store.UpdateTaskStatus(t.Context(), database.ProvisionerActor{Privileged: true}, task, "in_progress",
		map[string]interface{}{database.TaskDeviceReport: map[string]interface{}{"mac": newMAC}}, start)
	require.NoError(t, err)
	row, err := store.ReservationRow(t.Context(), task)
	require.NoError(t, err)
	require.NotNil(t, row)
	claimed, err := store.ClaimReservation(t.Context(), *row, start.UnixMilli())
	require.NoError(t, err)
	require.True(t, claimed)

	code, out := r.report(task, newMAC)
	assert.Equal(t, http.StatusServiceUnavailable, code, out)
	clock.set(start, 8)
	r.goesOn(task, newMAC)
	assert.Equal(t, "Reserving an address.", r.row())

	clock.set(start, int(database.ReserveClaimLimit/time.Second))
	assert.Equal(t, "Not known whether an address was reserved: look on the page of the device.", r.row())
	r.goesOn(task, newMAC)
}

// A connection that is refused names the address of the router in its error.
func TestSessionReserve_NoRouterAddressInTheLog(t *testing.T) {
	r := newReserveRun(t, true)
	out := &bytes.Buffer{}
	r.h.logger = &logging.Logger{Logger: slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	r.kea.stand.Close()

	r.goesOn(r.task("shelly1-AA01"), newMAC)
	r.h.WaitBackground()

	assert.Contains(t, out.String(), "Could not read the router")
	assert.NotContains(t, out.String(), "127.0.0.1")
}

// The answer that lets the agent write is read when it is given, not when the report came.
func TestSessionReserve_ATaskCanceledWhileItWaits(t *testing.T) {
	r := newReserveRun(t, true)
	task := r.task("shelly1-AA01")
	r.kea.onApply = func(w http.ResponseWriter) {
		_, err := r.h.provisionerStore().CancelTask(context.Background(), task, time.Now())
		assert.NoError(t, err)
		saveAnswer(w, `{"status":"ok"}`)
	}

	code, out := r.report(task, newMAC)

	require.Equal(t, http.StatusOK, code, out)
	assert.Contains(t, out, `"status":"failed"`)
}

// A job that waited so long that its claim could run out writes nothing.
func TestSessionReserve_AJobThatIsTooLateWritesNothing(t *testing.T) {
	r := newReserveRun(t, true)
	r.h.reserving.writeFor = 50 * time.Millisecond
	r.h.reserving.one.Lock()
	code, out := r.report(r.task("shelly1-AA01"), newMAC)
	require.Equal(t, http.StatusServiceUnavailable, code, out)

	r.h.reserving.one.Unlock()
	r.h.WaitBackground()

	assert.Empty(t, r.writes())
	assert.Equal(t, "Not known whether an address was reserved: look on the page of the device.", r.row())
}

// A report of another device under the same network name clears the claim: the job of the earlier one saves
// nothing on the router.
func TestSessionReserve_AJobWhoseClaimIsGoneWritesNothing(t *testing.T) {
	r := newReserveRun(t, true)
	r.h.reserving.one.Lock()
	task := r.task("shelly1-AA01")
	code, out := r.report(task, newMAC)
	require.Equal(t, http.StatusServiceUnavailable, code, out)
	code, out = r.report(task, "02000000AA02")
	require.Equal(t, http.StatusServiceUnavailable, code, out)

	r.h.reserving.one.Unlock()
	r.h.WaitBackground()

	assert.Equal(t, []string{"add_reservation", "reconfigure"}, r.writes(), "one reservation")
	assert.Contains(t, r.added(), `"hw_address":"02:00:00:00:aa:02"`)
}

// The claim counts from the time it is dated with, also where the database takes its time to write it.
func TestSessionReserve_TheLimitCountsFromBeforeTheClaim(t *testing.T) {
	r := newReserveRun(t, true)
	r.h.reserving.writeFor = 50 * time.Millisecond
	r.h.reserving.now = func() (time.Time, error) {
		at := time.Now()
		time.Sleep(100 * time.Millisecond)
		return at, nil
	}

	r.goesOn(r.task("shelly1-AA01"), newMAC)
	r.h.WaitBackground()

	assert.Empty(t, r.writes())
}

func TestSessionReserve_NoSecretInTheLogOrTheRow(t *testing.T) {
	r := newReserveRun(t, true)
	out := &bytes.Buffer{}
	r.h.logger = &logging.Logger{Logger: slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	r.kea.onWrite = func(w http.ResponseWriter, _ map[string]string) bool {
		saveAnswer(w, `{"result":"failed","validations":{"reservation.ip_address":"see https://127.0.0.1/x?key=`+
			routerKey+` `+routerSecret+`"}}`)
		return true
	}

	r.goesOn(r.task("shelly1-AA01"), newMAC)
	r.h.WaitBackground()

	assert.Contains(t, r.row(), "the router refused it")
	for _, secret := range []string{routerKey, routerSecret} {
		assert.NotContains(t, out.String(), secret)
	}
}
