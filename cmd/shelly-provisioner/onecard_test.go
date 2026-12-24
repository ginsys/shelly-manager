package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/provisioning"
)

// With no card named, the three commands that steer the card stop before they start.
func TestCommandsThatUseTheCardNeedItsName(t *testing.T) {
	saved := cfg
	t.Cleanup(func() { cfg = saved })

	for _, cmd := range []*cobra.Command{agentCmd, scanAPCmd, provisionCmd} {
		t.Run(cmd.Name(), func(t *testing.T) {
			require.NotNil(t, cmd.PreRunE, "nothing checks the card before the command runs")

			cfg = &config.Config{}
			err := cmd.PreRunE(cmd, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "network.interface")

			cfg.Network.Interface = "wlan1"
			assert.NoError(t, cmd.PreRunE(cmd, nil))
		})
	}
	for _, cmd := range []*cobra.Command{statusCmd, seedCmd, fingerprintCmd} {
		assert.Nil(t, cmd.PreRunE, "%s works with no card named", cmd.Name())
	}
}

// cardInState is a card that reports the given state and does nothing else.
type cardInState struct {
	provisioning.NetworkInterface
	info provisioning.NetworkInterfaceInfo
}

func (c cardInState) GetInterfaceInfo() provisioning.NetworkInterfaceInfo { return c.info }

// The agent runs on with a card it cannot use, so it says why when it starts. A card that works says nothing.
func TestAgentSaysWhyItCannotUseItsCard(t *testing.T) {
	savedLogger, savedCard := logger, netInterface
	t.Cleanup(func() { logger, netInterface = savedLogger, savedCard })

	for _, tc := range []struct {
		state string
		want  string
	}{{"error", "cannot be read with nmcli (is NetworkManager running?)"}, {"disconnected", ""}} {
		t.Run(tc.state, func(t *testing.T) {
			logFile := filepath.Join(t.TempDir(), "log")
			testLogger, err := logging.New(logging.Config{Level: "warn", Format: "text", Output: logFile})
			require.NoError(t, err)
			defer func() { _ = testLogger.Close() }()
			logger = testLogger
			netInterface = cardInState{info: provisioning.NetworkInterfaceInfo{Name: "wlan1", Status: tc.state}}

			logCardProblem()

			written, err := os.ReadFile(logFile)
			require.NoError(t, err)
			if tc.want == "" {
				assert.Empty(t, string(written))
			} else {
				assert.Contains(t, string(written), tc.want)
			}
		})
	}
}

// acceptingProvisioner is a device that takes every setting.
type acceptingProvisioner struct{}

func (acceptingProvisioner) DiscoverUnprovisionedDevices(context.Context) ([]provisioning.UnprovisionedDevice, error) {
	return []provisioning.UnprovisionedDevice{{MAC: "XX:XX:XX:AA:BB:CC", SSID: "shelly1-AABBCC", Generation: 1, IP: "192.0.2.1"}}, nil
}
func (acceptingProvisioner) ConnectToDeviceAP(context.Context, *provisioning.UnprovisionedDevice) error {
	return nil
}
func (acceptingProvisioner) ConfigureWiFi(context.Context, provisioning.UnprovisionedDevice, provisioning.ProvisioningRequest) error {
	return nil
}
func (acceptingProvisioner) ConfigureDevice(context.Context, provisioning.UnprovisionedDevice, provisioning.ProvisioningRequest) ([]string, error) {
	return nil, nil
}
func (acceptingProvisioner) RebootDevice(context.Context, provisioning.UnprovisionedDevice) error {
	return nil
}

// Check 6, the agent half: the report of a run says that the settings were sent and that nothing checked
// whether the device joined the network.
func TestAgentReportsSettingsSentAndNotChecked(t *testing.T) {
	var mu sync.Mutex
	var reports []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/provisioner/agents/register":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"success":true,"data":{"agent_id":"a","status":"registered"}}`))
		case "/api/v1/provisioner/agents/a/tasks":
			_, _ = w.Write([]byte(`{"success":true,"data":{"agent_id":"a","tasks":[{"id":"t1","type":"provision_device","target_ssid":"HomeNet"}],"count":1}}`))
		case "/api/v1/provisioner/tasks/t1/status":
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			reports = append(reports, string(body))
			mu.Unlock()
			_, _ = w.Write([]byte(`{"success":true,"data":{}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	testLogger, err := logging.New(logging.Config{Level: "error", Format: "text", Output: "stdout"})
	require.NoError(t, err)
	savedClient, savedLogger, savedManager, savedShelly := apiClient, logger, provisioningManager, shellyProvisioner
	t.Cleanup(func() {
		apiClient, logger, provisioningManager, shellyProvisioner = savedClient, savedLogger, savedManager, savedShelly
	})
	logger = testLogger
	apiClient = provisioning.NewAPIClient(server.URL, "k", "a", testLogger)
	network := provisioning.NewTestMockNetworkInterface(testLogger)
	shellyProvisioner = provisioning.NewShellyProvisioner(testLogger, network, "")
	provisioningManager = provisioning.NewProvisioningManager(&config.Config{}, testLogger)
	provisioningManager.SetNetworkInterface(network)
	provisioningManager.SetDeviceProvisioner(acceptingProvisioner{})

	require.NoError(t, pollForTasks(context.Background()))

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, reports, 1)
	var report struct {
		Status string                 `json:"status"`
		Result map[string]interface{} `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(reports[0]), &report))
	assert.Equal(t, "completed", report.Status)
	assert.Equal(t, map[string]interface{}{
		"wifi_settings_sent":   true,
		"seen_on_your_network": "not checked",
		"message":              "Wi-Fi settings sent to the device. Not checked: whether it joined your network.",
	}, report.Result)
}
