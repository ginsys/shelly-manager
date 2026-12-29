package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/provisioning"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// ginsys/shelly-manager#1121: a session finds every new device and gives each one the Wi-Fi of a template.

const sessionPassword = "home-network-password"

const sessionPath = "/api/v1/provisioning/session"

// newSessionDevices are stand-ins for the three device networks the mock card lists, each with its own address.
func newSessionDevices(t *testing.T) map[string]*fakeShelly {
	t.Helper()
	devices := map[string]*fakeShelly{}
	for name, mac := range map[string]string{
		"shelly1-AABBCC":      "A4CF12AABBCC",
		"shellyplus1-DDEEFF":  "A4CF12DDEEFF",
		"shellydimmer-112233": "A4CF12112233",
	} {
		devices[name] = newFakeShelly(t)
		devices[name].about = `{"type":"SHSW-1","mac":"` + mac + `"}`
	}
	return devices
}

func wifiWrites(d *fakeShelly) int {
	n := 0
	for _, request := range d.got() {
		if strings.HasPrefix(request, "POST /settings/sta ") {
			n++
		}
	}
	return n
}

type sessionView struct {
	Devices []struct {
		ID      uint   `json:"id"`
		Network string `json:"network"`
		State   string `json:"state"`
		Reason  string `json:"reason"`
	} `json:"devices"`
}

// readSession is the session as the page will read it. No answer holds the password.
func readSession(t *testing.T, web func(method, path, body string) (map[string]any, string)) sessionView {
	t.Helper()
	_, raw := web(http.MethodGet, sessionPath, "")
	assert.NotContains(t, raw, sessionPassword, "the session answer")
	var answer struct {
		Data struct {
			Session sessionView `json:"session"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &answer))
	return answer.Data.Session
}

func (v sessionView) states() map[string]string {
	states := map[string]string{}
	for _, d := range v.Devices {
		states[d.Network] = d.State
	}
	return states
}

func (v sessionView) id(network string) string {
	for _, d := range v.Devices {
		if d.Network == network {
			return strconv.Itoa(int(d.ID))
		}
	}
	return ""
}

// wifiTemplate makes a template for all devices with a Wi-Fi name and password, and returns its id.
func wifiTemplate(t *testing.T, web func(method, path, body string) (map[string]any, string)) string {
	t.Helper()
	created, _ := web(http.MethodPost, "/api/v1/config/templates/new",
		`{"name":"all","scope":"global","config":{"wifi":{"ssid":"HomeNet","password":"`+sessionPassword+`"}}}`)
	template, _ := created["template"].(map[string]any)
	id, ok := template["id"].(float64)
	require.True(t, ok, "%v", created)
	return strconv.Itoa(int(id))
}

func polls(t *testing.T, n int) {
	t.Helper()
	for range n {
		require.NoError(t, pollForTasks(context.Background()))
	}
}

func TestASessionSetsUpEachNewDeviceOnceOneAfterTheOther(t *testing.T) {
	devices := newSessionDevices(t)
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	_, web := agentAtFakesOn(t, db, devices)

	// While one device is written to, one row is in work and no other device has been written to.
	var mu sync.Mutex
	var during []map[string]string
	for _, device := range devices {
		device.answer = func(_ http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/settings/sta" {
				states := readSession(t, web).states()
				mu.Lock()
				during = append(during, states)
				mu.Unlock()
			}
		}
	}

	web(http.MethodPost, sessionPath, `{"templateId":`+wifiTemplate(t, web)+`}`)
	// One poll scans, then one poll per device; the rest find every network still on the air.
	polls(t, 8)

	for name, device := range devices {
		assert.Equal(t, 1, wifiWrites(device), name)
	}
	assert.Equal(t, map[string]string{
		"shelly1-AABBCC": "done", "shellyplus1-DDEEFF": "done", "shellydimmer-112233": "done",
	}, readSession(t, web).states())

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, during, 3)
	for i, states := range during {
		count := map[string]int{}
		for _, state := range states {
			count[state]++
		}
		assert.Equal(t, 1, count["setting_up"], "during write %d: %v", i+1, states)
		assert.Equal(t, i, count["done"], "during write %d: %v", i+1, states)
	}
}

func TestAFailedDeviceIsTriedAgainOnlyWhenAsked(t *testing.T) {
	devices := newSessionDevices(t)
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	_, web := agentAtFakesOn(t, db, devices)

	var refused atomic.Bool
	devices["shelly1-AABBCC"].answer = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/settings/sta" && refused.CompareAndSwap(false, true) {
			http.Error(w, "made-up refusal", http.StatusInternalServerError)
		}
	}

	web(http.MethodPost, sessionPath, `{"templateId":`+wifiTemplate(t, web)+`}`)
	polls(t, 8)
	view := readSession(t, web)
	assert.Equal(t, "failed", view.states()["shelly1-AABBCC"])
	assert.Equal(t, 1, wifiWrites(devices["shelly1-AABBCC"]), "not tried again by itself")

	web(http.MethodPost, sessionPath+"/devices/"+view.id("shelly1-AABBCC")+"/set-up-again", "")
	polls(t, 3)
	assert.Equal(t, 2, wifiWrites(devices["shelly1-AABBCC"]))
	assert.Equal(t, "done", readSession(t, web).states()["shelly1-AABBCC"])
}

func TestADeviceInTheListIsNotWrittenToUntilAsked(t *testing.T) {
	devices := newSessionDevices(t)
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	require.NoError(t, db.AddDevice(&database.Device{
		Name: "Porch", Type: "SHSW-1", IP: "192.0.2.10", MAC: "A4CF12AABBCC",
	}))
	_, web := agentAtFakesOn(t, db, devices)

	web(http.MethodPost, sessionPath, `{"templateId":`+wifiTemplate(t, web)+`}`)
	polls(t, 8)
	view := readSession(t, web)
	assert.Equal(t, "in_list", view.states()["shelly1-AABBCC"])
	for _, request := range devices["shelly1-AABBCC"].got() {
		assert.True(t, strings.HasPrefix(request, "GET /shelly"), "a listed device got %q", request)
	}
	assert.Equal(t, 1, wifiWrites(devices["shellyplus1-DDEEFF"]), "the others are set up")

	web(http.MethodPost, sessionPath+"/devices/"+view.id("shelly1-AABBCC")+"/set-up-again", "")
	polls(t, 3)
	assert.Equal(t, 1, wifiWrites(devices["shelly1-AABBCC"]))
	assert.Equal(t, "done", readSession(t, web).states()["shelly1-AABBCC"])
}

// The agent takes a device and stops before it did anything. Started again, it goes on with the session: that
// device is not known, and only a person has it set up.
func TestARestartedAgentGoesOnWithTheSession(t *testing.T) {
	devices := newSessionDevices(t)
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	_, web := agentAtFakesOn(t, db, devices)

	web(http.MethodPost, sessionPath, `{"templateId":`+wifiTemplate(t, web)+`}`)
	polls(t, 1) // the scan
	taken, err := apiClient.PollTasks()
	require.NoError(t, err)
	require.Len(t, taken, 1)
	require.NoError(t, apiClient.RegisterAgent(registrationDetails()))
	polls(t, 6)

	states := map[string]int{}
	writes := 0
	for name, state := range readSession(t, web).states() {
		states[state]++
		writes += wifiWrites(devices[name])
	}
	assert.Equal(t, map[string]int{"done": 2, "not_known": 1}, states)
	assert.Equal(t, 2, writes)
}

func sessionWarnings(t *testing.T, web func(method, path, body string) (map[string]any, string)) []any {
	t.Helper()
	data, _ := web(http.MethodGet, sessionPath, "")
	session, _ := data["session"].(map[string]any)
	warnings, ok := session["warnings"].([]any)
	require.True(t, ok, "%v", data)
	return warnings
}

func TestASessionSaysWhatKeepsItFromFinding(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	_, web := agentAtFakesOn(t, db, nil)
	testNetwork.SetNetworks(nil)
	web(http.MethodPost, sessionPath, `{"templateId":`+wifiTemplate(t, web)+`}`)

	testNetwork.SetScanError(errors.New("made-up card problem"))
	polls(t, 1)
	assert.Equal(t, []any{"The agent cannot scan: made-up card problem"}, sessionWarnings(t, web))

	testNetwork.SetScanError(nil)
	polls(t, 2)
	assert.Empty(t, sessionWarnings(t, web), "two scans without the Wi-Fi say nothing yet")
	polls(t, 1)
	assert.Equal(t, []any{"The agent does not see the Wi-Fi of the template. A hidden network is not seen either."},
		sessionWarnings(t, web))

	testNetwork.SetNetworks([]provisioning.WiFiNetwork{{SSID: "HomeNet", Security: "WPA2"}})
	polls(t, 1)
	assert.Empty(t, sessionWarnings(t, web))
}

// deadlineCard records whether each scan came with an end.
type deadlineCard struct {
	provisioning.NetworkInterface
	ends *[]bool
}

func (c deadlineCard) GetAvailableNetworks(ctx context.Context) ([]provisioning.WiFiNetwork, error) {
	_, ends := ctx.Deadline()
	*c.ends = append(*c.ends, ends)
	return c.NetworkInterface.GetAvailableNetworks(ctx)
}

// slowCard takes a while to list the networks.
type slowCard struct {
	provisioning.NetworkInterface
	takes time.Duration
}

func (c slowCard) GetAvailableNetworks(ctx context.Context) ([]provisioning.WiFiNetwork, error) {
	time.Sleep(c.takes)
	return c.NetworkInterface.GetAvailableNetworks(ctx)
}

// leftCard records, for each time the card leaves a device network, whether it had time to.
type leftCard struct {
	provisioning.NetworkInterface
	left *[]error
}

func (c leftCard) DisconnectFromNetwork(ctx context.Context) error {
	*c.left = append(*c.left, ctx.Err())
	return c.NetworkInterface.DisconnectFromNetwork(ctx)
}

// The look and the setup of one device share the limit: another agent takes over from one that is silent for
// twice it. A setup the limit ends while the Wi-Fi settings are on their way is not known.
func TestASetupAndItsLookShareOneLimit(t *testing.T) {
	devices := newSessionDevices(t)
	for _, device := range devices {
		device.answer = func(_ http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/settings/sta" {
				time.Sleep(4 * time.Second)
			}
		}
	}
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	_, web := agentAtFakesOn(t, db, devices)
	web(http.MethodPost, sessionPath, `{"templateId":`+wifiTemplate(t, web)+`}`)
	polls(t, 1)
	saved := runLimit
	t.Cleanup(func() { runLimit = saved })
	runLimit = 8 * time.Second
	shellyProvisioner = provisioning.NewShellyProvisioner(logger, slowCard{testNetwork, 4 * time.Second}, "")
	provisioningManager.SetDeviceProvisioner(atFakeDevices{shellyProvisioner, devices})
	var left []error
	provisioningManager.SetNetworkInterface(leftCard{testNetwork, &left})

	polls(t, 1)

	// The session reads it as done while the server searches for it, so the stored row is what says. A read
	// stores how the setup ended.
	readSession(t, web)
	var states []string
	require.NoError(t, db.GetDB().Model(&database.ProvisioningSessionDevice{}).Pluck("state", &states).Error)
	assert.Contains(t, states, "not_known")
	assert.NotContains(t, states, "done")
	assert.Equal(t, []error{nil}, left, "the card left the device network")
}

// A card tool that hangs may not stop the agent: the session is taken over from a silent one. A poll that scans
// and one that sets a device up both look for networks.
func TestASessionScanHasAnEnd(t *testing.T) {
	devices := newSessionDevices(t)
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	_, web := agentAtFakesOn(t, db, devices)
	var ends []bool
	shellyProvisioner = provisioning.NewShellyProvisioner(logger, deadlineCard{testNetwork, &ends}, "")
	provisioningManager.SetDeviceProvisioner(atFakeDevices{shellyProvisioner, devices})
	web(http.MethodPost, sessionPath, `{"templateId":`+wifiTemplate(t, web)+`}`)

	polls(t, 2)

	require.NotEmpty(t, ends)
	assert.NotContains(t, ends, false)
	assert.Greater(t, len(ends), 1, "control: the device's own look was counted too")
}

// The password is in no answer, no log line, and no row once its task ended.
func TestASessionKeepsThePasswordToItself(t *testing.T) {
	output, err := os.CreateTemp(t.TempDir(), "log")
	require.NoError(t, err)
	stdout, level := os.Stdout, testLogLevel
	os.Stdout, testLogLevel = output, "debug"
	t.Cleanup(func() { os.Stdout, testLogLevel = stdout, level })

	devices := newSessionDevices(t)
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	_, web := agentAtFakesOn(t, db, devices)
	web(http.MethodPost, sessionPath, `{"templateId":`+wifiTemplate(t, web)+`}`)
	polls(t, 5)
	require.Equal(t, 1, wifiWrites(devices["shelly1-AABBCC"]), "control: the password was in use")

	os.Stdout = stdout
	logged, err := os.ReadFile(output.Name())
	require.NoError(t, err)
	require.Contains(t, string(logged), "Provisioning session started", "control: the log was read")
	assert.NotContains(t, string(logged), sessionPassword)

	_, tasks := web(http.MethodGet, "/api/v1/provisioning/tasks", "")
	assert.NotContains(t, tasks, sessionPassword)
	for _, table := range []string{"provisioning_tasks", "provisioning_sessions", "provisioning_session_devices"} {
		var rows []map[string]any
		require.NoError(t, db.GetDB().Table(table).Find(&rows).Error)
		require.NotEmpty(t, rows, table)
		text, err := json.Marshal(rows)
		require.NoError(t, err)
		assert.NotContains(t, string(text), sessionPassword, table)
		for _, row := range rows {
			assert.NotContains(t, fmt.Sprintf("%s", row["config"]), sessionPassword, table)
		}
	}
}

// Two servers on one database: two starts at once give one session, and the agent may talk to either server.
func TestASessionWorksWithTwoServers(t *testing.T) {
	devices := newSessionDevices(t)
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)

	other := managerOn(t, db)
	var n atomic.Int64
	otherURL := httptest.NewServer(other)
	t.Cleanup(otherURL.Close)
	firstURL, web := agentAtFakesOn(t, db, devices, func(first http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/v1/provisioner/") && n.Add(1)%2 == 0 {
				other.ServeHTTP(w, r)
				return
			}
			first.ServeHTTP(w, r)
		})
	})
	template := wifiTemplate(t, web)

	codes := make(chan int, 2)
	var wg sync.WaitGroup
	for _, url := range []string{firstURL, otherURL.URL} {
		wg.Go(func() {
			req, err := http.NewRequest(http.MethodPost, url+sessionPath, strings.NewReader(`{"templateId":`+template+`}`))
			if !assert.NoError(t, err) {
				return
			}
			req.Header.Set("Authorization", "Bearer "+testAdminKey)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if !assert.NoError(t, err) {
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			codes <- resp.StatusCode
		})
	}
	wg.Wait()
	close(codes)
	var got []int
	for code := range codes {
		got = append(got, code)
	}
	assert.ElementsMatch(t, []int{http.StatusCreated, http.StatusConflict}, got)

	polls(t, 8)
	for name, device := range devices {
		assert.Equal(t, 1, wifiWrites(device), name)
	}
}
