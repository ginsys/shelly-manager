package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

// ginsys/shelly-manager#1125: a device that asks for a login and has none stored gets the login of
// the base template; the configured one only when no base template holds a login.

const (
	baseAuth = `{"auth":{"enable":true,"user":"admin","pass":"base-pw"}}`
	// baseUnreadable is what a read says when the base template cannot be read.
	baseUnreadable = "The base template could not be read"
)

// passwords keeps the password of every request that carried a login.
type passwords struct {
	mu       sync.Mutex
	sent     []string
	requests int
}

func (p *passwords) seen() (sent []string, requests int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.sent), p.requests
}

// recordingGen1 is a lockedGen1 that keeps the passwords it was sent. With open it asks for none.
func recordingGen1(t *testing.T, password string, open bool) (string, *passwords) {
	t.Helper()
	got := &passwords{}
	return serve(t, func(w http.ResponseWriter, r *http.Request) {
		user, pass, withLogin := r.BasicAuth()
		got.mu.Lock()
		got.requests++
		if withLogin {
			got.sent = append(got.sent, pass)
		}
		got.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if !open && r.URL.Path != "/shelly" && (user != "admin" || pass != password) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, `{"type":"SHPLG-S","mac":"68C63A123456","auth":true,"fw":"1.14.0"}`)
	}), got
}

// markBase marks a template as the base template and then stores config in it, as a later change
// does: the mark stays.
func markBase(t *testing.T, service *ShellyService, config string) {
	t.Helper()
	template := &configuration.ServiceConfigTemplate{
		Name: "made-up", Scope: configuration.ScopeGlobal, Config: json.RawMessage(baseAuth),
	}
	templates := service.ConfigSvc.ConfigurationSvc
	if err := templates.CreateTemplate(template); err != nil {
		t.Fatal(err)
	}
	if _, err := templates.MarkBaseTemplate(template); err != nil {
		t.Fatal(err)
	}
	err := service.DB.GetDB().Exec("UPDATE config_templates SET config = ? WHERE id = ?", config, template.ID).Error
	if err != nil {
		t.Fatal(err)
	}
}

// baseFixture is a service whose configured login is admin/cfg-pw, with one device at address that
// asks for a login and has none stored.
func baseFixture(t *testing.T, address string) (*ShellyService, *database.Device) {
	t.Helper()
	cfg := configuredLogin()
	cfg.Provisioning.AuthPassword = "cfg-pw"
	db := createTestDB(t)
	service := NewService(db, cfg)
	device := lockedDevice(t, db, address)
	scanFinds(service, address)
	return service, device
}

// The three ways the manager reads a device; each returns why the settings were not read.
var baseReads = map[string]func(*testing.T, *ShellyService, uint) []string{
	"search": func(t *testing.T, service *ShellyService, _ uint) []string {
		return reasons(search(t, service, "", ""))
	},
	"read of one device": func(t *testing.T, service *ShellyService, id uint) []string {
		if _, err := service.ImportDeviceConfig(id); err != nil {
			return []string{err.Error()}
		}
		return nil
	},
	"check of all devices": func(t *testing.T, service *ShellyService, _ uint) []string {
		run, err := service.StartDeviceCheck()
		if err != nil || run == nil {
			t.Fatalf("no check started: %v", err)
		}
		return reasons(run())
	},
}

func TestBaseLogin_IsTheOneEveryReadTries(t *testing.T) {
	for name, read := range baseReads {
		for template, config := range map[string]string{
			"base template": baseAuth,
			// A later change can leave a marked template that no longer fits every device.
			"base template that no longer fits": `{"auth":{"enable":true,"user":"admin","pass":"base-pw","realm":"made-up"}}`,
		} {
			t.Run(name+"/"+template, func(t *testing.T) {
				address, got := recordingGen1(t, "base-pw", false)
				service, device := baseFixture(t, address)
				markBase(t, service, config)

				if problems := read(t, service, device.ID); len(problems) != 0 {
					t.Errorf("problems: %v", problems)
				}
				if sent, _ := got.seen(); !slices.Equal(slices.Compact(sent), []string{"base-pw"}) {
					t.Errorf("passwords sent: %v, want the base template's only", sent)
				}
				user, settings := storedLogin(t, service, device.ID)
				if user != "admin" || settings["auth_pass"] != "base-pw" {
					t.Errorf("the stored login is %q/%v, want admin/base-pw", user, settings["auth_pass"])
				}
			})
		}
	}
}

// The typed login comes first, then the base template's; the configured one is not sent.
func TestBaseLogin_FollowsTheTypedOne(t *testing.T) {
	for name, c := range map[string]struct {
		typed, accepts string
		want           []string
	}{
		"both refused":       {"typed-pw", "another", []string{"typed-pw", "base-pw"}},
		"the second works":   {"typed-pw", "base-pw", []string{"typed-pw", "base-pw"}},
		"equal, sent once":   {"base-pw", "another", []string{"base-pw"}},
		"the typed one does": {"typed-pw", "typed-pw", []string{"typed-pw"}},
	} {
		t.Run(name, func(t *testing.T) {
			address, got := recordingGen1(t, c.accepts, false)
			service, _ := baseFixture(t, address)
			markBase(t, service, baseAuth)

			search(t, service, "", c.typed)

			sent, _ := got.seen()
			// A login that works is sent again by the read that follows.
			if c.accepts != "another" {
				sent = slices.Compact(sent)
			}
			if !slices.Equal(sent, c.want) {
				t.Errorf("passwords sent: %v, want %v", sent, c.want)
			}
		})
	}
}

// Without a base template that holds a whole login, the configured one is tried.
func TestBaseLogin_LeavesTheConfiguredOneWhereThereIsNone(t *testing.T) {
	for name, config := range map[string]string{
		"nothing marked":     "",
		"no login":           `{"cloud":{"enable":true}}`,
		"login switched off": `{"auth":{"enable":false,"user":"admin","pass":"base-pw"}}`,
		"no switch":          `{"auth":{"user":"admin","pass":"base-pw"}}`,
		"no user":            `{"auth":{"enable":true,"pass":"base-pw"}}`,
		"no password":        `{"auth":{"enable":true,"user":"admin","pass":""}}`,
		"a masked password":  `{"auth":{"enable":true,"user":"admin","pass":"********"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			address, got := recordingGen1(t, "cfg-pw", false)
			service, device := baseFixture(t, address)
			if config != "" {
				markBase(t, service, config)
			}

			if problems := reasons(search(t, service, "", "")); len(problems) != 0 {
				t.Errorf("problems: %v", problems)
			}
			if sent, _ := got.seen(); !slices.Equal(slices.Compact(sent), []string{"cfg-pw"}) {
				t.Errorf("passwords sent: %v, want the configured one only", sent)
			}
			if _, settings := storedLogin(t, service, device.ID); settings["auth_pass"] != "cfg-pw" {
				t.Errorf("the stored password is %v, want the configured one", settings["auth_pass"])
			}
		})
	}
}

// Where the base template cannot be read, nothing starts and no login is sent: the configured one
// does not take its place.
func TestBaseLogin_UnreadableStartsNothing(t *testing.T) {
	broken := map[string]func(*testing.T, *ShellyService){
		"the mark cannot be read": func(t *testing.T, service *ShellyService) {
			if err := service.DB.GetDB().Migrator().DropTable(&configuration.BaseTemplateMark{}); err != nil {
				t.Fatal(err)
			}
		},
		"the settings cannot be parsed": func(t *testing.T, service *ShellyService) {
			markBase(t, service, `{"auth":"base-pw"}`)
		},
		"another section cannot be parsed": func(t *testing.T, service *ShellyService) {
			markBase(t, service, `{"wifi":42,"auth":{"enable":true,"user":"admin","pass":"base-pw"}}`)
		},
	}
	for name, breakIt := range broken {
		t.Run(name, func(t *testing.T) {
			address, got := recordingGen1(t, "cfg-pw", false)
			service, device := baseFixture(t, address)
			breakIt(t, service)

			_, errSearch := service.StartDeviceSearch("auto", "", "typed-pw")
			_, errCheck := service.StartDeviceCheck()
			_, errRead := service.ImportDeviceConfig(device.ID)

			for what, err := range map[string]error{"search": errSearch, "check": errCheck, "read": errRead} {
				if err == nil || !strings.HasPrefix(err.Error(), baseUnreadable) || strings.Contains(err.Error(), "base-pw") {
					t.Errorf("%s: got %v, want %q and no value", what, err, baseUnreadable)
				}
			}
			if _, requests := got.seen(); requests != 0 {
				t.Errorf("%d requests reached the device", requests)
			}
			last, err := service.LastDeviceSearch()
			if err != nil {
				t.Fatal(err)
			}
			if last.RunID != "" {
				t.Errorf("a run was recorded: %+v", last)
			}
		})
	}
}

// The login of the base template goes where any other login goes, and nowhere else.
func TestBaseLogin_GoesNowhereElse(t *testing.T) {
	for name, c := range map[string]struct {
		mac, settings string
		open          bool
	}{
		"another device at the address":   {"68C63A654321", `{"gen":1,"auth_enabled":true}`, false},
		"a device that asks for none":     {"68C63A123456", `{"gen":1,"auth_enabled":true}`, true},
		"a device with a stored login":    {"68C63A123456", storedPair(1), false},
		"a record that asks for no login": {"68C63A123456", `{"gen":1,"auth_enabled":false}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			address, got := recordingGen1(t, "base-pw", c.open)
			service, device := baseFixture(t, address)
			device.MAC, device.Settings = c.mac, c.settings
			if err := saveDevice(service.DB, device); err != nil {
				t.Fatal(err)
			}
			markBase(t, service, baseAuth)

			_, _ = service.ImportDeviceConfig(device.ID)

			if sent, _ := got.seen(); slices.Contains(sent, "base-pw") {
				t.Errorf("passwords sent: %v, want none of the base template", sent)
			}
		})
	}
}
