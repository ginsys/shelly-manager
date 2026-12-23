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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/api"
	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/provisioning"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// fakeShelly is a Gen1 device on its own network. It keeps every request it gets, as "METHOD path body".
type fakeShelly struct {
	server   *httptest.Server
	mu       sync.Mutex
	requests []string
}

func newFakeShelly(t *testing.T) *fakeShelly {
	t.Helper()
	d := &fakeShelly{}
	d.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		d.mu.Lock()
		d.requests = append(d.requests, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))
		d.mu.Unlock()
		if r.URL.Path == "/shelly" {
			_, _ = w.Write([]byte(`{"type":"SHDM-1"}`))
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

// A person names one new device on the web page: the agent gives that device, and no other, the Wi-Fi
// settings, and the page reads what was and was not checked.
func TestTheNamedDeviceOfAWebTaskGetsTheWiFiSettings(t *testing.T) {
	const adminKey, agentKey, password = "admin-key", "agent-key", "home-network-password"

	testLogger, err := logging.New(logging.Config{Level: "error", Format: "text", Output: "stdout"})
	require.NoError(t, err)
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	handler := api.NewHandlerWithLogger(db, nil, nil, nil, testLogger)
	handler.SetAdminAPIKey(adminKey)
	handler.SetAgentAPIKey(agentKey)
	manager := httptest.NewServer(api.SetupRoutesWithLogger(handler, testLogger))
	t.Cleanup(manager.Close)

	// The mock scan lists three device networks. The named one is not the first.
	devices := map[string]*fakeShelly{
		"shelly1-AABBCC":      newFakeShelly(t),
		"shellyplus1-DDEEFF":  newFakeShelly(t),
		"shellydimmer-112233": newFakeShelly(t),
	}

	savedClient, savedLogger, savedManager, savedShelly := apiClient, logger, provisioningManager, shellyProvisioner
	t.Cleanup(func() {
		apiClient, logger, provisioningManager, shellyProvisioner = savedClient, savedLogger, savedManager, savedShelly
	})
	logger = testLogger
	apiClient = provisioning.NewAPIClient(manager.URL, agentKey, "office", testLogger)
	network := provisioning.NewTestMockNetworkInterface(testLogger)
	shellyProvisioner = provisioning.NewShellyProvisioner(testLogger, network, "")
	provisioningManager = provisioning.NewProvisioningManager(&config.Config{}, testLogger)
	provisioningManager.SetNetworkInterface(network)
	provisioningManager.SetDeviceProvisioner(atFakeDevices{shellyProvisioner, devices})

	// web is a request of the page: the admin key, and the answer's data and whole body.
	web := func(method, path, body string) (map[string]any, string) {
		t.Helper()
		req, err := http.NewRequest(method, manager.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+adminKey)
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
	require.NoError(t, apiClient.RegisterAgent("office", nil, nil))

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
