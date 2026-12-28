package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/provisioning"
)

const (
	nothingSent  = "No settings were sent to the device."
	notKnownText = "The Wi-Fi settings may have reached the device. Look for the device on your network first. " +
		"Only if it is not there, set it up again."
	wifiWrite = "POST /settings/sta enabled=1&key=home-network-password&ssid=HomeNet"
)

// air is a scan that sees the one device network it names, under the mock card.
type air struct {
	*provisioning.TestMockNetworkInterface
	ssid string
}

func (a air) GetAvailableNetworks(context.Context) ([]provisioning.WiFiNetwork, error) {
	return []provisioning.WiFiNetwork{{SSID: a.ssid, Signal: 70}}, nil
}

func (a air) ConnectToNetwork(context.Context, string) error { return nil }

// inTheAir replaces the card of the agent that agentAtFakes made by one that sees ssid.
func inTheAir(ssid string, device *fakeShelly) {
	card := air{provisioning.NewTestMockNetworkInterface(logger), ssid}
	shellyProvisioner = provisioning.NewShellyProvisioner(logger, card, "")
	provisioningManager.SetNetworkInterface(card)
	provisioningManager.SetDeviceProvisioner(atFakeDevices{shellyProvisioner, map[string]*fakeShelly{ssid: device}})
}

// statusReports lets handle judge every status report. It returns true when it answered it.
func statusReports(handle func(w http.ResponseWriter, r *http.Request, next http.Handler, beforeWrite bool) bool,
) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/status") {
				body, _ := io.ReadAll(r.Body)
				r.Body = io.NopCloser(bytes.NewReader(body))
				if handle(w, r, next, bytes.Contains(body, []byte(`"in_progress"`))) {
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// setUpOf makes the page's task for one device and returns a reader of it.
func setUpOf(t *testing.T, web func(method, path, body string) (map[string]any, string), ssid string,
) (string, func() map[string]any) {
	t.Helper()
	created, _ := web(http.MethodPost, "/api/v1/provisioning/tasks",
		`{"taskType":"provision_named_device","deviceNetwork":"`+ssid+`","targetSsid":"HomeNet","password":"home-network-password"}`)
	id, _ := created["id"].(string)
	require.NotEmpty(t, id)
	require.NoError(t, apiClient.RegisterAgent(registrationDetails()))
	return id, func() map[string]any {
		t.Helper()
		task, _ := web(http.MethodGet, "/api/v1/provisioning/tasks/"+id, "")
		return task
	}
}

func resultOf(task map[string]any) map[string]any {
	result, _ := task["result"].(map[string]any)
	return result
}

func errorOf(task map[string]any) string {
	text, _ := task["error"].(string)
	return text
}

// The task holds what the device said, and the device gets the Wi-Fi settings and the restart and nothing else.
func TestNamedTask_TheDeviceIsReadAndOnlyTheWiFiIsWritten(t *testing.T) {
	for name, tc := range map[string]struct {
		ssid, about, mac, model string
		generation              float64
		writes                  int
	}{
		"short name, first generation": {
			ssid: "shelly1-AABBCC", about: `{"type":"SHSW-1","mac":"A4CF12AABBCC"}`,
			mac: "A4:CF:12:AA:BB:CC", model: "SHSW-1", generation: 1, writes: 2,
		},
		"long name, later generation": {
			ssid: "shellyplus1-a4cf12ddeeff", about: `{"gen":2,"mac":"A4CF12DDEEFF","model":"SNSW-001X16EU"}`,
			mac: "A4:CF:12:DD:EE:FF", model: "SNSW-001X16EU", generation: 2, writes: 2,
		},
	} {
		t.Run(name, func(t *testing.T) {
			device := newFakeShelly(t)
			device.about = tc.about
			device.answer = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/rpc" {
					_, _ = w.Write([]byte(`{"id":1,"result":{}}`))
				}
			}
			web := agentAtFakes(t, nil)
			inTheAir(tc.ssid, device)
			_, read := setUpOf(t, web, tc.ssid)

			require.NoError(t, pollForTasks(context.Background()))

			task := read()
			require.Equal(t, "completed", task["status"], "%v", task["error"])
			assert.Equal(t, map[string]any{"mac": tc.mac, "model": tc.model, "generation": tc.generation}, task["device"])
			got := device.got()
			require.Len(t, got, 1+tc.writes, "%v", got)
			assert.Equal(t, "GET /shelly", got[0])
			if tc.generation == 1 {
				assert.Equal(t, []string{wifiWrite, "GET /reboot"}, got[1:])
			} else {
				assert.Contains(t, got[1], `"method":"WiFi.SetConfig"`)
				assert.Contains(t, got[2], `"method":"Shelly.Reboot"`)
			}
		})
	}
}

// Without a server that took what the device said, or without an address, nothing is written to the device.
func TestNamedTask_NothingIsWrittenWhenTheDeviceCannotBeReported(t *testing.T) {
	for name, tc := range map[string]struct {
		about  string
		report func(w http.ResponseWriter, r *http.Request, next http.Handler)
		says   string
	}{
		"the device says no address": {
			about: `{"type":"SHSW-1"}`,
			says:  "The device did not say its hardware address. " + nothingSent,
		},
		"the server refuses": {
			report: func(w http.ResponseWriter, _ *http.Request, _ http.Handler) { w.WriteHeader(http.StatusForbidden) },
			says:   "The server did not take what the device said. " + nothingSent,
		},
		"the server cannot be reached": {
			report: func(w http.ResponseWriter, _ *http.Request, _ http.Handler) { cut(w) },
			says: "The agent could not reach the server while it was on the network of the device. " +
				"Its computer needs a second connection, such as a cable. " + nothingSent,
		},
		"the task was canceled": {
			report: func(w http.ResponseWriter, r *http.Request, next http.Handler) {
				path := strings.Replace(strings.TrimSuffix(r.URL.Path, "/status"), "/provisioner/", "/provisioning/", 1)
				cancel, err := http.NewRequest(http.MethodPost, "http://"+r.Host+path+"/cancel", strings.NewReader("{}"))
				if !assert.NoError(t, err) {
					return
				}
				cancel.Header.Set("Authorization", "Bearer admin-key")
				cancel.Header.Set("Content-Type", "application/json")
				answer, err := http.DefaultClient.Do(cancel)
				if assert.NoError(t, err) {
					assert.Equal(t, http.StatusOK, answer.StatusCode, "control: the task is canceled")
					_ = answer.Body.Close()
				}
				next.ServeHTTP(w, r)
			},
			says: "The server did not take what the device said. " + nothingSent,
		},
	} {
		t.Run(name, func(t *testing.T) {
			device := newFakeShelly(t)
			if tc.about != "" {
				device.about = tc.about
			}
			var reports []string
			web := agentAtFakes(t, map[string]*fakeShelly{"shelly1-AABBCC": device},
				statusReports(func(w http.ResponseWriter, r *http.Request, next http.Handler, beforeWrite bool) bool {
					if !beforeWrite || tc.report == nil {
						return false
					}
					reports = append(reports, r.URL.Path)
					tc.report(w, r, next)
					return true
				}))
			_, read := setUpOf(t, web, "shelly1-AABBCC")

			require.NoError(t, pollForTasks(context.Background()))

			assert.Equal(t, []string{"GET /shelly"}, device.got())
			task := read()
			assert.Equal(t, "failed", task["status"])
			said := errorOf(task)
			if message, ok := resultOf(task)["message"].(string); ok {
				said += " " + message
			}
			assert.Contains(t, said, tc.says)
			if name == "the server cannot be reached" {
				assert.Len(t, reports, 3, "the report is tried three times")
			} else if tc.report != nil {
				assert.Len(t, reports, 1, "a refusal stops at once")
			}
		})
	}
}

// The path to the server may break for a moment when the card joins the device network.
func TestNamedTask_ALostReportIsSentAgainBeforeTheWrite(t *testing.T) {
	device := newFakeShelly(t)
	lost := false
	web := agentAtFakes(t, map[string]*fakeShelly{"shelly1-AABBCC": device},
		statusReports(func(w http.ResponseWriter, _ *http.Request, _ http.Handler, beforeWrite bool) bool {
			if beforeWrite && !lost {
				lost = true
				cut(w)
				return true
			}
			return false
		}))
	_, read := setUpOf(t, web, "shelly1-AABBCC")

	require.NoError(t, pollForTasks(context.Background()))

	require.True(t, lost, "control: the first report was lost")
	assert.Equal(t, "completed", read()["status"])
	assert.Contains(t, device.got(), wifiWrite)
}

func TestNamedTask_ALostAnswerToTheWiFiSettingsIsNotKnown(t *testing.T) {
	device := newFakeShelly(t)
	device.answer = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/settings/sta" {
			cut(w)
		}
	}
	web := agentAtFakes(t, map[string]*fakeShelly{"shelly1-AABBCC": device})
	_, read := setUpOf(t, web, "shelly1-AABBCC")

	require.NoError(t, pollForTasks(context.Background()))

	task := read()
	assert.Equal(t, "failed", task["status"])
	assert.Equal(t, true, resultOf(task)["not_known"])
	assert.Equal(t, notKnownText, resultOf(task)["message"])
}

// The answer about the Wi-Fi settings is known here, so the task is not "Not known".
func TestNamedTask_AFailureAfterTheWiFiSettingsSaysWhereToLook(t *testing.T) {
	device := newFakeShelly(t)
	device.answer = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reboot" {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}
	web := agentAtFakes(t, map[string]*fakeShelly{"shelly1-AABBCC": device})
	_, read := setUpOf(t, web, "shelly1-AABBCC")

	require.NoError(t, pollForTasks(context.Background()))

	task := read()
	assert.Equal(t, "failed", task["status"])
	assert.NotContains(t, resultOf(task), "not_known")
	assert.Contains(t, errorOf(task), "look for the device on your network first")
}

// A restarted agent has lost what it held. Its next poll ends the task it left.
func TestNamedTask_AnAgentThatAsksAgainEndsTheTaskItLeft(t *testing.T) {
	t.Run("after the device was read", func(t *testing.T) {
		device := newFakeShelly(t)
		down := true
		web := agentAtFakes(t, map[string]*fakeShelly{"shelly1-AABBCC": device},
			statusReports(func(w http.ResponseWriter, _ *http.Request, _ http.Handler, beforeWrite bool) bool {
				if down && !beforeWrite {
					cut(w)
					return true
				}
				return false
			}))
		_, read := setUpOf(t, web, "shelly1-AABBCC")
		require.NoError(t, pollForTasks(context.Background()))
		require.Equal(t, "running", read()["status"], "control: the result did not arrive")

		clear(unsent) // the restart
		down = false
		require.NoError(t, pollForTasks(context.Background()))

		task := read()
		assert.Equal(t, "failed", task["status"])
		assert.Equal(t, true, resultOf(task)["not_known"])
		assert.Equal(t, notKnownText, resultOf(task)["message"])
	})

	t.Run("before the device was read", func(t *testing.T) {
		device := newFakeShelly(t)
		web := agentAtFakes(t, map[string]*fakeShelly{"shelly1-AABBCC": device})
		_, read := setUpOf(t, web, "shelly1-AABBCC")
		claimed, err := apiClient.PollTasks()
		require.NoError(t, err)
		require.Len(t, claimed, 1, "control: the agent took the task and never ran it")

		require.NoError(t, pollForTasks(context.Background()))

		task := read()
		// The server cannot tell this from a run that wrote, so it says the same.
		assert.Equal(t, "failed", task["status"])
		assert.Equal(t, true, resultOf(task)["not_known"])
		assert.Equal(t, notKnownText, resultOf(task)["message"])
		assert.Empty(t, device.got())
	})
}

// An agent that is stopped while it waits for the answer to the Wi-Fi settings does not know what the device did.
func TestNamedTask_AStopDuringTheWiFiWriteIsNotKnown(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	device := newFakeShelly(t)
	device.answer = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/settings/sta" {
			stop()
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		}
	}
	web := agentAtFakes(t, map[string]*fakeShelly{"shelly1-AABBCC": device})
	_, read := setUpOf(t, web, "shelly1-AABBCC")

	require.NoError(t, pollForTasks(ctx))

	task := read()
	require.Contains(t, device.got(), wifiWrite, "control: the settings were sent")
	assert.Equal(t, "failed", task["status"])
	assert.Equal(t, true, resultOf(task)["not_known"], "%v", task["error"])
}

// A result that the server could not take is sent after the next poll has marked the task, and it wins.
func TestNamedTask_AHeldResultWinsOverNotKnown(t *testing.T) {
	refusals := 2
	web := agentAtFakes(t, map[string]*fakeShelly{"shelly1-AABBCC": newFakeShelly(t)},
		statusReports(func(w http.ResponseWriter, _ *http.Request, _ http.Handler, beforeWrite bool) bool {
			if !beforeWrite && refusals > 0 {
				refusals--
				w.WriteHeader(http.StatusServiceUnavailable)
				return true
			}
			return false
		}))
	_, read := setUpOf(t, web, "shelly1-AABBCC")

	require.NoError(t, pollForTasks(context.Background()))
	require.NoError(t, pollForTasks(context.Background()))
	require.Equal(t, true, resultOf(read())["not_known"], "control: the poll marked the task")

	require.NoError(t, pollForTasks(context.Background()))

	task := read()
	assert.Equal(t, "completed", task["status"])
	assert.NotContains(t, resultOf(task), "not_known")
	assert.Equal(t, provisioning.SettingsSentMessage, resultOf(task)["message"])
}

func TestNamedTask_AnAgentThatCannotReadTheDeviceFirstGetsNone(t *testing.T) {
	device := newFakeShelly(t)
	web := agentAtFakes(t, map[string]*fakeShelly{"shelly1-AABBCC": device})
	_, read := setUpOf(t, web, "shelly1-AABBCC")
	require.NoError(t, apiClient.RegisterAgent("office", []string{"wifi-provisioning"}, nil)) // an older agent

	require.NoError(t, pollForTasks(context.Background()))

	task := read()
	assert.Equal(t, "pending", task["status"])
	assert.Equal(t, true, task["waitingForAgentUpdate"])
	assert.Empty(t, device.got())

	// The same agent, updated, signs in under its old id: its row takes what it can do now.
	require.NoError(t, apiClient.RegisterAgent(registrationDetails()))
	require.NoError(t, pollForTasks(context.Background()))
	task = read()
	assert.Equal(t, "completed", task["status"], "%v", task["error"])
	assert.NotContains(t, task, "waitingForAgentUpdate")
}
