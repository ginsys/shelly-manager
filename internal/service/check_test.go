package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/database"
)

// ginsys/shelly-manager#1112: the check of all devices.

// flight counts the requests that run at one moment.
type flight struct {
	now, most atomic.Int32
}

func (f *flight) enter() {
	n := f.now.Add(1)
	for most := f.most.Load(); n > most && !f.most.CompareAndSwap(most, n); most = f.most.Load() {
	}
}

func (f *flight) leave() { f.now.Add(-1) }

// plug starts a Gen1 device with the given MAC that asks for no login. before runs for each request.
func plug(t *testing.T, mac string, before func(r *http.Request)) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if before != nil {
			before(r)
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/shelly" {
			_, _ = fmt.Fprintf(w, `{"type":"SHPLG-S","mac":%q,"auth":false,"fw":"1.14.0"}`, mac)
			return
		}
		_, _ = fmt.Fprint(w, `{"name":"plug"}`)
	}))
	t.Cleanup(server.Close)
	return server.URL[len("http://"):]
}

func plugDevice(t *testing.T, db *database.Manager, address, mac string) *database.Device {
	t.Helper()
	device := createTestDevice(t, db, address)
	device.MAC = mac
	if err := saveDevice(db, device); err != nil {
		t.Fatal(err)
	}
	return device
}

// claimCheck claims a check and returns its work.
func claimCheck(t *testing.T, service *ShellyService) func() *database.DeviceSearch {
	t.Helper()
	run, err := service.StartDeviceCheck()
	if err != nil {
		t.Fatal(err)
	}
	if run == nil {
		t.Fatal("no check started")
	}
	return run
}

func lastRun(t *testing.T, service *ShellyService) *database.DeviceSearch {
	t.Helper()
	last, err := service.LastDeviceSearch()
	if err != nil {
		t.Fatal(err)
	}
	return last
}

// check runs one check of all devices to its end and returns what it recorded.
func check(t *testing.T, service *ShellyService) *database.DeviceSearch {
	t.Helper()
	claimCheck(t, service)()
	last := lastRun(t, service)
	if status := last.Status(time.Now()); status != database.SearchDone || last.Phase != database.SearchChecking {
		t.Fatalf("the run reads as %s %s, want a done check", status, last.Phase)
	}
	return last
}

func storedReadings(t *testing.T, db *database.Manager, id uint) (count int64) {
	t.Helper()
	if err := db.GetDB().Table("device_configs").Where("device_id = ?", id).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

// A check whose row another run has taken reads no further device and keeps no result.
func TestDeviceCheck_ARunThatLostItsRowStops(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	var requests atomic.Int32
	var take sync.Once
	for i := 1; i <= 20; i++ {
		mac := fmt.Sprintf("0200000000%02d", i)
		plugDevice(t, db, plug(t, mac, func(r *http.Request) {
			if r.URL.Path != "/shelly" {
				return
			}
			requests.Add(1)
			take.Do(func() {
				if err := db.GetDB().Exec("UPDATE device_searches SET run_id = ? WHERE id = 1", "another").Error; err != nil {
					t.Error(err)
				}
			})
			time.Sleep(20 * time.Millisecond)
		}), mac)
	}

	claimCheck(t, service)()

	// The loss shows with the first finished read; those under way then still end.
	if n := requests.Load(); n >= 20 {
		t.Errorf("%d identity reads, want the check to stop", n)
	}
	kept, err := database.LastCheck(db.GetDB())
	if err != nil {
		t.Fatal(err)
	}
	if kept.RunID != "" {
		t.Errorf("a check that was taken over kept its result: %+v", kept)
	}
}

// A record made after the check can take the id of a removed one: the failure is not its own.
func TestDeviceCheck_AFailureIsNotShownForALaterRecord(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	at := time.Now()
	kept := &database.DeviceSearch{RunID: "kept", Problems: []database.SearchProblem{
		{DeviceID: 1, Reason: database.ProblemNoAnswer, At: at.UnixMilli()},
	}}
	if claimed, err := database.ClaimDeviceSearch(db.GetDB(), kept, at); err != nil || !claimed {
		t.Fatal(claimed, err)
	}
	if stored, err := database.SaveLastCheck(db.GetDB(), kept, at); err != nil || !stored {
		t.Fatal(stored, err)
	}

	for _, c := range []struct {
		name    string
		created time.Time
		want    int
	}{{"the checked record", at.Add(-time.Hour), 1}, {"a later record", at.Add(time.Second), 0}} {
		got, err := service.CheckFailures([]database.Device{{ID: 1, CreatedAt: c.created}})
		if err != nil || len(got) != c.want {
			t.Errorf("%s: %d failures, %v; want %d", c.name, len(got), err, c.want)
		}
	}
}

// A device that hangs holds up its own worker only: the others are read while it is held.
func TestDeviceCheck_AHeldDeviceDoesNotStopTheOthers(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	release := make(chan struct{})
	held := plugDevice(t, db, plug(t, "020000000001", func(*http.Request) { <-release }), "020000000001")
	for i := 2; i <= 8; i++ {
		mac := fmt.Sprintf("0200000000%02d", i)
		plugDevice(t, db, plug(t, mac, nil), mac)
	}

	run := claimCheck(t, service)
	done := make(chan struct{})
	go func() { defer close(done); run() }()

	for deadline := time.Now().Add(2 * time.Second); lastRun(t, service).ReadDone < 7; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Errorf("%d devices read while one is held, want 7", lastRun(t, service).ReadDone)
			break
		}
	}
	close(release)
	<-done
	if last := lastRun(t, service); last.ReadDone != 8 {
		t.Errorf("read %d devices, want 8 (device %d was held)", last.ReadDone, held.ID)
	}
}

// Several devices are read at once and at most five, each gets one request at a time, and its
// settings are asked once.
func TestDeviceCheck_ReadsAFewAtATimeAndOneRequestPerDevice(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	var all flight
	var one []*flight
	var settings [13]atomic.Int32
	for i := 1; i <= 13; i++ {
		own := &flight{}
		one = append(one, own)
		mac := fmt.Sprintf("0200000000%02d", i)
		plugDevice(t, db, plug(t, mac, func(r *http.Request) {
			if r.URL.Path == "/settings" {
				settings[i-1].Add(1)
			}
			all.enter()
			defer all.leave()
			own.enter()
			defer own.leave()
			time.Sleep(10 * time.Millisecond)
		}), mac)
	}

	last := check(t, service)

	if last.Found != 13 || last.ReadDone != 13 || len(last.Problems) != 0 {
		t.Errorf("found %d, read %d, problems %v", last.Found, last.ReadDone, last.Problems)
	}
	if most := all.most.Load(); most < 2 || most > 5 {
		t.Errorf("%d requests ran at once, want more than 1 and at most 5", most)
	}
	for i, own := range one {
		if most := own.most.Load(); most != 1 {
			t.Errorf("device %d had %d requests at once, want 1", i+1, most)
		}
		if n := settings[i].Load(); n != 1 {
			t.Errorf("device %d was asked for its settings %d times, want 1", i+1, n)
		}
	}
}

// One search or check runs at a time, across the servers of one database.
func TestDeviceCheck_OneRunAcrossServers(t *testing.T) {
	db := createTestDB(t)
	first, second := NewService(db, createTestConfig()), NewService(db, createTestConfig())

	claimCheck(t, first)
	other, err := second.StartDeviceCheck()
	if err != nil || other != nil {
		t.Errorf("a second check started (%v)", err)
	}
	search, err := second.StartDeviceSearch("auto", "", "")
	if err != nil || search != nil {
		t.Errorf("a search started during a check (%v)", err)
	}

	// A server that stops gives no sign of life, so the run reads as stopped and another starts.
	stale := time.Now().Add(-time.Minute).UnixMilli()
	if err = db.GetDB().Exec("UPDATE device_searches SET alive_at = ? WHERE id = 1", stale).Error; err != nil {
		t.Fatal(err)
	}
	if status := lastRun(t, first).Status(time.Now()); status != database.SearchStopped {
		t.Errorf("a check without a sign of life reads as %s", status)
	}
	if search, err = second.StartDeviceSearch("auto", "", ""); err != nil || search == nil {
		t.Fatalf("no search after a stopped check (%v)", err)
	}
	other, err = first.StartDeviceCheck()
	if err != nil || other != nil {
		t.Errorf("a check started during a search (%v)", err)
	}
}

// A device removed before its turn gets no request and no reading, and is not counted as checked.
// One removed while it is read ends no run and is listed as no failure.
func TestDeviceCheck_ARemovedDeviceIsLeftOut(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	var requests atomic.Int32
	before := plugDevice(t, db, plug(t, "020000000001", func(*http.Request) { requests.Add(1) }), "020000000001")
	var during *database.Device
	var once sync.Once
	address := plug(t, "020000000002", func(r *http.Request) {
		if r.URL.Path == "/settings" {
			once.Do(func() {
				if err := db.DeleteDevice(during.ID); err != nil {
					t.Error(err)
				}
			})
		}
	})
	during = plugDevice(t, db, address, "020000000002")

	run := claimCheck(t, service)
	if err := db.DeleteDevice(before.ID); err != nil {
		t.Fatal(err)
	}
	run()

	last := lastRun(t, service)
	if last.EndedAt == 0 || last.Found != last.ReadDone || last.Found > 1 || len(last.Problems) != 0 {
		t.Errorf("ended %d, found %d, read %d, problems %v", last.EndedAt, last.Found, last.ReadDone, last.Problems)
	}
	if requests.Load() != 0 || storedReadings(t, db, before.ID) != 0 {
		t.Errorf("the device removed before its turn got %d requests and %d readings",
			requests.Load(), storedReadings(t, db, before.ID))
	}
}

// Another device at a stored address gets no login, and its settings are not stored.
func TestDeviceCheck_ADeviceAtAnotherAddressGetsNoLogin(t *testing.T) {
	db := createTestDB(t)
	cfg := createTestConfig()
	cfg.Provisioning.AuthEnabled, cfg.Provisioning.AuthUser, cfg.Provisioning.AuthPassword = true, "admin", "pw"
	service := NewService(db, cfg)
	var withLogin atomic.Int32
	// The record names another device than the one that answers at its address and asks for a login.
	device := lockedDevice(t, db, lockedGen1(t, "pw", &withLogin))
	device.MAC = "020000000009"
	if err := saveDevice(db, device); err != nil {
		t.Fatal(err)
	}

	last := check(t, service)

	if got := reasons(last); !slices.Equal(got, []string{database.ProblemReadFailed}) {
		t.Errorf("problems: %v, want read_failed", got)
	}
	if withLogin.Load() != 0 || storedReadings(t, db, device.ID) != 0 {
		t.Errorf("%d requests carried a login, %d readings stored", withLogin.Load(), storedReadings(t, db, device.ID))
	}
}

// ginsys/shelly-manager#1169: a check of some devices contacts those and no other. A device named
// twice is read once, and an id with no device is left out.
func TestDeviceCheck_OfSomeDevicesContactsThoseOnly(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	var requests [5]atomic.Int32
	var ids []uint
	for i := range requests {
		mac := fmt.Sprintf("0200000000%02d", i+1)
		ids = append(ids, plugDevice(t, db, plug(t, mac, func(*http.Request) { requests[i].Add(1) }), mac).ID)
	}

	run, err := service.StartDeviceCheck(ids[1], ids[3], ids[3], 999)
	if err != nil || run == nil {
		t.Fatal("no check started", err)
	}
	run()

	for i := range requests {
		if got, want := requests[i].Load() > 0, i == 1 || i == 3; got != want {
			t.Errorf("device %d contacted: %v, want %v", i+1, got, want)
		}
	}
	if last := lastRun(t, service); last.Found != 2 || last.ReadDone != 2 {
		t.Errorf("found %d, read %d, want 2 and 2", last.Found, last.ReadDone)
	}
}

// A read from the page of a device that asks for a login counts the device as seen, so that the
// list does not keep "no answer" for one that answered (ginsys/shelly-manager#1169).
func TestImportDeviceConfig_ALoginQuestionCountsAsSeen(t *testing.T) {
	for name, test := range map[string]struct {
		configured string
		silent     bool
	}{
		"the login is refused": {configured: "wrong"},
		"a login is needed":    {},
		"no answer":            {silent: true},
	} {
		t.Run(name, func(t *testing.T) {
			db := createTestDB(t)
			cfg := createTestConfig()
			cfg.Provisioning.AuthEnabled = test.configured != ""
			cfg.Provisioning.AuthUser, cfg.Provisioning.AuthPassword = "admin", test.configured
			address := "127.0.0.1:1"
			if !test.silent {
				address = lockedGen1(t, "pw")
			}
			device := lockedDevice(t, db, address)
			if err := db.GetDB().Exec("UPDATE devices SET last_seen = ? WHERE id = ?",
				time.Now().Add(-time.Hour), device.ID).Error; err != nil {
				t.Fatal(err)
			}

			_, readErr := NewService(db, cfg).ImportDeviceConfig(device.ID)

			stored, err := db.GetDevice(device.ID)
			if err != nil {
				t.Fatal(err)
			}
			if seen := time.Since(stored.LastSeen) < time.Minute; seen == test.silent {
				t.Errorf("seen: %t after %v", seen, readErr)
			}
		})
	}
}

// A check tries the configured login and no other, and a device that answered counts as seen.
func TestDeviceCheck_TriesTheConfiguredLoginAndCountsAnAnswer(t *testing.T) {
	for name, test := range map[string]struct {
		configured, reason string
	}{
		"the configured login works": {"pw", ""},
		"it is refused":              {"wrong", database.ProblemLoginRefused},
		"none is configured":         {"", database.ProblemLoginNeeded},
	} {
		t.Run(name, func(t *testing.T) {
			db := createTestDB(t)
			cfg := createTestConfig()
			cfg.Provisioning.AuthEnabled = test.configured != ""
			cfg.Provisioning.AuthUser, cfg.Provisioning.AuthPassword = "admin", test.configured
			service := NewService(db, cfg)
			device := lockedDevice(t, db, lockedGen1(t, "pw"))
			if err := db.GetDB().Exec("UPDATE devices SET status = ?, last_seen = ? WHERE id = ?",
				"unknown", time.Now().Add(-time.Hour), device.ID).Error; err != nil {
				t.Fatal(err)
			}

			last := check(t, service)

			want := []string{test.reason}
			if test.reason == "" {
				want = nil
			}
			if got := reasons(last); !slices.Equal(got, want) {
				t.Errorf("problems: %v, want %v", got, want)
			}
			stored, err := db.GetDevice(device.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.Status != "online" || time.Since(stored.LastSeen) > time.Minute {
				t.Errorf("status %q, last seen %v", stored.Status, stored.LastSeen)
			}
			var settings map[string]any
			if err := json.Unmarshal([]byte(stored.Settings), &settings); err != nil {
				t.Fatal(err)
			}
			if saved := settings["auth_pass"] == "pw"; saved != (test.reason == "") {
				t.Errorf("the login saved: %v; settings %s", saved, strings.ReplaceAll(stored.Settings, "pw", "**"))
			}
		})
	}
}
