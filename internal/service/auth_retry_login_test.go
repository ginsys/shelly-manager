package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/database"
)

// gatedDevice is a Gen1 device that accepts only some logins. A request from any other login
// gets 401. The first 401 runs onReject, which lets a test land a credential update at the
// moment a request is rejected.
type gatedDevice struct {
	mu       sync.Mutex
	accept   map[string]bool
	byPair   bool // accept and last() use "user:password" instead of the user alone
	gateGET  bool
	gatePOST bool
	onReject func()
	once     sync.Once
	// onServe runs once, on the first request that the device answers with 200.
	onServe   func()
	serveOnce sync.Once
	users     []string
}

func (g *gatedDevice) handler(w http.ResponseWriter, r *http.Request) {
	// A device serves /shelly to the service's identity read, which sends no login: the service
	// reads who answers before it clears or saves a login. The read is neither gated nor counted,
	// so it changes nothing in the order of requests these tests observe. Every other request
	// to /shelly, a wrong login included, is still gated: that is where these tests make the
	// device reject.
	if r.URL.Path == "/shelly" && r.UserAgent() == identityProbeUserAgent {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"type":"SHPLG-S","mac":"68C63A123456","auth":true,"fw":"1.14.0"}`)
		return
	}
	user, pass, _ := r.BasicAuth()
	if g.byPair {
		user = user + ":" + pass
	}
	gated := (r.Method == http.MethodGet && g.gateGET) || (r.Method == http.MethodPost && g.gatePOST)
	g.mu.Lock()
	allowed := g.accept[user]
	g.users = append(g.users, user)
	hook := g.onReject
	g.mu.Unlock()

	if gated && !allowed {
		if hook != nil {
			g.once.Do(hook)
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	g.mu.Lock()
	serve := g.onServe
	g.mu.Unlock()
	if serve != nil {
		g.serveOnce.Do(serve)
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodPost {
		_, _ = fmt.Fprint(w, `{"ison":true}`)
		return
	}
	// The MAC of the record that createTestDevice stores: the device is the stored device.
	_, _ = fmt.Fprint(w, `{"type":"SHPLG-S","mac":"68C63A123456","auth":true,"fw":"1.14.0"}`)
}

func (g *gatedDevice) setReject(f func()) {
	g.mu.Lock()
	g.onReject = f
	g.mu.Unlock()
}

func (g *gatedDevice) last() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.users) == 0 {
		return "(no request)"
	}
	return g.users[len(g.users)-1]
}

// retryFixture is a service with one Gen1 device that stores the login old/oldpw.
func retryFixture(t *testing.T, gate *gatedDevice) (*ShellyService, *database.Device) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(gate.handler))
	t.Cleanup(server.Close)

	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	device := createTestDevice(t, db, server.URL[len("http://"):])
	device.Settings = `{"gen":1,"auth_enabled":true,"auth_user":"old","auth_pass":"oldpw","note":"keep"}`
	if err := saveDevice(db, device); err != nil {
		t.Fatal(err)
	}
	return service, device
}

// storedLogin reads the login that the database holds for the device.
func storedLogin(t *testing.T, service *ShellyService, id uint) (user string, settings map[string]any) {
	t.Helper()
	stored, err := service.DB.GetDevice(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(stored.Settings), &settings); err != nil {
		t.Fatalf("stored settings are not JSON: %v", err)
	}
	user, _ = settings["auth_user"].(string)
	return user, settings
}

// The device rejects the old login. While it does, a credential update stores a new login. The
// 401 path must see that the stored login is no longer the rejected one and write nothing.
func TestGetClient_401DoesNotEraseALoginSavedDuringTheRead(t *testing.T) {
	gate := &gatedDevice{accept: map[string]bool{"new": true}, gateGET: true}
	service, device := retryFixture(t, gate)
	gate.setReject(func() {
		if err := service.UpdateDeviceAuth(device.ID, "new", "newpw"); err != nil {
			t.Errorf("UpdateDeviceAuth failed: %v", err)
		}
	})

	if _, err := service.getClientWithRetry(device, true); err != nil {
		t.Fatalf("getClientWithRetry failed: %v", err)
	}

	if user, _ := storedLogin(t, service, device.ID); user != "new" {
		t.Errorf("the stored login is %q after the 401 path ran, want new", user)
	}
	if got := gate.last(); got != "new" {
		t.Errorf("the retry sent login %q, want new", got)
	}
}

// A password-only rotation: the user stays the same and the password changes while the request
// is rejected. A compare of the user alone would clear the new password.
func TestGetClient_401DoesNotEraseAPasswordRotatedDuringTheRead(t *testing.T) {
	gate := &gatedDevice{accept: map[string]bool{"old:newpw": true}, byPair: true, gateGET: true}
	service, device := retryFixture(t, gate)
	gate.setReject(func() {
		if err := service.UpdateDeviceAuth(device.ID, "old", "newpw"); err != nil {
			t.Errorf("UpdateDeviceAuth failed: %v", err)
		}
	})

	if _, err := service.getClientWithRetry(device, true); err != nil {
		t.Fatalf("getClientWithRetry failed: %v", err)
	}

	_, settings := storedLogin(t, service, device.ID)
	if settings["auth_pass"] != "newpw" {
		t.Errorf("the stored password is %v after the 401 path ran, want newpw", settings["auth_pass"])
	}
	if got := gate.last(); got != "old:newpw" {
		t.Errorf("the retry sent %q, want old:newpw", got)
	}
}

// The control: nothing updates the login, so the 401 path clears the rejected one and keeps the
// other settings.
func TestGetClient_401ClearsALoginThatIsStillTheRejectedOne(t *testing.T) {
	gate := &gatedDevice{accept: map[string]bool{"": true}, gateGET: true}
	service, device := retryFixture(t, gate)

	if _, err := service.getClientWithRetry(device, true); err != nil {
		t.Fatalf("getClientWithRetry failed: %v", err)
	}

	user, settings := storedLogin(t, service, device.ID)
	if user != "" {
		t.Errorf("the stored login is %q, want it cleared", user)
	}
	if settings["note"] != "keep" {
		t.Errorf("the clear dropped other settings: %v", settings)
	}
	if got := gate.last(); got != "" {
		t.Errorf("the retry sent login %q, want none", got)
	}
}

// The same interleave on the control path: the action is rejected, a credential update lands,
// and the retry must not erase the new login.
func TestControlDevice_401DoesNotEraseALoginSavedDuringTheAction(t *testing.T) {
	gate := &gatedDevice{accept: map[string]bool{"new": true}, gatePOST: true}
	service, device := retryFixture(t, gate)
	gate.setReject(func() {
		if err := service.UpdateDeviceAuth(device.ID, "new", "newpw"); err != nil {
			t.Errorf("UpdateDeviceAuth failed: %v", err)
		}
	})

	if err := service.ControlDevice(device.ID, "on", nil); err != nil {
		t.Fatalf("ControlDevice failed: %v", err)
	}

	if user, _ := storedLogin(t, service, device.ID); user != "new" {
		t.Errorf("the stored login is %q after the retry, want new", user)
	}
	if got := gate.last(); got != "new" {
		t.Errorf("the retried action sent login %q, want new", got)
	}
}

// The control for the control path: the rejected login is still the stored one, so it is cleared.
func TestControlDevice_401ClearsALoginThatIsStillTheRejectedOne(t *testing.T) {
	gate := &gatedDevice{accept: map[string]bool{"": true}, gatePOST: true}
	service, device := retryFixture(t, gate)

	if err := service.ControlDevice(device.ID, "on", nil); err != nil {
		t.Fatalf("ControlDevice failed: %v", err)
	}

	user, settings := storedLogin(t, service, device.ID)
	if user != "" {
		t.Errorf("the stored login is %q, want it cleared", user)
	}
	if settings["note"] != "keep" {
		t.Errorf("the clear dropped other settings: %v", settings)
	}
}

// The third retry path, used by configuration import, export and drift checks: its test request
// is rejected, a credential update lands, and the retry must not erase the new login.
func TestGetClientWithAuthRetry_401DoesNotEraseALoginSavedDuringTheTest(t *testing.T) {
	gate := &gatedDevice{accept: map[string]bool{"new": true}, gateGET: true}
	service, device := retryFixture(t, gate)
	gate.setReject(func() {
		if err := service.UpdateDeviceAuth(device.ID, "new", "newpw"); err != nil {
			t.Errorf("UpdateDeviceAuth failed: %v", err)
		}
	})

	if _, err := service.getClientWithAuthRetry(device); err != nil {
		t.Fatalf("getClientWithAuthRetry failed: %v", err)
	}

	if user, _ := storedLogin(t, service, device.ID); user != "new" {
		t.Errorf("the stored login is %q after the retry, want new", user)
	}
	if got := gate.last(); got != "new" {
		t.Errorf("the retry sent login %q, want new", got)
	}
}

// A device that stores its login only in the legacy settings.auth pair counts as auth enabled.
// After the pair is cleared, the retry must fall back to the provisioning login and not go
// unauthenticated.
func TestGetClient_401ClearingALegacyLoginFallsBackToTheProvisioningLogin(t *testing.T) {
	gate := &gatedDevice{accept: map[string]bool{"prov": true}, gateGET: true}
	service, device := retryFixture(t, gate)
	service.Config.Provisioning.AuthEnabled = true
	service.Config.Provisioning.AuthUser = "prov"
	service.Config.Provisioning.AuthPassword = "provpw"
	device.Settings = `{"gen":1,"auth":{"username":"old","password":"bad"}}`
	if err := saveDevice(service.DB, device); err != nil {
		t.Fatal(err)
	}

	if _, err := service.getClientWithRetry(device, true); err != nil {
		t.Fatalf("getClientWithRetry failed: %v", err)
	}

	if got := gate.last(); got != "prov" {
		t.Errorf("the retry sent login %q, want prov", got)
	}
}

// A cache hit never refreshes the caller's snapshot, so the cached client can carry a login that
// differs from the snapshot. When the stored login is not the one the caller compared, the
// helper keeps the stored login and drops the cached client, so the retry builds a new one.
func TestClearRejectedLogin_StoredLoginDiffersDropsTheCachedClient(t *testing.T) {
	gate := &gatedDevice{accept: map[string]bool{"old": true}}
	service, device := retryFixture(t, gate)
	if _, err := service.getClientWithRetry(device, false); err != nil {
		t.Fatal(err)
	}

	snapshot := *device
	if !service.clearRejectedLogin(&snapshot, "other", "otherpw") {
		t.Error("clearRejectedLogin returned false, want true so the caller retries")
	}

	if user, _ := storedLogin(t, service, device.ID); user != "old" {
		t.Errorf("the stored login is %q, want old kept", user)
	}
	service.clientMu.RLock()
	cached := len(service.clients)
	service.clientMu.RUnlock()
	if cached != 0 {
		t.Errorf("%d client(s) stay cached, want 0", cached)
	}
}

// Both 401 paths and UpdateDeviceAuth run together. The device accepts every login that an
// update stores, so nothing may ever clear one. Run under -race. The deadline turns a deadlock
// into a failure instead of a hung Job.
func TestAuthRetryPaths_ConcurrentUpdatesNeitherDeadlockNorLoseALogin(t *testing.T) {
	gate := &gatedDevice{accept: map[string]bool{"a": true, "b": true}, gateGET: true, gatePOST: true}
	service, device := retryFixture(t, gate)

	done := make(chan struct{})
	var wg sync.WaitGroup
	lastUpdate := ""
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			user := "a"
			if i%2 == 1 {
				user = "b"
			}
			if err := service.UpdateDeviceAuth(device.ID, user, user+"pw"); err != nil {
				t.Errorf("UpdateDeviceAuth failed: %v", err)
				return
			}
			lastUpdate = user
		}
	}()
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func(r int) {
			defer wg.Done()
			stale := *device // each reader keeps the snapshot it loaded first
			for i := 0; i < 15; i++ {
				snapshot := stale
				if r%2 == 0 {
					_, _ = service.getClientWithRetry(&snapshot, true)
				} else {
					_ = service.ControlDevice(device.ID, "on", nil)
				}
			}
		}(r)
	}
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Minute):
		t.Fatal("readers and updates did not finish in 2 minutes: deadlock")
	}

	if user, _ := storedLogin(t, service, device.ID); user != lastUpdate {
		t.Errorf("the stored login is %q, want the last update %q", user, lastUpdate)
	}
}
