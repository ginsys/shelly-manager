package service

import (
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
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
