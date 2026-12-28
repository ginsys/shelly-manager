package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/provisioning"
)

// noAnswer makes the manager close the connection of a status report instead of answering it.
const noAnswer = -1

// sentReport is one status report as the manager received it, with what it answered.
type sentReport struct {
	Task   string
	Status string
	Error  string
	Result map[string]interface{}
	Code   int
}

// reportManager is a manager whose answer to each status report a case sets. Each poll hands out the next batch.
type reportManager struct {
	mu      sync.Mutex
	batches []string
	polls   int
	reports []sentReport
	answer  func(task string, attempt int) int
	// upload answers the report of discovered devices; zero accepts it. uploads counts those reports.
	upload  int
	uploads int
}

func (m *reportManager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/api/v1/provisioner/agents/register":
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"success":true,"data":{"agent_id":"a","status":"registered"}}`))
	case r.URL.Path == "/api/v1/provisioner/agents/a/tasks":
		tasks := ""
		if m.polls < len(m.batches) {
			tasks = m.batches[m.polls]
		}
		m.polls++
		_, _ = fmt.Fprintf(w, `{"success":true,"data":{"agent_id":"a","tasks":[%s]}}`, tasks)
	case r.URL.Path == "/api/v1/provisioner/discovered-devices":
		m.uploads++
		code := m.upload
		if code == 0 {
			code = http.StatusOK
		}
		w.WriteHeader(code)
		_, _ = fmt.Fprintf(w, `{"success":%t,"data":{}}`, code == http.StatusOK)
	case strings.HasSuffix(r.URL.Path, "/status"):
		sent := sentReport{Task: strings.Split(r.URL.Path, "/")[5], Code: http.StatusOK}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &sent)
		attempt := 1
		for _, earlier := range m.reports {
			if earlier.Task == sent.Task {
				attempt++
			}
		}
		if m.answer != nil {
			sent.Code = m.answer(sent.Task, attempt)
		}
		m.reports = append(m.reports, sent)
		if sent.Code == noAnswer {
			cut(w)
			return
		}
		w.WriteHeader(sent.Code)
		_, _ = fmt.Fprintf(w, `{"success":%t,"data":{}}`, sent.Code == http.StatusOK)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// cut closes the connection of a request without an answer.
func cut(w http.ResponseWriter) {
	if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
		_ = conn.Close()
	}
}

// of is what the manager received for one task, in order.
func (m *reportManager) of(task string) []sentReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	var got []sentReport
	for _, report := range m.reports {
		if report.Task == task {
			got = append(got, report)
		}
	}
	return got
}

func (m *reportManager) polled() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.polls
}

// agentOf makes this program the agent "a" of the manager, with a device that accepts every setting. The task
// ids of a case are its own: a result that one case leaves unsent goes to the manager of the next.
func agentOf(t *testing.T, manager *reportManager) {
	t.Helper()
	server := httptest.NewServer(manager)
	t.Cleanup(server.Close)

	testLogger, err := logging.New(logging.Config{Level: "error", Format: "text", Output: "stdout"})
	require.NoError(t, err)
	savedClient, savedLogger, savedManager, savedShelly := apiClient, logger, provisioningManager, shellyProvisioner
	t.Cleanup(func() {
		apiClient, logger, provisioningManager, shellyProvisioner = savedClient, savedLogger, savedManager, savedShelly
	})
	logger = testLogger
	apiClient = provisioning.NewAPIClient(server.URL, "k", "a", testLogger)
	network := provisioning.NewTestMockNetworkInterface(testLogger)
	shellyProvisioner = provisioning.NewShellyProvisioner(testLogger, network, "")
	provisioningManager = provisioning.NewProvisioningManager(&config.Config{}, testLogger)
	provisioningManager.SetNetworkInterface(network)
	provisioningManager.SetDeviceProvisioner(acceptingProvisioner{})
}

// completes is a task that the agent carries out; fails is one that it reports as failed, naming kind.
func completes(id string) string {
	return `{"id":"` + id + `","type":"provision_device","target_ssid":"HomeNet"}`
}

func fails(id, kind string) string {
	return `{"id":"` + id + `","type":"` + kind + `"}`
}

// With no answer the result is kept, the poll ends before it asks for tasks, and a later poll sends it. Every
// task of the batch still runs: a claimed task is not offered again.
func TestAResultWithNoAnswerGoesAtALaterPoll(t *testing.T) {
	down := true
	manager := &reportManager{batches: []string{completes("cut-done") + "," + fails("cut-failed", "other")}}
	manager.answer = func(string, int) int {
		if down {
			return noAnswer
		}
		return http.StatusOK
	}
	agentOf(t, manager)

	require.NoError(t, pollForTasks(context.Background()))
	require.Len(t, manager.of("cut-done"), 1)
	require.Len(t, manager.of("cut-failed"), 1, "the second task of the batch runs too")

	require.Error(t, pollForTasks(context.Background()), "still no answer")
	assert.Equal(t, 1, manager.polled(), "no poll for tasks while the manager does not answer")

	down = false
	require.NoError(t, pollForTasks(context.Background()))
	assert.Equal(t, 2, manager.polled())
	require.NotEmpty(t, manager.of("cut-done")[0].Result, "a provisioning run has a result to lose")
	for task, want := range map[string]sentReport{
		"cut-done":   {Task: "cut-done", Status: "completed", Code: http.StatusOK},
		"cut-failed": {Task: "cut-failed", Status: "failed", Error: "unknown task type: other", Code: http.StatusOK},
	} {
		got := manager.of(task)
		want.Result = got[0].Result
		assert.Equal(t, want, got[len(got)-1])
	}

	before := len(manager.of("cut-done")) + len(manager.of("cut-failed"))
	require.NoError(t, pollForTasks(context.Background()))
	assert.Equal(t, before, len(manager.of("cut-done"))+len(manager.of("cut-failed")), "a result that arrived is not sent again")
}

// A server error or a rate limit on one result keeps that result and stops nothing else.
func TestAServerErrorOnOneResultDoesNotStopTheNextTask(t *testing.T) {
	for name, code := range map[string]int{
		"server-error": http.StatusInternalServerError,
		"rate-limit":   http.StatusTooManyRequests,
		"timeout":      http.StatusRequestTimeout,
	} {
		t.Run(name, func(t *testing.T) {
			held, next := name+"-held", name+"-next"
			manager := &reportManager{batches: []string{completes(held), completes(next)}}
			manager.answer = func(task string, attempt int) int {
				if task == held && attempt < 3 {
					return code
				}
				return http.StatusOK
			}
			agentOf(t, manager)

			require.NoError(t, pollForTasks(context.Background()))
			require.NoError(t, pollForTasks(context.Background()))
			require.Len(t, manager.of(next), 1, "the next task runs while a result waits")

			require.NoError(t, pollForTasks(context.Background()))
			require.NoError(t, pollForTasks(context.Background()))
			got := manager.of(held)
			require.Len(t, got, 3)
			assert.Equal(t, http.StatusOK, got[2].Code)
		})
	}
}

// The operator started the task again, so the result of the earlier run would end the new one.
func TestAHeldResultOfATaskHandedOutAgainIsNeverSent(t *testing.T) {
	manager := &reportManager{batches: []string{fails("again", "first"), fails("again", "second")}}
	manager.answer = func(_ string, attempt int) int {
		if attempt < 3 {
			return http.StatusInternalServerError
		}
		return http.StatusOK
	}
	agentOf(t, manager)

	for range 3 {
		require.NoError(t, pollForTasks(context.Background()))
	}
	var sent []string
	for _, report := range manager.of("again") {
		sent = append(sent, report.Error)
	}
	assert.Equal(t, []string{
		"unknown task type: first", "unknown task type: first", "unknown task type: second",
	}, sent)
}

// A refusal is the manager's answer: the result is not sent again.
func TestARefusedResultIsDroppedOnce(t *testing.T) {
	manager := &reportManager{batches: []string{completes("refused")}}
	manager.answer = func(_ string, attempt int) int {
		if attempt == 1 {
			return http.StatusInternalServerError
		}
		return http.StatusForbidden
	}
	agentOf(t, manager)

	for range 3 {
		require.NoError(t, pollForTasks(context.Background()))
	}
	assert.Len(t, manager.of("refused"), 2)
	assert.Equal(t, 3, manager.polled())
}

// The manager stored the result and only its answer was lost: the second copy changes nothing.
func TestAResultWhoseAnswerWasLostIsSentTwice(t *testing.T) {
	var reports int
	lost := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// The report before the first write is the first one; the result is the one after it.
			if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/status") {
				reports++
				if reports == 2 {
					next.ServeHTTP(httptest.NewRecorder(), r)
					cut(w)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
	web := agentAtFakes(t, map[string]*fakeShelly{"shelly1-AABBCC": newFakeShelly(t)}, lost)

	created, _ := web(http.MethodPost, "/api/v1/provisioning/tasks",
		`{"taskType":"provision_named_device","deviceNetwork":"shelly1-AABBCC","targetSsid":"HomeNet","password":"home-network-password"}`)
	id, _ := created["id"].(string)
	require.NotEmpty(t, id)

	require.NoError(t, pollForTasks(context.Background()))
	stored, _ := web(http.MethodGet, "/api/v1/provisioning/tasks/"+id, "")
	require.Equal(t, "completed", stored["status"], "%v", stored["error"])

	require.NoError(t, pollForTasks(context.Background()))
	require.Equal(t, 3, reports)
	again, _ := web(http.MethodGet, "/api/v1/provisioning/tasks/"+id, "")
	delete(stored, "updatedAt")
	delete(again, "updatedAt")
	want, err := json.Marshal(stored)
	require.NoError(t, err)
	got, err := json.Marshal(again)
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(got))
}

// emptyAir is a Wi-Fi scan that sees no network.
type emptyAir struct {
	*provisioning.TestMockNetworkInterface
}

func (emptyAir) GetAvailableNetworks(context.Context) ([]provisioning.WiFiNetwork, error) {
	return nil, nil
}

// A discovery whose devices the manager did not confirm must not read as done: nothing is kept to send later.
func TestADiscoveryWhoseDevicesAreNotReportedFails(t *testing.T) {
	const notConfirmed = "did not confirm"

	t.Run("the upload is refused", func(t *testing.T) {
		manager := &reportManager{batches: []string{fails("scan-refused", "discover_devices")}, upload: http.StatusInternalServerError}
		agentOf(t, manager)

		require.NoError(t, pollForTasks(context.Background()))
		got := manager.of("scan-refused")
		require.Len(t, got, 1)
		assert.Equal(t, "failed", got[0].Status)
		assert.Contains(t, got[0].Error, notConfirmed)
	})

	t.Run("the agent is no longer registered", func(t *testing.T) {
		manager := &reportManager{batches: []string{completes("scan-before") + "," + fails("scan-unknown", "discover_devices")}}
		manager.answer = func(task string, attempt int) int {
			if task == "scan-before" && attempt == 1 {
				return http.StatusUnauthorized
			}
			return http.StatusOK
		}
		agentOf(t, manager)

		require.NoError(t, pollForTasks(context.Background()))
		assert.Empty(t, manager.of("scan-unknown"), "not registered: nothing is sent in this poll")
		require.NoError(t, pollForTasks(context.Background()))
		got := manager.of("scan-unknown")
		require.Len(t, got, 1)
		assert.Equal(t, "failed", got[0].Status)
		assert.Contains(t, got[0].Error, notConfirmed)
		assert.Zero(t, manager.uploads, "an agent that is not registered uploads nothing")
	})

	t.Run("nothing is found", func(t *testing.T) {
		manager := &reportManager{batches: []string{fails("scan-empty", "discover_devices")}}
		agentOf(t, manager)
		shellyProvisioner = provisioning.NewShellyProvisioner(logger, emptyAir{provisioning.NewTestMockNetworkInterface(logger)}, "")

		require.NoError(t, pollForTasks(context.Background()))
		got := manager.of("scan-empty")
		require.Len(t, got, 1)
		assert.Equal(t, "completed", got[0].Status)
		assert.Zero(t, manager.uploads, "a search that finds nothing uploads nothing")
	})
}

// A task from before the API refused this form: without this the device is set up with no login.
func TestATaskWithTextEnableAuthReachesNoDevice(t *testing.T) {
	devices := map[string]*fakeShelly{"shelly1-AABBCC": newFakeShelly(t)}
	agentAtFakes(t, devices)

	_, err := processTask(context.Background(), &provisioning.ProvisioningTask{
		ID:         "old-auth",
		Type:       provisioning.TaskNamedDevice,
		TargetSSID: "HomeNet",
		Config: map[string]interface{}{
			provisioning.TaskDeviceSSID: "shelly1-AABBCC",
			"password":                  "home-network-password",
			"enable_auth":               "true",
			"auth_user":                 "admin",
			"auth_password":             "device-password",
		},
	})

	require.ErrorContains(t, err, "enable_auth")
	assert.Empty(t, devices["shelly1-AABBCC"].got(), "nothing was sent to the device")
}
