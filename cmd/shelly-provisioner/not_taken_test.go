package main

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The task reads what the device took: a refused login fails it before any Wi-Fi request, and a refused
// name leaves it completed with the name listed.
func TestTheTaskSaysWhatTheDeviceDidNotTake(t *testing.T) {
	const password, loginPassword = "home-network-password", "device-login-password"

	noLogin, noName := newFakeShelly(t), newFakeShelly(t)
	noLogin.answer = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/settings/login" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(loginPassword))
		}
	}
	noName.answer = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/settings" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(password))
		}
	}
	web := agentAtFakes(t, map[string]*fakeShelly{"shelly1-AABBCC": noLogin, "shellydimmer-112233": noName})

	// run creates a task for the named device and lets the agent poll once. The web form sets no login, so
	// the task is created on the route that takes a task config.
	run := func(deviceNetwork, login string) (map[string]any, string) {
		t.Helper()
		created, createAnswer := web(http.MethodPost, "/api/v1/provisioner/tasks",
			`{"type":"provision_named_device","agent_id":"office","target_ssid":"HomeNet","config":{"device_ssid":"`+
				deviceNetwork+`","password":"`+password+`"`+login+`}}`)
		require.NoError(t, pollForTasks(context.Background()))
		id, _ := created["task_id"].(string)
		require.NotEmpty(t, id)
		task, answer := web(http.MethodGet, "/api/v1/provisioning/tasks/"+id, "")
		for _, secret := range []string{password, loginPassword} {
			assert.NotContains(t, createAnswer, secret, "the create answer")
			assert.NotContains(t, answer, secret, "the task answer")
		}
		return task, answer
	}

	task, _ := run("shelly1-AABBCC", `,"enable_auth":true,"auth_user":"admin","auth_password":"`+loginPassword+`"`)
	assert.Equal(t, "failed", task["status"])
	assert.Contains(t, task["error"], "the device refused the login; no Wi-Fi settings were sent")
	for _, request := range noLogin.got() {
		assert.NotContains(t, request, "/settings/sta")
	}

	// The agent writes a name only when the task gives one.
	task, _ = run("shellydimmer-112233", `,"device_name":"kitchen"`)
	assert.Equal(t, "completed", task["status"], "%v", task["error"])
	result, _ := task["result"].(map[string]any)
	assert.Equal(t, []any{"device name (the device refused it)"}, result["not_taken"])
	assert.Contains(t, result["message"], "Not set on the device: device name (the device refused it).")
	assert.Contains(t, noName.got(), "POST /settings/sta enabled=1&key="+password+"&ssid=HomeNet")
}
