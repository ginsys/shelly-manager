package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/discovery"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// madeUp is a Gen1 device on the loopback. It keeps each request it gets.
type madeUp struct {
	address, mac string
	mu           sync.Mutex
	requests     []string
}

func newMadeUp(t *testing.T, mac string, locked bool) *madeUp {
	t.Helper()
	d := &madeUp{mac: mac}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.requests = append(d.requests, r.Method+" "+r.URL.RequestURI())
		d.mu.Unlock()
		if locked && r.URL.Path != "/shelly" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"type":"SHPLG-S","mac":%q,"auth":%t,"fw":"1.14.0"}`, mac, locked)
	}))
	t.Cleanup(server.Close)
	d.address = server.URL[len("http://"):]
	return d
}

func byItselfConfig() *config.Config {
	cfg := createTestConfig()
	cfg.Discovery.Automatic = true
	return cfg
}

// finds makes the service's scan answer with these devices at these addresses, and no other.
func finds(s *ShellyService, found map[string]*madeUp) {
	s.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
		var devices []discovery.ShellyDevice
		for name, d := range found {
			devices = append(devices, d.found(name))
		}
		return devices, nil
	})
}

// found is the device as a search reports it.
func (d *madeUp) found(name string) discovery.ShellyDevice {
	return discovery.ShellyDevice{
		ID: name, IP: d.address, MAC: d.mac, Model: "SHPLG-S", Generation: 1, Discovered: time.Now(),
	}
}

// due claims a search by itself, and runs it where one is due. It reports whether one ran.
func due(t *testing.T, s *ShellyService) bool {
	t.Helper()
	run, err := s.StartDueSearch()
	if err != nil {
		t.Fatal(err)
	}
	if run == nil {
		return false
	}
	run()
	return true
}

// later makes the next search by itself due now, as 15 minutes would.
func later(t *testing.T, s *ShellyService) {
	t.Helper()
	err := s.DB.GetDB().Model(&database.SearchSchedule{}).Where("id = 1").UpdateColumn("next_due", 0).Error
	if err != nil {
		t.Fatal(err)
	}
}

func schedule(t *testing.T, s *ShellyService) *database.SearchSchedule {
	t.Helper()
	state, err := database.SearchScheduleState(s.DB.GetDB())
	if err != nil {
		t.Fatal(err)
	}
	return state
}

// ginsys/shelly-manager#1126: of two servers on one database, one searches.
func TestSearchByItself_IsOneSearchForTwoServers(t *testing.T) {
	db := createTestDB(t)
	first, second := NewService(db, byItselfConfig()), NewService(db, byItselfConfig())
	finds(first, nil)
	finds(second, nil)

	run, err := first.StartDueSearch()
	if err != nil || run == nil {
		t.Fatalf("a new installation starts no search: %v", err)
	}
	later(t, first) // so that only the running search holds the second server back
	if due(t, second) {
		t.Fatal("a second search started beside a running one")
	}
	run()
	if due(t, second) {
		t.Error("the turn that found a search running was not used up")
	}
	if due(t, first) {
		t.Error("a search started just after one ended")
	}
}

func TestSearchByItself_DoesNotRunBesideACheck(t *testing.T) {
	service := NewService(createTestDB(t), byItselfConfig())
	finds(service, nil)
	check, err := service.StartDeviceCheck()
	if err != nil || check == nil {
		t.Fatal("no check started", err)
	}

	if due(t, service) {
		t.Fatal("a search started beside a check")
	}
	check()
	if due(t, service) {
		t.Error("the next search does not wait for the next turn")
	}
	later(t, service)
	if !due(t, service) {
		t.Error("the search of the next turn did not start")
	}
}

func TestSearchByItself_StartsNoneThatIsNotAskedFor(t *testing.T) {
	db := createTestDB(t)
	off := NewService(db, createTestConfig()) // discovery.automatic false
	finds(off, nil)
	if due(t, off) {
		t.Error("a server with discovery.automatic false searched")
	}

	service := NewService(db, byItselfConfig())
	finds(service, nil)
	if err := database.SetSearchByItself(db.GetDB(), false); err != nil {
		t.Fatal(err)
	}
	if due(t, service) {
		t.Error("a search started with the switch off")
	}
	if err := database.SetSearchByItself(db.GetDB(), true); err != nil {
		t.Fatal(err)
	}
	if !due(t, service) {
		t.Error("switched on, no search started at the next look")
	}
}

// ginsys/shelly-manager#1126: a search whose row another run has taken keeps no change summary.
func TestSearchByItself_ARunThatLostItsRowKeepsNoChange(t *testing.T) {
	service := NewService(createTestDB(t), byItselfConfig())
	device := newMadeUp(t, "68C63A000001", false)
	service.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
		if err := service.DB.GetDB().Exec("UPDATE device_searches SET run_id = ?", "another").Error; err != nil {
			t.Error(err)
		}
		return []discovery.ShellyDevice{{
			ID: "made-up a", IP: device.address, MAC: device.mac, Model: "SHPLG-S", Generation: 1,
			Discovered: time.Now(),
		}}, nil
	})

	if !due(t, service) {
		t.Fatal("no search started")
	}

	if state := schedule(t, service); state.ChangedAt != 0 {
		t.Errorf("a search that was taken over kept its change: %v", state.NewNames)
	}
}

// A search that was running when the switch went off ends, and leaves the switch off.
func TestSearchByItself_EndsAfterASwitchOffAndStaysOff(t *testing.T) {
	service := NewService(createTestDB(t), byItselfConfig())
	finds(service, map[string]*madeUp{"made-up a": newMadeUp(t, "68C63A000001", false)})
	run, err := service.StartDueSearch()
	if err != nil || run == nil {
		t.Fatal("no search started", err)
	}
	if err := database.SetSearchByItself(service.DB.GetDB(), false); err != nil {
		t.Fatal(err)
	}

	ended := run()

	if status := ended.Status(time.Now()); status != database.SearchDone {
		t.Errorf("the running search reads as %s, want done", status)
	}
	if state := schedule(t, service); state.Enabled || state.LastSearchAt == 0 {
		t.Errorf("switch on: %t, end kept: %t; want off and kept", state.Enabled, state.LastSearchAt != 0)
	}
}

// The state names what was new and what changed its address, and a search that finds nothing of the
// kind keeps both.
func TestSearchByItself_SaysWhatChanged(t *testing.T) {
	service := NewService(createTestDB(t), byItselfConfig())
	a, b := newMadeUp(t, "68C63A000001", false), newMadeUp(t, "68C63A000002", false)
	finds(service, map[string]*madeUp{"made-up a": a, "made-up b": b})
	if !due(t, service) {
		t.Fatal("no search started")
	}
	first := schedule(t, service)
	slices.Sort(first.NewNames)
	if !slices.Equal(first.NewNames, []string{"made-up a", "made-up b"}) || len(first.Moved) != 0 {
		t.Fatalf("after the first search: new %v, moved %v", first.NewNames, first.Moved)
	}

	// Both are now at other addresses.
	aMoved, bMoved := newMadeUp(t, a.mac, false), newMadeUp(t, b.mac, false)
	finds(service, map[string]*madeUp{"made-up a": aMoved, "made-up b": bMoved})
	later(t, service)
	due(t, service)

	moved := schedule(t, service)
	stored := slices.Clone(moved.Moved) // in the order of the search, which is not fixed
	slices.SortFunc(moved.Moved, func(x, y database.MovedDevice) int { return strings.Compare(x.Name, y.Name) })
	want := []database.MovedDevice{
		{Name: "made-up a", From: a.address, To: aMoved.address},
		{Name: "made-up b", From: b.address, To: bMoved.address},
	}
	if !slices.Equal(moved.Moved, want) || len(moved.NewNames) != 0 {
		t.Errorf("after the move: new %v, moved %v, want %v", moved.NewNames, moved.Moved, want)
	}

	later(t, service)
	due(t, service)
	if kept := schedule(t, service); !slices.Equal(kept.Moved, stored) || kept.ChangedAt != moved.ChangedAt {
		t.Errorf("a search that changed nothing replaced the change: %v", kept.Moved)
	}
}

// A device that takes the address of another leaves that one without any, and the change says both.
// The other one comes back at a new address.
func TestSearchByItself_SaysAnAddressThatWasLostAndFoundAgain(t *testing.T) {
	service := NewService(createTestDB(t), byItselfConfig())
	a, b := newMadeUp(t, "68C63A000001", false), newMadeUp(t, "68C63A000002", false)
	finds(service, map[string]*madeUp{"made-up a": a, "made-up b": b})
	due(t, service)

	taken := newMadeUp(t, b.mac, false)
	taken.address = a.address
	finds(service, map[string]*madeUp{"made-up b": taken})
	later(t, service)
	due(t, service)

	want := []database.MovedDevice{
		{Name: "made-up b", From: b.address, To: a.address},
		{Name: "made-up a", From: a.address},
	}
	if got := schedule(t, service).Moved; !slices.Equal(got, want) {
		t.Errorf("after the take-over: moved %v, want %v", got, want)
	}

	back := newMadeUp(t, a.mac, false)
	finds(service, map[string]*madeUp{"made-up a": back})
	later(t, service)
	due(t, service)

	want = []database.MovedDevice{{Name: "made-up a", To: back.address}}
	if got := schedule(t, service).Moved; !slices.Equal(got, want) {
		t.Errorf("after it came back: moved %v, want %v", got, want)
	}
}

// Two devices that swapped their addresses are both right after one search, and the change says each
// one's old and new address, in whichever order they are found.
func TestSearchByItself_SaysASwap(t *testing.T) {
	for _, order := range []string{"a first", "b first"} {
		t.Run(order, func(t *testing.T) {
			db := createTestDB(t)
			service := NewService(db, byItselfConfig())
			a, b := newMadeUp(t, "68C63A000001", false), newMadeUp(t, "68C63A000002", false)
			finds(service, map[string]*madeUp{"made-up a": a, "made-up b": b})
			due(t, service)

			aNow, bNow := newMadeUp(t, a.mac, false), newMadeUp(t, b.mac, false)
			aNow.address, bNow.address = b.address, a.address
			found := []discovery.ShellyDevice{aNow.found("made-up a"), bNow.found("made-up b")}
			if order == "b first" {
				slices.Reverse(found)
			}
			service.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
				return found, nil
			})
			later(t, service)
			due(t, service)

			moved := schedule(t, service).Moved
			slices.SortFunc(moved, func(x, y database.MovedDevice) int { return strings.Compare(x.Name, y.Name) })
			want := []database.MovedDevice{
				{Name: "made-up a", From: a.address, To: b.address},
				{Name: "made-up b", From: b.address, To: a.address},
			}
			if !slices.Equal(moved, want) {
				t.Errorf("moved %v, want %v", moved, want)
			}
			for _, now := range []struct{ mac, address string }{{a.mac, b.address}, {b.mac, a.address}} {
				device, err := db.GetDeviceByMAC(now.mac)
				if err != nil || device.IP != now.address {
					t.Errorf("record %s is at %v (%v), want %s", now.mac, device, err, now.address)
				}
			}
		})
	}
}

// A found device that cannot be stored is listed each time and it is no change.
func TestSearchByItself_ADeviceThatIsNotSavedIsNoChange(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, byItselfConfig())
	a, b := newMadeUp(t, "68C63A000001", false), newMadeUp(t, "68C63A000002", false)
	finds(service, map[string]*madeUp{"made-up a": a, "made-up b": b})
	due(t, service)
	first := schedule(t, service)
	service.DB = refusesDevice{db, b.mac}
	finds(service, map[string]*madeUp{"made-up b": newMadeUp(t, b.mac, false)})
	later(t, service)

	due(t, service)

	last, err := service.LastDeviceSearch()
	if err != nil {
		t.Fatal(err)
	}
	if got := reasons(last); !slices.Equal(got, []string{database.ProblemNotSaved}) {
		t.Errorf("the search lines: %v, want one that was not saved", got)
	}
	if state := schedule(t, service); state.ChangedAt != first.ChangedAt || len(state.Moved) != 0 {
		t.Errorf("a device that was not saved reads as a change: moved %v", state.Moved)
	}
}

// A search by itself only reads: a device it adds gets no request that changes something.
func TestSearchByItself_OnlyReadsADeviceItAdds(t *testing.T) {
	cfg := byItselfConfig()
	cfg.Provisioning.AuthEnabled, cfg.Provisioning.AuthUser, cfg.Provisioning.AuthPassword = true, "admin", "made-up"
	service := NewService(createTestDB(t), cfg)
	open, locked := newMadeUp(t, "68C63A000001", false), newMadeUp(t, "68C63A000002", true)
	finds(service, map[string]*madeUp{"made-up a": open, "made-up b": locked})

	due(t, service)

	for _, device := range []*madeUp{open, locked} {
		device.mu.Lock()
		if len(device.requests) == 0 {
			t.Error("control: the device was not asked")
		}
		for _, request := range device.requests {
			if !strings.HasPrefix(request, "GET /") || strings.ContainsAny(request, "?") ||
				strings.HasPrefix(request, "GET /reboot") || strings.HasPrefix(request, "GET /ota") {
				t.Errorf("the device got %q", request)
			}
		}
		device.mu.Unlock()
	}
}

func TestSearchByItself_IsQuietWhereNothingIsNew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.log")
	logger, err := logging.New(logging.Config{Level: "info", Format: "json", Output: path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logger.Close() })
	before := logging.GetDefault()
	logging.SetDefault(logger)
	t.Cleanup(func() { logging.SetDefault(before) })
	db, err := database.NewManagerFromPathWithLogger(filepath.Join(t.TempDir(), "shelly.db"), logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	service := NewServiceWithLogger(db, byItselfConfig(), logger)
	open, locked := newMadeUp(t, "68C63A000001", false), newMadeUp(t, "68C63A000002", true)
	finds(service, map[string]*madeUp{"made-up a": open, "made-up b": locked})
	// loud is what the searches have written at Info or above since the last call.
	read := 0
	loud := func() (lines []string) {
		log, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(log[read:]), "\n") {
			if line != "" && !strings.Contains(line, `"level":"DEBUG"`) {
				lines = append(lines, line)
			}
		}
		read = len(log)
		return lines
	}

	loud()
	due(t, service)
	if first := strings.Join(loud(), "\n"); strings.Count(first, "found new devices or changed addresses") != 1 {
		t.Errorf("a search that found two new devices does not say so in one line:\n%s", first)
	}
	later(t, service)
	due(t, service)

	if lines := loud(); len(lines) != 0 {
		t.Errorf("a search that found nothing new wrote:\n%s", strings.Join(lines, "\n"))
	}
}

// A base template that cannot be read starts no search, and the next one is tried at the next turn.
func TestSearchByItself_StartsNoneWithoutTheBaseTemplate(t *testing.T) {
	service := NewService(createTestDB(t), byItselfConfig())
	finds(service, nil)
	if err := service.DB.GetDB().Migrator().DropTable("base_templates"); err != nil {
		t.Fatal(err)
	}

	run, err := service.StartDueSearch()

	if run != nil || err == nil {
		t.Errorf("a search started: %t, error: %v", run != nil, err)
	}
	if _, err := service.BaseLoginTemplate(); err == nil {
		t.Error("the state does not learn that the template cannot be read")
	}
	if last, err := service.LastDeviceSearch(); err != nil || last.RunID != "" {
		t.Error("the search was claimed", err)
	}
}
