package service

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// ginsys/shelly-manager#1214: each check renews the lines of Past checks.

// The made-up plug reports the name "plug".
const (
	savedOtherName = `{"system":{"device":{"name":"kitchen"}}}`
	savedSameName  = `{"system":{"device":{"name":"plug"}}}`
	namePath       = "system.device.name"
	linesMAC       = "02:00:00:00:12:14"
)

var earlier = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

type linesFixture struct {
	t       *testing.T
	db      *database.Manager
	service *ShellyService
	device  *database.Device
	asked   atomic.Int32
	// during runs when the device is asked for its settings.
	during func()
}

func newLinesFixture(t *testing.T, db *database.Manager, saved string) *linesFixture {
	t.Helper()
	f := &linesFixture{t: t, db: db, service: NewService(db, createTestConfig())}
	address := plug(t, linesMAC, func(r *http.Request) {
		f.asked.Add(1)
		if r.URL.Path == "/settings" && f.during != nil {
			f.during()
		}
	})
	f.device = &database.Device{
		IP: address, MAC: linesMAC, Type: "SHPLG-S", Name: "Made-up plug", LastSeen: earlier,
		Settings: `{"model":"SHPLG-S","gen":1,"auth_enabled":false}`,
	}
	if err := db.AddDevice(f.device); err != nil {
		t.Fatal(err)
	}
	f.set(map[string]any{"desired_config": saved, "config_applied": true, "settings_sent_at": earlier})
	return f
}

func (f *linesFixture) set(columns map[string]any) {
	f.t.Helper()
	err := f.db.GetDB().Table("devices").Where("id = ?", f.device.ID).UpdateColumns(columns).Error
	if err != nil {
		f.t.Error(err)
	}
}

func (f *linesFixture) afterQuery(do func(tx *gorm.DB)) {
	f.t.Helper()
	if err := f.db.GetDB().Callback().Query().After("gorm:query").Register("lines:after", do); err != nil {
		f.t.Fatal(err)
	}
}

// between runs change once, after the renewal has looked at the devices and before it writes.
func (f *linesFixture) between(change func()) {
	var once sync.Once
	f.afterQuery(func(tx *gorm.DB) {
		if _, open := tx.Statement.Dest.(*[]uint); open && tx.Statement.Table == "drift_trends" {
			once.Do(change)
		}
	})
}

// line stores an open line as an earlier check left it.
func (f *linesFixture) line(path string) {
	f.t.Helper()
	err := f.db.GetDB().Create(&configuration.DriftTrend{
		DeviceID: f.device.ID, Path: path, Category: "system", Severity: "info",
		FirstSeen: earlier, LastSeen: earlier, Occurrences: 5, CreatedAt: earlier, UpdatedAt: earlier,
	}).Error
	if err != nil {
		f.t.Fatal(err)
	}
}

// lines gives the lines of the device by path.
func (f *linesFixture) lines() map[string]configuration.DriftTrend {
	f.t.Helper()
	var rows []configuration.DriftTrend
	if err := f.db.GetDB().Where("device_id = ?", f.device.ID).Find(&rows).Error; err != nil {
		f.t.Fatal(err)
	}
	lines := map[string]configuration.DriftTrend{}
	for _, row := range rows {
		if _, twice := lines[row.Path]; twice {
			f.t.Errorf("two lines for %s", row.Path)
		}
		lines[row.Path] = row
	}
	return lines
}

// untouched says that the line is as an earlier check left it.
func (f *linesFixture) untouched(path string) {
	f.t.Helper()
	line, ok := f.lines()[path]
	if !ok || line.Resolved || line.Occurrences != 5 || !line.LastSeen.Equal(earlier) {
		f.t.Errorf("line %s is %+v, want it as it was", path, line)
	}
}

func (f *linesFixture) only(paths ...string) {
	f.t.Helper()
	lines := f.lines()
	if len(lines) != len(paths) {
		f.t.Errorf("lines are %+v, want only %v", lines, paths)
	}
}

func checkDriftLines(t *testing.T, open func(t *testing.T) *database.Manager) {
	t.Run("a difference that is still there is renewed", func(t *testing.T) {
		f := newLinesFixture(t, open(t), savedOtherName)
		f.line(namePath)
		check(t, f.service)
		line := f.lines()[namePath]
		if line.Resolved || line.Occurrences != 6 || !line.LastSeen.After(earlier) || !line.FirstSeen.Equal(earlier) {
			t.Errorf("line is %+v, want one more occurrence and a new last-seen time", line)
		}
		// The check asks the device no more than it did before lines were renewed.
		if asked := f.asked.Load(); asked != 3 {
			t.Errorf("the device was asked %d times", asked)
		}
	})
	t.Run("a new difference gets a line", func(t *testing.T) {
		f := newLinesFixture(t, open(t), savedOtherName)
		check(t, f.service)
		f.only(namePath)
		line := f.lines()[namePath]
		if line.Resolved || line.Occurrences != 1 || line.Category == "" || line.Severity == "" {
			t.Errorf("line is %+v", line)
		}
	})
	t.Run("a difference that is gone is closed", func(t *testing.T) {
		f := newLinesFixture(t, open(t), savedSameName)
		f.line(namePath)
		f.line("actions.made_up")
		f.line("actions") // what a report writes for a model with no list of actions
		check(t, f.service)
		line := f.lines()[namePath]
		if !line.Resolved || line.ResolvedAt == nil || !line.ResolvedAt.After(earlier) {
			t.Errorf("line is %+v, want it closed with a time", line)
		}
		// A stored reading does not compare actions.
		f.untouched("actions.made_up")
		f.untouched("actions")
	})
	t.Run("what changes while the lines are renewed counts", func(t *testing.T) {
		for name, change := range map[string]map[string]any{
			// Another check stored a newer reading that differs; a save shows the same here.
			"a difference that appears stays open": {"desired_config": savedOtherName},
		} {
			t.Run(name, func(t *testing.T) {
				f := newLinesFixture(t, open(t), savedSameName)
				check(t, f.service) // stores a reading
				f.line(namePath)
				f.between(func() { f.set(change) })
				f.service.ConfigSvc.RenewDriftLines([]uint{f.device.ID})
				line := f.lines()[namePath]
				if line.Resolved || line.Occurrences != 6 {
					t.Errorf("line is %+v, want it renewed", line)
				}
			})
		}
		t.Run("a removed device gets no line", func(t *testing.T) {
			f := newLinesFixture(t, open(t), savedOtherName)
			check(t, f.service)
			db := f.db.GetDB()
			if err := db.Where("device_id = ?", f.device.ID).Delete(&configuration.DriftTrend{}).Error; err != nil {
				t.Fatal(err)
			}
			f.between(func() {
				if err := db.Exec("DELETE FROM devices WHERE id = ?", f.device.ID).Error; err != nil {
					t.Error(err)
				}
			})
			f.service.ConfigSvc.RenewDriftLines([]uint{f.device.ID})
			f.only()
		})
	})
	t.Run("a line resolved while the lines are renewed stays resolved", func(t *testing.T) {
		f := newLinesFixture(t, open(t), savedOtherName)
		check(t, f.service)
		var once sync.Once
		// A person presses Resolve between the read of the open lines and the write.
		f.afterQuery(func(tx *gorm.DB) {
			if _, lines := tx.Statement.Dest.(*[]configuration.DriftTrend); !lines {
				return
			}
			once.Do(func() {
				err := tx.Session(&gorm.Session{NewDB: true}).Model(&configuration.DriftTrend{}).
					Where("device_id = ?", f.device.ID).Updates(map[string]any{"resolved": true}).Error
				if err != nil {
					t.Error(err)
				}
			})
		})
		f.service.ConfigSvc.RenewDriftLines([]uint{f.device.ID})
		if line := f.lines()[namePath]; !line.Resolved || line.Occurrences != 1 {
			t.Errorf("line is %+v, want it resolved as the person left it", line)
		}
	})
	t.Run("a device that does not answer keeps its lines", func(t *testing.T) {
		f := newLinesFixture(t, open(t), savedOtherName)
		check(t, f.service) // stores a reading
		f.set(map[string]any{"desired_config": savedSameName, "ip": "127.0.0.1:1"})
		before := f.lines()[namePath]
		check(t, f.service)
		line := f.lines()[namePath]
		if before.ID == 0 || line.Resolved || line.Occurrences != 1 {
			t.Errorf("line is %+v, want it kept", line)
		}
	})
	t.Run("a device with unsent saved settings keeps its lines and gets none", func(t *testing.T) {
		f := newLinesFixture(t, open(t), savedOtherName)
		f.set(map[string]any{"config_applied": false})
		f.line("system.device.earlier")
		check(t, f.service)
		f.only("system.device.earlier")
		f.untouched("system.device.earlier")
	})
	t.Run("a save during the check counts", func(t *testing.T) {
		f := newLinesFixture(t, open(t), savedOtherName)
		f.line("system.device.earlier")
		f.during = func() { f.set(map[string]any{"config_applied": false}) }
		check(t, f.service)
		f.only("system.device.earlier")
		f.untouched("system.device.earlier")
	})
	t.Run("a device whose saved settings cannot be compared keeps its lines", func(t *testing.T) {
		f := newLinesFixture(t, open(t), `{"system":`)
		f.line(namePath)
		check(t, f.service)
		f.untouched(namePath)
	})
	t.Run("a password is in no line", func(t *testing.T) {
		const password = "made-up-password-never-kept"
		f := newLinesFixture(t, open(t),
			`{"system":{"device":{"name":"kitchen"}},"mqtt":{"enable":true,"server":"broker.invalid","pass":"`+password+`"}}`)
		check(t, f.service)
		lines := f.lines()
		if len(lines) == 0 {
			t.Fatal("no line was written")
		}
		if strings.Contains(fmt.Sprintf("%+v", lines), password) {
			t.Error("a line holds the password")
		}
	})
}

// checkOneOpenLine: the end of a check on one server beside Add to Past checks on another.
func checkOneOpenLine(t *testing.T, a, b *database.Manager) {
	f := newLinesFixture(t, a, savedOtherName)
	check(t, f.service) // stores a reading
	if err := a.GetDB().Where("device_id = ?", f.device.ID).Delete(&configuration.DriftTrend{}).Error; err != nil {
		t.Fatal(err)
	}
	other := NewService(b, createTestConfig())

	// Each writer, once it has read the open lines, waits a moment for the other to have read them.
	var readers atomic.Int32
	both := make(chan struct{})
	wait := func(tx *gorm.DB) {
		if _, lines := tx.Statement.Dest.(*[]configuration.DriftTrend); !lines {
			return
		}
		if readers.Add(1) == 2 {
			close(both)
		}
		select {
		case <-both:
		case <-time.After(time.Second):
		}
	}
	handles := []*database.Manager{a, b}
	if a == b {
		handles = handles[:1]
	}
	for _, db := range handles {
		if err := db.GetDB().Callback().Query().After("gorm:query").Register("lines:wait", wait); err != nil {
			t.Fatal(err)
		}
	}

	var writers sync.WaitGroup
	writers.Add(2)
	go func() {
		defer writers.Done()
		f.service.ConfigSvc.RenewDriftLines([]uint{f.device.ID})
	}()
	go func() {
		defer writers.Done()
		_, err := other.ConfigSvc.GenerateDriftReport("bulk", nil, nil, []configuration.DriftResult{{
			DeviceID: f.device.ID, Status: "drift", Drift: &configuration.ConfigDrift{
				Differences: []configuration.ConfigDifference{{Path: namePath, Type: "modified"}},
			},
		}})
		if err != nil {
			t.Error(err)
		}
	}()
	writers.Wait()

	f.only(namePath) // lines() fails on a second line of a path
	if line := f.lines()[namePath]; line.Occurrences != 2 {
		t.Errorf("line is %+v, want both writers counted", line)
	}
}

func TestDriftLines_DeviceCheck(t *testing.T) {
	checkDriftLines(t, createTestDB)
	t.Run("two writers leave one open line", func(t *testing.T) {
		db := createTestDB(t)
		checkOneOpenLine(t, db, db)
	})
}

// The same cases on a PostgreSQL and a MySQL server. Each subtest skips when its server is not
// configured; the Database Provider Migration job of the CI supplies both.
func TestDeviceWriteProviders_DriftLines(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			sharedServerConfig(t, name) // skips without the server
			open := func(t *testing.T, config provider.DatabaseConfig) *database.Manager {
				db, err := database.NewManagerWithLogger(config, createTestLogger(t))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = db.Close() })
				return db
			}
			checkDriftLines(t, func(t *testing.T) *database.Manager {
				return open(t, sharedServerConfig(t, name))
			})
			t.Run("two writers leave one open line", func(t *testing.T) {
				config := sharedServerConfig(t, name)
				checkOneOpenLine(t, open(t, config), open(t, config))
			})
		})
	}
}
