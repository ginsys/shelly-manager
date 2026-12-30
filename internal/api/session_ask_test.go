package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/gate"
)

// ginsys/shelly-manager#1124: a session that asks before each device, over the routes of the page and the agent.

type askedSession struct {
	Data struct {
		Session struct {
			Asks    bool `json:"asks"`
			Devices []struct {
				ID    uint   `json:"id"`
				State string `json:"state"`
			} `json:"devices"`
		} `json:"session"`
	} `json:"data"`
}

// startAskingWithADevice starts a session that asks, has an agent see one new device, and returns what the
// agent gets on its next poll, the id of the row and the poll.
func startAskingWithADevice(t *testing.T, b *baseHarness) (string, string, func() string) {
	t.Helper()
	template := b.adminTemplate("all", "global", wifiConfig)
	// A route of its own: an older server refuses it, where it would drop a field of the other in silence.
	code, out := b.admin(http.MethodPost, sessionRoute+"/ask", `{"templateId":`+template+`}`)
	require.Equal(t, http.StatusCreated, code, out)

	headers := map[string]string{"Content-Type": "application/json", "User-Agent": "made-up-agent", "X-API-Key": "agent-secret"}
	agent := func(method, path, body string, want int) string {
		t.Helper()
		w := call(b.router, method, "/api/v1/provisioner/agents/"+path, body, headers)
		require.Equal(t, want, w.Code, w.Body.String())
		return w.Body.String()
	}
	out = agent(http.MethodPost, "register",
		`{"id":"agent-1","hostname":"h","capabilities":["report-device-first","provisioning-session"]}`, http.StatusCreated)
	var registered struct {
		Data struct {
			Token string `json:"agent_token"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &registered))
	headers["X-Agent-Token"] = registered.Data.Token
	poll := func() string { return agent(http.MethodGet, "agent-1/tasks", "", http.StatusOK) }

	poll()
	agent(http.MethodPost, "agent-1/session-scan", `{"devices":[{"network":"shelly1-AABBCC"}],"wifi_seen":true}`,
		http.StatusOK)
	next := poll()

	code, out = b.admin(http.MethodGet, sessionRoute, "")
	require.Equal(t, http.StatusOK, code, out)
	var read askedSession
	require.NoError(t, json.Unmarshal([]byte(out), &read))
	assert.True(t, read.Data.Session.Asks)
	require.Len(t, read.Data.Session.Devices, 1)
	assert.Equal(t, "asking", read.Data.Session.Devices[0].State)
	return next, strconv.Itoa(int(read.Data.Session.Devices[0].ID)), poll
}

func TestSessionAsk_ADeviceIsSetUpAfterThePress(t *testing.T) {
	b := newSessionHarness(t, nil)
	next, id, poll := startAskingWithADevice(t, b)
	assert.NotContains(t, next, "made-up-password", "no press, no Wi-Fi")

	code, out := b.admin(http.MethodPost, sessionRoute+"/devices/"+id+"/skip", "{}")
	require.Equal(t, http.StatusOK, code, out)
	assert.Contains(t, out, `"state":"skipped"`)
	assert.NotContains(t, poll(), "made-up-password")

	code, out = b.admin(http.MethodPost, sessionRoute+"/devices/"+id+"/set-up", "{}")
	require.Equal(t, http.StatusOK, code, out)
	assert.Contains(t, out, `"state":"waiting"`)
	assert.Contains(t, poll(), "made-up-password")

	code, out = b.admin(http.MethodPost, sessionRoute+"/devices/"+id+"/skip", "{}")
	assert.Equal(t, http.StatusConflict, code, out)
	assert.Contains(t, out, "This device does not wait for your answer.")
}

func TestSessionAsk_APressAfterTheEndIsRefused(t *testing.T) {
	b := newSessionHarness(t, nil)
	_, id, _ := startAskingWithADevice(t, b)
	code, out := b.admin(http.MethodPost, sessionRoute+"/stop", "{}")
	require.Equal(t, http.StatusOK, code, out)

	for _, press := range []string{"set-up", "set-up-with", "skip"} {
		code, out = b.admin(http.MethodPost, sessionRoute+"/devices/"+id+"/"+press, "{}")
		assert.Equal(t, http.StatusConflict, code, "%s: %s", press, out)
		assert.Contains(t, out, "No session is running.")
	}
}

// While a backup is put back, a press waits like every other write.
func TestSessionAsk_APressHoldsTheGate(t *testing.T) {
	b := newSessionHarness(t, func(h *Handler) { h.gate = &gate.Gate{} })
	_, id, _ := startAskingWithADevice(t, b)
	open, err := b.h.Gate().Close(context.Background())
	require.NoError(t, err)
	defer open()

	for _, press := range []string{"set-up", "set-up-with", "skip"} {
		code, out := b.admin(http.MethodPost, sessionRoute+"/devices/"+id+"/"+press, "{}")
		assert.Equal(t, http.StatusServiceUnavailable, code, "%s: %s", press, out)
	}
}

// While a backup is put back, a session that asks starts no more than another does.
func TestSessionAsk_AStartHoldsTheGate(t *testing.T) {
	b := newSessionHarness(t, func(h *Handler) { h.gate = &gate.Gate{} })
	template := b.adminTemplate("all", "global", wifiConfig)
	open, err := b.h.Gate().Close(context.Background())
	require.NoError(t, err)
	defer open()

	code, out := b.admin(http.MethodPost, sessionRoute+"/ask", `{"templateId":`+template+`}`)
	assert.Equal(t, http.StatusServiceUnavailable, code, out)
}

// A server from before the option reads no template on an asking session, and ends a session for that.
func TestSessionAsk_NoTemplateEndsASession(t *testing.T) {
	b := newSessionHarness(t, nil)
	template, err := b.h.sessionTemplate(0, database.SessionChoice{})
	require.NoError(t, err)
	assert.Equal(t, "There is no such template.", template.Refusal)
}
