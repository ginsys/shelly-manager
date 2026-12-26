package service

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

// ginsys/shelly-manager#1034: a client takes the address, the MAC address and the settings of a
// device from one read of its record.

func serve(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://")
}

// changeRecord writes columns of the device row as another server would: no cache is touched.
func changeRecord(t *testing.T, service *ShellyService, id uint, columns map[string]any) {
	t.Helper()
	err := service.DB.GetDB().Model(&database.Device{}).Where("id = ?", id).UpdateColumns(columns).Error
	if err != nil {
		t.Errorf("could not change the record: %v", err)
	}
}

func (l *loginRecorder) saw(user string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.users, user)
}

func configLogin(service *ShellyService) {
	service.Config.Provisioning.AuthEnabled = true
	service.Config.Provisioning.AuthUser = "cfg"
	service.Config.Provisioning.AuthPassword = "cfgpw"
}

func TestGetClient_ADeviceThatMovesDuringTheReadGetsTheNewLoginAtItsNewAddress(t *testing.T) {
	service, device, oldAddress := credentialCacheFixture(t)
	newAddress := &loginRecorder{}
	address := serve(t, newAddress.handler)
	service.beforeClientBuild = func() {
		if err := service.UpdateDeviceAuth(device.ID, "new", "newpw"); err != nil {
			t.Errorf("UpdateDeviceAuth failed: %v", err)
		}
		changeRecord(t, service, device.ID, map[string]any{"ip": address})
	}

	if got := useLogin(t, service, device, newAddress); got != "new" {
		t.Errorf("the new address saw login %q, want new", got)
	}
	if oldAddress.saw("new") {
		t.Error("the old address received the new login")
	}
}

func TestGetClient_ACacheHitFollowsADeviceThatMoved(t *testing.T) {
	service, device, oldAddress := credentialCacheFixture(t)
	useLogin(t, service, device, oldAddress)
	newAddress := &loginRecorder{}
	changeRecord(t, service, device.ID, map[string]any{
		"ip":       serve(t, newAddress.handler),
		"settings": `{"gen":1,"auth_enabled":true,"auth_user":"new","auth_pass":"newpw"}`,
	})

	if got := useLogin(t, service, device, newAddress); got != "new" {
		t.Errorf("the new address saw login %q, want new", got)
	}
	if oldAddress.saw("new") {
		t.Error("the old address received the new login")
	}
}

// The identity read was made for the MAC address that the record held before, so nothing is saved.
func TestGetClient_AMACThatChangesDuringTheReadSavesNoLogin(t *testing.T) {
	dev := &identityDevice{mac: identityReportedMAC, login: "cfg:cfgpw"}
	service, device := identityFixture(t, dev, identityStoredMAC, `{"gen":1,"auth_enabled":true}`)
	configLogin(service)
	service.beforeClientBuild = func() {
		changeRecord(t, service, device.ID, map[string]any{"mac": identityOtherMAC})
	}

	// The check for the old MAC address does not count, and the one for the new refuses.
	if _, err := service.getClient(device); !errors.Is(err, configuration.ErrDeviceIdentity) {
		t.Fatalf("got %v, want an error wrapping ErrDeviceIdentity", err)
	}
	if _, reads := dev.counts(); reads != 0 {
		t.Errorf("the login was sent in %d reads", reads)
	}
	if user, _ := storedLogin(t, service, device.ID); user != "" {
		t.Errorf("the stored login is %q, want none", user)
	}
}

// failingSave is a database whose settings write fails on demand.
type failingSave struct {
	database.DatabaseInterface
	fail bool
}

func (f *failingSave) UpdateDeviceSettings(id uint, settings string, version time.Time) error {
	if f.fail {
		return errors.New("database is read-only")
	}
	return f.DatabaseInterface.UpdateDeviceSettings(id, settings, version)
}

func TestGetClient_ALoginThatCouldNotBeSavedIsSavedLater(t *testing.T) {
	dev := &identityDevice{mac: identityReportedMAC, login: "cfg:cfgpw"}
	service, device := identityFixture(t, dev, identityStoredMAC, `{"gen":1,"auth_enabled":true}`)
	configLogin(service)
	db := &failingSave{DatabaseInterface: service.DB, fail: true}
	service.DB = db
	client := func() shelly.Client {
		t.Helper()
		got, err := service.getClient(device)
		if err != nil {
			t.Fatalf("getClient failed: %v", err)
		}
		return got
	}

	client()
	if user, _ := storedLogin(t, service, device.ID); user != "" {
		t.Fatalf("the stored login is %q although the write failed", user)
	}
	db.fail = false
	saved := client()
	if user, _ := storedLogin(t, service, device.ID); user != "cfg" {
		t.Errorf("the stored login is %q, want the save tried again", user)
	}
	if client() != saved {
		t.Error("the client is not reused after the login was saved")
	}
}

// Another device gets no client, so every request reads it once, without a login, and nothing else.
func TestGetClient_AnotherDeviceIsReadOnceAtEveryRequest(t *testing.T) {
	dev := &identityDevice{mac: identityOtherMAC, login: "cfg:cfgpw"}
	var probes, others atomic.Int32
	address := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if _, _, hasLogin := r.BasicAuth(); r.UserAgent() == identityProbeUserAgent && !hasLogin {
			probes.Add(1)
		} else {
			others.Add(1)
		}
		dev.handler(w, r)
	})
	service, device := serviceWithDeviceAt(t, address, identityStoredMAC, `{"gen":1,"auth_enabled":true}`)
	configLogin(service)

	for range 2 {
		if _, err := service.getClient(device); !errors.Is(err, configuration.ErrDeviceIdentity) {
			t.Fatalf("got %v, want an error wrapping ErrDeviceIdentity", err)
		}
	}
	if probes.Load() != 2 || others.Load() != 0 {
		t.Errorf("identity reads = %d, other requests = %d; want 2 and 0", probes.Load(), others.Load())
	}
	if user, _ := storedLogin(t, service, device.ID); user != "" {
		t.Errorf("the stored login is %q, want none", user)
	}
}

// A request with no answer says nothing about the login, so the search does not ask for one.
func TestDeviceSearch_ALoginTryWithNoAnswerDoesNotAskForALogin(t *testing.T) {
	for name, dropWithLogin := range map[string]bool{"the request without a login": false, "a tried login": true} {
		t.Run(name, func(t *testing.T) {
			address := serve(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/shelly" {
					_, _ = fmt.Fprint(w, `{"type":"SHPLG-S","mac":"68C63A123456","auth":true,"fw":"1.14.0"}`)
					return
				}
				_, _, hasLogin := r.BasicAuth()
				if r.URL.Path == "/status" && hasLogin == dropWithLogin {
					if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
						_ = conn.Close()
					}
					return
				}
				w.WriteHeader(http.StatusUnauthorized)
			})
			db := createTestDB(t)
			service := NewService(db, createTestConfig())
			device := lockedDevice(t, db, address)
			scanFinds(service, address)

			if got := reasons(search(t, service, "", "pw")); !slices.Equal(got, []string{database.ProblemReadFailed}) {
				t.Errorf("problems: %v, want %s", got, database.ProblemReadFailed)
			}
			if user, _ := storedLogin(t, service, device.ID); user != "" {
				t.Errorf("the stored login is %q, want none", user)
			}
		})
	}
}

// The stored device refuses a switch command, and the record moves to another device before the
// retry: that device gets no command.
func TestControlDevice_ADeviceThatMovesDuringTheRetryGetsNoCommand(t *testing.T) {
	var refused atomic.Bool
	stored := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			refused.Store(true)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, `{"type":"SHPLG-S","mac":"68C63A123456","auth":true,"fw":"1.14.0"}`)
	})
	other := &identityDevice{mac: identityOtherMAC}
	otherAddress := serve(t, other.handler)
	service, device := serviceWithDeviceAt(t, stored, identityStoredMAC,
		`{"gen":1,"auth_enabled":true,"auth_user":"old","auth_pass":"oldpw"}`)
	service.beforeClientBuild = func() {
		if refused.Load() {
			changeRecord(t, service, device.ID, map[string]any{"ip": otherAddress})
		}
	}

	err := service.ControlDevice(device.ID, "on", map[string]interface{}{"force": true})

	if !refused.Load() {
		t.Fatal("the stored device got no command, so no retry ran")
	}
	if !errors.Is(err, configuration.ErrDeviceIdentity) {
		t.Errorf("got %v, want an error wrapping ErrDeviceIdentity", err)
	}
	if writes, _ := other.counts(); writes != 0 {
		t.Errorf("the other device was sent %d commands, want none", writes)
	}
}
