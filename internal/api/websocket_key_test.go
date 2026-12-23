package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/metrics"
)

const socketAdmin = "admin-secret"

// keyServer is one server of the live connection on the database of cfg.
type keyServer struct {
	url string
	db  *gorm.DB
}

func newKeyServer(t *testing.T, cfg provider.DatabaseConfig) keyServer {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	manager, err := database.NewManagerWithLogger(cfg, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })
	handler := metrics.NewHandler(metrics.NewService(manager.GetDB(), logger, prometheus.NewRegistry()), logger)
	handler.SetAdminAPIKey(socketAdmin)
	r := mux.NewRouter()
	r.HandleFunc("/api/v1/metrics/ws-key", handler.IssueWebSocketKey).Methods("POST")
	r.HandleFunc("/metrics/ws", handler.HandleWebSocket).Methods("GET")
	return keyServer{url: serveLive(t, r, handler), db: manager.GetDB()}
}

// serveLive serves r with the hub of handler running, and returns the server's address.
func serveLive(t *testing.T, r http.Handler, handler *metrics.Handler) string {
	t.Helper()
	before := liveGoroutines()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go handler.GetWebSocketHub().Run(ctx)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	// Registered last, so it runs first. A hub stopped while it still serves a connection leaves a
	// goroutine blocked for good; earlier tests of the package can have left some.
	t.Cleanup(func() {
		require.Eventually(t, func() bool { return liveGoroutines() <= before },
			5*time.Second, 10*time.Millisecond, "a live connection is still being served")
	})
	return srv.URL
}

// liveGoroutines counts the goroutines that serve live connections, in the whole test process.
func liveGoroutines() int {
	stacks := make([]byte, 1<<22)
	return bytes.Count(stacks[:runtime.Stack(stacks, true)], []byte("(*WebSocketHub).HandleWebSocket"))
}

// askKey asks url for a connection key with the given admin key.
func askKey(t *testing.T, url, admin string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url+"/api/v1/metrics/ws-key", nil)
	require.NoError(t, err)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	if admin != "" {
		req.Header.Set("Authorization", "Bearer "+admin)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var answer struct {
		Data struct {
			Key string `json:"key"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&answer))
	return answer.Data.Key
}

// dialLive opens the live connection at url and closes it again; it returns the status, 101 when it
// opened and 0 when there was no answer.
func dialLive(url, query, bearer string) int {
	header := http.Header{}
	if bearer != "" {
		header.Set("Authorization", "Bearer "+bearer)
	}
	conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(url, "http")+"/metrics/ws"+query, header)
	if resp != nil {
		defer func() { _ = resp.Body.Close() }()
	}
	if conn != nil {
		_ = conn.Close()
	}
	if resp == nil || (err == nil && conn == nil) {
		return 0
	}
	return resp.StatusCode
}

func sqliteKeyConfig(t *testing.T) provider.DatabaseConfig {
	// `make test` sets the test mode, which locks a SQLite file to one server.
	t.Setenv("SHELLY_SECURITY_VALIDATION_TEST_MODE", "")
	return provider.DatabaseConfig{Provider: "sqlite", DSN: filepath.Join(t.TempDir(), "shelly.db"), LogLevel: "error"}
}

// A key from one server opens on another server of the same database, once.
func checkKeyOnTwoServers(t *testing.T, cfg provider.DatabaseConfig) {
	first, second := newKeyServer(t, cfg), newKeyServer(t, cfg)
	query := "?key=" + askKey(t, first.url, socketAdmin)

	assert.Equal(t, http.StatusSwitchingProtocols, dialLive(second.url, query, ""))
	assert.Equal(t, http.StatusUnauthorized, dialLive(first.url, query, ""), "a second use where it was made")
	assert.Equal(t, http.StatusUnauthorized, dialLive(second.url, query, ""), "a second use where it opened")
}

// Two connections bring one key to two servers. Each is held just before its statement until both
// are there, so the statements meet; exactly one connection opens.
func checkKeyUsedByTwoAtOnce(t *testing.T, cfg provider.DatabaseConfig) {
	servers := []keyServer{newKeyServer(t, cfg), newKeyServer(t, cfg)}
	query := "?key=" + askKey(t, servers[0].url, socketAdmin)

	var arrived sync.WaitGroup
	arrived.Add(len(servers))
	all := make(chan struct{})
	go func() { arrived.Wait(); close(all) }()
	var met atomic.Int32
	for _, server := range servers {
		require.NoError(t, server.db.Callback().Delete().Before("gorm:delete").Register("test:meet", func(tx *gorm.DB) {
			if tx.Statement.Table != "websocket_keys" {
				return
			}
			arrived.Done()
			select {
			case <-all:
				met.Add(1)
			case <-time.After(10 * time.Second):
				_ = tx.AddError(errors.New("the other connection did not arrive"))
			}
		}))
	}

	statuses := make([]int, len(servers))
	var wg sync.WaitGroup
	for i, server := range servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses[i] = dialLive(server.url, query, "")
		}()
	}
	wg.Wait()

	require.Equal(t, int32(2), met.Load(), "the two uses did not meet")
	assert.ElementsMatch(t, []int{http.StatusSwitchingProtocols, http.StatusUnauthorized}, statuses)
}

func TestWebSocketKey_TwoServers(t *testing.T) {
	t.Run("one after the other", func(t *testing.T) { checkKeyOnTwoServers(t, sqliteKeyConfig(t)) })
	t.Run("at once", func(t *testing.T) { checkKeyUsedByTwoAtOnce(t, sqliteKeyConfig(t)) })
}

func TestWebSocketKeyProviders_TwoServers(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name+"/one after the other", func(t *testing.T) { checkKeyOnTwoServers(t, serverExportConfig(t, name)) })
		t.Run(name+"/at once", func(t *testing.T) { checkKeyUsedByTwoAtOnce(t, serverExportConfig(t, name)) })
	}
}

// Both routers: the key route is behind the admin guard, `?token=` no longer opens, a bearer header
// does, and without an admin key the connection is open.
func TestWebSocketKey_Routers(t *testing.T) {
	for name, testRouter := range map[string]bool{"production": false, "test mode": true} {
		t.Run(name, func(t *testing.T) {
			r, h := managedRouter(t, managedSetup{admin: socketAdmin, testRouter: testRouter})
			url := serveLive(t, r, h.MetricsHandler)

			assert.Equal(t, http.StatusUnauthorized, call(r, "POST", "/api/v1/metrics/ws-key", "", nil).Code)
			key := askKey(t, url, socketAdmin)
			require.NotEmpty(t, key)
			assert.Equal(t, http.StatusUnauthorized, dialLive(url, "?token="+socketAdmin, ""))
			assert.Equal(t, http.StatusSwitchingProtocols, dialLive(url, "", socketAdmin))
			assert.Equal(t, http.StatusSwitchingProtocols, dialLive(url, "?key="+key, ""))
		})
		t.Run(name+", no admin key", func(t *testing.T) {
			r, h := managedRouter(t, managedSetup{testRouter: testRouter})
			url := serveLive(t, r, h.MetricsHandler)

			assert.Empty(t, askKey(t, url, ""))
			assert.Equal(t, http.StatusSwitchingProtocols, dialLive(url, "", ""))
		})
	}
}

func TestWebSocketKey_RotatingTheAdminKeyEndsEarlierKeys(t *testing.T) {
	r, h := managedRouter(t, managedSetup{admin: socketAdmin})
	h.ShareAdminKey() // as the server does, so that one rotation switches every handler
	url := serveLive(t, r, h.MetricsHandler)
	before := askKey(t, url, socketAdmin)

	w := call(r, "POST", "/api/v1/admin/rotate-admin-key", `{"new_key":"the-next-admin-key"}`, keyHeader(socketAdmin))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	assert.Equal(t, http.StatusUnauthorized, dialLive(url, "?key="+before, ""))
	assert.Equal(t, http.StatusSwitchingProtocols, dialLive(url, "?key="+askKey(t, url, "the-next-admin-key"), ""))
}
