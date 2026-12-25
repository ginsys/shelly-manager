package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/provisioning"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

type storedOutcome struct {
	Status string                 `json:"status"`
	Result map[string]interface{} `json:"result"`
	Error  string                 `json:"error"`
}

// outcomeRig is a manager with one agent that holds one task.
type outcomeRig struct {
	srv    *httptest.Server
	agent  *provisioning.APIClient
	taskID string
	db     *database.Manager
}

func newOutcomeRig(t *testing.T) outcomeRig {
	t.Helper()
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	srv := httptest.NewServer(configRoutesRouterOn(t, db, "admin-secret", "agent-secret"))
	t.Cleanup(srv.Close)
	agent := provisioning.NewAPIClient(srv.URL, "agent-secret", "outcome-agent", logging.GetDefault())
	require.NoError(t, agent.RegisterAgent("host-1", nil, nil))
	code, body := adminCall(t, srv, "admin-secret", "POST", "/api/v1/provisioner/tasks", `{"type":"provision_device"}`)
	require.Equal(t, http.StatusCreated, code, body)
	tasks, err := agent.PollTasks()
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	return outcomeRig{srv: srv, agent: agent, taskID: tasks[0].ID, db: db}
}

// shown is the task as the web page reads it.
func (r outcomeRig) shown(t *testing.T) storedOutcome {
	t.Helper()
	code, body := adminCall(t, r.srv, "admin-secret", "GET", "/api/v1/provisioning/tasks/"+r.taskID, "")
	require.Equal(t, http.StatusOK, code, body)
	var answer struct {
		Data storedOutcome `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &answer))
	return answer.Data
}

func (r outcomeRig) cancel(t *testing.T) {
	t.Helper()
	code, body := adminCall(t, r.srv, "admin-secret", "POST", "/api/v1/provisioning/tasks/"+r.taskID+"/cancel", "")
	require.Equal(t, http.StatusOK, code, body)
}

func TestTaskStatus_StoresTheAgentsResultAndError(t *testing.T) {
	rig := newOutcomeRig(t)

	require.NoError(t, rig.agent.UpdateTaskStatus(rig.taskID, "completed", map[string]interface{}{"seen_on_your_network": "not checked"}, ""))
	got := rig.shown(t)
	assert.Equal(t, "completed", got.Status)
	assert.Equal(t, "not checked", got.Result["seen_on_your_network"])
	assert.Empty(t, got.Error)

	require.NoError(t, rig.agent.UpdateTaskStatus(rig.taskID, "failed", nil, "no device found"))
	got = rig.shown(t)
	assert.Equal(t, "no device found", got.Error)
	assert.Nil(t, got.Result, "the earlier result does not stay beside the error")

	require.NoError(t, rig.agent.UpdateTaskStatus(rig.taskID, "failed", nil, ""))
	assert.Equal(t, "no device found", rig.shown(t).Error, "a report that carries neither, for the same status, leaves them")

	require.NoError(t, rig.agent.UpdateTaskStatus(rig.taskID, "completed", nil, ""))
	assert.Empty(t, rig.shown(t).Error, "a new status does not keep the old outcome")
}

func TestTaskStatus_BoundsWhatItStores(t *testing.T) {
	rig := newOutcomeRig(t)

	require.NoError(t, rig.agent.UpdateTaskStatus(rig.taskID, "failed", nil, strings.Repeat("é", 1500)))
	assert.Equal(t, strings.Repeat("é", 1000), rig.shown(t).Error)

	big := map[string]interface{}{"blob": strings.Repeat("x", 5000)}
	require.NoError(t, rig.agent.UpdateTaskStatus(rig.taskID, "completed", big, ""))
	got := rig.shown(t)
	assert.Equal(t, "completed", got.Status, "the status is stored")
	assert.Nil(t, got.Result, "a result over the bound is not")
	assert.Empty(t, got.Error, "and the report still replaces the earlier error")
}

// A result is masked before it is measured and stored, also while the task can still run.
func TestTaskStatus_MasksAResultBeforeItIsMeasuredAndStored(t *testing.T) {
	rig := newOutcomeRig(t)

	require.NoError(t, rig.agent.UpdateTaskStatus(rig.taskID, "running",
		map[string]interface{}{"password": "home-network-password"}, ""))
	code, body := adminCall(t, rig.srv, "admin-secret", "GET", "/api/v1/provisioner/tasks", "")
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"password":"********"`)
	var stored database.ProvisioningTask
	require.NoError(t, rig.db.GetDB().Where("task_id = ?", rig.taskID).First(&stored).Error)
	assert.Equal(t, map[string]interface{}{"password": "********"}, stored.Config["_result"])

	// 4096 bytes as sent; the mask is 7 bytes longer than what it hides.
	long := map[string]interface{}{"password": "x", "blob": strings.Repeat("b", 4096-len(`{"blob":"","password":"x"}`))}
	require.NoError(t, rig.agent.UpdateTaskStatus(rig.taskID, "completed", long, ""))
	got := rig.shown(t)
	assert.Equal(t, "completed", got.Status)
	assert.Nil(t, got.Result, "over the bound once masked")
}

// A report on a task that the operator set to run again is a conflict, which the agent does not send again.
func TestTaskStatus_AReportOnAWaitingTaskIsAConflict(t *testing.T) {
	rig := newOutcomeRig(t)
	code, body := adminCall(t, rig.srv, "admin-secret", "PUT", "/api/v1/provisioner/tasks/"+rig.taskID+"/status",
		`{"status":"pending"}`)
	require.Equal(t, http.StatusOK, code, body)

	err := rig.agent.UpdateTaskStatus(rig.taskID, "completed", nil, "")

	var refused *provisioning.HTTPError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, http.StatusConflict, refused.StatusCode)
	assert.Equal(t, "pending", rig.shown(t).Status)
}

// An agent that reports after the operator cancelled leaves the cancel; what it said is kept beside it.
func TestTaskStatus_ALateReportKeepsTheCancel(t *testing.T) {
	const said = "The task was canceled. The agent reported afterwards: "

	succeeded := newOutcomeRig(t)
	succeeded.cancel(t)
	require.Equal(t, "canceled", succeeded.shown(t).Error)
	require.NoError(t, succeeded.agent.UpdateTaskStatus(succeeded.taskID, "completed", map[string]interface{}{"ok": true}, ""))
	got := succeeded.shown(t)
	assert.Equal(t, "failed", got.Status)
	assert.Equal(t, "canceled", got.Error)
	assert.Equal(t, true, got.Result["ok"])
	assert.Equal(t, said+"completed.", got.Result["message"])

	failed := newOutcomeRig(t)
	failed.cancel(t)
	require.NoError(t, failed.agent.UpdateTaskStatus(failed.taskID, "failed", nil, "device not reachable"))
	got = failed.shown(t)
	assert.Equal(t, "canceled", got.Error)
	assert.Equal(t, "device not reachable", got.Result["error"])
	assert.Equal(t, said+"failed. device not reachable", got.Result["message"])
}

// The kept late report stays inside the bounds of a report.
func TestTaskStatus_ALateReportOverTheBoundsStillKeepsTheCancel(t *testing.T) {
	const said = "The task was canceled. The agent reported afterwards: completed."
	for name, size := range map[string]int{
		"a result that is not stored":                     5000,
		"a result that leaves no room beside the message": 4080,
	} {
		t.Run(name, func(t *testing.T) {
			rig := newOutcomeRig(t)
			rig.cancel(t)

			require.NoError(t, rig.agent.UpdateTaskStatus(rig.taskID, "completed",
				map[string]interface{}{"blob": strings.Repeat("x", size)}, ""))

			got := rig.shown(t)
			assert.Equal(t, "failed", got.Status)
			assert.Equal(t, "canceled", got.Error)
			assert.Equal(t, map[string]interface{}{"late_status": "completed", "message": said}, got.Result)
		})
	}

	long := newOutcomeRig(t)
	long.cancel(t)
	require.NoError(t, long.agent.UpdateTaskStatus(long.taskID, "failed", nil, strings.Repeat("e", 1500)))
	got := long.shown(t)
	assert.Len(t, got.Result["error"], 1000)
	assert.Len(t, got.Result["message"], 1000)
}
