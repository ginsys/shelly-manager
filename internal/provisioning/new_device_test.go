package provisioning

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/logging"
)

const (
	gen1About = `{"type":"SHSW-1","mac":"A4CF12345678"}`
	gen2About = `{"gen":2,"id":"shellyplus1-a4cf12345678"}`
)

// newDevice stands in for one new device. It keeps every request as "METHOD path body", answers /shelly
// with about, and leaves the rest to answer.
type newDevice struct {
	server   *httptest.Server
	mu       sync.Mutex
	requests []string
}

func startDevice(t *testing.T, about string, answer http.HandlerFunc) *newDevice {
	t.Helper()
	d := &newDevice{}
	d.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		d.mu.Lock()
		d.requests = append(d.requests, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))
		d.mu.Unlock()
		if r.URL.Path == "/shelly" {
			_, _ = w.Write([]byte(about))
			return
		}
		if answer != nil {
			answer(w, r)
		}
	}))
	t.Cleanup(d.server.Close)
	return d
}

func (d *newDevice) got() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.requests...)
}

// noAnswer ends the connection without one, as a device that left its own network.
func noAnswer() { panic(http.ErrAbortHandler) }

// setUp runs the whole workflow against the device and returns the error and everything that was logged.
func setUp(t *testing.T, d *newDevice, request ProvisioningRequest) (string, error) {
	t.Helper()
	logFile := filepath.Join(t.TempDir(), "log")
	logger, err := logging.New(logging.Config{Level: "debug", Format: "text", Output: logFile})
	require.NoError(t, err)
	defer func() { _ = logger.Close() }()

	network := NewTestMockNetworkInterface(logger)
	manager := NewProvisioningManager(&config.Config{}, logger)
	manager.SetNetworkInterface(network)
	manager.SetDeviceProvisioner(NewShellyProvisioner(logger, network, ""))

	// The name says first generation.
	_, err = manager.ProvisionDevice(context.Background(), UnprovisionedDevice{
		MAC: "A4:CF:12:00:00:00", SSID: "shelly1-AABBCC", Generation: 1, IP: d.server.Listener.Addr().String(),
	}, request)

	logged, readErr := os.ReadFile(logFile)
	require.NoError(t, readErr)
	return string(logged), err
}

func toHomeNet() ProvisioningRequest {
	return ProvisioningRequest{SSID: "HomeNet", Password: "echoed-secret", DeviceName: "Hall"}
}

func TestSetUp_TheNameArrivesBeforeTheDeviceLeaves(t *testing.T) {
	gone := false
	d := startDevice(t, gen1About, func(_ http.ResponseWriter, r *http.Request) {
		if gone {
			noAnswer()
		}
		gone = r.URL.Path == "/settings/sta"
	})

	_, err := setUp(t, d, toHomeNet())

	require.NoError(t, err, "no answer to the reboot after the settings were accepted")
	assert.Equal(t, []string{
		"GET /shelly",
		"POST /settings name=Hall",
		"POST /settings/sta enabled=1&key=echoed-secret&ssid=HomeNet",
		"GET /reboot",
	}, d.got())
}

func TestSetUp_ARefusedRebootStaysAFailure(t *testing.T) {
	d := startDevice(t, gen1About, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reboot" {
			w.WriteHeader(http.StatusInternalServerError)
		}
	})

	_, err := setUp(t, d, toHomeNet())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "the Wi-Fi settings were sent")
}

func TestSetUp_ALostAnswerToTheWiFiSettingsSaysTheDeviceMayHaveThem(t *testing.T) {
	d := startDevice(t, gen1About, func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/settings/sta" {
			noAnswer()
		}
	})

	_, err := setUp(t, d, toHomeNet())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "may already have the settings")
}

// An answer with status 200 and neither a result nor an error is no acknowledgement: the device may have
// left with the settings.
func TestSetUp_AnEmptyAnswerToTheWiFiSettingsSaysTheDeviceMayHaveThem(t *testing.T) {
	for _, reply := range []string{"", "null", "{}"} {
		t.Run("reply "+reply, func(t *testing.T) {
			calls := 0
			d := startDevice(t, gen2About, func(w http.ResponseWriter, _ *http.Request) {
				if calls++; calls != 2 { // the second call writes the Wi-Fi settings
					_, _ = w.Write([]byte(`{"id":1,"result":null}`))
					return
				}
				_, _ = w.Write([]byte(reply))
			})

			_, err := setUp(t, d, toHomeNet())

			require.Error(t, err)
			assert.Contains(t, err.Error(), "may already have the settings")
		})
	}
}

func TestSetUp_CloudIsWrittenOnlyWhenAskedFor(t *testing.T) {
	d := startDevice(t, gen1About, nil)
	request := toHomeNet()
	request.EnableCloud = true

	_, err := setUp(t, d, request)

	require.NoError(t, err)
	assert.Contains(t, d.got(), "POST /settings/cloud enabled=1")
}

// A first generation device asks for a new login on the requests that follow it.
func TestSetUp_TheRequestsAfterTheLoginCarryIt(t *testing.T) {
	const user, password = "admin", "device-login-secret"
	var set bool
	var refused []string
	d := startDevice(t, gen1About, func(w http.ResponseWriter, r *http.Request) {
		gotUser, gotPassword, ok := r.BasicAuth()
		if set && (!ok || gotUser != user || gotPassword != password) {
			refused = append(refused, r.URL.Path)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		set = set || r.URL.Path == "/settings/login"
	})
	request := toHomeNet()
	request.EnableAuth, request.AuthUser, request.AuthPassword = true, user, password

	logged, err := setUp(t, d, request)

	require.NoError(t, err)
	assert.Empty(t, refused)
	assert.Contains(t, d.got(), "POST /settings/sta enabled=1&key=echoed-secret&ssid=HomeNet")
	assert.NotContains(t, logged, password)
	assert.NotContains(t, logged, base64.StdEncoding.EncodeToString([]byte(user+":"+password)))
}

func TestSetUp_ASecondGenerationRefusalIsAFailure(t *testing.T) {
	for name, answer := range map[string]string{
		"an error member": `{"id":1,"error":{"code":-103,"message":"echoed-secret is too short"}}`,
		"no JSON":         `<html>echoed-secret</html>`,
	} {
		t.Run(name, func(t *testing.T) {
			d := startDevice(t, gen2About, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(answer))
			})

			logged, err := setUp(t, d, toHomeNet())

			require.Error(t, err)
			if name == "an error member" {
				assert.Contains(t, err.Error(), "-103")
			}
			assert.NotContains(t, err.Error(), "echoed-secret")
			assert.NotContains(t, logged, "echoed-secret")
		})
	}
}

func TestSetUp_TheDeviceSaysItsGeneration(t *testing.T) {
	d := startDevice(t, gen2About, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":1,"result":{}}`))
	})

	_, err := setUp(t, d, toHomeNet())

	require.NoError(t, err)
	requests := d.got()
	require.Len(t, requests, 4)
	assert.Contains(t, requests[1], "Sys.SetConfig")
	assert.Contains(t, requests[2], "WiFi.SetConfig")
	assert.Contains(t, requests[3], "Shelly.Reboot")
}

func TestSetUp_ADeviceThatSaysNeitherGetsNoPassword(t *testing.T) {
	d := startDevice(t, `{}`, nil)

	_, err := setUp(t, d, toHomeNet())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "generation")
	assert.Equal(t, []string{"GET /shelly"}, d.got())
}

// longName lists one device network whose name ends in the whole MAC address.
type longName struct{ *TestMockNetworkInterface }

func (longName) GetAvailableNetworks(context.Context) ([]WiFiNetwork, error) {
	return []WiFiNetwork{{SSID: "shellyplus2pm-a8032ab636ec", Signal: 50}}, nil
}

func TestSetUp_ANameWithTheWholeMACIsFound(t *testing.T) {
	logger := quietTestLogger(t)
	sp := NewShellyProvisioner(logger, longName{NewTestMockNetworkInterface(logger)}, "")

	found, err := sp.DiscoverUnprovisionedDevices(context.Background())

	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Equal(t, "A8:03:2A:B6:36:EC", found[0].MAC)
}

func quietTestLogger(t *testing.T) *logging.Logger {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text", Output: "stdout"})
	require.NoError(t, err)
	return logger
}
