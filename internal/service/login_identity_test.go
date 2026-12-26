package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

// ginsys/shelly-manager#1046: a login leaves the server only for a device that has just shown the
// stored MAC address in a read without a login.

// addressDevice is whatever answers at a stored address. It tells its MAC to a read without a login,
// asks for a login everywhere else (unless open) and accepts any, so a login sent to it is never refused. logins
// counts the requests that carried one.
type addressDevice struct {
	mu       sync.Mutex
	gen      int
	mac      string
	open     bool // it asks for no login, so a client that sends none succeeds too
	logins   int
	requests int
	methods  []string // the Gen2 calls it answered, the identity read aside
	onProbe  func()   // runs while the identity read is being answered
	onLogin  func()   // runs after a login change was accepted
}

func (d *addressDevice) handler(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	d.requests++
	if r.Header.Get("Authorization") != "" {
		d.logins++
	}
	gen, mac, onProbe, onLogin := d.gen, d.mac, d.onProbe, d.onLogin
	d.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")

	var call struct {
		Method string `json:"method"`
	}
	if r.URL.Path == "/rpc" {
		_ = json.NewDecoder(r.Body).Decode(&call)
	}
	if r.URL.Path == "/shelly" || call.Method == "Shelly.GetDeviceInfo" {
		if r.UserAgent() == identityProbeUserAgent && onProbe != nil {
			onProbe()
		}
		info := map[string]any{"type": "SHPLG-S", "mac": mac, "auth": true, "fw": "1.14.0"}
		if r.URL.Path == "/rpc" {
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "result": map[string]any{
				"id": "shellyplus1-fake", "mac": mac, "gen": 2, "model": "SNSW-001X16EU", "auth_en": true,
			}})
			return
		}
		_ = json.NewEncoder(w).Encode(info)
		return
	}
	// A device of one generation has nothing at the other's paths.
	if (r.URL.Path == "/rpc") != (gen == 2) {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("Authorization") == "" && !d.open {
		challenge := `Basic realm="fake"`
		if gen == 2 {
			challenge = `Digest qop="auth", realm="fake", nonce="1", algorithm=SHA-256`
		}
		w.Header().Set("WWW-Authenticate", challenge)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if gen == 2 {
		d.mu.Lock()
		d.methods = append(d.methods, call.Method)
		d.mu.Unlock()
		_, _ = fmt.Fprint(w, `{"id":1,"result":{}}`)
		return
	}
	_, _ = fmt.Fprint(w, `{}`)
	if r.Method == http.MethodPost && r.URL.Path == "/settings/login" && onLogin != nil {
		onLogin()
	}
}

func (d *addressDevice) become(mac string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.mac, d.logins, d.requests = mac, 0, 0
}

// speak makes the address answer as a device of another generation.
func (d *addressDevice) speak(gen int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.gen = gen
}

func (d *addressDevice) answered() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.methods)
}

func (d *addressDevice) seen() (logins, requests int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.logins, d.requests
}

func storedPair(gen int) string {
	return fmt.Sprintf(`{"gen":%d,"auth_enabled":true,"auth_user":"admin","auth_pass":"made-up"}`, gen)
}

func addressFixture(t *testing.T, dev *addressDevice, storedMAC, settings string) (*ShellyService, *database.Device) {
	t.Helper()
	return serviceWithDeviceAt(t, serve(t, dev.handler), storedMAC, settings)
}

// statusOfAnotherDevice reads the status of a device whose address another device holds now.
func statusOfAnotherDevice(t *testing.T, service *ShellyService, id uint, dev *addressDevice) {
	t.Helper()
	_, err := service.GetDeviceStatus(id)
	if !errors.Is(err, configuration.ErrDeviceIdentity) {
		t.Errorf("got %v, want an error wrapping ErrDeviceIdentity", err)
	}
	if logins, _ := dev.seen(); logins != 0 {
		t.Errorf("another device received a login in %d requests", logins)
	}
}

func TestDeviceStatus_SendsNoStoredLoginToAnotherDevice(t *testing.T) {
	for _, gen := range []int{1, 2} {
		t.Run(fmt.Sprintf("gen%d/no client cached", gen), func(t *testing.T) {
			dev := &addressDevice{gen: gen, mac: identityOtherMAC}
			service, device := addressFixture(t, dev, identityStoredMAC, storedPair(gen))

			statusOfAnotherDevice(t, service, device.ID, dev)
		})
		t.Run(fmt.Sprintf("gen%d/client cached for the stored device", gen), func(t *testing.T) {
			dev := &addressDevice{gen: gen, mac: identityReportedMAC}
			service, device := addressFixture(t, dev, identityStoredMAC, storedPair(gen))
			if _, err := service.GetDeviceStatus(device.ID); err != nil {
				t.Fatalf("the stored device: %v", err)
			}
			if logins, _ := dev.seen(); logins == 0 {
				t.Fatal("the stored device received no login")
			}
			dev.become(identityOtherMAC)

			statusOfAnotherDevice(t, service, device.ID, dev)
		})
		t.Run(fmt.Sprintf("gen%d/only the configured login", gen), func(t *testing.T) {
			dev := &addressDevice{gen: gen, mac: identityOtherMAC}
			service, device := addressFixture(t, dev, identityStoredMAC, fmt.Sprintf(`{"gen":%d,"auth_enabled":true}`, gen))
			configLogin(service)

			statusOfAnotherDevice(t, service, device.ID, dev)
		})
	}
}

// The record moves to another address while the identity read of the first one runs: the check of
// the first says nothing about the second.
func TestDeviceStatus_AnAddressThatChangesDuringTheCheckGetsItsOwnCheck(t *testing.T) {
	cases := map[string]struct {
		secondMAC  string
		wantSecond bool
	}{
		"another device":    {identityOtherMAC, false},
		"the stored device": {identityReportedMAC, true},
	}
	for name, tc := range cases {
		for loginName, settings := range map[string]string{
			"stored login": storedPair(1), "configured login": `{"gen":1,"auth_enabled":true}`,
		} {
			t.Run(name+"/"+loginName, func(t *testing.T) {
				first := &addressDevice{gen: 1, mac: identityReportedMAC}
				second := &addressDevice{gen: 1, mac: tc.secondMAC}
				secondAddress := serve(t, second.handler)
				service, device := addressFixture(t, first, identityStoredMAC, settings)
				configLogin(service)
				var once sync.Once
				first.onProbe = func() {
					once.Do(func() { changeRecord(t, service, device.ID, map[string]any{"ip": secondAddress}) })
				}

				_, err := service.GetDeviceStatus(device.ID)

				if logins, _ := first.seen(); logins != 0 {
					t.Errorf("the address the record left received a login in %d requests", logins)
				}
				logins, _ := second.seen()
				if got := logins > 0; got != tc.wantSecond {
					t.Errorf("the new address received a login = %t, want %t (err %v)", got, tc.wantSecond, err)
				}
				if !tc.wantSecond && !errors.Is(err, configuration.ErrDeviceIdentity) {
					t.Errorf("got %v, want an error wrapping ErrDeviceIdentity", err)
				}
			})
		}
	}
}

// The command's retry after a refused login falls back to the configured one. By then the record
// points at another device, which gets neither a login nor the command.
func TestControlDevice_TheRetrySendsNoConfiguredLoginToAnotherDevice(t *testing.T) {
	var refused sync.Once
	var moved atomic.Bool
	stored := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			refused.Do(func() { moved.Store(true) })
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, `{"type":"SHPLG-S","mac":"68C63A123456","auth":true,"fw":"1.14.0"}`)
	})
	other := &addressDevice{gen: 1, mac: identityOtherMAC}
	otherAddress := serve(t, other.handler)
	service, device := serviceWithDeviceAt(t, stored, identityStoredMAC, storedPair(1))
	configLogin(service)
	service.beforeClientBuild = func() {
		if moved.Load() {
			changeRecord(t, service, device.ID, map[string]any{"ip": otherAddress})
		}
	}

	err := service.ControlDevice(device.ID, "on", map[string]interface{}{"force": true})

	if !moved.Load() {
		t.Fatal("the stored device got no command, so no retry ran")
	}
	if !errors.Is(err, configuration.ErrDeviceIdentity) {
		t.Errorf("got %v, want an error wrapping ErrDeviceIdentity", err)
	}
	if logins, _ := other.seen(); logins != 0 {
		t.Errorf("another device received a login in %d requests", logins)
	}
}

// An apply changes the login, and another device holds the address when the client is built again.
// It receives neither the new login nor the old one.
func TestApplyDesiredConfig_TheNewLoginGoesToNoOtherDevice(t *testing.T) {
	dev := &addressDevice{gen: 1, mac: identityReportedMAC}
	service, device := addressFixture(t, dev, identityStoredMAC, storedPair(1))
	changeRecord(t, service, device.ID, map[string]any{
		"desired_config": `{"auth":{"enable":true,"user":"admin","pass":"made-up-new"}}`,
	})
	var swapped atomic.Bool
	dev.onLogin = func() {
		swapped.Store(true)
		dev.become(identityOtherMAC)
	}

	_, err := service.ApplyDesiredConfig(context.Background(), device.ID)

	if !swapped.Load() {
		t.Fatalf("the apply changed no login: %v", err)
	}
	if !errors.Is(err, configuration.ErrLoginStored) || !errors.Is(err, configuration.ErrDeviceIdentity) {
		t.Errorf("got %v, want ErrLoginStored and ErrDeviceIdentity", err)
	}
	if logins, _ := dev.seen(); logins != 0 {
		t.Errorf("another device received a login in %d requests", logins)
	}
}

// ginsys/shelly-manager#1047: a record without settings reads as Gen1, and discovery corrects it.
func TestGetClient_AGenerationThatDiscoveryCorrectsGetsANewClient(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	address := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		info := map[string]any{"id": "shellyplus1-fake", "mac": identityReportedMAC, "gen": 2, "model": "SNSW-001X16EU"}
		switch r.URL.Path {
		case "/shelly":
			_ = json.NewEncoder(w).Encode(info)
		case "/rpc":
			var call struct {
				Method string `json:"method"`
			}
			_ = json.NewDecoder(r.Body).Decode(&call)
			mu.Lock()
			methods = append(methods, call.Method)
			mu.Unlock()
			result := map[string]any{}
			if call.Method == "Shelly.GetDeviceInfo" {
				result = info
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "result": result})
		default:
			http.NotFound(w, r)
		}
	})
	service, device := serviceWithDeviceAt(t, address, identityStoredMAC, "")
	if _, err := service.GetDeviceStatus(device.ID); err == nil {
		t.Fatal("a Gen1 read of a Gen2 device succeeded, so no client of the wrong generation is cached")
	}
	if err := service.backfillDiscoverySettings(device, "SNSW-001X16EU", 2, false); err != nil {
		t.Fatal(err)
	}

	if _, err := service.GetDeviceStatus(device.ID); err != nil {
		t.Errorf("the read after the correction: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(methods, "Shelly.GetStatus") {
		t.Errorf("methods = %v, want a Shelly.GetStatus among them", methods)
	}
}

// Another server changes the record while the configured login is tried. The client is cached as
// what it was built with, so the next read sees the difference and builds again.
func TestGetClient_ARecordThatChangesDuringTheLoginTryGetsItsOwnClient(t *testing.T) {
	cases := map[string]string{
		"the record stops asking for a login": `{"gen":1,"auth_enabled":false,"auth_user":"cfg","auth_pass":"cfgpw"}`,
		"the record gets another generation":  `{"gen":2,"auth_enabled":true}`,
	}
	for name, changed := range cases {
		t.Run(name, func(t *testing.T) {
			dev := &addressDevice{gen: 1, mac: identityReportedMAC}
			var once sync.Once
			var service *ShellyService
			var device *database.Device
			address := serve(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/status" && r.Header.Get("Authorization") != "" {
					once.Do(func() { changeRecord(t, service, device.ID, map[string]any{"settings": changed}) })
				}
				dev.handler(w, r)
			})
			service, device = serviceWithDeviceAt(t, address, identityStoredMAC, `{"gen":1,"auth_enabled":true}`)
			configLogin(service)
			_, _ = service.GetDeviceStatus(device.ID)
			asksNone := strings.Contains(changed, `"auth_enabled":false`)
			if asksNone {
				dev.become(identityOtherMAC)
			} else {
				dev.speak(2) // as the changed record says
			}

			_, err := service.GetDeviceStatus(device.ID)

			if asksNone {
				if logins, _ := dev.seen(); logins != 0 {
					t.Errorf("another device received a login in %d requests", logins)
				}
				return
			}
			if methods := dev.answered(); err != nil || !slices.Contains(methods, "Shelly.GetStatus") {
				t.Errorf("err = %v, methods = %v; want a successful Shelly.GetStatus", err, methods)
			}
		})
	}
}

// The record changes while a cached client's identity read runs: that read says nothing about the
// record as it is now.
func TestDeviceStatus_ARecordThatChangesDuringACachedCheckIsCheckedAgain(t *testing.T) {
	cases := map[string]bool{"the MAC address": false, "the address": true}
	for name, moves := range cases {
		t.Run(name, func(t *testing.T) {
			first := &addressDevice{gen: 1, mac: identityReportedMAC}
			second := &addressDevice{gen: 1, mac: identityReportedMAC}
			secondAddress := serve(t, second.handler)
			service, device := addressFixture(t, first, identityStoredMAC, storedPair(1))
			if _, err := service.GetDeviceStatus(device.ID); err != nil {
				t.Fatalf("the first read: %v", err)
			}
			first.become(identityReportedMAC)
			change := map[string]any{"mac": identityOtherMAC}
			if moves {
				change = map[string]any{"ip": secondAddress}
			}
			var once sync.Once
			first.onProbe = func() {
				once.Do(func() { changeRecord(t, service, device.ID, change) })
			}

			_, err := service.GetDeviceStatus(device.ID)

			if logins, _ := first.seen(); logins != 0 {
				t.Errorf("the device that the record no longer names received a login in %d requests", logins)
			}
			if logins, _ := second.seen(); moves && logins == 0 {
				t.Errorf("the new address received no login (err %v)", err)
			}
			if !moves && !errors.Is(err, configuration.ErrDeviceIdentity) {
				t.Errorf("got %v, want an error wrapping ErrDeviceIdentity", err)
			}
		})
	}
}

// Every Shelly answers the identity read without a login. What asks for one there is something else,
// and it was sent none that it could have rejected.
func TestDeviceStatus_AnIdentityReadThatAsksForALoginIsNoRejectedLogin(t *testing.T) {
	address := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
	service, device := serviceWithDeviceAt(t, address, identityStoredMAC, storedPair(1))

	_, err := service.GetDeviceStatus(device.ID)

	if !errors.Is(err, configuration.ErrDeviceIdentity) || shelly.IsAuthError(err) {
		t.Errorf("got %v, want ErrDeviceIdentity and no authentication error", err)
	}
}

// A database that times out is not a device that does not answer.
func TestDeviceStatus_ADatabaseTimeoutIsNotASilentDevice(t *testing.T) {
	dev := &addressDevice{gen: 1, mac: identityReportedMAC}
	service, device := addressFixture(t, dev, identityStoredMAC, storedPair(1))
	service.beforeClientBuild = func() {
		err := service.DB.GetDB().Callback().Query().Before("gorm:query").Register("test:timeout",
			func(tx *gorm.DB) { _ = tx.AddError(context.DeadlineExceeded) })
		if err != nil {
			t.Errorf("could not make the database time out: %v", err)
		}
	}

	_, err := service.GetDeviceStatus(device.ID)

	var unanswered *DeviceUnansweredError
	if err == nil || errors.As(err, &unanswered) {
		t.Errorf("got %v, want an error that is no DeviceUnansweredError", err)
	}
}

// A configured login with one value only is sent nowhere and saved nowhere.
func TestDeviceStatus_AHalfConfiguredLoginIsNotUsed(t *testing.T) {
	// It answers without a login, so an attempt to use the half pair would succeed and save it.
	dev := &addressDevice{gen: 1, mac: identityReportedMAC, open: true}
	service, device := addressFixture(t, dev, identityStoredMAC, `{"gen":1,"auth_enabled":true}`)
	service.Config.Provisioning.AuthEnabled = true
	service.Config.Provisioning.AuthUser = "cfg"

	_, _ = service.GetDeviceStatus(device.ID)

	if logins, _ := dev.seen(); logins != 0 {
		t.Errorf("the device received a login in %d requests", logins)
	}
	stored, err := service.DB.GetDevice(device.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored.Settings, "cfg") {
		t.Errorf("settings = %s, want none of the configured login", stored.Settings)
	}
}

// A record that would send no login is read as before, also without a MAC address.
func TestDeviceStatus_ARecordThatSendsNoLoginNeedsNoMAC(t *testing.T) {
	for name, settings := range map[string]string{
		"no login":                  `{"gen":1,"auth_enabled":false}`,
		"login asked, none stored":  `{"gen":1,"auth_enabled":true}`,
		"user without a password":   `{"gen":1,"auth_enabled":true,"auth_user":"admin"}`,
		"a password without a user": `{"gen":1,"auth_enabled":true,"auth_pass":"made-up"}`,
		"a pair that is not in use": `{"gen":1,"auth_enabled":false,"auth_user":"admin","auth_pass":"made-up"}`,
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var logins, probes int
			address := serve(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				if r.Header.Get("Authorization") != "" {
					logins++
				}
				if r.UserAgent() == identityProbeUserAgent {
					probes++
				}
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"type":"SHPLG-S","mac":"DCAA2E000000","auth":false,"fw":"1.14.0"}`)
			})
			service, device := serviceWithDeviceAt(t, address, "", settings)

			for range 2 {
				if _, err := service.GetDeviceStatus(device.ID); err != nil {
					t.Fatalf("GetDeviceStatus: %v", err)
				}
			}

			mu.Lock()
			defer mu.Unlock()
			if logins != 0 || probes != 0 {
				t.Errorf("logins = %d, identity reads = %d; want none of both", logins, probes)
			}
		})
	}
}

// The identity read takes the place of the connection test: a status read through a cached client
// sends the requests it sent before.
func TestDeviceStatus_ACachedClientSendsNoMoreRequests(t *testing.T) {
	for gen, want := range map[int]int{1: 2, 2: 3} {
		t.Run(fmt.Sprintf("gen%d", gen), func(t *testing.T) {
			dev := &addressDevice{gen: gen, mac: identityReportedMAC}
			service, device := addressFixture(t, dev, identityStoredMAC, storedPair(gen))
			if _, err := service.GetDeviceStatus(device.ID); err != nil {
				t.Fatalf("the first read: %v", err)
			}
			dev.become(identityReportedMAC)

			if _, err := service.GetDeviceStatus(device.ID); err != nil {
				t.Fatalf("the second read: %v", err)
			}

			if _, requests := dev.seen(); requests != want {
				t.Errorf("the second read sent %d requests, want %d", requests, want)
			}
		})
	}
}

// A device that does not answer is told apart from a failure of the manager, also where the first
// request is now the identity read.
func TestDeviceReads_ASilentDeviceWithALoginIsUnanswered(t *testing.T) {
	address := serve(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	service, device := serviceWithDeviceAt(t, address, identityStoredMAC, storedPair(1))
	for name, read := range map[string]func() error{
		"status": func() error { _, err := service.GetDeviceStatus(device.ID); return err },
		"energy": func() error { _, err := service.GetDeviceEnergy(device.ID, 0); return err },
	} {
		t.Run(name, func(t *testing.T) {
			var unanswered *DeviceUnansweredError
			if err := read(); !errors.As(err, &unanswered) {
				t.Errorf("got %v, want a DeviceUnansweredError", err)
			}
		})
	}
}
