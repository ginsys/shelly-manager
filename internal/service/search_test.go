package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/discovery"
)

// lockedGen1 starts a Gen1 device that answers /shelly without a login, as a Shelly does, and
// everything else only to admin with password. The MAC is the one of createTestDevice.
func lockedGen1(t *testing.T, password string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/shelly" {
			if user, pass, _ := r.BasicAuth(); user != "admin" || pass != password {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		_, _ = fmt.Fprint(w, `{"type":"SHPLG-S","mac":"68C63A123456","auth":true,"fw":"1.14.0"}`)
	}))
	t.Cleanup(server.Close)
	return server.URL[len("http://"):]
}

// lockedDevice stores a device that asks for a login and holds none.
func lockedDevice(t *testing.T, db *database.Manager, address string) *database.Device {
	t.Helper()
	device := createTestDevice(t, db, address)
	device.Settings = `{"gen":1,"auth_enabled":true,"auth_user":"","auth_pass":""}`
	if err := saveDevice(db, device); err != nil {
		t.Fatal(err)
	}
	return device
}

// ginsys/shelly-manager#1030: one /24 fits in the scan time. At 50 addresses at a time and 5 seconds
// for an address that does not answer it takes 6 rounds, and mDNS waits one timeout more.
func TestDiscoverDevicesReport_GivesA24EnoughTime(t *testing.T) {
	cfg := createTestConfig()
	cfg.Discovery.Networks = []string{"192.0.2.0/24"}
	cfg.Discovery.Timeout = 5
	cfg.Discovery.EnableMDNS = true
	service := NewService(createTestDB(t), cfg)
	var left time.Duration
	service.SetDiscoverFunc(func(ctx context.Context, _ []string, _ time.Duration) ([]discovery.ShellyDevice, error) {
		deadline, _ := ctx.Deadline()
		left = time.Until(deadline)
		return nil, nil
	})

	if _, err := service.DiscoverDevicesReport("auto"); err != nil {
		t.Fatal(err)
	}
	if left < 44*time.Second {
		t.Errorf("the scan of one /24 gets %s, want at least 44s", left)
	}
}

// scanFinds makes the service find the device at address, which asks for a login, and no other.
func scanFinds(service *ShellyService, address string) {
	service.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
		return []discovery.ShellyDevice{{
			ID: "plug", IP: address, MAC: "68C63A123456", Model: "SHPLG-S",
			Generation: 1, AuthEn: true, Discovered: time.Now(),
		}}, nil
	})
}

// search runs one search to its end and returns what it recorded.
func search(t *testing.T, service *ShellyService, username, password string) *database.DeviceSearch {
	t.Helper()
	run, err := service.StartDeviceSearch("auto", username, password)
	if err != nil {
		t.Fatal(err)
	}
	if run == nil {
		t.Fatal("no search started")
	}
	run()
	last, err := service.LastDeviceSearch()
	if err != nil {
		t.Fatal(err)
	}
	if status := last.Status(time.Now()); status != database.SearchDone {
		t.Fatalf("the search reads as %s, want done", status)
	}
	return last
}

func reasons(last *database.DeviceSearch) []string {
	var got []string
	for _, problem := range last.Problems {
		got = append(got, problem.Reason)
	}
	return got
}

// ginsys/shelly-manager#1030: a search that ran out of time says so.
func TestDeviceSearch_SaysThatItRanOutOfTime(t *testing.T) {
	service := NewService(createTestDB(t), createTestConfig())
	service.scanCeiling = 50 * time.Millisecond
	service.SetDiscoverFunc(func(ctx context.Context, _ []string, _ time.Duration) ([]discovery.ShellyDevice, error) {
		<-ctx.Done()
		return nil, nil
	})

	if last := search(t, service, "", ""); !last.TimedOut {
		t.Error("a scan that was cut off does not read as timed out")
	}
}

// A search without a password says that a login is needed; a second one with the password saves it
// for the device and reads its settings, with the same service and its cached client.
func TestDeviceSearch_SavesTheLoginThatTheDeviceAccepts(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	address := lockedGen1(t, "pw")
	device := lockedDevice(t, db, address)
	scanFinds(service, address)

	first := search(t, service, "", "")
	if got := reasons(first); !slices.Equal(got, []string{database.ProblemLoginNeeded}) {
		t.Fatalf("problems of the search without a password: %v", got)
	}
	if first.Found != 1 || first.ReadDone != 1 || first.NewDevices != 0 {
		t.Errorf("found %d, read %d, new %d; want 1, 1, 0", first.Found, first.ReadDone, first.NewDevices)
	}

	second := search(t, service, "", "pw")
	if got := reasons(second); len(got) != 0 {
		t.Errorf("problems of the search with the password: %v", got)
	}
	user, settings := storedLogin(t, service, device.ID)
	if user != "admin" || settings["auth_pass"] != "pw" {
		t.Errorf("the stored login is %q/%v, want admin/pw", user, settings["auth_pass"])
	}
}

// A refused login is not saved, and a stored login is neither replaced nor removed.
func TestDeviceSearch_KeepsTheStoredLogin(t *testing.T) {
	for name, stored := range map[string]struct{ settings, user, pass, reason string }{
		"no login stored": {`{"gen":1,"auth_enabled":true}`, "", "", database.ProblemLoginRefused},
		"a stored login that the device refuses": {
			`{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"old"}`,
			"admin", "old", database.ProblemStoredLoginRefused,
		},
	} {
		t.Run(name, func(t *testing.T) {
			db := createTestDB(t)
			service := NewService(db, createTestConfig())
			address := lockedGen1(t, "pw")
			device := lockedDevice(t, db, address)
			device.Settings = stored.settings
			if err := saveDevice(db, device); err != nil {
				t.Fatal(err)
			}
			scanFinds(service, address)

			// The typed login is the wrong one for the first case; the second never tries it.
			typed := "wrong"
			if stored.pass != "" {
				typed = "pw"
			}
			if got := reasons(search(t, service, "", typed)); !slices.Equal(got, []string{stored.reason}) {
				t.Errorf("problems: %v, want %s", got, stored.reason)
			}
			user, settings := storedLogin(t, service, device.ID)
			pass, _ := settings["auth_pass"].(string)
			if user != stored.user || pass != stored.pass {
				t.Errorf("the stored login is %q/%q, want %q/%q", user, pass, stored.user, stored.pass)
			}
		})
	}
}

// A device at the address that is not the stored one gets no login saved.
func TestDeviceSearch_SavesNoLoginForAnotherDevice(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	address := lockedGen1(t, "pw") // answers with the MAC 68C63A123456
	device := createTestDevice(t, db, "192.0.2.9")
	device.MAC, device.Settings = "DCAA2E000000", `{"gen":1,"auth_enabled":true}`
	if err := saveDevice(db, device); err != nil {
		t.Fatal(err)
	}
	service.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
		return []discovery.ShellyDevice{{
			ID: "plug", IP: address, MAC: "DCAA2E000000", Model: "SHPLG-S",
			Generation: 1, AuthEn: true, Discovered: time.Now(),
		}}, nil
	})

	if got := reasons(search(t, service, "", "pw")); !slices.Equal(got, []string{database.ProblemReadFailed}) {
		t.Errorf("problems: %v, want read_failed", got)
	}
	user, settings := storedLogin(t, service, device.ID)
	if pass, _ := settings["auth_pass"].(string); user != "" || pass != "" {
		t.Errorf("a login was saved for another device: %q/%q", user, pass)
	}
}

// One search runs at a time, on one database.
func TestStartDeviceSearch_StartsNothingBesideARunningOne(t *testing.T) {
	db := createTestDB(t)
	first := NewService(db, createTestConfig())
	second := NewService(db, createTestConfig())
	run, err := first.StartDeviceSearch("auto", "", "")
	if err != nil || run == nil {
		t.Fatalf("the first search did not start: %v", err)
	}
	other, err := second.StartDeviceSearch("auto", "", "pw")
	if err != nil {
		t.Fatal(err)
	}
	if other != nil {
		t.Error("a second search started beside the first")
	}
}

// ginsys/shelly-manager#1030: a login saved on one server is used by the other one, which already
// holds a client that was built without a login.
func TestImportDeviceConfig_UsesALoginSavedOnAnotherServer(t *testing.T) {
	db := createTestDB(t)
	first := NewService(db, createTestConfig())
	second := NewService(db, createTestConfig())
	device := lockedDevice(t, db, lockedGen1(t, "pw"))

	if _, err := first.ImportDeviceConfig(device.ID); err == nil {
		t.Fatal("an import with no login must fail")
	}
	if err := second.UpdateDeviceAuth(device.ID, "admin", "pw"); err != nil {
		t.Fatal(err)
	}
	if _, err := first.ImportDeviceConfig(device.ID); err != nil {
		t.Errorf("the import after the login was saved elsewhere failed: %v", err)
	}
}
