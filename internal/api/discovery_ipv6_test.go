package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/ginsys/shelly-manager/internal/discovery"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// The discovery runs in the background, so the refusal of an IPv6 network has to answer the request.
func TestDiscoverHandlerRefusesIPv6(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	svc := testShellyService(t, db)
	var discoveries atomic.Int32
	svc.SetDiscoverFunc(func(ctx context.Context, networks []string, timeout time.Duration) ([]discovery.ShellyDevice, error) {
		discoveries.Add(1)
		return noDiscovery(ctx, networks, timeout)
	})
	handler := NewHandlerWithLogger(db, svc, testNotificationHandler(t, db), nil, logging.GetDefault())
	defer handler.WaitBackground()

	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handler.DiscoverHandler(w, httptest.NewRequest("POST", "/api/v1/discover", strings.NewReader(body)))
		handler.WaitBackground()
		return w
	}

	w := post(`{"network":"2001:db8::/64"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "discovery scans IPv4 only")

	svc.Config.Discovery.Networks = []string{"2001:db8:1::/64"}
	w = post(`{}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "discovery.networks")

	assert.Zero(t, discoveries.Load())
}
