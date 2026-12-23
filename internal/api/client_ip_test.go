package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/api/middleware"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/metrics"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// Which address the server counts a request against (ginsys/shelly-manager#954). The proxy's address
// is the connection's; only a proxy named in security.trusted_proxies may name another one.

const (
	proxyAddr  = "10.0.0.1"
	directAddr = "192.0.2.10"
	xff        = "X-Forwarded-For"
	xRealIP    = "X-Real-IP"
)

type proxySettings struct {
	use     bool
	trusted []string
}

func behindProxy() proxySettings {
	return proxySettings{use: true, trusted: []string{proxyAddr, "10.0.1.0/24"}}
}

// proxiedRouter builds the production router with these proxy settings and a request limit of one.
func proxiedRouter(t *testing.T, p proxySettings) (*mux.Router, *Handler, *database.Manager) {
	t.Helper()
	t.Setenv(testModeEnv, "")

	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	msvc := metrics.NewService(db.GetDB(), logger, prometheus.NewRegistry())
	h := NewHandlerWithLogger(db, nil, testNotificationHandler(t, db), metrics.NewHandler(msvc, logger), logger)

	cfg := middleware.DefaultSecurityConfig()
	cfg.RateLimit = 1
	cfg.RateLimitWindow = time.Hour
	cfg.RateLimitByPath = map[string]int{}
	cfg.CORSAllowedOrigins = nil
	cfg.UseProxyHeaders = p.use
	cfg.TrustedProxies = p.trusted
	return SetupRoutesWithSecurity(h, logger, cfg, middleware.DefaultValidationConfig()), h, db
}

func getDevices(r http.Handler, remote string, headers http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil)
	req.RemoteAddr = remote + ":4000"
	req.Header = headers.Clone()
	req.Header.Set("User-Agent", browserUA)
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	return rr
}

// The headers of the nginx example in docs/security/TLS-CONFIGURATION.md.
func TestProxyHeadersAreAccepted(t *testing.T) {
	r, _, _ := proxiedRouter(t, proxySettings{})
	h := http.Header{}
	h.Set("Host", "manager.example.com")
	h.Set(xRealIP, "203.0.113.5")
	h.Set(xff, "203.0.113.5")
	h.Set("X-Forwarded-Proto", "https")
	h.Set("X-Forwarded-Host", "manager.example.com")
	h.Set("X-Forwarded-Port", "443")

	rr := getDevices(r, proxyAddr, h)
	assert.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
}

// With a limit of one, the second request is refused only when both count as the same client.
func TestRequestLimitClientAddress(t *testing.T) {
	header := func(pairs ...string) http.Header {
		h := http.Header{}
		for i := 0; i < len(pairs); i += 2 {
			h.Add(pairs[i], pairs[i+1])
		}
		return h
	}
	const same, apart = http.StatusTooManyRequests, http.StatusOK

	cases := []struct {
		name          string
		settings      proxySettings
		remote        string
		first, second http.Header
		want          int
	}{
		{"proxy headers off, forged X-Forwarded-For", proxySettings{}, directAddr,
			header(xff, "198.51.100.1"), header(xff, "198.51.100.2"), same},
		{"proxy headers off, forged X-Real-IP", proxySettings{}, directAddr,
			header(xRealIP, "198.51.100.1"), header(xRealIP, "198.51.100.2"), same},
		{"proxy headers off, connection from a listed proxy", proxySettings{trusted: []string{proxyAddr}}, proxyAddr,
			header(xff, "198.51.100.1"), header(xff, "198.51.100.2"), same},
		{"connection is not a trusted proxy", behindProxy(), directAddr,
			header(xff, "198.51.100.1"), header(xff, "198.51.100.2"), same},
		{"no trusted proxy listed", proxySettings{use: true}, proxyAddr,
			header(xff, "198.51.100.1"), header(xff, "198.51.100.2"), same},
		{"right-most entry that is no trusted proxy", behindProxy(), proxyAddr,
			header(xff, "198.51.100.1, 203.0.113.5, 10.0.1.7"), header(xff, "198.51.100.2, 203.0.113.5, 10.0.1.7"), same},
		{"two header lines are one list", behindProxy(), proxyAddr,
			header(xff, "198.51.100.1", xff, "203.0.113.5"), header(xff, "198.51.100.2", xff, "203.0.113.5"), same},
		{"a client named on an earlier header line", behindProxy(), proxyAddr,
			header(xff, "203.0.113.5", xff, "10.0.1.7"), header(xff, "203.0.113.6", xff, "10.0.1.7"), apart},
		{"an entry that is no address stops the walk", behindProxy(), proxyAddr,
			header(xff, "198.51.100.1, unknown", xRealIP, "198.51.100.3"),
			header(xff, "198.51.100.2, unknown", xRealIP, "198.51.100.4"), same},
		{"two clients behind the proxy", behindProxy(), proxyAddr,
			header(xff, "203.0.113.5"), header(xff, "203.0.113.6"), apart},
		{"two clients with the same left entry", behindProxy(), proxyAddr,
			header(xff, "198.51.100.1, 203.0.113.5"), header(xff, "198.51.100.1, 203.0.113.6"), apart},
		{"X-Real-IP from a trusted proxy that sends no X-Forwarded-For", behindProxy(), proxyAddr,
			header(xRealIP, "203.0.113.5"), header(xRealIP, "203.0.113.6"), apart},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, _, _ := proxiedRouter(t, c.settings)
			require.Equal(t, http.StatusOK, getDevices(r, c.remote, c.first).Code)
			assert.Equal(t, c.want, getDevices(r, c.remote, c.second).Code)
		})
	}
}

// /metrics/ws has its own chain, so it needs its own proof that the settings reach it.
func TestWebSocketLimitClientAddress(t *testing.T) {
	r, h, _ := proxiedRouter(t, proxySettings{use: true, trusted: []string{"127.0.0.1"}})
	hub := h.MetricsHandler.GetWebSocketHub()
	hub.SetConnectionLimitPerIP(1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go hub.Run(ctx)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	// Each dial writes a new left entry, as a caller who tries to pass the limit does.
	dials := 0
	dial := func(client string) int {
		dials++
		header := http.Header{}
		header.Set(xff, fmt.Sprintf("198.51.100.%d, %s", dials%250+1, client))
		conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/metrics/ws", header)
		if resp != nil {
			defer func() { _ = resp.Body.Close() }()
		}
		if err != nil {
			if resp == nil {
				return 0
			}
			return resp.StatusCode
		}
		t.Cleanup(func() { _ = conn.Close() })
		return resp.StatusCode
	}

	require.Equal(t, http.StatusSwitchingProtocols, dial("203.0.113.5"))
	// The hub counts a connection just after the upgrade, so ask until it does.
	require.Eventually(t, func() bool { return dial("203.0.113.5") == http.StatusTooManyRequests }, 5*time.Second, 50*time.Millisecond)
	// Another client behind the same proxy has its own count. Without the middleware on this route,
	// both would count as the proxy and this dial would be refused.
	assert.Equal(t, http.StatusSwitchingProtocols, dial("203.0.113.6"))
}

// The address a register stores for an agent follows the same rule.
func TestRegisterClientAddress(t *testing.T) {
	cases := []struct {
		name     string
		settings proxySettings
		remote   string
		want     string
	}{
		{"forged header without a proxy", proxySettings{}, directAddr, directAddr},
		{"behind a trusted proxy", behindProxy(), proxyAddr, "203.0.113.5"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, _, db := proxiedRouter(t, c.settings)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/provisioner/agents/register",
				strings.NewReader(`{"id":"agent-954","hostname":"h-954"}`))
			req.RemoteAddr = c.remote + ":4000"
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", browserUA)
			req.Header.Set(xff, "198.51.100.1, 203.0.113.5")
			rr := httptest.NewRecorder()
			r.ServeHTTP(rr, req)
			require.Equal(t, http.StatusCreated, rr.Code, rr.Body.String())

			agent, err := database.NewProvisionerStore(db.GetDB()).GetAgent(registryDeadline(t), "agent-954")
			require.NoError(t, err)
			assert.Equal(t, c.want, agent.IP)
		})
	}
}
