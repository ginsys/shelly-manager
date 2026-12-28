package database

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/provisioning/named"
)

// Every store test runs under a context with a deadline. On SQLite the pool has one connection, so a
// store call made while a store transaction is open waits for ever; the deadline, 2 minutes after the
// context is made, turns that into a failure with a message (ProvisionerStore doc comment).
func provisionerCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

const testOfflineAfter = 5 * time.Minute

var adminActor = ProvisionerActor{Privileged: true}

func tokenActor(token string) ProvisionerActor {
	return ProvisionerActor{TokenHash: HashAgentToken(token)}
}

func agentRow(id, token string, at time.Time) ProvisionerAgent {
	return ProvisionerAgent{
		AgentID: id, TokenHash: HashAgentToken(token), Hostname: id + ".local", IP: "192.0.2.7",
		Status: "online", LastSeen: at, RegisteredAt: at,
	}
}

func register(t *testing.T, s *ProvisionerStore, actor ProvisionerActor, id, token string, at time.Time) {
	t.Helper()
	_, _, err := s.RegisterAgent(provisionerCtx(t), actor, agentRow(id, token, at), testOfflineAfter)
	require.NoError(t, err, "register %q", id)
}

func newTask(id, status, agent string, priority int, at time.Time) *ProvisioningTask {
	return &ProvisioningTask{TaskID: id, Type: "discover", Status: status, AgentID: agent, Priority: priority, CreatedAt: at, UpdatedAt: at}
}

func taskIDs(tasks []ProvisioningTask) []string {
	ids := make([]string, 0, len(tasks))
	for _, task := range tasks {
		ids = append(ids, task.TaskID)
	}
	return ids
}

// checkProvisionerStore holds the cases every provider must pass, so SQLite runs them here and
// PostgreSQL and MySQL run them in the Database Provider Migration job.
func checkProvisionerStore(t *testing.T, manager *Manager) {
	t.Helper()
	s := NewProvisionerStore(manager.GetDB())
	ctx := provisionerCtx(t)
	now := time.Now()

	t.Run("ids are compared byte for byte", func(t *testing.T) {
		// "alpha " is a row from before the id rule (a new id with a space is refused now), so it is written
		// directly; the other two register after it and must not be read as it, whatever the collation pads.
		old := agentRow("alpha ", "tok-alpha ", now)
		require.NoError(t, manager.GetDB().Create(&old).Error, "insert the pre-rule row")
		for _, id := range []string{"alpha", "Alpha"} {
			_, created, err := s.RegisterAgent(ctx, adminActor, agentRow(id, "tok-"+id, now), testOfflineAfter)
			require.NoError(t, err, "register %q", id)
			assert.True(t, created, "%q must be a new agent, not a re-register of another id", id)
		}
		var n int64
		require.NoError(t, manager.GetDB().Model(&ProvisionerAgent{}).Where("agent_id IN ?", []string{"alpha", "Alpha", "alpha "}).Count(&n).Error)
		assert.EqualValues(t, 3, n)
	})

	t.Run("the token is stored hashed and never serialised", func(t *testing.T) {
		register(t, s, adminActor, "hashed", "tok-secret", now)
		var stored string
		require.NoError(t, manager.GetDB().Raw("SELECT token_hash FROM provisioner_agents WHERE agent_id = ?", "hashed").Scan(&stored).Error)
		assert.Equal(t, HashAgentToken("tok-secret"), stored)
		assert.Len(t, stored, 64)
		agent, err := s.GetAgent(ctx, "hashed")
		require.NoError(t, err)
		body, err := json.Marshal(agent)
		require.NoError(t, err)
		assert.NotContains(t, string(body), stored)
		assert.NotContains(t, string(body), "tok-secret")
		assert.Empty(t, HashAgentToken(""))
	})

	t.Run("a registered id is held for five minutes and a new token replaces the old", func(t *testing.T) {
		register(t, s, adminActor, "held", "tok-1", now)
		_, _, err := s.RegisterAgent(ctx, ProvisionerActor{}, agentRow("held", "tok-x", now.Add(time.Minute)), testOfflineAfter)
		assert.ErrorIs(t, err, ErrAgentInUse, "no token")
		_, _, err = s.RegisterAgent(ctx, tokenActor("wrong"), agentRow("held", "tok-x", now.Add(time.Minute)), testOfflineAfter)
		assert.ErrorIs(t, err, ErrAgentInUse, "wrong token")

		_, created, err := s.RegisterAgent(ctx, tokenActor("tok-1"), agentRow("held", "tok-2", now.Add(time.Minute)), testOfflineAfter)
		require.NoError(t, err, "the holder re-registers")
		assert.False(t, created)

		_, err = s.ClaimTasks(ctx, tokenActor("tok-1"), "held", now)
		assert.ErrorIs(t, err, ErrUnauthorized, "the replaced token authorizes nothing")
		_, err = s.ClaimTasks(ctx, tokenActor("tok-2"), "held", now)
		assert.NoError(t, err)

		_, _, err = s.RegisterAgent(ctx, ProvisionerActor{}, agentRow("held", "tok-3", now.Add(2*time.Minute)), testOfflineAfter)
		assert.ErrorIs(t, err, ErrAgentInUse, "still online")
		_, _, err = s.RegisterAgent(ctx, adminActor, agentRow("held", "tok-3", now.Add(2*time.Minute)), testOfflineAfter)
		assert.NoError(t, err, "the admin key may take any id")
		_, _, err = s.RegisterAgent(ctx, ProvisionerActor{}, agentRow("held", "tok-4", now.Add(10*time.Minute)), testOfflineAfter)
		assert.NoError(t, err, "silent for more than five minutes")
	})

	t.Run("who may act for an agent", func(t *testing.T) {
		register(t, s, adminActor, "who-a", "tok-who-a", now)
		register(t, s, adminActor, "who-b", "tok-who-b", now)
		_, err := s.ClaimTasks(ctx, ProvisionerActor{}, "who-a", now)
		assert.ErrorIs(t, err, ErrUnauthorized, "an empty token never matches")
		_, err = s.ClaimTasks(ctx, tokenActor("nobody"), "who-a", now)
		assert.ErrorIs(t, err, ErrUnauthorized)
		_, err = s.ClaimTasks(ctx, tokenActor("tok-who-b"), "who-a", now)
		assert.ErrorIs(t, err, ErrForbidden)
		_, err = s.ClaimTasks(ctx, adminActor, "who-missing", now)
		assert.ErrorIs(t, err, ErrAgentNotFound)
		_, err = s.ClaimTasks(ctx, adminActor, "who-a", now)
		assert.NoError(t, err)
	})

	t.Run("a poll claims what is claimable, once, in priority order", func(t *testing.T) {
		register(t, s, adminActor, "claimer", "tok-claimer", now)
		for i, task := range []*ProvisioningTask{
			newTask("c-low", "pending", "", 0, now),
			newTask("c-high", "pending", "", 5, now.Add(time.Second)),
			newTask("c-mine", "pending", "claimer", 0, now.Add(2*time.Second)),
			newTask("c-other", "pending", "somebody-else", 9, now.Add(3*time.Second)),
			newTask("c-upper", "PENDING", "", 9, now.Add(4*time.Second)),
			newTask("c-done", "completed", "", 9, now.Add(5*time.Second)),
		} {
			require.NoError(t, s.CreateTask(ctx, task), "task %d", i)
		}

		claimed, err := s.ClaimTasks(ctx, tokenActor("tok-claimer"), "claimer", now)
		require.NoError(t, err)
		assert.Equal(t, []string{"c-high", "c-low", "c-mine"}, taskIDs(claimed))
		for _, task := range claimed {
			assert.Equal(t, "assigned", task.Status)
			assert.Equal(t, "claimer", task.AgentID)
		}
		again, err := s.ClaimTasks(ctx, tokenActor("tok-claimer"), "claimer", now)
		require.NoError(t, err)
		assert.Empty(t, again)
		for id, want := range map[string]string{"c-other": "pending", "c-upper": "PENDING", "c-done": "completed"} {
			got, getErr := s.GetTask(ctx, id)
			require.NoError(t, getErr)
			assert.Equal(t, want, got.Status, "task %s", id)
		}
	})

	t.Run("a task status is updated by its agent or the admin", func(t *testing.T) {
		register(t, s, adminActor, "st-a", "tok-st-a", now)
		register(t, s, adminActor, "st-b", "tok-st-b", now)
		require.NoError(t, s.CreateTask(ctx, newTask("st-1", "assigned", "st-a", 0, now)))
		require.NoError(t, s.CreateTask(ctx, newTask("st-free", "pending", "", 0, now)))

		_, err := s.UpdateTaskStatus(ctx, tokenActor("tok-st-b"), "st-1", "completed", nil, now)
		assert.ErrorIs(t, err, ErrForbidden, "another agent's task")
		_, err = s.UpdateTaskStatus(ctx, tokenActor("tok-st-a"), "st-free", "completed", nil, now)
		assert.ErrorIs(t, err, ErrForbidden, "an unassigned task is nobody's")
		_, err = s.UpdateTaskStatus(ctx, tokenActor("tok-st-a"), "st-missing", "completed", nil, now)
		assert.ErrorIs(t, err, ErrForbidden, "an agent learns nothing about which ids exist")
		_, err = s.UpdateTaskStatus(ctx, tokenActor("nobody"), "st-1", "completed", nil, now)
		assert.ErrorIs(t, err, ErrUnauthorized)
		_, err = s.UpdateTaskStatus(ctx, adminActor, "st-missing", "completed", nil, now)
		assert.ErrorIs(t, err, ErrTaskNotFound)

		task, err := s.UpdateTaskStatus(ctx, tokenActor("tok-st-a"), "st-1", "in_progress", nil, now.Add(time.Second))
		require.NoError(t, err)
		assert.Equal(t, "in_progress", task.Status)
		task, err = s.UpdateTaskStatus(ctx, adminActor, "st-free", "failed", nil, now.Add(time.Second))
		require.NoError(t, err)
		assert.Equal(t, "failed", task.Status)
		// An update that changes no column reports 0 affected rows on MySQL: it is still an update of an existing task.
		task, err = s.UpdateTaskStatus(ctx, adminActor, "st-free", "failed", nil, now.Add(time.Second))
		require.NoError(t, err)
		assert.Equal(t, "failed", task.Status)
		// The stored time is the caller's.
		_, err = s.UpdateTaskStatus(ctx, adminActor, "st-free", "failed", nil, now.Add(time.Hour))
		require.NoError(t, err)
		stored, err := s.GetTask(ctx, "st-free")
		require.NoError(t, err)
		assert.WithinDuration(t, now.Add(time.Hour), stored.UpdatedAt, time.Second)
	})

	t.Run("a report upserts devices and completes only its own task", func(t *testing.T) {
		register(t, s, adminActor, "rp-a", "tok-rp-a", now)
		register(t, s, adminActor, "rp-b", "tok-rp-b", now)
		require.NoError(t, s.CreateTask(ctx, newTask("rp-mine", "assigned", "rp-a", 0, now)))
		require.NoError(t, s.CreateTask(ctx, newTask("rp-theirs", "assigned", "rp-b", 0, now)))
		device := func(mac, ip string) DiscoveredDevice {
			return DiscoveredDevice{MAC: mac, IP: ip, Model: "SHSW-1", Discovered: now, ExpiresAt: now.Add(24 * time.Hour)}
		}

		_, _, err := s.ReportDiscovered(ctx, tokenActor("tok-rp-a"), "rp-a", "rp-theirs", []DiscoveredDevice{device("AA:01", "192.0.2.1")}, now)
		require.NoError(t, err)
		theirs, err := s.GetTask(ctx, "rp-theirs")
		require.NoError(t, err)
		assert.Equal(t, "assigned", theirs.Status, "a report must not complete another agent's task")

		persisted, failures, err := s.ReportDiscovered(ctx, tokenActor("tok-rp-a"), "rp-a", "rp-mine",
			[]DiscoveredDevice{device("AA:01", "192.0.2.2"), device(strings.Repeat("M", 300), "192.0.2.3"), device("AA:02", "192.0.2.4")}, now)
		require.NoError(t, err)
		assert.Equal(t, 3, persisted+len(failures), "every device is persisted or reported as failed")
		assert.LessOrEqual(t, len(failures), 1, "only the 300-character MAC may fail, and only where the column has a length: %v", failures)
		mine, err := s.GetTask(ctx, "rp-mine")
		require.NoError(t, err)
		assert.Equal(t, "completed", mine.Status)

		// A discovery that ends after a cancel leaves the task canceled.
		require.NoError(t, s.CreateTask(ctx, newTask("rp-late", "assigned", "rp-a", 0, now)))
		_, err = s.CancelTask(ctx, "rp-late", now)
		require.NoError(t, err)
		_, _, err = s.ReportDiscovered(ctx, tokenActor("tok-rp-a"), "rp-a", "rp-late", []DiscoveredDevice{device("AA:02", "192.0.2.4")}, now)
		require.NoError(t, err)
		late, err := s.GetTask(ctx, "rp-late")
		require.NoError(t, err)
		assert.Equal(t, "failed", late.Status)
		assert.Equal(t, "canceled", late.Config["_error"])

		// A discovery report completes no setup task, the admin key's neither.
		for id, kind := range map[string]string{"rp-setup": "provision_device", "rp-named": "provision_named_device"} {
			task := newTask(id, "assigned", "rp-a", 0, now)
			task.Type, task.Config = kind, map[string]interface{}{"password": "home-network-password"}
			require.NoError(t, s.CreateTask(ctx, task))
			for _, actor := range []ProvisionerActor{tokenActor("tok-rp-a"), adminActor} {
				_, _, err = s.ReportDiscovered(ctx, actor, "rp-a", id, []DiscoveredDevice{device("AA:02", "192.0.2.4")}, now)
				require.NoError(t, err)
			}
			stored, getErr := s.GetTask(ctx, id)
			require.NoError(t, getErr)
			assert.Equal(t, "assigned", stored.Status, id)
			assert.Equal(t, "home-network-password", stored.Config["password"], id)
		}

		// A task that was made pending again waits for its next run: the earlier scan does not complete it.
		require.NoError(t, s.CreateTask(ctx, newTask("rp-waiting", "pending", "rp-a", 0, now)))
		for _, actor := range []ProvisionerActor{tokenActor("tok-rp-a"), {Privileged: true, TokenHash: HashAgentToken("tok-rp-a")}} {
			_, _, err = s.ReportDiscovered(ctx, actor, "rp-a", "rp-waiting", []DiscoveredDevice{device("AA:02", "192.0.2.4")}, now)
			require.NoError(t, err)
			waiting, getErr := s.GetTask(ctx, "rp-waiting")
			require.NoError(t, getErr)
			assert.Equal(t, "pending", waiting.Status)
		}

		var rows []DiscoveredDevice
		require.NoError(t, manager.GetDB().Where("agent_id = ?", "rp-a").Order("mac").Find(&rows).Error)
		byMAC := map[string]string{}
		for _, row := range rows {
			byMAC[row.MAC] = row.IP
		}
		assert.Equal(t, "192.0.2.2", byMAC["AA:01"], "the second report updates the row, never adds one")
		assert.Equal(t, "192.0.2.4", byMAC["AA:02"], "devices after a failed one are still stored")

		_, _, err = s.ReportDiscovered(ctx, adminActor, "rp-a", "rp-theirs", []DiscoveredDevice{device("AA:03", "192.0.2.5")}, now)
		require.NoError(t, err)
		theirs, err = s.GetTask(ctx, "rp-theirs")
		require.NoError(t, err)
		assert.Equal(t, "completed", theirs.Status, "the admin key may complete any task")

		_, _, err = s.ReportDiscovered(ctx, tokenActor("tok-rp-a"), "rp-a", "", nil, now)
		assert.ErrorIs(t, err, ErrNoDevices)
		_, _, err = s.ReportDiscovered(ctx, adminActor, "", "", []DiscoveredDevice{device("AA:04", "192.0.2.6")}, now)
		assert.ErrorIs(t, err, ErrAgentIDRequired)
		_, _, err = s.ReportDiscovered(ctx, tokenActor("tok-rp-a"), "", "", []DiscoveredDevice{device("AA:04", "192.0.2.6")}, now)
		assert.ErrorIs(t, err, ErrForbidden)
		_, _, err = s.ReportDiscovered(ctx, adminActor, "rp-missing", "", []DiscoveredDevice{device("AA:04", "192.0.2.6")}, now)
		assert.ErrorIs(t, err, ErrAgentNotFound)
	})

	t.Run("a named task goes only to an agent that reads the device first", func(t *testing.T) {
		register(t, s, adminActor, "older", "tok-older", now)
		task := newTask("nm-1", "pending", "older", 0, now)
		task.Type = named.TaskType
		require.NoError(t, s.CreateTask(ctx, task))

		claimed, err := s.ClaimTasks(ctx, tokenActor("tok-older"), "older", now)
		require.NoError(t, err)
		assert.NotContains(t, taskIDs(claimed), "nm-1")

		// Updated, it registers again under its id, with a new token as the manager issues one, and the row
		// takes what it can do now.
		row := agentRow("older", "tok-older-2", now)
		row.Capabilities = []string{named.CapabilityReportsDevice}
		_, _, err = s.RegisterAgent(ctx, tokenActor("tok-older"), row, testOfflineAfter)
		require.NoError(t, err)

		// Without the agent's own token the task waits, with or without a password.
		var held []string
		claimed, err = s.OnHeldTasks(func(ids []string) { held = ids }).ClaimTasks(ctx, adminActor, "older", now)
		require.NoError(t, err)
		assert.NotContains(t, taskIDs(claimed), "nm-1")
		assert.Contains(t, held, "nm-1")

		claimed, err = s.ClaimTasks(ctx, tokenActor("tok-older-2"), "older", now)
		require.NoError(t, err)
		assert.Contains(t, taskIDs(claimed), "nm-1")
	})

	t.Run("an agent that asks again ends the named tasks it left", func(t *testing.T) {
		row := agentRow("left", "tok-left", now)
		row.Capabilities = []string{named.CapabilityReportsDevice}
		_, _, err := s.RegisterAgent(ctx, adminActor, row, testOfflineAfter)
		require.NoError(t, err)
		register(t, s, adminActor, "busy", "tok-busy", now)
		register(t, s, adminActor, "downgraded", "tok-downgraded", now) // an older binary under an id that had tasks
		for id, state := range map[string]struct{ kind, status, agent string }{
			"lf-older":   {named.TaskType, "assigned", "downgraded"},
			"lf-claimed": {named.TaskType, "assigned", "left"},
			"lf-read":    {named.TaskType, "in_progress", "left"},
			"lf-other":   {"provision_device", "in_progress", "left"},
			"lf-theirs":  {named.TaskType, "in_progress", "busy"},
		} {
			task := newTask(id, state.status, state.agent, 0, now)
			task.Type = state.kind
			task.Config = map[string]interface{}{"password": "home-network-password"}
			require.NoError(t, s.CreateTask(ctx, task))
		}

		stored := func(id string) ProvisioningTask {
			task, getErr := s.GetTask(ctx, id)
			require.NoError(t, getErr)
			return task
		}
		_, err = s.ClaimTasks(ctx, adminActor, "left", now)
		require.NoError(t, err)
		assert.Equal(t, "in_progress", stored("lf-read").Status, "the admin key's poll ends nothing")

		_, err = s.ClaimTasks(ctx, tokenActor("tok-left"), "left", now)
		require.NoError(t, err)

		notKnown := map[string]interface{}{"not_known": true, "message": named.NotKnownMessage}
		for _, id := range []string{"lf-claimed", "lf-read"} {
			assert.Equal(t, "failed", stored(id).Status, id)
			assert.Equal(t, notKnown, stored(id).Config["_result"], id)
			assert.NotEqual(t, "home-network-password", stored(id).Config["password"], "%s: an ended task keeps no password", id)
		}
		assert.Equal(t, "in_progress", stored("lf-other").Status, "only a named task")
		assert.Equal(t, "in_progress", stored("lf-theirs").Status, "only the agent's own")

		_, err = s.ClaimTasks(ctx, tokenActor("tok-downgraded"), "downgraded", now)
		require.NoError(t, err)
		assert.Equal(t, "failed", stored("lf-older").Status, "whatever the agent can do now")
		assert.Equal(t, notKnown, stored("lf-older").Config["_result"])

		// The result the agent still held is the truth about that run.
		late, err := s.UpdateTaskStatus(ctx, tokenActor("tok-left"), "lf-read", "completed",
			map[string]interface{}{"_result": map[string]interface{}{"wifi_settings_sent": true}}, now)
		require.NoError(t, err)
		assert.Equal(t, "completed", late.Status)
		assert.NotContains(t, late.Config["_result"], "not_known")
	})

	// A report is sent again when a try got no answer in time, and that try may arrive after the result.
	t.Run("an agent cannot open an ended task again", func(t *testing.T) {
		register(t, s, adminActor, "late", "tok-late", now)
		withToken := ProvisionerActor{Privileged: true, TokenHash: HashAgentToken("tok-late")}
		device := map[string]interface{}{"mac": "AABBCCDDEEFF"}
		for id, end := range map[string]struct {
			status string
			result map[string]interface{}
		}{
			"end-completed": {"completed", map[string]interface{}{"wifi_settings_sent": true}},
			"end-failed":    {"failed", map[string]interface{}{"step": "one"}},
			"end-not-known": {"failed", named.NotKnownResult()},
		} {
			task := newTask(id, end.status, "late", 0, now)
			task.Type = named.TaskType
			task.Config = map[string]interface{}{"_result": end.result, TaskDeviceReport: device}
			require.NoError(t, s.CreateTask(ctx, task))
			for name, actor := range map[string]ProvisionerActor{"agent": tokenActor("tok-late"), "no admin key": withToken} {
				for _, status := range []string{"in_progress", "running", "assigned", "pending"} {
					_, err := s.UpdateTaskStatus(ctx, actor, id, status,
						map[string]interface{}{TaskDeviceReport: map[string]interface{}{"mac": "000000000000"}}, now)
					assert.ErrorIs(t, err, ErrTaskEnded, "%s %s %s", id, name, status)
				}
			}
			stored, err := s.GetTask(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, end.status, stored.Status, id)
			assert.Equal(t, end.result, stored.Config["_result"], id)
			assert.Equal(t, device, stored.Config[TaskDeviceReport], id)
		}

		// The operator, who sends no agent token, sets it to run again: the last run's device goes.
		again, err := s.UpdateTaskStatus(ctx, adminActor, "end-failed", "pending", nil, now)
		require.NoError(t, err)
		assert.Equal(t, "pending", again.Status)
		assert.NotContains(t, again.Config, TaskDeviceReport)
		stored, err := s.GetTask(ctx, "end-failed")
		require.NoError(t, err)
		assert.NotContains(t, stored.Config, TaskDeviceReport)
	})

	t.Run("a claim drops the report of an earlier run", func(t *testing.T) {
		register(t, s, adminActor, "again", "tok-again", now)
		task := newTask("ag-1", "assigned", "again", 0, now)
		task.Config = map[string]interface{}{"kept": "yes"}
		require.NoError(t, s.CreateTask(ctx, task))
		report := map[string]interface{}{"_error": "the first run failed", "_result": map[string]interface{}{"step": "one"}}
		waiting, err := s.UpdateTaskStatus(ctx, tokenActor("tok-again"), "ag-1", "pending", report, now)
		require.NoError(t, err)
		require.Contains(t, waiting.Config, "_error", "control: the report is stored with the pending task")

		claimed, err := s.ClaimTasks(ctx, tokenActor("tok-again"), "again", now)
		require.NoError(t, err)
		var got *ProvisioningTask
		for i := range claimed {
			if claimed[i].TaskID == "ag-1" {
				got = &claimed[i]
			}
		}
		require.NotNil(t, got, "the task is claimed again")
		stored, err := s.GetTask(ctx, "ag-1")
		require.NoError(t, err)
		for name, task := range map[string]ProvisioningTask{"claimed": *got, "stored": stored} {
			assert.NotContains(t, task.Config, "_error", name)
			assert.NotContains(t, task.Config, "_result", name)
			assert.Equal(t, "yes", task.Config["kept"], name)
			assert.Equal(t, "assigned", task.Status, name)
		}
	})

	// An agent sends a result again when the first send got no answer. By then the operator may have set the
	// task to run again, and the old result must not end that run.
	t.Run("a report with an agent token does not end a task that waits", func(t *testing.T) {
		register(t, s, adminActor, "old", "tok-old", now)
		require.NoError(t, s.CreateTask(ctx, newTask("old-1", "assigned", "old", 0, now)))
		_, err := s.UpdateTaskStatus(ctx, adminActor, "old-1", "pending", nil, now)
		require.NoError(t, err)

		withToken := ProvisionerActor{Privileged: true, TokenHash: HashAgentToken("tok-old")}
		for name, actor := range map[string]ProvisionerActor{"agent": tokenActor("tok-old"), "no admin key": withToken} {
			for _, status := range []string{"completed", "failed"} {
				_, err = s.UpdateTaskStatus(ctx, actor, "old-1", status, map[string]interface{}{"_error": "old"}, now)
				assert.ErrorContains(t, err, "waits to be claimed", "%s %s", name, status)
			}
		}
		waiting, err := s.GetTask(ctx, "old-1")
		require.NoError(t, err)
		assert.Equal(t, "pending", waiting.Status)
		assert.NotContains(t, waiting.Config, "_error")

		// The operator, who sends no agent token, may still end it.
		ended, err := s.UpdateTaskStatus(ctx, adminActor, "old-1", "failed", nil, now)
		require.NoError(t, err)
		assert.Equal(t, "failed", ended.Status)
	})

	t.Run("a canceled task stays canceled", func(t *testing.T) {
		register(t, s, adminActor, "lc-a", "tok-lc-a", now)
		for i, late := range []struct {
			actor  ProvisionerActor
			status string
			report map[string]interface{}
			want   map[string]interface{}
		}{
			{tokenActor("tok-lc-a"), "completed",
				map[string]interface{}{"_result": map[string]interface{}{"wifi_settings_sent": true, "message": "Wi-Fi settings sent."}},
				map[string]interface{}{"wifi_settings_sent": true, "late_status": "completed",
					"message": "The task was canceled. The agent reported afterwards: completed. Wi-Fi settings sent."}},
			{tokenActor("tok-lc-a"), "failed", map[string]interface{}{"_error": "device provisioning failed"},
				map[string]interface{}{"error": "device provisioning failed", "late_status": "failed",
					"message": "The task was canceled. The agent reported afterwards: failed. device provisioning failed"}},
			{adminActor, "completed", nil, map[string]interface{}{"late_status": "completed",
				"message": "The task was canceled. The agent reported afterwards: completed."}},
			// A secret in a late result is removed like every secret of a task that cannot run.
			{tokenActor("tok-lc-a"), "completed",
				map[string]interface{}{"_result": map[string]interface{}{"password": "home-network-password"}},
				map[string]interface{}{"password": "********", "late_status": "completed",
					"message": "The task was canceled. The agent reported afterwards: completed."}},
			{tokenActor("tok-lc-a"), "pending", nil, map[string]interface{}{"late_status": "pending",
				"message": "The task was canceled. The agent reported afterwards: pending."}},
		} {
			id := fmt.Sprintf("lc-%d", i)
			task := newTask(id, "assigned", "lc-a", 0, now)
			if late.status == "pending" {
				// The cancel removes this one, and a late report asks for no run.
				task.Config = map[string]interface{}{"password": "home-network-password"}
			}
			require.NoError(t, s.CreateTask(ctx, task))
			_, err := s.CancelTask(ctx, id, now)
			require.NoError(t, err)

			// A second report replaces the first.
			for range 2 {
				_, err = s.UpdateTaskStatus(ctx, late.actor, id, late.status, late.report, now)
				require.NoError(t, err)
			}

			stored, err := s.GetTask(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, "failed", stored.Status, id)
			assert.Equal(t, "canceled", stored.Config["_error"], id)
			assert.Equal(t, late.want, stored.Config["_result"], id)
		}

		// A late copy of a report of the run takes nothing from the result that the task keeps.
		kept, err := s.GetTask(ctx, "lc-0")
		require.NoError(t, err)
		for _, status := range []string{"in_progress", "running", "assigned"} {
			_, err = s.UpdateTaskStatus(ctx, tokenActor("tok-lc-a"), "lc-0", status,
				map[string]interface{}{TaskDeviceReport: map[string]interface{}{"model": "made-up"}}, now)
			assert.ErrorIs(t, err, ErrTaskEnded, status)
		}
		stored, err := s.GetTask(ctx, "lc-0")
		require.NoError(t, err)
		assert.Equal(t, kept.Config, stored.Config)

		// The bound holds for the result as stored: the mask that hides a secret is longer than a short one.
		require.NoError(t, s.CreateTask(ctx, newTask("lc-long", "assigned", "lc-a", 0, now)))
		_, err = s.CancelTask(ctx, "lc-long", now)
		require.NoError(t, err)
		long, err := s.UpdateTaskStatus(ctx, adminActor, "lc-long", "completed", map[string]interface{}{
			"_result": map[string]interface{}{"password": "x", "blob": strings.Repeat("b", 3966)}}, now)
		require.NoError(t, err)
		raw, err := json.Marshal(long.Config["_result"])
		require.NoError(t, err)
		assert.LessOrEqual(t, len(raw), MaxTaskResultBytes)

		// lc-3 keeps a masked field in its late result. The reset drops that result, so it blocks nothing.
		for _, id := range []string{"lc-3", "lc-long"} {
			_, err = s.UpdateTaskStatus(ctx, adminActor, id, "pending", nil, now)
			require.NoError(t, err, id)
		}

		again, err := s.UpdateTaskStatus(ctx, adminActor, "lc-0", "pending", nil, now)
		require.NoError(t, err)
		assert.Equal(t, "pending", again.Status, "the admin key sets a canceled task to run again")
		assert.NotContains(t, again.Config, "_error")
		assert.NotContains(t, again.Config, "_result")
	})

	t.Run("cancel, list and count", func(t *testing.T) {
		before, err := s.Counts(ctx, now, testOfflineAfter)
		require.NoError(t, err)
		require.NoError(t, s.CreateTask(ctx, newTask("cn-1", "pending", "", 0, now)))
		require.NoError(t, s.CreateTask(ctx, newTask("cn-2", "completed", "", 0, now)))
		after, err := s.Counts(ctx, now, testOfflineAfter)
		require.NoError(t, err)
		assert.EqualValues(t, before.Tasks+2, after.Tasks)
		assert.EqualValues(t, before.PendingTasks+1, after.PendingTasks)

		canceled, err := s.CancelTask(ctx, "cn-1", now)
		require.NoError(t, err)
		assert.Equal(t, "failed", canceled.Status)
		assert.Equal(t, "canceled", canceled.Config["_error"])
		require.NoError(t, s.CreateTask(ctx, newTask("cn-3", "pending", "", 0, now)))
		_, err = s.UpdateTaskStatus(ctx, adminActor, "cn-3", "in_progress", map[string]interface{}{"_result": "half way"}, now)
		require.NoError(t, err)
		canceled, err = s.CancelTask(ctx, "cn-3", now)
		require.NoError(t, err)
		assert.NotContains(t, canceled.Config, "_result", "a canceled task keeps no earlier result")
		finished, err := s.CancelTask(ctx, "cn-2", now)
		require.NoError(t, err)
		assert.Equal(t, "completed", finished.Status, "a finished task is not canceled")
		_, err = s.CancelTask(ctx, "cn-missing", now)
		assert.ErrorIs(t, err, ErrTaskNotFound)

		tasks, err := s.ListTasks(ctx)
		require.NoError(t, err)
		assert.GreaterOrEqual(t, len(tasks), 2)
		_, err = s.GetAgent(ctx, "no-such-agent")
		assert.ErrorIs(t, err, ErrAgentNotFound)
	})

	t.Run("a long config round-trips and a 192-character id is refused", func(t *testing.T) {
		big := strings.Repeat("x", 8<<20)
		task := newTask("big", "pending", "", 0, now)
		task.Config = map[string]interface{}{"blob": big}
		require.NoError(t, s.CreateTask(ctx, task))
		got, err := s.GetTask(ctx, "big")
		require.NoError(t, err)
		assert.Equal(t, big, got.Config["blob"])

		// SQLite does not enforce a column's length; PostgreSQL and MySQL do, and the handler (PR B) refuses first.
		if manager.GetDB().Name() != "sqlite" {
			_, _, err = s.RegisterAgent(ctx, adminActor, agentRow(strings.Repeat("i", 192), "tok-long", now), testOfflineAfter)
			assert.Error(t, err)
		}
		_, _, err = s.RegisterAgent(ctx, adminActor, agentRow(strings.Repeat("i", 191), "tok-long-191", now), testOfflineAfter)
		assert.NoError(t, err)
	})

	t.Run("a replaced token cannot authorize a request that began before the replace", func(t *testing.T) {
		checkReplaceWaitsForRequestInFlight(t, manager, "flight-token", false)
	})

	t.Run("an admin poll takes the agent lock too", func(t *testing.T) {
		checkReplaceWaitsForRequestInFlight(t, manager, "flight-admin", true)
	})

	t.Run("twenty registers of one new id: one wins", func(t *testing.T) { checkRegisterRace(t, manager) })

	t.Run("delete and purge remove old rows and fail stranded tasks", func(t *testing.T) { checkDeleteAndPurge(t, manager) })

	t.Run("a create for an agent waits for a purge that holds the agent", func(t *testing.T) { checkCreateWaitsForPurge(t, manager) })

	// Last: see checkClaimOnce.
	t.Run("two agents poll one task: it is claimed once", func(t *testing.T) { checkClaimOnce(t, manager) })
}

// checkDeleteAndPurge runs the delete and the purge on the provider's own SQL. Its agent and task ids carry
// a prefix, so the rows of the other cases stay out of its counts.
func checkDeleteAndPurge(t *testing.T, manager *Manager) {
	t.Helper()
	s := NewProvisionerStore(manager.GetDB())
	ctx := provisionerCtx(t)
	now := time.Now()
	old, recent := now.Add(-31*24*time.Hour), now.Add(-29*24*time.Hour)
	month := 30 * 24 * time.Hour

	for _, id := range []string{"gone", "gone-assigned", "kept-pending", "kept-recent", "deleted"} {
		register(t, s, adminActor, "pg-"+id, "tok-pg-"+id, now)
	}
	for _, id := range []string{"gone", "gone-assigned", "kept-pending"} {
		require.NoError(t, manager.GetDB().Model(&ProvisionerAgent{}).Where("agent_id = ?", "pg-"+id).Update("last_seen", old).Error)
	}
	require.NoError(t, manager.GetDB().Model(&ProvisionerAgent{}).Where("agent_id = ?", "pg-kept-recent").Update("last_seen", recent).Error)
	for _, task := range []*ProvisioningTask{
		newTask("pg-stranded", "assigned", "pg-gone-assigned", 0, old),
		newTask("pg-in-progress", "in_progress", "pg-deleted", 0, old),
		newTask("pg-pending", "pending", "pg-kept-pending", 0, old),
		newTask("pg-old-completed", "completed", "", 0, old),
		newTask("pg-old-failed", "failed", "", 0, old),
		newTask("pg-recent-completed", "completed", "", 0, recent),
	} {
		require.NoError(t, s.CreateTask(ctx, task))
	}

	require.ErrorIs(t, s.DeleteAgent(ctx, "pg-nobody", now), ErrAgentNotFound)
	require.NoError(t, s.DeleteAgent(ctx, "pg-deleted", now))
	got, err := s.GetTask(ctx, "pg-in-progress")
	require.NoError(t, err)
	assert.Equal(t, "failed", got.Status)
	assert.NotEmpty(t, got.Config["_error"])

	res, err := s.Purge(ctx, now, month, 7*24*time.Hour, month)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, res.Agents, int64(2), "pg-gone and pg-gone-assigned")
	assert.GreaterOrEqual(t, res.Tasks, int64(2), "pg-old-completed and pg-old-failed")

	_, err = s.GetAgent(ctx, "pg-gone")
	assert.ErrorIs(t, err, ErrAgentNotFound)
	_, err = s.GetAgent(ctx, "pg-gone-assigned")
	assert.ErrorIs(t, err, ErrAgentNotFound)
	for _, id := range []string{"pg-kept-pending", "pg-kept-recent"} {
		_, err = s.GetAgent(ctx, id)
		assert.NoError(t, err, id)
	}
	got, err = s.GetTask(ctx, "pg-stranded")
	require.NoError(t, err)
	assert.Equal(t, "failed", got.Status)
	assert.NotEmpty(t, got.Config["_error"])
	for _, id := range []string{"pg-old-completed", "pg-old-failed"} {
		_, err = s.GetTask(ctx, id)
		assert.ErrorIs(t, err, ErrTaskNotFound, id)
	}
	for _, id := range []string{"pg-pending", "pg-recent-completed"} {
		_, err = s.GetTask(ctx, id)
		assert.NoError(t, err, id)
	}
}

// checkReplaceWaitsForRequestInFlight holds a poll between "I hold the agent's lock" and "I read my
// tasks", starts a register that replaces the token, and asserts that the register does not finish
// while the poll is in flight. The register must then finish, and only the new token works.
func checkReplaceWaitsForRequestInFlight(t *testing.T, manager *Manager, id string, admin bool) {
	t.Helper()
	ctx := provisionerCtx(t)
	now := time.Now()
	oldToken, newToken := "tok-"+id+"-1", "tok-"+id+"-2"
	pollActor := tokenActor(oldToken)
	if admin {
		pollActor = adminActor
	}
	holder := NewProvisionerStore(manager.GetDB())
	register(t, holder, adminActor, id, oldToken, now)

	locked, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	holder.afterLock = func() {
		once.Do(func() {
			close(locked)
			<-release
		})
	}
	pollDone := make(chan error, 1)
	go func() {
		_, err := holder.ClaimTasks(ctx, pollActor, id, now)
		pollDone <- err
	}()
	<-locked

	replaceDone := make(chan error, 1)
	go func() {
		_, _, err := NewProvisionerStore(manager.GetDB()).RegisterAgent(ctx, tokenActor(oldToken), agentRow(id, newToken, now), testOfflineAfter)
		replaceDone <- err
	}()
	select {
	case err := <-replaceDone:
		t.Fatalf("the register finished while a request under the old token was in flight (err=%v)", err)
	case <-time.After(300 * time.Millisecond):
	}

	close(release)
	require.NoError(t, <-pollDone)
	require.NoError(t, <-replaceDone)

	fresh := NewProvisionerStore(manager.GetDB())
	_, err := fresh.ClaimTasks(ctx, tokenActor(oldToken), id, now)
	assert.ErrorIs(t, err, ErrUnauthorized)
	_, err = fresh.ClaimTasks(ctx, tokenActor(newToken), id, now)
	assert.NoError(t, err)
}

// checkCreateWaitsForPurge holds a purge between "I hold the agent's lock" and "I look for a pending task",
// starts a task for that agent, and asserts that the create does not finish while the purge is in flight. A
// purge that did not lock out the create could delete the agent after the create's task was committed.
func checkCreateWaitsForPurge(t *testing.T, manager *Manager) {
	t.Helper()
	ctx := provisionerCtx(t)
	now := time.Now()
	month := 30 * 24 * time.Hour
	holder := NewProvisionerStore(manager.GetDB())
	// The purge must meet no other silent agent first, or its hook would fire on that one.
	require.NoError(t, manager.GetDB().Where("agent_id LIKE ?", "pg-%").Delete(&ProvisionerAgent{}).Error)
	register(t, holder, adminActor, "pg-purge-race", "tok-pg-race", now.Add(-31*24*time.Hour))

	locked, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	holder.afterLock = func() {
		once.Do(func() {
			close(locked)
			<-release
		})
	}
	purgeDone := make(chan error, 1)
	go func() {
		_, err := holder.Purge(ctx, now, month, 7*24*time.Hour, month)
		purgeDone <- err
	}()
	<-locked

	createDone := make(chan error, 1)
	go func() {
		createDone <- NewProvisionerStore(manager.GetDB()).CreateTask(ctx, newTask("pg-race-task", "pending", "pg-purge-race", 0, now))
	}()
	select {
	case err := <-createDone:
		t.Fatalf("the create finished while the purge held the agent's row (err=%v)", err)
	case <-time.After(300 * time.Millisecond):
	}

	close(release)
	require.NoError(t, <-purgeDone)
	require.NoError(t, <-createDone)

	// Either order is consistent: the purge removed an agent with no pending task, and the task came after.
	_, agentErr := NewProvisionerStore(manager.GetDB()).GetAgent(ctx, "pg-purge-race")
	assert.ErrorIs(t, agentErr, ErrAgentNotFound)
	_, err := NewProvisionerStore(manager.GetDB()).GetTask(ctx, "pg-race-task")
	assert.NoError(t, err)
}

// checkReRegisterReplacesToken reads whether a register found the id from the stored row. A MySQL DSN with
// clientFoundRows reports 1 affected row for the no-op insert of an existing id, and a store that took
// that for an insert would answer the holder with a token that authorizes nothing and keep the old one.
func checkReRegisterReplacesToken(t *testing.T, manager *Manager) {
	t.Helper()
	s := NewProvisionerStore(manager.GetDB())
	ctx := provisionerCtx(t)
	now := time.Now()
	register(t, s, adminActor, "found-rows", "tok-fr-1", now)

	_, created, err := s.RegisterAgent(ctx, ProvisionerActor{}, agentRow("found-rows", "tok-fr-x", now), testOfflineAfter)
	assert.ErrorIs(t, err, ErrAgentInUse, "an online id is not taken without its token")
	assert.False(t, created)
	_, created, err = s.RegisterAgent(ctx, tokenActor("tok-fr-1"), agentRow("found-rows", "tok-fr-2", now), testOfflineAfter)
	require.NoError(t, err)
	assert.False(t, created, "the id existed")
	_, err = s.ClaimTasks(ctx, tokenActor("tok-fr-1"), "found-rows", now)
	assert.ErrorIs(t, err, ErrUnauthorized, "the replaced token authorizes nothing")
	_, err = s.ClaimTasks(ctx, tokenActor("tok-fr-2"), "found-rows", now)
	assert.NoError(t, err, "the new token works")
}

func TestProvisionerStore_SQLite(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()
	checkProvisionerStore(t, manager)
}

// A claim whose writes are rolled back hands out nothing: the tasks are still pending in the database.
func TestProvisionerStore_AFailedClaimReturnsNoTask(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()
	ctx := provisionerCtx(t)
	s := NewProvisionerStore(manager.GetDB())
	now := time.Now().UTC()

	register(t, s, adminActor, "rolled", "tok-rolled", now)
	task := newTask("rb-1", "pending", "rolled", 0, now)
	task.Config = map[string]interface{}{"_error": "from an earlier run"}
	require.NoError(t, s.CreateTask(ctx, task))
	require.NoError(t, manager.GetDB().Exec(
		`CREATE TRIGGER refuse_config BEFORE UPDATE OF config ON provisioning_tasks BEGIN SELECT RAISE(ABORT, 'refused'); END`).Error)

	claimed, err := s.ClaimTasks(ctx, tokenActor("tok-rolled"), "rolled", now)

	require.ErrorContains(t, err, "SQLite error 1811", "control: the trigger refused the claim's write")
	assert.Empty(t, claimed)
	stored, err := s.GetTask(ctx, "rb-1")
	require.NoError(t, err)
	assert.Equal(t, "pending", stored.Status)
}

// checkRegisterRace has twenty callers register one new id with no token: one gets the id and the others
// find it in use. Any other error, a database deadlock included, fails the test by name. On SQLite the
// pool has one connection and the callers run one after another; only PostgreSQL and MySQL prove that the
// insert-first register does not deadlock.
func checkRegisterRace(t *testing.T, manager *Manager) {
	t.Helper()
	ctx := provisionerCtx(t)
	now := time.Now()

	const callers = 20
	var wins, inUse atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := NewProvisionerStore(manager.GetDB())
			_, _, err := s.RegisterAgent(ctx, ProvisionerActor{}, agentRow("race", fmt.Sprintf("tok-race-%d", i), now), testOfflineAfter)
			switch {
			case err == nil:
				wins.Add(1)
			case errors.Is(err, ErrAgentInUse):
				inUse.Add(1)
			default:
				t.Errorf("a concurrent register failed with a database error (a deadlock fails here): %v", err)
			}
		}()
	}
	wg.Wait()
	assert.EqualValues(t, 1, wins.Load(), "exactly one register gets the id")
	assert.EqualValues(t, callers-1, inUse.Load(), "every other register finds it in use")
}

// checkClaimOnce has two agents poll one unassigned task at once, twenty times: exactly one gets it each
// time. Run it last: every task it creates ends assigned, so it leaves nothing for another case to claim.
func checkClaimOnce(t *testing.T, manager *Manager) {
	t.Helper()
	ctx := provisionerCtx(t)
	now := time.Now()
	s := NewProvisionerStore(manager.GetDB())
	register(t, s, adminActor, "claim-a", "tok-claim-a", now)
	register(t, s, adminActor, "claim-b", "tok-claim-b", now)

	for round := 0; round < 20; round++ {
		taskID := fmt.Sprintf("once-%d", round)
		require.NoError(t, s.CreateTask(ctx, newTask(taskID, "pending", "", 0, now)))
		var claimed atomic.Int32
		var wg sync.WaitGroup
		for _, who := range []struct{ id, token string }{{"claim-a", "tok-claim-a"}, {"claim-b", "tok-claim-b"}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				tasks, err := NewProvisionerStore(manager.GetDB()).ClaimTasks(ctx, tokenActor(who.token), who.id, now)
				if err != nil {
					t.Errorf("a concurrent claim failed with a database error: %v", err)
					return
				}
				for _, task := range tasks {
					if task.TaskID == taskID {
						claimed.Add(1)
					}
				}
			}()
		}
		wg.Wait()
		require.EqualValues(t, 1, claimed.Load(), "round %d", round)
	}
}
