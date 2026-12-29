package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/api"
	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/discovery"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/provisioning"
	"github.com/ginsys/shelly-manager/internal/service"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// fakeShelly is a Gen1 device on its own network. It keeps every request it gets, as "METHOD path body".
// about answers /shelly; answer, when set, answers the requests after it.
type fakeShelly struct {
	server   *httptest.Server
	mu       sync.Mutex
	requests []string
	about    string
	answer   http.HandlerFunc
}

func newFakeShelly(t *testing.T) *fakeShelly {
	t.Helper()
	d := &fakeShelly{about: `{"type":"SHDM-1","mac":"A4CF12112233"}`}
	d.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		d.mu.Lock()
		d.requests = append(d.requests, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))
		d.mu.Unlock()
		if r.URL.Path == "/shelly" {
			_, _ = w.Write([]byte(d.about))
			return
		}
		if d.answer != nil {
			d.answer(w, r)
		}
	}))
	t.Cleanup(d.server.Close)
	return d
}

func (d *fakeShelly) got() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.requests...)
}

// atFakeDevices is the real provisioner. The scan gives each device the address of its stand-in in
// place of 192.168.33.1, so every request after it is the real one.
type atFakeDevices struct {
	*provisioning.ShellyProvisioner
	devices map[string]*fakeShelly
}

func (p atFakeDevices) DiscoverUnprovisionedDevices(ctx context.Context) ([]provisioning.UnprovisionedDevice, error) {
	found, err := p.ShellyProvisioner.DiscoverUnprovisionedDevices(ctx)
	for i := range found {
		if d := p.devices[found[i].SSID]; d != nil {
			found[i].IP = d.server.Listener.Addr().String()
		}
	}
	return found, err
}

// agentAtFakes starts a manager and makes this program its agent "office", with devices in the place of
// the new devices. It returns a request with the admin key: the answer's data and whole body. wrap, when given,
// stands between the agent and the manager.
func agentAtFakes(t *testing.T, devices map[string]*fakeShelly,
	wrap ...func(http.Handler) http.Handler,
) func(method, path, body string) (map[string]any, string) {
	t.Helper()
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	_, web := agentAtFakesOn(t, db, devices, wrap...)
	return web
}

// managerOn is one server on db, with the admin and the agent key of these tests.
func managerOn(t *testing.T, db *database.Manager) http.Handler {
	t.Helper()
	testLogger, err := logging.New(logging.Config{Level: testLogLevel, Format: "text", Output: "stdout"})
	require.NoError(t, err)
	// As a started server: it has the shelly service, whose login part the template check of a session
	// needs. It searches and reads no network.
	// It may search by itself, so that a session has no warning of its own about that.
	config := testutil.TestConfig()
	config.Discovery.Automatic, config.Discovery.Networks = true, []string{"192.0.2.0/24"}
	svc := service.NewService(db, config)
	svc.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
		return nil, nil
	})
	svc.SetProbeFunc(func(context.Context, string, time.Duration) (*discovery.ShellyDevice, error) {
		return nil, nil
	})
	handler := api.NewHandlerWithLogger(db, svc, nil, nil, testLogger)
	handler.SetAdminAPIKey(testAdminKey)
	handler.SetAgentAPIKey(testAgentKey)
	return api.SetupRoutesWithLogger(handler, testLogger)
}

const testAdminKey, testAgentKey = "admin-key", "agent-key"

// testLogLevel is the level of the loggers these tests make.
var testLogLevel = "error"

// testNetwork is the mock card of the agent the last agentAtFakesOn made.
var testNetwork *provisioning.TestMockNetworkInterface

// agentAtFakesOn is agentAtFakes on a database of the test's own. It also returns the server's address.
func agentAtFakesOn(t *testing.T, db *database.Manager, devices map[string]*fakeShelly,
	wrap ...func(http.Handler) http.Handler,
) (string, func(method, path, body string) (map[string]any, string)) {
	t.Helper()
	testLogger, err := logging.New(logging.Config{Level: testLogLevel, Format: "text", Output: "stdout"})
	require.NoError(t, err)
	routes := managerOn(t, db)
	for _, around := range wrap {
		routes = around(routes)
	}
	manager := httptest.NewServer(routes)
	t.Cleanup(manager.Close)

	savedClient, savedLogger, savedManager, savedShelly := apiClient, logger, provisioningManager, shellyProvisioner
	t.Cleanup(func() {
		apiClient, logger, provisioningManager, shellyProvisioner = savedClient, savedLogger, savedManager, savedShelly
	})
	logger = testLogger
	apiClient = provisioning.NewAPIClient(manager.URL, testAgentKey, "office", testLogger)
	network := provisioning.NewTestMockNetworkInterface(testLogger)
	testNetwork = network
	shellyProvisioner = provisioning.NewShellyProvisioner(testLogger, network, "")
	provisioningManager = provisioning.NewProvisioningManager(&config.Config{}, testLogger)
	provisioningManager.SetNetworkInterface(network)
	provisioningManager.SetDeviceProvisioner(atFakeDevices{shellyProvisioner, devices})

	require.NoError(t, apiClient.RegisterAgent(registrationDetails()))

	return manager.URL, func(method, path, body string) (map[string]any, string) {
		t.Helper()
		req, err := http.NewRequest(method, manager.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+testAdminKey)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Less(t, resp.StatusCode, 300, "%s %s: %s", method, path, raw)
		var answer struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(raw, &answer))
		return answer.Data, string(raw)
	}
}

// A person names one new device on the web page: the agent gives that device, and no other, the Wi-Fi
// settings, and the page reads what was and was not checked.
func TestTheNamedDeviceOfAWebTaskGetsTheWiFiSettings(t *testing.T) {
	const password = "home-network-password"

	// The mock scan lists three device networks. The named one is not the first.
	devices := map[string]*fakeShelly{
		"shelly1-AABBCC":      newFakeShelly(t),
		"shellyplus1-DDEEFF":  newFakeShelly(t),
		"shellydimmer-112233": newFakeShelly(t),
	}
	web := agentAtFakes(t, devices)

	// run creates the task the form creates, lets the agent poll once, and returns the task as the page
	// reads it afterwards.
	run := func(deviceNetwork string) (map[string]any, string) {
		t.Helper()
		created, answer := web(http.MethodPost, "/api/v1/provisioning/tasks",
			`{"taskType":"provision_named_device","deviceNetwork":"`+deviceNetwork+
				`","targetSsid":"HomeNet","password":"`+password+`"}`)
		assert.NotContains(t, answer, password, "the create answer")
		require.NoError(t, pollForTasks(context.Background()))
		id, _ := created["id"].(string)
		require.NotEmpty(t, id)
		return web(http.MethodGet, "/api/v1/provisioning/tasks/"+id, "")
	}

	task, answer := run("shellydimmer-112233")
	assert.Equal(t, "completed", task["status"], "%v", task["error"])
	assert.Equal(t, "shellydimmer-112233", task["deviceName"])
	result, _ := task["result"].(map[string]any)
	assert.Equal(t, provisioning.SettingsSentMessage, result["message"])
	assert.NotContains(t, answer, password, "the task answer")
	named := devices["shellydimmer-112233"].got()
	assert.Contains(t, named, "POST /settings/sta enabled=1&key="+password+"&ssid=HomeNet")
	assert.Empty(t, devices["shelly1-AABBCC"].got(), "a device that was not named")
	assert.Empty(t, devices["shellyplus1-DDEEFF"].got(), "a device that was not named")

	task, _ = run("shelly1-FFFFFF")
	assert.Equal(t, "failed", task["status"])
	assert.Contains(t, task["error"], "shelly1-FFFFFF")
	assert.Equal(t, named, devices["shellydimmer-112233"].got(), "no request for a device that is not there")
	assert.Empty(t, devices["shelly1-AABBCC"].got())
	assert.Empty(t, devices["shellyplus1-DDEEFF"].got())
}
