package provisioning

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/provisioning/named"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// An agent the manager no longer knows has no session work, so it does not keep asking at the session's pace.
func TestAPIClient_ALostRegistrationDropsTheSessionWork(t *testing.T) {
	testutil.SkipIfNoSocketPermissions(t)
	logger, err := logging.New(logging.Config{Level: "info", Format: "text", Output: "stdout"})
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/provisioner/agents/register":
			writeEnvelope(t, w, http.StatusCreated, map[string]any{"agent_id": "a", "status": "registered"})
		case r.Method == http.MethodGet:
			writeEnvelope(t, w, http.StatusOK, map[string]any{
				"tasks": []any{}, "count": 0, "session": map[string]any{"scan": true, "poll_after_seconds": 5},
			})
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(server.Close)
	client := NewAPIClient(server.URL, "k", "a", logger)
	require.NoError(t, client.EnsureRegistered("h", nil, nil))
	_, err = client.PollTasks()
	require.NoError(t, err)
	require.NotNil(t, client.SessionWork(), "control: the poll gave session work")

	require.Error(t, client.ReportScan(named.ScanReport{}))

	assert.Nil(t, client.SessionWork())
}
