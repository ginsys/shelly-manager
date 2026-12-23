package database_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/api"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/discovery"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/notification"
	"github.com/ginsys/shelly-manager/internal/service"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

const standInMAC = "A4CF12345678"

// standInDevice is a Gen1 device on the loopback that keeps the name written to it.
func standInDevice(t *testing.T, onWrite func()) string {
	t.Helper()
	var name atomic.Value
	name.Store("")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/shelly":
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "SHPLG-S", "mac": standInMAC, "auth": false, "fw": "1.14.0"})
		case r.URL.Path == "/settings" && r.Method == http.MethodPost:
			_ = r.ParseForm()
			if v := r.Form.Get("name"); v != "" {
				name.Store(v)
			}
			if onWrite != nil {
				onWrite()
			}
			_, _ = w.Write([]byte(`{}`))
		case r.URL.Path == "/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": name.Load().(string)})
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://")
}

// testServer is one server: its database and the real HTTP routes on it.
type testServer struct {
	db  *database.Manager
	url string
}

func startServer(t *testing.T, cfg provider.DatabaseConfig) testServer {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	cfg.LogLevel = "silent"
	db, err := database.NewManagerWithLogger(cfg, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	shelly := service.NewService(db, testutil.TestConfig())
	shelly.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) { return nil, nil })
	mail := notification.NewService(db.GetDB(), logger, notification.EmailSMTPConfig{})
	handler := api.NewHandlerWithLogger(db, shelly, notification.NewHandler(mail, logger), nil, logger)
	routes := httptest.NewServer(api.SetupRoutesWithLogger(handler, logger))
	t.Cleanup(routes.Close)
	return testServer{db: db, url: routes.URL}
}

func addStandIn(t *testing.T, s testServer, addr string) uint {
	t.Helper()
	device := testutil.TestDevice()
	device.IP, device.MAC = addr, standInMAC
	require.NoError(t, s.db.AddDevice(device))
	require.NoError(t, s.db.GetDB().Create(&configuration.DeviceConfig{
		DeviceID: device.ID, Config: json.RawMessage(`{"name":"exported"}`), SyncStatus: "pending",
	}).Error)
	return device.ID
}

// call asks a server and returns the status and the body; status 0 where it got no answer.
func (s testServer) call(method, path, body string) (int, string) {
	req, err := http.NewRequest(method, s.url+path, strings.NewReader(body))
	if err != nil {
		return 0, err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "shelly-manager-test")
	res, err := (&http.Client{Timeout: time.Minute}).Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer func() { _ = res.Body.Close() }()
	answer, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(answer)
}

func (s testServer) apply(id uint, name string) (int, string) {
	return s.call(http.MethodPost, "/api/v1/config/bulk-apply",
		fmt.Sprintf(`{"device_ids":[%d],"config":{"system":{"device":{"name":%q}}}}`, id, name))
}

func (s testServer) requireServes(t *testing.T, id uint, name string) {
	t.Helper()
	status, body := s.apply(id, name)
	require.Equal(t, http.StatusOK, status, body)
	require.Contains(t, body, `"applied":1`)
	s.requireReads(t)
}

func (s testServer) requireReads(t *testing.T) {
	t.Helper()
	for _, path := range []string{"/readyz", "/api/v1/devices"} {
		status, body := s.call(http.MethodGet, path, "")
		require.Equal(t, http.StatusOK, status, "%s: %s", path, body)
	}
}

// A running server keeps serving requests and applying to a device while a second server adds a step.
func testServesWhileAStepIsAdded(t *testing.T, cfg provider.DatabaseConfig) {
	database.ShortServerTimes(t)
	old := startServer(t, cfg)
	id := addStandIn(t, old, standInDevice(t, nil))
	old.requireServes(t, id, "before")

	inside, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	t.Cleanup(finish)
	database.AddStep(t, 0, func(db *gorm.DB) error {
		close(inside)
		<-release
		return db.Exec("CREATE TABLE probe_step (id integer)").Error
	})
	started := make(chan error, 1)
	go func() {
		logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
		if err == nil {
			var db *database.Manager
			if db, err = database.NewManagerWithLogger(cfg, logger); err == nil {
				err = db.Close()
			}
		}
		started <- err
	}()
	select {
	case <-inside:
	case err := <-started:
		t.Fatalf("the start ended before its step: %v", err)
	case <-time.After(time.Minute):
		t.Fatal("the step did not begin")
	}
	// The step is held until the requests are answered, so none of them waited for its end. On SQLite
	// a step holds the database's write lock, so there only reads are answered meanwhile.
	if cfg.Provider == "sqlite" {
		old.requireReads(t)
	} else {
		old.requireServes(t, id, "during")
	}
	finish()
	require.NoError(t, <-started)
	old.requireServes(t, id, "after")
}

func TestUpgrade_ServesWhileAStepIsAdded(t *testing.T) {
	testServesWhileAStepIsAdded(t, provider.DatabaseConfig{Provider: "sqlite", DSN: filepath.Join(t.TempDir(), "shelly.db")})
}

func TestUpgradeProviders_ServesWhileAStepIsAdded(t *testing.T) {
	for _, target := range database.ServerTargets() {
		t.Run(target.Name, func(t *testing.T) { testServesWhileAStepIsAdded(t, target.Open(t)) })
	}
}
