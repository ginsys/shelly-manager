package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/discovery"
)

// lockedGen1 starts a Gen1 device that answers /shelly without a login, as a Shelly does, and
// everything else only to admin with password. The MAC is the one of createTestDevice. Each request
// that carries a login is counted in sent.
func lockedGen1(t *testing.T, password string, sent ...*atomic.Int32) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "" {
			for _, count := range sent {
				count.Add(1)
			}
		}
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

// A search of a small network, or by mDNS alone, gets no less time than a search had before:
// devices found by mDNS are asked one after the other, which the sum of timeouts does not count.
func TestScanTime_IsNeverShorterThanASearchHad(t *testing.T) {
	service := NewService(createTestDB(t), createTestConfig())
	service.Config.Discovery.EnableMDNS = true

	for name, networks := range map[string][]string{"mDNS only": nil, "one /30": {"192.0.2.0/30"}} {
		if got := service.scanTime(networks, 5*time.Second); got < 30*time.Second {
			t.Errorf("%s: the search gets %s, want at least 30s", name, got)
		}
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

// configuredLogin is a configuration with a provisioning login, which the search tries too.
func configuredLogin() *config.Config {
	cfg := createTestConfig()
	cfg.Provisioning.AuthEnabled, cfg.Provisioning.AuthUser, cfg.Provisioning.AuthPassword = true, "admin", "pw"
	return cfg
}

// A device at the address that is not the stored one gets no login, typed or configured, sent or
// saved.
func TestDeviceSearch_SendsNoLoginToAnotherDevice(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, configuredLogin())
	var sent atomic.Int32
	address := lockedGen1(t, "pw", &sent) // answers with the MAC 68C63A123456
	device := createTestDevice(t, db, "192.0.2.9")
	device.MAC, device.Settings = "68C63A654321", `{"gen":1,"auth_enabled":true}`
	if err := saveDevice(db, device); err != nil {
		t.Fatal(err)
	}
	service.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
		return []discovery.ShellyDevice{{
			ID: "plug", IP: address, MAC: "68C63A654321", Model: "SHPLG-S",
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
	if got := sent.Load(); got != 0 {
		t.Errorf("%d requests carried the login to another device", got)
	}
}

// Another device at the address, which asks for no login: its settings do not replace the ones
// stored for this record, and the record's own login is not sent to it.
func TestDeviceSearch_ImportsNothingFromAnotherDevice(t *testing.T) {
	for name, settings := range map[string]string{
		"no stored login": `{"gen":1,"auth_enabled":false}`,
		"a stored login":  `{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"pw"}`,
	} {
		t.Run(name, func(t *testing.T) {
			db := createTestDB(t)
			service := NewService(db, createTestConfig())
			var sent atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					sent.Add(1)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"type":"SHPLG-S","mac":"68C63A123456","auth":false,"fw":"1.14.0"}`)
			}))
			t.Cleanup(server.Close)
			address := server.URL[len("http://"):]
			device := createTestDevice(t, db, "192.0.2.9")
			device.MAC, device.Settings = "68C63A654321", settings
			if err := saveDevice(db, device); err != nil {
				t.Fatal(err)
			}
			const own = `{"name":"mine"}`
			if err := db.GetDB().Create(&configuration.DeviceConfig{DeviceID: device.ID, Config: []byte(own)}).Error; err != nil {
				t.Fatal(err)
			}
			service.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
				return []discovery.ShellyDevice{{
					ID: "plug", IP: address, MAC: "68C63A654321", Model: "SHPLG-S",
					Generation: 1, AuthEn: strings.Contains(settings, `"auth_enabled":true`), Discovered: time.Now(),
				}}, nil
			})

			if got := reasons(search(t, service, "", "")); !slices.Equal(got, []string{database.ProblemReadFailed}) {
				t.Errorf("problems: %v, want read_failed", got)
			}
			kept, err := service.ConfigSvc.GetDeviceConfig(device.ID)
			if err != nil {
				t.Fatal(err)
			}
			if string(kept.Config) != own {
				t.Errorf("the stored settings became %s", kept.Config)
			}
			if got := sent.Load(); got != 0 {
				t.Errorf("%d requests carried the login to another device", got)
			}
		})
	}
}

// A found device that no longer answers when its settings are read is listed as such.
func TestDeviceSearch_ListsADeviceThatStoppedAnswering(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	address := server.URL[len("http://"):]
	lockedDevice(t, db, address)
	scanFinds(service, address)

	if got := reasons(search(t, service, "", "")); !slices.Equal(got, []string{database.ProblemNoAnswer}) {
		t.Errorf("problems: %v, want no_answer", got)
	}
}

// A login that this search saved and that the read of the settings refuses is a refused saved login:
// another search cannot replace it.
func TestDeviceSearch_SaysThatTheLoginItSavedWasRefused(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pass, _ := r.BasicAuth()
		if r.URL.Path == "/settings" || r.URL.Path != "/shelly" && pass != "pw" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"type":"SHPLG-S","mac":"68C63A123456","auth":true,"fw":"1.14.0"}`)
	}))
	t.Cleanup(server.Close)
	address := server.URL[len("http://"):]
	lockedDevice(t, db, address)
	scanFinds(service, address)

	if got := reasons(search(t, service, "", "pw")); !slices.Equal(got, []string{database.ProblemStoredLoginRefused}) {
		t.Errorf("problems: %v, want stored_login_refused", got)
	}
}

// ginsys/shelly-manager#1036: the identity read sends no login, so a device that refuses it has not
// refused the saved one.
func TestDeviceSearch_ARefusedIdentityReadIsNoRefusedLogin(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	address := server.URL[len("http://"):]
	device := lockedDevice(t, db, address)
	device.Settings = `{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"pw"}`
	if err := saveDevice(db, device); err != nil {
		t.Fatal(err)
	}
	scanFinds(service, address)

	if got := reasons(search(t, service, "", "")); !slices.Equal(got, []string{database.ProblemReadFailed}) {
		t.Errorf("problems: %v, want read_failed", got)
	}
}

// A record that still says a device asks for a login, while the device no longer does: the login is
// not sent, and none is saved that nothing checked.
func TestDeviceSearch_SavesNoLoginThatTheDeviceDidNotAskFor(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, configuredLogin())
	var sent atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			sent.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"type":"SHPLG-S","mac":"68C63A123456","auth":false,"fw":"1.14.0"}`)
	}))
	t.Cleanup(server.Close)
	address := server.URL[len("http://"):]
	device := lockedDevice(t, db, address)
	scanFinds(service, address)

	search(t, service, "", "pw")
	if user, settings := storedLogin(t, service, device.ID); user != "" {
		t.Errorf("a login that the device never checked was saved: %q/%v", user, settings["auth_pass"])
	}
	if got := sent.Load(); got != 0 {
		t.Errorf("%d requests carried a login that the device did not ask for", got)
	}
}

// A device that stops asking for a login right after it refused a request without one takes any
// login: none is saved.
func TestDeviceSearch_SavesNoLoginWhenTheDeviceStopsAsking(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	var refused atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/status" && r.Header.Get("Authorization") == "" && !refused.Swap(true) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"type":"SHPLG-S","mac":"68C63A123456","auth":true,"fw":"1.14.0"}`)
	}))
	t.Cleanup(server.Close)
	address := server.URL[len("http://"):]
	device := lockedDevice(t, db, address)
	scanFinds(service, address)

	search(t, service, "", "not checked")
	if user, settings := storedLogin(t, service, device.ID); user != "" {
		t.Errorf("a login that nothing checked was saved: %q/%v", user, settings["auth_pass"])
	}
}

// Another server gave the record another MAC after the check: the login is not written to it.
func TestDeviceSearch_SavesNoLoginOnARecordThatChangedItsMAC(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	device := lockedDevice(t, db, "192.0.2.9")
	checked := *device
	device.MAC = "68C63A654321"
	if err := saveDevice(db, device); err != nil {
		t.Fatal(err)
	}

	service.clientMu.Lock()
	kept := service.keepWorkingLoginLocked(&checked, "admin", "pw")
	service.clientMu.Unlock()
	if user, _ := storedLogin(t, service, device.ID); kept || user != "" {
		t.Errorf("the login was written for another MAC: kept %v, user %q", kept, user)
	}
}

// refusesDevice fails to store the device with this MAC.
type refusesDevice struct {
	database.DatabaseInterface
	mac string
}

func (d refusesDevice) UpsertDeviceFromDiscovery(mac string, update database.DiscoveryUpdate, initialName string) (
	*database.Device, bool, []database.ReleasedDevice, error,
) {
	if mac == d.mac {
		return nil, false, nil, errors.New("made-up failure of the database")
	}
	return d.DatabaseInterface.UpsertDeviceFromDiscovery(mac, update, initialName)
}

// A found device that cannot be stored is counted and listed, not dropped.
func TestDeviceSearch_ListsAFoundDeviceThatCannotBeSaved(t *testing.T) {
	service := NewService(refusesDevice{createTestDB(t), "68C63A654321"}, createTestConfig())
	service.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
		return []discovery.ShellyDevice{{
			ID: "plug", IP: "192.0.2.9", MAC: "68C63A654321", Model: "SHPLG-S",
			Generation: 1, Discovered: time.Now(),
		}}, nil
	})

	last := search(t, service, "", "")
	want := []database.SearchProblem{{Name: "plug", IP: "192.0.2.9", Reason: database.ProblemNotSaved}}
	if !slices.Equal(last.Problems, want) {
		t.Errorf("problems: %+v, want %+v", last.Problems, want)
	}
	if last.Found != 1 || last.ReadDone != 1 || last.NewDevices != 0 {
		t.Errorf("found %d, read %d, new %d; want 1, 1, 0", last.Found, last.ReadDone, last.NewDevices)
	}
}

// The login check is about one client: another one that took its place in the cache does not pass for
// it.
func TestBuiltWithLocked_IsAboutTheClientThatWasRead(t *testing.T) {
	service := NewService(createTestDB(t), createTestConfig())
	older, errOlder := newDeviceClient(1, "192.0.2.9", "", "")
	newer, errNewer := newDeviceClient(1, "192.0.2.9", "admin", "pw")
	if errOlder != nil || errNewer != nil {
		t.Fatal(errOlder, errNewer)
	}
	settings := `{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"pw"}`
	service.clientMu.Lock()
	defer service.clientMu.Unlock()
	service.storeClientLocked(&database.Device{IP: "192.0.2.9", Settings: settings}, newer, "admin", "pw")
	if service.builtWithLocked("192.0.2.9", older, settings) {
		t.Error("a replaced client passes for the cached one")
	}
	if !service.builtWithLocked("192.0.2.9", newer, settings) {
		t.Error("the cached client does not pass")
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
