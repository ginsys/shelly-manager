package service

import (
	"sync"
	"testing"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/shelly/gen1"
)

// storedAfterFirstRead stores settings right after the first read of a device, as another server
// on the same database does between a caller's read and the use of its cached client.
type storedAfterFirstRead struct {
	database.DatabaseInterface
	t        *testing.T
	settings string
	once     sync.Once
}

func (s *storedAfterFirstRead) GetDevice(id uint) (*database.Device, error) {
	device, err := s.DatabaseInterface.GetDevice(id)
	s.once.Do(func() {
		later, readErr := s.DatabaseInterface.GetDevice(id)
		if readErr != nil {
			s.t.Error(readErr)
			return
		}
		later.Settings = s.settings
		if saveErr := saveDevice(s.DatabaseInterface, later); saveErr != nil {
			s.t.Error(saveErr)
		}
	})
	return device, err
}

const loginB = `{"gen":1,"auth_enabled":true,"auth_user":"bee","auth_pass":"beepw","note":"keep"}`

// cacheClientWithOtherLogin caches a client that carries login B (bee/beepw). The next call reads
// a record with login A (old/oldpw), and B is stored again before the cached client is used, so
// the client is current while the caller's record is not. The device accepts only A.
func cacheClientWithOtherLogin(t *testing.T, service *ShellyService, device *database.Device) {
	t.Helper()
	saved := device.Settings
	if err := service.UpdateDeviceAuth(device.ID, "bee", "beepw"); err != nil {
		t.Fatalf("UpdateDeviceAuth failed: %v", err)
	}
	reloaded, err := service.DB.GetDevice(device.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.getClientWithRetry(reloaded, true); err != nil {
		t.Fatalf("getClientWithRetry failed: %v", err)
	}
	restore, err := service.DB.GetDevice(device.ID)
	if err != nil {
		t.Fatal(err)
	}
	restore.Settings = saved
	if err := saveDevice(service.DB, restore); err != nil {
		t.Fatal(err)
	}
	service.DB = &storedAfterFirstRead{DatabaseInterface: service.DB, t: t, settings: loginB}
}

// loginGoesAToBToA moves the saved login from A to B and back to A, as a request is rejected.
// It writes the record directly, as a writer that takes no clientMu does. UpdateDeviceAuth would
// drop the cached client, and then the test would not read the login from the cache entry.
func loginGoesAToBToA(t *testing.T, service *ShellyService, id uint, saved string) func() {
	return func() {
		for _, settings := range []string{loginB, saved} {
			stored, err := service.DB.GetDevice(id)
			if err != nil {
				t.Errorf("GetDevice failed: %v", err)
				return
			}
			stored.Settings = settings
			if err := saveDevice(service.DB, stored); err != nil {
				t.Errorf("saveDevice failed: %v", err)
			}
		}
	}
}

func requireLoginAKept(t *testing.T, service *ShellyService, id uint, gate *gatedDevice) {
	t.Helper()
	user, settings := storedLogin(t, service, id)
	if user != "old" || settings["auth_pass"] != "oldpw" {
		t.Errorf("the stored login is %q/%v after the call, want old/oldpw", user, settings["auth_pass"])
	}
	if got := gate.last(); got != "old:oldpw" {
		t.Errorf("the retry sent login %q, want old:oldpw", got)
	}
}

// The cached client was built without a saved login. A writer that takes no clientMu stores login
// B and leaves that client cached, and the device now accepts B only. The client's rejection must
// still start the retry, whatever the caller's record holds: it clears nothing, keeps B and
// rebuilds from the stored record. A gate that reads only the cached client's login would return
// the auth error.
func TestGetClientWithAuthRetry_401RetriesWhenTheCachedClientHadNoSavedLogin(t *testing.T) {
	t.Run("the caller's record holds login A", func(t *testing.T) { retryAfterALaterLogin(t, false) })
	t.Run("the caller's record holds no login", func(t *testing.T) { retryAfterALaterLogin(t, true) })
}

func retryAfterALaterLogin(t *testing.T, callerHoldsNone bool) {
	gate := &gatedDevice{accept: map[string]bool{":": true}, byPair: true, gateGET: true}
	service, device := retryFixture(t, gate)

	// The stored record has no login when the cached client is used.
	bare, err := service.DB.GetDevice(device.ID)
	if err != nil {
		t.Fatal(err)
	}
	bare.Settings = `{"gen":1,"auth_enabled":true,"note":"keep"}`
	if err := saveDevice(service.DB, bare); err != nil {
		t.Fatal(err)
	}
	if callerHoldsNone {
		device.Settings = bare.Settings
	}

	// Cache a client without a login. The first request that the device serves flips the device
	// to B only and stores B, as a lock-free writer does.
	service.clientMu.Lock()
	service.storeClientLocked(device, gen1.NewClient(device.IP), "", "")
	service.clientMu.Unlock()
	gate.mu.Lock()
	gate.onServe = func() {
		gate.mu.Lock()
		gate.accept = map[string]bool{"bee:beepw": true}
		gate.mu.Unlock()
		stored, err := service.DB.GetDevice(device.ID)
		if err != nil {
			t.Errorf("GetDevice failed: %v", err)
			return
		}
		stored.Settings = loginB
		if err := saveDevice(service.DB, stored); err != nil {
			t.Errorf("saveDevice failed: %v", err)
		}
	}
	gate.mu.Unlock()

	if _, err := service.getClientWithAuthRetry(device); err != nil {
		t.Fatalf("getClientWithAuthRetry failed: %v", err)
	}
	user, settings := storedLogin(t, service, device.ID)
	if user != "bee" || settings["auth_pass"] != "beepw" {
		t.Errorf("the stored login is %q/%v, want bee/beepw", user, settings["auth_pass"])
	}
	if got := gate.last(); got != "bee:beepw" {
		t.Errorf("the retry sent login %q, want bee:beepw", got)
	}
}

// The clear hands the retry the address and MAC address of the record it read, with its settings: a
// retry that finds the record gone must not send its login to an older address.
func TestClearRejectedLogin_TakesTheAddressWithTheSettings(t *testing.T) {
	service, device := retryFixture(t, &gatedDevice{})
	older := *device
	device.IP, device.MAC = "192.0.2.7", "112233445566"
	if err := saveDevice(service.DB, device); err != nil {
		t.Fatal(err)
	}

	if !service.clearRejectedLogin(&older, "old", "oldpw") {
		t.Fatal("the rejected login was not cleared")
	}

	if older.IP != device.IP || older.MAC != device.MAC {
		t.Errorf("the caller's record is at %s/%s, want %s/%s", older.IP, older.MAC, device.IP, device.MAC)
	}
}

// A cached client carries login B. The caller first read a record with login A, and B is stored
// again before the client lookup. The device rejects B. During the request the saved login goes A to B to A. The
// clear must compare the stored login with B, the login that the device rejected, and keep A.
// A compare against the caller's record reads A against A and clears a login that nobody
// rejected (ginsys/shelly-manager#487).
func TestControlDevice_401TakesTheRejectedLoginFromTheCachedClient(t *testing.T) {
	gate := &gatedDevice{accept: map[string]bool{"old:oldpw": true}, byPair: true, gatePOST: true}
	service, device := retryFixture(t, gate)
	saved := device.Settings
	cacheClientWithOtherLogin(t, service, device)
	gate.setReject(loginGoesAToBToA(t, service, device.ID, saved))

	if err := service.ControlDevice(device.ID, "on", nil); err != nil {
		t.Fatalf("ControlDevice failed: %v", err)
	}
	requireLoginAKept(t, service, device.ID, gate)
}
