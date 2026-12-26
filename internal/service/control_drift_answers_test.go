package service

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

// ginsys/shelly-manager#1051.

// The toggle that follows a refused command reads the relays again. Where the channel is not there
// any more, nothing was switched, so the answer is that error and never success.
func TestControlDevice_ARetriedToggleWithoutItsChannelIsNoSuccess(t *testing.T) {
	var commands atomic.Int32
	addr := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			commands.Add(1)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		case r.URL.Path == "/shelly":
			_, _ = fmt.Fprint(w, `{"type":"SHSW-1","mac":"A4CF12345678","auth":true,"fw":"1.14.0"}`)
		case r.URL.Path == "/status" && commands.Load() == 0:
			_, _ = fmt.Fprint(w, `{"relays":[{"ison":false}]}`)
		default:
			_, _ = fmt.Fprint(w, `{"relays":[]}`)
		}
	})
	service, device := serviceWithDeviceAt(t, addr, "A4:CF:12:34:56:78", storedPair(1))

	err := service.ControlDevice(device.ID, "toggle", map[string]interface{}{"force": true})

	if err == nil || err.Error() != "action failed: channel 0 not found" {
		t.Errorf("got %v, want the channel not found", err)
	}
	if got := commands.Load(); got != 1 {
		t.Errorf("%d commands sent, want the refused one alone", got)
	}
}

// The login that a refused command leads to clearing belongs to the record that was identified. A
// record that another writer has given another MAC since keeps it; another notation of the same
// MAC is no change.
func TestControlDevice_ARecordWithAnotherMACKeepsItsLogin(t *testing.T) {
	cases := []struct {
		name, newMAC string
		kept         bool
		commands     int32
	}{
		{"another MAC", "11:22:33:44:55:66", true, 1},
		{"the same MAC in another notation", "a4cf12345678", false, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var commands atomic.Int32
			var change func()
			addr := serve(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost:
					if commands.Add(1) == 1 {
						http.Error(w, "unauthorized", http.StatusUnauthorized)
						return
					}
					_, _ = fmt.Fprint(w, `{}`)
				case r.URL.Path == "/shelly":
					if r.UserAgent() == identityProbeUserAgent && commands.Load() == 1 {
						change()
					}
					_, _ = fmt.Fprint(w, `{"type":"SHSW-1","mac":"A4CF12345678","auth":true,"fw":"1.14.0"}`)
				default:
					_, _ = fmt.Fprint(w, `{"relays":[{"ison":false}]}`)
				}
			})
			service, device := serviceWithDeviceAt(t, addr, "A4:CF:12:34:56:78", storedPair(1))
			change = func() {
				err := service.DB.GetDB().Model(&database.Device{}).Where("id = ?", device.ID).Update("mac", tc.newMAC).Error
				if err != nil {
					t.Error(err)
				}
			}

			err := service.ControlDevice(device.ID, "on", map[string]interface{}{"force": true})

			if tc.kept != errors.Is(err, configuration.ErrDeviceIdentity) {
				t.Errorf("got %v", err)
			}
			user, settings := storedLogin(t, service, device.ID)
			if (user == "admin") != tc.kept || (settings["auth_pass"] == "made-up") != tc.kept {
				t.Errorf("stored user %q, want the whole login kept = %t", user, tc.kept)
			}
			if got := commands.Load(); got != tc.commands {
				t.Errorf("%d commands sent, want %d", got, tc.commands)
			}
		})
	}
}

// The address can change hands after the login is cleared: the device is asked who it is before
// every retried command, by the client builder too where the retry carries the configured login.
func TestControlDevice_ADeviceThatChangesBeforeTheRetryGetsNoCommand(t *testing.T) {
	cases := []struct {
		later      string // what the identity reads after the deciding one find
		configured bool
	}{
		{"another", false}, {"another", true},
		{"silent", false}, {"silent", true},
		{"garbled", false}, {"garbled", true},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s configured=%t", tc.later, tc.configured), func(t *testing.T) {
			release := make(chan struct{})
			var commands, identityReads atomic.Int32
			addr := serve(t, func(w http.ResponseWriter, r *http.Request) {
				mac := "A4CF12345678"
				if r.UserAgent() == identityProbeUserAgent && commands.Load() > 0 && identityReads.Add(1) > 1 {
					// The first read after the refusal decides about the login; this one is later.
					switch tc.later {
					case "silent":
						select {
						case <-release:
						case <-r.Context().Done():
						}
						return
					case "garbled":
						_, _ = fmt.Fprint(w, `not a device`)
						return
					}
					mac = "112233445566"
				}
				switch {
				case r.Method == http.MethodPost:
					commands.Add(1)
					http.Error(w, "unauthorized", http.StatusUnauthorized)
				case r.URL.Path == "/shelly":
					_, _ = fmt.Fprintf(w, `{"type":"SHSW-1","mac":"%s","auth":true,"fw":"1.14.0"}`, mac)
				default:
					_, _ = fmt.Fprint(w, `{"relays":[{"ison":false}]}`)
				}
			})
			t.Cleanup(func() { close(release) })
			service, device := serviceWithDeviceAt(t, addr, "A4:CF:12:34:56:78", storedPair(1))
			if tc.configured {
				service.Config.Provisioning.AuthEnabled = true
				service.Config.Provisioning.AuthUser = "fleet"
				service.Config.Provisioning.AuthPassword = "fleetpw"
			}

			err := service.ControlDevice(device.ID, "on", map[string]interface{}{"force": true})

			var unanswered *DeviceUnansweredError
			switch tc.later {
			case "silent":
				if !errors.As(err, &unanswered) || unanswered.Outcome != commandNotCarriedOut {
					t.Errorf("got %v, want an unanswered device and no command carried out", err)
				}
			case "another":
				if !errors.Is(err, configuration.ErrDeviceIdentity) || strings.Contains(err.Error(), "left as it is") {
					t.Errorf("got %v, want the identity error alone", err)
				}
			default: // the read says nothing about the device: the refused login is the answer
				if !shelly.IsAuthError(err) {
					t.Errorf("got %v, want the refused login", err)
				}
			}
			if got := commands.Load(); got != 1 {
				t.Errorf("%d commands sent, want the refused one alone", got)
			}
		})
	}
}

// One deadline covers the whole single-device drift check, so a silent device with no login is named
// before the server's request deadline. Without it each read of the comparison takes 43 s.
func TestDriftChecks_ASilentDeviceEndsAtTheDeadline(t *testing.T) {
	release := make(chan struct{})
	addr := serve(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	t.Cleanup(func() { close(release) })
	checks := map[string]func(*ShellyService, uint) error{
		"drift": func(s *ShellyService, id uint) error { _, err := s.DetectConfigDrift(id); return err },
		"report": func(s *ShellyService, id uint) error {
			_, err := s.GenerateDeviceDriftReport(id)
			return err
		},
	}
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			service, device := serviceWithDeviceAt(t, addr, "A4:CF:12:34:56:78", identityNoLogin)
			device.DesiredConfig = `{"system":{"device":{"name":"fleet"}}}`
			if err := saveDevice(service.DB, device); err != nil {
				t.Fatal(err)
			}
			service.driftDeadline = time.Second
			start := time.Now()

			err := check(service, device.ID)

			var unanswered *DeviceUnansweredError
			if !errors.As(err, &unanswered) {
				t.Errorf("got %v, want a DeviceUnansweredError", err)
			}
			// The client is built before the comparison, with its own short reads.
			if took := time.Since(start); took > 15*time.Second {
				t.Errorf("the check took %s", took)
			}
		})
	}
}
