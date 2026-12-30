package api

import (
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"

	"github.com/ginsys/shelly-manager/internal/api/middleware"
	"github.com/ginsys/shelly-manager/internal/logging"
	imetrics "github.com/ginsys/shelly-manager/internal/metrics"
	"github.com/ginsys/shelly-manager/internal/security"
)

// httpMetricsMiddleware registers Prometheus HTTP metrics once. Tests build
// SetupRoutesWithSecurity more than once in a process, and promauto panics
// on a second registration against the default registerer. The server calls
// this once.
var (
	httpMetricsOnce sync.Once
	httpMetricsMW   func(http.Handler) http.Handler
)

func httpMetricsMiddleware() func(http.Handler) http.Handler {
	httpMetricsOnce.Do(func() {
		httpMetricsMW = imetrics.NewHTTPMetrics(nil).HTTPMiddleware()
	})
	return httpMetricsMW
}

// The names of the routes that have a request deadline of their own.
const (
	bulkApplyRouteName   = "bulk-apply"
	configApplyRouteName = "config-apply"
	backupRouteName      = "backup-create"

	backupDownloadRouteName = "backup-download"
)

// backupDeadline covers a backup of a database without a file of its own, which is first copied, and
// the download of a large file.
var backupDeadline = 5 * time.Minute // a test shortens it

// routeDeadline is the request deadline of the route the request matched, where it has one of its
// own: only a route that carries one of the names above, or restoreRouteName, set where the routes
// are registered. Every other route gets the default of the security configuration.
func routeDeadline(r *http.Request) (time.Duration, bool) {
	route := mux.CurrentRoute(r)
	if route == nil {
		return 0, false
	}
	switch route.GetName() {
	case bulkApplyRouteName:
		return bulkApplyDeadline, true
	case configApplyRouteName:
		return configApplyDeadline, true
	case dhcpApplyRouteName:
		return dhcpApplyDeadline, true
	case backupRouteName, backupDownloadRouteName, restoreRouteName, restorePreviewRouteName, backupUploadRouteName:
		return backupDeadline, true
	}
	return 0, false
}

// hasOwnBodyLimit reports the one route whose handler sets the limit of its request body itself.
func hasOwnBodyLimit(r *http.Request) bool {
	route := mux.CurrentRoute(r)
	return route != nil && route.GetName() == backupUploadRouteName
}

// cutStalledUpload gives the connection of the upload route a read deadline. The deadline of the
// request ends the handler's context, which does not end a read that waits for the client, and the
// upload holds its lock and the request gate while it reads. It needs the writer of the server, so it
// is the first middleware. net/http sets the deadline anew for the next request on the connection.
func cutStalledUpload(config *middleware.SecurityConfig, logger *logging.Logger) mux.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if config.RequestTimeout > 0 && hasOwnBodyLimit(r) {
				deadline, _ := routeDeadline(r)
				err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(deadline))
				if err != nil && !errors.Is(err, http.ErrNotSupported) { // a test's recorder has no connection
					logger.Warn("The upload has no read deadline", "error", err)
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// SetupRoutes configures all API routes
func SetupRoutes(handler *Handler) *mux.Router {
	return SetupRoutesWithLogger(handler, logging.GetDefault())
}

// SetupRoutesWithLogger configures all API routes with logging middleware
func SetupRoutesWithLogger(handler *Handler, logger *logging.Logger) *mux.Router {
	return SetupRoutesWithSecurity(handler, logger, middleware.DefaultSecurityConfig(), middleware.DefaultValidationConfig())
}

// SetupRoutesWithSecurity configures all API routes with comprehensive security middleware
func SetupRoutesWithSecurity(handler *Handler, logger *logging.Logger, securityConfig *middleware.SecurityConfig, validationConfig *middleware.ValidationConfig) *mux.Router {
	// TEST MODE: Use optimized router
	if os.Getenv(testModeEnv) == "true" {
		return SetupTestModeRoutes(handler, logger)
	}

	// The validation config's test mode (security.validation_test_mode, or the env
	// var set to a value other than "true" that viper still reads as true) keeps
	// this router and only skips two request checks.
	if validationConfig.TestMode {
		logger.Warn("TEST MODE for request validation (security.validation_test_mode): request validation no longer blocks suspicious header content or suspicious User-Agent values. The other protections stay on.")
	}

	r := mux.NewRouter()

	// On the root router, so every route (/metrics/ws included) sees one client address.
	if securityConfig != nil {
		r.Use(security.ClientIPMiddleware(securityConfig.UseProxyHeaders, securityConfig.TrustedProxies))
	}

	// A path with no route skips every middleware, so give its 404 the CORS headers: a page on an
	// allowed origin reads that answer.
	r.NotFoundHandler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		setCORSHeaders(w, req, securityConfig)
		http.NotFound(w, req)
	})

	// Health endpoints FIRST, with minimal middleware to allow curl health checks
	// These endpoints need to be accessible without user agent validation for CI/CD
	if handler != nil {
		// Create a subrouter for health endpoints with only basic middleware
		healthRouter := r.PathPrefix("/").Subrouter()
		healthRouter.Use(logging.RecoveryMiddleware(logger))
		healthRouter.Use(logging.HTTPMiddleware(logger))
		healthRouter.HandleFunc("/livez", handler.Livez).Methods("GET")
		healthRouter.HandleFunc("/healthz", handler.Healthz).Methods("GET")
		healthRouter.HandleFunc("/readyz", handler.Readyz).Methods("GET")
		// Version endpoint used by UI to detect mismatches
		healthRouter.HandleFunc("/version", handler.Version).Methods("GET")
	}

	// WebSocket endpoint with minimal middleware to preserve Hijacker interface
	if handler.MetricsHandler != nil {
		// Optionally restrict WebSocket origins using security config
		if securityConfig != nil {
			if hub := handler.MetricsHandler.GetWebSocketHub(); hub != nil {
				hub.SetAllowedOrigins(securityConfig.CORSAllowedOrigins)
				// Without a key, a page of the same domain may hold a sign-in proxy's cookie, so only the
				// server's own page may connect.
				if securityConfig.ManagedDeployment || securityConfig.NoAdminAuth {
					hub.RequireSameOriginWhenNoneListed()
				}
			}
		}
		wsRouter := r.PathPrefix("/").Subrouter()
		wsRouter.Use(logging.RecoveryMiddleware(logger))
		wsRouter.HandleFunc("/metrics/ws", handler.MetricsHandler.HandleWebSocket).Methods("GET")
	}

	// Create protected subrouter for all other routes with full security middleware
	protected := r.PathPrefix("/").Subrouter()
	protect(protected, handler, logger, securityConfig, validationConfig)

	// API routes. Test mode calls registerAPIRoutes on its own subrouter;
	// the middleware above is the only difference.
	api := protected.PathPrefix("/api/v1").Subrouter()
	// Test mode needs no such guard: the start refuses it without an admin key (config.ValidateAdminAuth).
	if handler != nil && securityConfig.NoAdminAuth {
		api.Use(handler.keylessGuard(securityConfig.CORSAllowedOrigins))
	}
	registerAPIRoutes(api, handler)

	// Static file serving removed (Phase 8): legacy UI is deleted; SPA will be served by the new UI build.

	return r
}

// protect puts the security middleware on protected, for both ports.
func protect(protected *mux.Router, handler *Handler, logger *logging.Logger, securityConfig *middleware.SecurityConfig, validationConfig *middleware.ValidationConfig) {
	// Apply security middleware in proper order. Before any of them wraps the writer:
	protected.Use(cutStalledUpload(securityConfig, logger))

	// 1. Recovery middleware (catch panics first)
	protected.Use(logging.RecoveryMiddleware(logger))

	// 2. Security logging middleware (log all requests for monitoring)
	protected.Use(middleware.SecurityLoggingMiddleware(securityConfig, logger))

	// 3. Security headers middleware (set security headers early)
	protected.Use(middleware.SecurityHeadersMiddleware(securityConfig, logger))

	// 4. Request timeout middleware (prevent resource exhaustion)
	protected.Use(middleware.TimeoutMiddlewareFor(securityConfig, logger, routeDeadline))

	// 5. Rate limiting middleware (prevent DoS attacks)
	protected.Use(middleware.RateLimitMiddleware(securityConfig, logger))

	// 6. Request size limiting middleware (prevent large payload attacks)
	protected.Use(middleware.RequestSizeMiddlewareFor(securityConfig, logger, hasOwnBodyLimit))

	// 7. Request validation middleware (validate headers, content types, etc.)
	protected.Use(middleware.ValidateHeadersMiddleware(validationConfig, logger))
	protected.Use(middleware.ValidateContentTypeMiddleware(validationConfig, logger))
	protected.Use(middleware.ValidateQueryParamsMiddleware(validationConfig, logger))
	// A request with no credential is refused before ValidateJSON reads its body.
	if handler != nil {
		protected.Use(handler.refuseKeylessBeforeBody(securityConfig))
	}
	protected.Use(middleware.ValidateJSONMiddleware(validationConfig, logger))

	// 8. Enhanced CORS middleware (security-aware CORS handling)
	protected.Use(enhancedCORSMiddleware(logger, securityConfig))

	// 9. Standard logging middleware (existing functionality)
	protected.Use(logging.HTTPMiddleware(logger))

	// 10. Prometheus HTTP metrics middleware (baseline observability)
	if handler != nil {
		protected.Use(httpMetricsMiddleware())
		// 11. Innermost, inside the timeout: a handler that goes on after its request timed out still
		// holds the gate. The health routes are not protected, so a closed gate does not fail them.
		protected.Use(handler.holdGate)
	}
}

// setCORSHeaders sets Vary and, for an allowed origin, the Access-Control-* headers on w, and returns
// the origin it allowed ("" when it refused one). The CORS middleware and the step that answers a
// request with no credential before its body is read (refuseKeylessBeforeBody) both call it.
func setCORSHeaders(w http.ResponseWriter, r *http.Request, config *middleware.SecurityConfig) string {
	origin := r.Header.Get("Origin")
	w.Header().Set("Vary", "Origin")

	// A managed or keyless installation with no listed origin allows none: the server's own page needs no
	// header.
	// Else, with no allowlist or no Origin header: "*". With an allowlist, an Origin
	// outside it is refused (allowedOrigin ""): it gets no Access-Control-*
	// header, so a browser blocks its preflight and will not let the page read
	// the response. The request itself is still served.
	allowedOrigin := "*"
	if config != nil && (config.ManagedDeployment || config.NoAdminAuth) && len(config.CORSAllowedOrigins) == 0 {
		allowedOrigin = ""
	} else if config != nil && len(config.CORSAllowedOrigins) > 0 && origin != "" {
		allowedOrigin = ""
		for _, ao := range config.CORSAllowedOrigins {
			if ao == "*" || ao == origin {
				allowedOrigin = origin
				break
			}
		}
	}

	if allowedOrigin != "" {
		methods := "GET, POST, PUT, DELETE, OPTIONS"
		if config != nil && len(config.CORSAllowedMethods) > 0 {
			methods = strings.Join(config.CORSAllowedMethods, ", ")
		}
		headers := "Content-Type, Authorization, X-Requested-With"
		if config != nil && len(config.CORSAllowedHeaders) > 0 {
			headers = strings.Join(config.CORSAllowedHeaders, ", ")
		}
		maxAge := "86400"
		if config != nil && config.CORSMaxAge > 0 {
			maxAge = strconv.Itoa(config.CORSMaxAge)
		}
		w.Header().Set("Access-Control-Allow-Origin", allowedOrigin)
		w.Header().Set("Access-Control-Allow-Methods", methods)
		w.Header().Set("Access-Control-Allow-Headers", headers)
		w.Header().Set("Access-Control-Expose-Headers", "X-RateLimit-Limit, X-RateLimit-Remaining, X-RateLimit-Reset")
		w.Header().Set("Access-Control-Max-Age", maxAge)
	}
	return allowedOrigin
}

// enhancedCORSMiddleware provides security-aware CORS handling
func enhancedCORSMiddleware(logger *logging.Logger, config *middleware.SecurityConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			allowedOrigin := setCORSHeaders(w, r, config)

			// Log CORS requests for security monitoring
			if origin != "" {
				logger.WithFields(map[string]any{
					"method":    r.Method,
					"path":      r.URL.Path,
					"origin":    origin,
					"allowed":   allowedOrigin != "",
					"component": "cors",
				}).Debug("CORS request processed")
			}

			// Handle preflight requests
			if r.Method == "OPTIONS" {
				w.WriteHeader(http.StatusOK)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// SetupTestModeRoutes creates an optimized router with minimal middleware stack for testing
func SetupTestModeRoutes(handler *Handler, logger *logging.Logger) *mux.Router {
	r := mux.NewRouter()

	// Health endpoints with ZERO middleware for maximum speed
	if handler != nil {
		r.HandleFunc("/livez", handler.Livez).Methods("GET")
		r.HandleFunc("/healthz", handler.FastHealthz).Methods("GET")
		r.HandleFunc("/readyz", handler.FastHealthz).Methods("GET")
		// Version endpoint for UI parity
		r.HandleFunc("/version", handler.Version).Methods("GET")
	}

	// WebSocket with minimal middleware (if metrics enabled)
	if handler.MetricsHandler != nil {
		r.HandleFunc("/metrics/ws", handler.MetricsHandler.HandleWebSocket).Methods("GET")
	}

	// Same /api/v1 table as production. Middleware stays minimal.
	api := r.PathPrefix("/api/v1").Subrouter()
	api.Use(logging.RecoveryMiddleware(logger)) // Only recovery for error handling
	api.Use(testModeCORSMiddleware(logger))     // Minimal CORS for browser tests

	if handler != nil {
		api.Use(handler.holdGate)
		registerAPIRoutes(api, handler)
	}

	logger.Warn("TEST MODE ENABLED ("+testModeEnv+"=true): this router serves the full API without the protections listed in disabled_protections. Admin authorization is per handler and still applies. Never use test mode outside tests.",
		"disabled_protections", testModeDisabledProtections)
	return r
}

// testModeEnv is the environment variable that selects the test-mode router.
const testModeEnv = "SHELLY_SECURITY_VALIDATION_TEST_MODE"

// testModeDisabledProtections names what the production chain applies and the
// test-mode router does not (see SetupRoutesWithSecurity).
var testModeDisabledProtections = []string{
	"security logging", "security headers",
	"request timeout", "rate limiting", "request size limit",
	"request validation (headers, content type, query, JSON)",
	"configured CORS methods and headers (fixed wildcard CORS instead)", "request logging",
}

// testModeCORSMiddleware provides minimal CORS middleware for test mode
func testModeCORSMiddleware(logger *logging.Logger) mux.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Requested-With")

			if r.Method == "OPTIONS" {
				w.WriteHeader(http.StatusOK)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
