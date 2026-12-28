package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/gorilla/mux"

	"github.com/ginsys/shelly-manager/internal/agentkey"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/provisioning"
	"github.com/ginsys/shelly-manager/internal/provisioning/named"
	"github.com/ginsys/shelly-manager/internal/redact"
)

// UI-facing DTOs for the `/api/v1/provisioning/*` endpoints. The backend keeps
// tasks/agents in the database (see provisioner_handlers.go) with snake_case
// field names and agent-oriented status vocabulary; the UI expects camelCase
// fields and a coarser status set. These DTOs + translators bridge the two so
// the frontend contract stays stable.

type uiProvisioningTask struct {
	ID            string                 `json:"id"`
	DeviceID      string                 `json:"deviceId,omitempty"`
	DeviceName    string                 `json:"deviceName,omitempty"`
	Status        string                 `json:"status"`
	TaskType      string                 `json:"taskType"`
	Configuration map[string]interface{} `json:"config,omitempty"`
	Result        map[string]interface{} `json:"result,omitempty"`
	Error         string                 `json:"error,omitempty"`
	CreatedAt     time.Time              `json:"createdAt"`
	UpdatedAt     time.Time              `json:"updatedAt"`
	// Device is what the agent read from the device of a named task.
	Device *uiTaskDevice `json:"device,omitempty"`
	// WaitingForAgentUpdate: a named task waits, and no agent that could take it can do it.
	WaitingForAgentUpdate bool `json:"waitingForAgentUpdate,omitempty"`
}

type uiTaskDevice struct {
	MAC        string `json:"mac"`
	Model      string `json:"model"`
	Generation int    `json:"generation"`
}

// uiProvisioningAgent is an agent as the page shows it. EnrolmentState is the row's state (a keyless row is
// legacy) and Fingerprint is the key's fingerprint in the readable form, empty for a keyless row. Never the
// key, the challenge or the token hash.
type uiProvisioningAgent struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Status         string    `json:"status"`
	Version        string    `json:"version"`
	Capabilities   []string  `json:"capabilities"`
	LastSeen       time.Time `json:"lastSeen"`
	EnrolmentState string    `json:"enrolmentState"`
	Fingerprint    string    `json:"fingerprint,omitempty"`
}

type uiCreateTaskRequest struct {
	DeviceID      string                 `json:"deviceId"`
	TaskType      string                 `json:"taskType"`
	Configuration map[string]interface{} `json:"config,omitempty"`
	// For provision_named_device: the new device's own network, and the network it is to join.
	DeviceNetwork string `json:"deviceNetwork,omitempty"`
	TargetSSID    string `json:"targetSsid,omitempty"`
	Password      string `json:"password,omitempty"`
}

// mapInternalToUIStatus collapses internal task statuses into the four
// values the UI filter/state machine expects.
func mapInternalToUIStatus(internal string) string {
	switch internal {
	case "assigned", "in_progress":
		return "running"
	case "pending", "completed", "failed":
		return internal
	default:
		return internal
	}
}

// agentStatus derives the UI-facing agent status from LastSeen timestamp,
// using the registry's freshness threshold, agentOfflineAfter.
func agentStatus(agent *database.ProvisionerAgent) string {
	if time.Since(agent.LastSeen) > agentOfflineAfter {
		return "offline"
	}
	if agent.Status != "" {
		return agent.Status
	}
	return "online"
}

// toUITask translates an internal ProvisioningTask to its UI representation.
// deviceName is resolved by MAC lookup when the task carries DeviceMAC, and is else the network name of
// the new device. Secrets of the config are masked in the task itself, which the caller only shows.
func (h *Handler) toUITask(task *database.ProvisioningTask) uiProvisioningTask {
	redact.Mask(task.Config, redact.Placeholder)
	out := uiProvisioningTask{
		ID:            task.TaskID,
		Status:        mapInternalToUIStatus(task.Status),
		TaskType:      task.Type,
		Configuration: task.Config,
		CreatedAt:     task.CreatedAt,
		UpdatedAt:     task.UpdatedAt,
	}

	// A named task sets up the device of its network name, whatever stored device it mentions.
	if task.DeviceMAC != "" && task.Type != provisioning.TaskNamedDevice && h.DB != nil {
		if dev, err := h.DB.GetDeviceByMAC(task.DeviceMAC); err == nil && dev != nil {
			out.DeviceID = strconv.FormatUint(uint64(dev.ID), 10)
			out.DeviceName = dev.Name
		}
	}

	if name, ok := task.Config[provisioning.TaskDeviceSSID].(string); ok && out.DeviceName == "" {
		out.DeviceName = name
	}

	if said, ok := task.Config[database.TaskDeviceReport].(map[string]interface{}); ok {
		mac, _ := said["mac"].(string)
		model, _ := said["model"].(string)
		generation, _ := said["generation"].(float64)
		out.Device = &uiTaskDevice{MAC: configuration.ColonMAC(mac), Model: model, Generation: int(generation)}
	}

	if result, ok := task.Config["_result"].(map[string]interface{}); ok {
		out.Result = result
	}
	if errMsg, ok := task.Config["_error"].(string); ok {
		out.Error = errMsg
	}

	return out
}

func toUIAgent(agent *database.ProvisionerAgent) uiProvisioningAgent {
	capabilities := agent.Capabilities
	if capabilities == nil {
		capabilities = []string{}
	}
	fingerprint := ""
	if agent.Fingerprint != nil {
		fingerprint = agentkey.Readable(*agent.Fingerprint)
	}
	return uiProvisioningAgent{
		ID:             agent.AgentID,
		Name:           agent.Hostname,
		Status:         agentStatus(agent),
		Version:        agent.Version,
		Capabilities:   capabilities,
		LastSeen:       agent.LastSeen,
		EnrolmentState: agent.State(),
		Fingerprint:    fingerprint,
	}
}

// resolveDeviceMAC looks up the MAC address for a numeric device ID carried
// in a UI request. Empty deviceId is allowed (task may target any agent).
func (h *Handler) resolveDeviceMAC(deviceID string) (string, error) {
	if deviceID == "" {
		return "", nil
	}
	id, err := strconv.ParseUint(deviceID, 10, 32)
	if err != nil {
		return "", fmt.Errorf("deviceId must be a numeric device id")
	}
	dev, err := h.DB.GetDevice(uint(id))
	if err != nil {
		return "", fmt.Errorf("device not found")
	}
	// The agent compares this text with the MAC that it writes with colons.
	return configuration.ColonMAC(dev.MAC), nil
}

// ListProvisioningTasksUI handles GET /api/v1/provisioning/tasks
func (h *Handler) ListProvisioningTasksUI(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}

	statusFilter := r.URL.Query().Get("status")

	tasks, err := h.provisionerStore().ListTasks(r.Context())
	if err != nil {
		h.writeProvisionerError(w, r, err)
		return
	}

	sort.Slice(tasks, func(i, j int) bool {
		return tasks[i].CreatedAt.After(tasks[j].CreatedAt)
	})

	uiTasks := make([]uiProvisioningTask, 0, len(tasks))
	for i := range tasks {
		ui := h.toUITask(&tasks[i])
		if statusFilter != "" && ui.Status != statusFilter {
			continue
		}
		uiTasks = append(uiTasks, ui)
	}

	h.responseWriter().WriteSuccess(w, r, map[string]interface{}{
		"tasks": uiTasks,
		"count": len(uiTasks),
	})
}

// GetProvisioningTaskUI handles GET /api/v1/provisioning/tasks/{id}
func (h *Handler) GetProvisioningTaskUI(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}

	task, err := h.provisionerStore().GetTask(r.Context(), mux.Vars(r)["id"])
	if errors.Is(err, database.ErrTaskNotFound) {
		h.responseWriter().WriteNotFoundError(w, r, "Provisioning task")
		return
	}
	if err != nil {
		h.writeProvisionerError(w, r, err)
		return
	}

	out := h.toUITask(&task)
	out.WaitingForAgentUpdate = h.waitsForAgentUpdate(r.Context(), &task)
	h.responseWriter().WriteSuccess(w, r, out)
}

// waitsForAgentUpdate says whether a named task waits and no agent that could take it can read the device
// first. With no agent at all, or when the agents cannot be read, it says nothing.
func (h *Handler) waitsForAgentUpdate(ctx context.Context, task *database.ProvisioningTask) bool {
	if task.Type != provisioning.TaskNamedDevice || task.Status != "pending" {
		return false
	}
	agents, err := h.provisionerStore().ListAgents(ctx)
	if err != nil {
		return false
	}
	older := false
	for i := range agents {
		switch agents[i].State() {
		case database.EnrolmentPending, database.EnrolmentPreapproved, database.EnrolmentRejected:
			continue
		case database.EnrolmentLegacy:
			if h.strictEnrolment {
				continue // a keyless agent takes no task there
			}
		}
		if task.AgentID != "" && agents[i].AgentID != task.AgentID {
			continue
		}
		if slices.Contains(agents[i].Capabilities, named.CapabilityReportsDevice) {
			return false
		}
		older = true
	}
	return older
}

// CreateProvisioningTaskUI handles POST /api/v1/provisioning/tasks
func (h *Handler) CreateProvisioningTaskUI(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}

	var req uiCreateTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.responseWriter().WriteValidationError(w, r, "Invalid JSON request body")
		return
	}
	if req.TaskType == "" {
		h.responseWriter().WriteValidationError(w, r, "taskType is required")
		return
	}
	if h.tooLongForRegistry(w, r, "taskType", req.TaskType) {
		return
	}

	mac, err := h.resolveDeviceMAC(req.DeviceID)
	if err != nil {
		h.responseWriter().WriteValidationError(w, r, err.Error())
		return
	}

	config := req.Configuration
	if req.TaskType == provisioning.TaskNamedDevice {
		if config == nil {
			config = map[string]interface{}{}
		}
		config[provisioning.TaskDeviceSSID], config["password"] = req.DeviceNetwork, req.Password
	}
	if refusal := taskRefusal(req.TaskType, req.TargetSSID, config); refusal != "" {
		h.responseWriter().WriteValidationError(w, r, refusal)
		return
	}

	task, err := h.createTask(r.Context(), req.TaskType, mac, req.TargetSSID, config)
	if err != nil {
		h.writeProvisionerError(w, r, err)
		return
	}
	h.responseWriter().WriteCreated(w, r, h.toUITask(task))
}

// createTask builds and stores a pending task.
func (h *Handler) createTask(ctx context.Context, taskType, deviceMAC, targetSSID string, config map[string]interface{}) (*database.ProvisioningTask, error) {
	if config == nil {
		config = map[string]interface{}{}
	}
	now := time.Now()
	task := &database.ProvisioningTask{
		TaskID:     fmt.Sprintf("task_%d", now.UnixNano()),
		Type:       taskType,
		DeviceMAC:  deviceMAC,
		TargetSSID: targetSSID,
		Config:     config,
		Status:     "pending",
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := h.provisionerStore().CreateTask(ctx, task); err != nil {
		return nil, err
	}

	h.logger.WithFields(map[string]any{
		"task_id":    task.TaskID,
		"task_type":  taskType,
		"device_mac": deviceMAC,
		"component":  "provisioning_ui",
	}).Info("UI-initiated provisioning task created")

	return task, nil
}

// CancelProvisioningTaskUI handles POST /api/v1/provisioning/tasks/{id}/cancel
//
// For unassigned tasks this is a clean flip to "failed" with error="canceled".
// An agent that already holds the task is not stopped: it finishes its run. The task
// stays canceled, and the agent's report is kept in its result.
func (h *Handler) CancelProvisioningTaskUI(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}

	task, err := h.provisionerStore().CancelTask(r.Context(), mux.Vars(r)["id"], time.Now())
	if errors.Is(err, database.ErrTaskNotFound) {
		h.responseWriter().WriteNotFoundError(w, r, "Provisioning task")
		return
	}
	if err != nil {
		h.writeProvisionerError(w, r, err)
		return
	}

	h.responseWriter().WriteSuccess(w, r, h.toUITask(&task))
}

// ListProvisioningAgentsUI handles GET /api/v1/provisioning/agents
func (h *Handler) ListProvisioningAgentsUI(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}

	agents, err := h.provisionerStore().ListAgents(r.Context()) // by hostname
	if err != nil {
		h.writeProvisionerError(w, r, err)
		return
	}

	uiAgents := make([]uiProvisioningAgent, 0, len(agents))
	for i := range agents {
		uiAgents = append(uiAgents, toUIAgent(&agents[i]))
	}

	h.responseWriter().WriteSuccess(w, r, map[string]interface{}{
		"agents": uiAgents,
		"count":  len(uiAgents),
	})
}

// GetProvisioningAgentStatusUI handles GET /api/v1/provisioning/agents/{id}/status
func (h *Handler) GetProvisioningAgentStatusUI(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}

	agent, err := h.provisionerStore().GetAgent(r.Context(), mux.Vars(r)["id"])
	if errors.Is(err, database.ErrAgentNotFound) {
		h.responseWriter().WriteNotFoundError(w, r, "Provisioning agent")
		return
	}
	if err != nil {
		h.writeProvisionerError(w, r, err)
		return
	}

	h.responseWriter().WriteSuccess(w, r, toUIAgent(&agent))
}
