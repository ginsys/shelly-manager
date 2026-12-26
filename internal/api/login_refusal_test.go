package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/testutil"
)

// identityProbeUserAgent is what the service's identity read sends; the fake keys on it.
const identityProbeUserAgent = "shelly-manager/identity-probe"

// refusingDevice is a Gen1 device that refuses every request with 401, the saved login included,
// except the service's identity read. That read names mac until a login was refused; after that it
// never answers where probeHangs. The read before the first login has to answer, or no login is sent
// (ginsys/shelly-manager#1046). Keying on the user agent reaches the identity read whatever order the
// client uses.
func refusingDevice(t *testing.T, probeHangs bool) (addr string) {
	t.Helper()
	return refusingDeviceReporting(t, probeHangs, reportedMAC)
}

// refusingDeviceReporting is refusingDevice whose identity read names mac, which may be another
// device's MAC or empty (a device that reports none).
func refusingDeviceReporting(t *testing.T, probeHangs bool, mac string) (addr string) {
	t.Helper()
	return refusingDeviceChanging(t, probeHangs, mac, mac)
}

// countingLogins stands before the device at addr and counts the requests that carry a login.
func countingLogins(t *testing.T, addr string) (front string, logins *atomic.Int32) {
	t.Helper()
	logins = new(atomic.Int32)
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: addr})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			logins.Add(1)
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://"), logins
}

// demandsLogin, given to refusingDeviceChanging as after, makes the identity read ask for a login.
const demandsLogin = "asks for a login"

// refusingDeviceChanging is refusingDevice whose identity read names before until a login was
// refused, and after from then on: the address passes to another device during the call.
func refusingDeviceChanging(t *testing.T, probeHangs bool, before, after string) (addr string) {
	t.Helper()
	release := make(chan struct{})
	var refused atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != identityProbeUserAgent {
			// A request without a login is refused too, but no login was.
			if r.Header.Get("Authorization") != "" {
				refused.Store(true)
			}
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if probeHangs && refused.Load() {
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		mac := before
		if refused.Load() {
			mac = after
		}
		if mac == demandsLogin {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "SHPLG-S", "mac": mac, "auth": true, "fw": "1.14.0"})
	}))
	t.Cleanup(func() { close(release); server.Close() })
	return strings.TrimPrefix(server.URL, "http://")
}

// A device that refuses the saved login is answered 502 with the credentials message on every read,
// also when the identity read that follows the refusal fails (ginsys/shelly-manager#759). Status and
// energy reach the builder's second clear site, current config the first. When the identity read
// times out, all four said "did not answer" or a bare 500 before. When it answers with the stored
// MAC the login is cleared and retried and neither clear site returns early: those rows are
// controls, and only status and energy answered 500 there before.
func TestDeviceReads_ARefusedLoginIsA502WhateverTheIdentityReadDoes(t *testing.T) {
	routes := []struct {
		name string
		path string
		call func(*Handler, http.ResponseWriter, *http.Request)
	}{
		{"status", "/api/v1/devices/%d/status", (*Handler).GetDeviceStatus},
		{"energy", "/api/v1/devices/%d/energy", (*Handler).GetDeviceEnergy},
		{"current config", "/api/v1/devices/%d/config/current", (*Handler).GetCurrentDeviceConfig},
		{"current config, normalized", "/api/v1/devices/%d/config/current/normalized", (*Handler).GetCurrentDeviceConfigNormalized},
	}
	for _, probeHangs := range []bool{true, false} {
		for _, route := range routes {
			name := route.name + "/identity read answers"
			if probeHangs {
				name = route.name + "/identity read times out"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				db, cleanup := testutil.TestDatabase(t)
				defer cleanup()
				handler := exportHandler(t, db)
				addr := refusingDevice(t, probeHangs)
				device := deviceAt(t, db, addr, storedMAC)
				require.NoError(t, db.GetDB().Model(device).Update("settings",
					`{"gen":1,"auth_enabled":true,"auth_user":"old","auth_pass":"oldpw"}`).Error)
				path := strings.Replace(route.path, "%d", strconv.Itoa(int(device.ID)), 1)

				w := getDeviceRoute(handler, route.call, path, device.ID)

				require.Equal(t, http.StatusBadGateway, w.Code, w.Body.String())
				_, message := errorOf(t, w)
				assert.Contains(t, message, "rejected the stored credentials")
				assert.NotContains(t, message, "did not answer")
			})
		}
	}
}
