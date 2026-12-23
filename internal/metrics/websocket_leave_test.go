package metrics

import (
	"context"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// A client that leaves before its first message is built gets nothing, and the server keeps running.
// The hub used to send on the channel it had closed, which ends the process.
func TestWebSocketHub_ClientLeavesBeforeItsFirstMessage(t *testing.T) {
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	db := setupTestDB(t)
	// A second connection to ":memory:" would see no tables, and the collection would fail before the send.
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	hub := NewWebSocketHub(NewService(db, logger, prometheus.NewRegistry()), logger)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go hub.Run(ctx)
	_, err = hub.collectDashboardMetrics(ctx)
	require.NoError(t, err, "a failed collection returns before the send this test is about")

	client := &WebSocketClient{hub: hub, send: make(chan *MetricsUpdate, 1)}
	hub.register <- client
	hub.unregister <- client
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for range client.send { // until the hub closes it
		}
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the hub did not close the client's channel")
	}

	// The first message of a client that has left, made now rather than by chance.
	hub.sendInitialMetrics(client)
}
