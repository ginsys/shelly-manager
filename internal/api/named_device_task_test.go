package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/provisioning"
	"github.com/ginsys/shelly-manager/internal/provisioning/named"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

const homePassword = "home-network-password"

// namedTaskBody is what the form of the page sends.
func namedTaskBody(device, network, password string) string {
	raw, _ := json.Marshal(map[string]string{
		"taskType": "provision_named_device", "deviceNetwork": device, "targetSsid": network, "password": password,
	})
	return string(raw)
}

type taskServer struct {
	t   *testing.T
	db  *database.Manager
	srv *httptest.Server
}

func newTaskServer(t *testing.T) *taskServer {
	t.Helper()
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	srv := httptest.NewServer(configRoutesRouterOn(t, db, "admin-secret", "agent-secret"))
	t.Cleanup(srv.Close)
	return &taskServer{t: t, db: db, srv: srv}
}

// admin calls a route with the admin key and no agent token.
func (s *taskServer) admin(method, path, body string) (int, string) {
	s.t.Helper()
	return adminCall(s.t, s.srv, "admin-secret", method, path, body)
}

// create makes a task by the route of the page and returns its id and the answer.
func (s *taskServer) create(body string) (string, string) {
	s.t.Helper()
	code, answer := s.admin(http.MethodPost, "/api/v1/provisioning/tasks", body)
	require.Equal(s.t, http.StatusCreated, code, answer)
	var created struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(s.t, json.Unmarshal([]byte(answer), &created))
	return created.Data.ID, answer
}

func (s *taskServer) agent(id string) *provisioning.APIClient {
	s.t.Helper()
	client := provisioning.NewAPIClient(s.srv.URL, "agent-secret", id, logging.GetDefault())
	require.NoError(s.t, client.RegisterAgent(id, []string{named.CapabilityReportsDevice}, nil))
	return client
}

// The server keeps of a device report what it checked, and a task cannot bring its own.
func TestNamedDeviceTask_TheServerChecksWhatTheAgentSaysTheDeviceIs(t *testing.T) {
	s := newTaskServer(t)
	agent := provisioning.NewAPIClient(s.srv.URL, "agent-secret", "office", logging.GetDefault())
	require.NoError(t, agent.RegisterAgent("office", []string{named.CapabilityReportsDevice}, nil))

	code, answer := s.admin(http.MethodPost, "/api/v1/provisioner/tasks",
		`{"type":"provision_named_device","target_ssid":"HomeNet","config":{"device_ssid":"shelly1-AABBCC","_device":{"mac":"000000000000"}}}`)
	require.Equal(t, http.StatusCreated, code, answer)
	var made struct {
		Data struct {
			ID string `json:"task_id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(answer), &made))
	id := made.Data.ID
	// Read before the claim, which drops it too.
	assert.NotContains(t, s.stored(id).Config, "_device", "brought by the task")
	tasks, err := agent.PollTasks()
	require.NoError(t, err)
	require.Len(t, tasks, 1)

	for name, device := range map[string]any{
		"no address":        map[string]any{"generation": 1},
		"short address":     map[string]any{"mac": "A4CF12", "generation": 1},
		"not hexadecimal":   map[string]any{"mac": "A4CF12ZZZZZZ", "generation": 1},
		"no generation":     map[string]any{"mac": "A4CF12AABBCC"},
		"half a generation": map[string]any{"mac": "A4CF12AABBCC", "generation": 1.5},
		"not an object":     "SHSW-1",
	} {
		refused := agent.UpdateTaskStatus(id, "in_progress", map[string]interface{}{"device": device}, "")
		assert.ErrorContains(t, refused, "400", name)
	}
	assert.Equal(t, "assigned", s.stored(id).Status, "a refused report changes nothing")

	require.NoError(t, agent.UpdateTaskStatus(id, "in_progress", map[string]interface{}{
		"device": map[string]any{"mac": "a4cf12aabbcc", "model": strings.Repeat("m", 100), "generation": 2, "other": "x"},
		"more":   "y",
	}, ""))
	stored := s.stored(id)
	assert.Equal(t, map[string]interface{}{"mac": "A4CF12AABBCC", "model": strings.Repeat("m", 64), "generation": float64(2)},
		stored.Config["_device"])
	assert.NotContains(t, stored.Config, "_result")

	require.NoError(t, agent.UpdateTaskStatus(id, "completed", map[string]interface{}{"wifi_settings_sent": true}, ""))
	assert.Contains(t, s.stored(id).Config, "_device", "it stays through the result")

	// The report is sent again when a try got no answer in time, and that try may arrive after the result.
	err = agent.UpdateTaskStatus(id, "in_progress",
		map[string]interface{}{"device": map[string]any{"mac": "A4CF12AABBCC", "generation": 2}}, "")
	assert.ErrorContains(t, err, "409")
	assert.ErrorContains(t, err, "The task has ended")
	assert.Equal(t, "completed", s.stored(id).Status)
}

func (s *taskServer) stored(taskID string) database.ProvisioningTask {
	s.t.Helper()
	var task database.ProvisioningTask
	require.NoError(s.t, s.db.GetDB().Where("task_id = ?", taskID).First(&task).Error)
	return task
}

func TestNamedDeviceTask_OnlyTheClaimingAgentGetsThePassword(t *testing.T) {
	s := newTaskServer(t)
	s.agent("other")
	agent := s.agent("office")

	id, answer := s.create(namedTaskBody("shelly1-AABBCC", "HomeNet", homePassword))
	assert.NotContains(t, answer, homePassword, "the create answer")
	other, _ := s.create(`{"taskType":"discover_devices"}`)

	// A poll with the admin key and no token of the agent: the task with the password waits, the other goes.
	code, polled := s.admin(http.MethodGet, "/api/v1/provisioner/agents/office/tasks", "")
	require.Equal(t, http.StatusOK, code, polled)
	assert.NotContains(t, polled, homePassword)
	assert.NotContains(t, polled, id)
	assert.Contains(t, polled, other)
	assert.Equal(t, "pending", s.stored(id).Status)

	tasks, err := agent.PollTasks()
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	assert.Equal(t, "HomeNet", tasks[0].TargetSSID)
	assert.Equal(t, homePassword, tasks[0].Config["password"])
	assert.Equal(t, "shelly1-AABBCC", tasks[0].Config["device_ssid"])

	for _, path := range []string{"/api/v1/provisioning/tasks", "/api/v1/provisioning/tasks/" + id, "/api/v1/provisioner/tasks"} {
		code, answer := s.admin(http.MethodGet, path, "")
		require.Equal(t, http.StatusOK, code, answer)
		assert.Contains(t, answer, id, path)
		assert.NotContains(t, answer, homePassword, path)
	}

	require.NoError(t, agent.UpdateTaskStatus(id, "in_progress", nil, ""))
	assert.Equal(t, homePassword, s.stored(id).Config["password"], "a task that runs keeps it")
}

func TestNamedDeviceTask_ThePasswordGoesWhenTheTaskEnds(t *testing.T) {
	endings := map[string]func(s *taskServer, agent *provisioning.APIClient, id string){
		"completed": func(s *taskServer, agent *provisioning.APIClient, id string) {
			require.NoError(s.t, agent.UpdateTaskStatus(id, "completed", nil, ""))
		},
		"failed": func(s *taskServer, agent *provisioning.APIClient, id string) {
			require.NoError(s.t, agent.UpdateTaskStatus(id, "failed", nil, "no such device"))
		},
		"cancelled": func(s *taskServer, _ *provisioning.APIClient, id string) {
			code, answer := s.admin(http.MethodPost, "/api/v1/provisioning/tasks/"+id+"/cancel", "{}")
			require.Equal(s.t, http.StatusOK, code, answer)
			assert.NotContains(s.t, answer, homePassword)
		},
		"its agent deleted": func(s *taskServer, _ *provisioning.APIClient, _ string) {
			code, answer := s.admin(http.MethodDelete, "/api/v1/provisioner/agents/"+url.PathEscape("office"), "")
			require.Equal(s.t, http.StatusOK, code, answer)
		},
		"cancelled while reported running": func(s *taskServer, agent *provisioning.APIClient, id string) {
			require.NoError(s.t, agent.UpdateTaskStatus(id, "running", nil, ""))
			code, answer := s.admin(http.MethodPost, "/api/v1/provisioning/tasks/"+id+"/cancel", "{}")
			require.Equal(s.t, http.StatusOK, code, answer)
		},
		"its agent deleted while reported running": func(s *taskServer, agent *provisioning.APIClient, id string) {
			require.NoError(s.t, agent.UpdateTaskStatus(id, "running", nil, ""))
			code, answer := s.admin(http.MethodDelete, "/api/v1/provisioner/agents/office", "")
			require.Equal(s.t, http.StatusOK, code, answer)
		},
	}
	for name, end := range endings {
		t.Run(name, func(t *testing.T) {
			s := newTaskServer(t)
			agent := s.agent("office")
			id, _ := s.create(namedTaskBody("shelly1-AABBCC", "HomeNet", homePassword))
			tasks, err := agent.PollTasks()
			require.NoError(t, err)
			require.Len(t, tasks, 1)

			end(s, agent, id)

			task := s.stored(id)
			assert.Contains(t, []string{"completed", "failed"}, task.Status)
			assert.Equal(t, "********", task.Config["password"])
			assert.Equal(t, "shelly1-AABBCC", task.Config["device_ssid"], "the rest stays")

			code, answer := s.admin(http.MethodPut, "/api/v1/provisioner/tasks/"+id+"/status", `{"status":"pending"}`)
			assert.Equal(t, http.StatusConflict, code, answer)
			assert.Contains(t, answer, "create a new task")
		})
	}
}

// A discovery report cannot have set a device up, so it does not end the task that would.
func TestNamedDeviceTask_ADiscoveryReportDoesNotCompleteIt(t *testing.T) {
	s := newTaskServer(t)
	agent := s.agent("office")
	id, _ := s.create(namedTaskBody("shelly1-AABBCC", "HomeNet", homePassword))
	_, err := agent.PollTasks()
	require.NoError(t, err)

	require.NoError(t, agent.ReportDiscoveredDevices(id, []*provisioning.DiscoveredDevice{{MAC: "AA:BB:CC:DD:EE:02", SSID: "shelly1-DDEE02"}}))

	task := s.stored(id)
	assert.Equal(t, "assigned", task.Status)
	assert.Equal(t, homePassword, task.Config["password"])
}

func TestCreateTask_BothRoutesCheckTheTypeAndTheNetworkValues(t *testing.T) {
	s := newTaskServer(t)
	long := strings.Repeat("n", 33)
	cases := []struct {
		name, device, network, password string
		ok                              bool
	}{
		{"open network", "shelly1-AABBCC", "HomeNet", "", true},
		{"shortest password", "shelly1-AABBCC", "HomeNet", "12345678", true},
		{"longest password", "shelly1-AABBCC", "HomeNet", strings.Repeat("p", 63), true},
		{"longest names", long[:32], long[:32], "", true},
		{"no device name", " ", "HomeNet", "", false},
		{"no network name", "shelly1-AABBCC", "", "", false},
		{"device name too long", long, "HomeNet", "", false},
		{"network name too long", "shelly1-AABBCC", long, "", false},
		{"password too short", "shelly1-AABBCC", "HomeNet", "1234567", false},
		{"password too long", "shelly1-AABBCC", "HomeNet", strings.Repeat("p", 64), false},
		{"the mask as password", "shelly1-AABBCC", "HomeNet", "********", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := http.StatusBadRequest
			if tc.ok {
				want = http.StatusCreated
			}
			code, answer := s.admin(http.MethodPost, "/api/v1/provisioning/tasks", namedTaskBody(tc.device, tc.network, tc.password))
			assert.Equal(t, want, code, "page route: %s", answer)

			raw, err := json.Marshal(map[string]any{
				"type": "provision_named_device", "target_ssid": tc.network,
				"config": map[string]any{"device_ssid": tc.device, "password": tc.password},
			})
			require.NoError(t, err)
			code, answer = s.admin(http.MethodPost, "/api/v1/provisioner/tasks", string(raw))
			assert.Equal(t, want, code, "agent route: %s", answer)
		})
	}

	code, answer := s.admin(http.MethodPost, "/api/v1/provisioning/tasks", `{"taskType":"configure"}`)
	assert.Equal(t, http.StatusBadRequest, code, answer)
	code, answer = s.admin(http.MethodPost, "/api/v1/provisioner/tasks", `{"type":"configure"}`)
	assert.Equal(t, http.StatusBadRequest, code, answer)

	// The mask as a secret would be a task that any poll gets, whatever its type.
	for _, key := range []string{"password", "auth_password"} {
		body := `{"type":"provision_device","target_ssid":"HomeNet","config":{"` + key + `":"********"}}`
		code, answer = s.admin(http.MethodPost, "/api/v1/provisioner/tasks", body)
		assert.Equal(t, http.StatusBadRequest, code, "%s: %s", key, answer)
	}
	code, answer = s.admin(http.MethodPost, "/api/v1/provisioner/tasks",
		`{"type":"provision_named_device","target_ssid":"HomeNet","config":{"device_ssid":"shelly1-AABBCC","password":"********","auth_password":"set"}}`)
	assert.Equal(t, http.StatusBadRequest, code, "the mask beside another secret: %s", answer)

	// A login the agent would drop, or would send empty, leaves the device open. No answer repeats the value.
	const sent = "value-that-was-sent"
	logins := map[string]struct {
		login string
		ok    bool
	}{
		"no login":                {`"enable_auth":false`, true},
		"a login":                 {`"enable_auth":true,"auth_user":"admin","auth_password":"` + sent + `"`, true},
		"switch as text":          {`"enable_auth":"true","auth_user":"admin","auth_password":"` + sent + `"`, false},
		"user not text":           {`"enable_auth":true,"auth_user":7,"auth_password":"` + sent + `"`, false},
		"password not text":       {`"auth_password":["` + sent + `"]`, false},
		"no user":                 {`"enable_auth":true,"auth_password":"` + sent + `"`, false},
		"empty user":              {`"enable_auth":true,"auth_user":"","auth_password":"` + sent + `"`, false},
		"misspelled password key": {`"enable_auth":true,"auth_user":"admin","auth_pasword":"` + sent + `"`, false},
		"empty password":          {`"enable_auth":true,"auth_user":"admin","auth_password":""`, false},
	}
	for name, tc := range logins {
		t.Run(name, func(t *testing.T) {
			want := http.StatusBadRequest
			if tc.ok {
				want = http.StatusCreated
			}
			for path, typeKey := range map[string]string{"/api/v1/provisioning/tasks": "taskType", "/api/v1/provisioner/tasks": "type"} {
				config := `{"device_ssid":"shelly1-AABBCC",` + tc.login + `}`
				body := `{"` + typeKey + `":"provision_named_device","target_ssid":"HomeNet","targetSsid":"HomeNet","deviceNetwork":"shelly1-AABBCC","config":` + config + `}`
				code, answer := s.admin(http.MethodPost, path, body)
				assert.Equal(t, want, code, "%s: %s", path, answer)
				if !tc.ok {
					assert.NotContains(t, answer, sent, path)
				}
			}
		})
	}
}

// In strict enrolment a keyless row takes no task, so it says nothing about which agent can take one.
func TestNamedDeviceTask_InStrictEnrolmentOnlyApprovedAgentsCountForTheUpdateHint(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	_, handler := configRoutesHandlerOn(t, db, "admin-secret", "agent-secret")
	store := database.NewProvisionerStore(db.GetDB())
	for id, capabilities := range map[string][]string{"keyless": {named.CapabilityReportsDevice}, "approved": nil} {
		_, _, err := store.RegisterAgent(t.Context(), database.ProvisionerActor{Privileged: true}, database.ProvisionerAgent{
			AgentID: id, TokenHash: database.HashAgentToken(id), Capabilities: capabilities,
			LastSeen: time.Now(), RegisteredAt: time.Now(),
		}, time.Minute)
		require.NoError(t, err)
	}
	require.NoError(t, db.GetDB().Model(&database.ProvisionerAgent{}).Where("agent_id = ?", "approved").
		UpdateColumn("enrolment_state", database.EnrolmentApproved).Error)
	task := &database.ProvisioningTask{Type: named.TaskType, Status: "pending"}

	assert.False(t, handler.waitsForAgentUpdate(t.Context(), task), "open enrolment: the keyless agent can take it")
	handler.SetAgentEnrolment(config.EnrolmentStrict)
	assert.True(t, handler.waitsForAgentUpdate(t.Context(), task))
}

// A named task sets up the device of its network name, so the page names that one and no stored device.
func TestNamedDeviceTask_ThePageNamesTheDeviceThatGetsTheSettings(t *testing.T) {
	s := newTaskServer(t)
	require.NoError(t, s.db.AddDevice(&database.Device{MAC: "AA:BB:CC:DD:EE:09", Name: "Kitchen", IP: "192.0.2.9"}))

	code, answer := s.admin(http.MethodPost, "/api/v1/provisioner/tasks",
		`{"type":"provision_named_device","device_mac":"AA:BB:CC:DD:EE:09","target_ssid":"HomeNet","config":{"device_ssid":"shelly1-AABBCC"}}`)
	require.Equal(t, http.StatusCreated, code, answer)

	code, answer = s.admin(http.MethodGet, "/api/v1/provisioning/tasks", "")
	require.Equal(t, http.StatusOK, code, answer)
	assert.Contains(t, answer, `"deviceName":"shelly1-AABBCC"`)
	assert.NotContains(t, answer, "Kitchen")
}
