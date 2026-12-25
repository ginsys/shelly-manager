package main

import (
	"errors"
	"net/http"

	"github.com/ginsys/shelly-manager/internal/provisioning"
)

// report is the result of a task that the manager has not taken.
type report struct {
	status  string
	result  map[string]interface{}
	failure string
}

// unsent holds those results by task id. It is in memory only: a restart of the agent loses them.
var unsent = map[string]report{}

// sendReport sends the held result of one task. It keeps the result when the manager may take it later, and
// returns an error when the manager cannot be reached or does not know the agent.
func sendReport(taskID string) error {
	held := unsent[taskID]
	err := apiClient.UpdateTaskStatus(taskID, held.status, held.result, held.failure)
	entry := logger.WithFields(map[string]any{"task_id": taskID, "status": held.status, "component": "agent"})
	var answer *provisioning.HTTPError
	switch {
	case err == nil:
	case !errors.As(err, &answer) || answer.StatusCode == http.StatusUnauthorized:
		entry.Warn("The result of a task is kept until the manager can be reached")
		return err
	case answer.StatusCode == http.StatusRequestTimeout || answer.StatusCode == http.StatusTooManyRequests ||
		answer.StatusCode >= http.StatusInternalServerError:
		entry.Warn("The result of a task is kept and sent again at the next poll")
		return nil
	default:
		entry.Error("The manager refused the result of a task, it is not sent again")
	}
	delete(unsent, taskID)
	return nil
}

// sendReports sends every held result, and stops when the manager cannot be reached.
func sendReports() error {
	for taskID := range unsent {
		if err := sendReport(taskID); err != nil {
			return err
		}
	}
	return nil
}
