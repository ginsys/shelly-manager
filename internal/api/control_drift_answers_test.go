package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/api/middleware"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// Control, the drift check and the drift report answer a device that is silent, that refuses the
// login or that is another device as the live reads do (ginsys/shelly-manager#1051). Control also says
// whether its command went out.

const (
	notDone     = "the command was not carried out"
	mayHaveRun  = "the command may have been carried out"
	savedLogin  = `{"gen":1,"auth_enabled":true,"auth_user":"old","auth_pass":"oldpw"}`
	fleetConfig = `{"system":{"device":{"name":"fleet"}}}`
)

// deviceAnswer is what a scripted device does with one request.
type deviceAnswer int

const (
	answers deviceAnswer = iota
	hangs
	refuses
)

// seenRequest is one request a scripted device got: whether it is the service's identity read, and
// how many commands (POST requests) the device has had, this one included.
type seenRequest struct {
	method, path string
	probe        bool
	commands     int32
}

// scriptedDevice is a Gen1 device with one relay whose script says what happens to each request.
// mac names the MAC the identity read reports, after the number of commands the device has had.
func scriptedDevice(t *testing.T, script func(seenRequest) deviceAnswer, mac func(commands int32) string) (addr string, commands *atomic.Int32) {
	t.Helper()
	release := make(chan struct{})
	commands = new(atomic.Int32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			commands.Add(1)
		}
		seen := seenRequest{r.Method, r.URL.Path, r.UserAgent() == identityProbeUserAgent, commands.Load()}
		switch script(seen) {
		case hangs:
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		case refuses:
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/shelly":
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "SHPLG-S", "mac": mac(seen.commands), "auth": true, "fw": "1.14.0"})
		case "/status":
			_, _ = w.Write([]byte(`{"relays":[{"ison":false}]}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(func() { close(release); server.Close() })
	return strings.TrimPrefix(server.URL, "http://"), commands
}

func sameMAC(int32) string { return reportedMAC }

// answerTest stores a record with these settings at addr and returns the handler that serves it.
func answerTest(t *testing.T, addr, settings string) (*Handler, *database.Manager, *database.Device) {
	t.Helper()
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	device := deviceAt(t, db, addr, storedMAC)
	require.NoError(t, db.GetDB().Model(device).Update("settings", settings).Error)
	require.NoError(t, db.GetDB().Model(device).Update("desired_config", fleetConfig).Error)
	return exportHandler(t, db), db, device
}

// requireUnanswered asserts the 504 that names the device, inside the server's request deadline.
func requireUnanswered(t *testing.T, w *httptest.ResponseRecorder, start time.Time, device *database.Device) (message string) {
	t.Helper()
	require.Equal(t, http.StatusGatewayTimeout, w.Code, w.Body.String())
	assert.Less(t, time.Since(start), middleware.DefaultSecurityConfig().RequestTimeout)
	code, message := errorOf(t, w)
	assert.Equal(t, "DEVICE_UNREACHABLE", code)
	assert.Contains(t, message, device.Name)
	assert.Contains(t, message, device.IP)
	assert.Contains(t, message, "did not answer")
	return message
}

func TestControlDevice_ADeviceSilentBeforeTheCommandIsToldItWasNotDone(t *testing.T) {
	for _, settings := range []string{`{"gen":1}`, savedLogin} {
		for _, action := range []string{"on", "off", "toggle", "reboot"} {
			t.Run(action+" "+settings, func(t *testing.T) {
				t.Parallel()
				handler, _, device := answerTest(t, silentDevice(t), settings)
				start := time.Now()

				w := postControl(handler, device.ID, action)

				message := requireUnanswered(t, w, start, device)
				assert.Contains(t, message, notDone)
				assert.NotContains(t, message, mayHaveRun)
			})
		}
	}
}

func TestControlDevice_ASilentCommandMayHaveBeenCarriedOut(t *testing.T) {
	for _, action := range []string{"on", "off", "toggle", "reboot"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			addr, commands := scriptedDevice(t, func(r seenRequest) deviceAnswer {
				if r.method == http.MethodPost {
					return hangs
				}
				return answers
			}, sameMAC)
			handler, _, device := answerTest(t, addr, `{"gen":1}`)
			start := time.Now()

			w := postControl(handler, device.ID, action)

			message := requireUnanswered(t, w, start, device)
			assert.Contains(t, message, mayHaveRun)
			assert.NotContains(t, message, notDone)
			assert.Positive(t, commands.Load())
		})
	}
}

func TestControlDevice_AToggleWhoseStatusReadIsSilentSendsNothing(t *testing.T) {
	// This and the other top-level tests that call t.Parallel each wait out the fixed 10 s limit of
	// ControlDevice. They change nothing of the whole program, so the waits overlap.
	t.Parallel()
	addr, commands := scriptedDevice(t, func(r seenRequest) deviceAnswer {
		if r.path == "/status" {
			return hangs
		}
		return answers
	}, sameMAC)
	handler, _, device := answerTest(t, addr, `{"gen":1}`)
	start := time.Now()

	w := postControl(handler, device.ID, "toggle")

	assert.Contains(t, requireUnanswered(t, w, start, device), notDone)
	assert.Zero(t, commands.Load())
}

// The command is refused with 401 and control then decides about the stored login.
func TestControlDevice_ARefusedCommand(t *testing.T) {
	refusesCommands := func(r seenRequest) deviceAnswer {
		if r.method == http.MethodPost {
			return refuses
		}
		return answers
	}
	silentIdentityAfterwards := func(r seenRequest) deviceAnswer {
		if r.probe && r.commands > 0 {
			return hangs
		}
		return refusesCommands(r)
	}
	anotherAfterwards := func(commands int32) string {
		if commands > 0 {
			return otherDeviceID
		}
		return reportedMAC
	}
	cases := []struct {
		name     string
		script   func(seenRequest) deviceAnswer
		mac      func(int32) string
		status   int
		kept     bool // the stored login stays
		commands int32
	}{
		{"by the stored device", refusesCommands, sameMAC, http.StatusBadGateway, false, 2},
		{"and the identity read gets no answer", silentIdentityAfterwards, sameMAC, http.StatusBadGateway, true, 1},
		{"by another device", refusesCommands, anotherAfterwards, http.StatusConflict, true, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			addr, commands := scriptedDevice(t, tc.script, tc.mac)
			handler, db, device := answerTest(t, addr, savedLogin)

			w := postControl(handler, device.ID, "on")

			assert.Equal(t, tc.status, w.Code, w.Body.String())
			stored, err := db.GetDevice(device.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.kept, strings.Contains(stored.Settings, "oldpw"), "stored login kept")
			assert.Equal(t, tc.commands, commands.Load(), "commands sent")
		})
	}
}

// The first command is refused, the login is cleared and the second command gets no answer.
func TestControlDevice_ASilentRetryMayHaveBeenCarriedOut(t *testing.T) {
	t.Parallel()
	addr, commands := scriptedDevice(t, func(r seenRequest) deviceAnswer {
		switch {
		case r.method != http.MethodPost:
			return answers
		case r.commands == 1:
			return refuses
		}
		return hangs
	}, sameMAC)
	handler, db, device := answerTest(t, addr, savedLogin)
	start := time.Now()

	w := postControl(handler, device.ID, "on")

	assert.Contains(t, requireUnanswered(t, w, start, device), mayHaveRun)
	assert.GreaterOrEqual(t, commands.Load(), int32(2), "the second command went out")
	stored, err := db.GetDevice(device.ID)
	require.NoError(t, err)
	assert.NotContains(t, stored.Settings, "oldpw", "the rejected login is cleared")
}

// A Gen2 device takes its reads and its commands as POST to /rpc, through another client.
func TestControlDevice_ASilentGen2CommandMayHaveBeenCarriedOut(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	var commands atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var call struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&call)
		if call.Method == "Switch.Set" {
			commands.Add(1)
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "result": map[string]any{"mac": reportedMAC, "gen": 2}})
	}))
	t.Cleanup(func() { close(release); server.Close() })
	handler, _, device := answerTest(t, strings.TrimPrefix(server.URL, "http://"), `{"gen":2}`)
	start := time.Now()

	w := postControl(handler, device.ID, "on")

	assert.Contains(t, requireUnanswered(t, w, start, device), mayHaveRun)
	assert.Positive(t, commands.Load())
}

// An action the server does not know is refused before any device call.
func TestControlDevice_AnUnknownActionAsksNoDevice(t *testing.T) {
	var asked atomic.Int32
	addr, _ := scriptedDevice(t, func(seenRequest) deviceAnswer {
		asked.Add(1)
		return hangs
	}, sameMAC)
	handler, _, device := answerTest(t, addr, `{"gen":1}`)

	w := postControl(handler, device.ID, "restart")

	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.Zero(t, asked.Load())
}

// The drift check reads more than the identity: with a silent device it ends before the server's
// request deadline, and with a device that refuses the login it says so.
func TestDriftRoutes_AnswerLikeTheReads(t *testing.T) {
	for _, route := range []deviceRoute{driftRoute, driftReportRoute} {
		t.Run(route.name+"/silent device with a login", func(t *testing.T) {
			t.Parallel()
			handler, _, device := answerTest(t, silentDevice(t), savedLogin)
			start := time.Now()

			w := route.call(handler, device)

			message := requireUnanswered(t, w, start, device)
			assert.NotContains(t, message, "command")
		})
		for name, addr := range map[string]func(*testing.T) string{
			"the login is refused": func(t *testing.T) string { return refusingDevice(t, false) },
			"the login is refused and the identity read then hangs": func(t *testing.T) string {
				return refusingDevice(t, true)
			},
			"a configuration read is refused": func(t *testing.T) string {
				addr, _ := scriptedDevice(t, func(r seenRequest) deviceAnswer {
					if r.path != "/shelly" {
						return refuses
					}
					return answers
				}, sameMAC)
				return addr
			},
		} {
			t.Run(route.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				handler, _, device := answerTest(t, addr(t), savedLogin)

				w := route.call(handler, device)

				require.Equal(t, http.StatusBadGateway, w.Code, w.Body.String())
				_, message := errorOf(t, w)
				assert.Contains(t, message, "rejected the stored credentials")
			})
		}
	}
}
