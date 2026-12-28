package provisioning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/provisioning/named"
)

// ProvisioningStatus represents the current status of a provisioning operation
type ProvisioningStatus string

const (
	StatusIdle        ProvisioningStatus = "idle"
	StatusScanning    ProvisioningStatus = "scanning"
	StatusConnecting  ProvisioningStatus = "connecting"
	StatusConfiguring ProvisioningStatus = "configuring"
	StatusCompleted   ProvisioningStatus = "completed"
	StatusFailed      ProvisioningStatus = "failed"
	StatusTimeout     ProvisioningStatus = "timeout"
)

// ProvisioningRequest contains WiFi credentials and device configuration
type ProvisioningRequest struct {
	SSID         string `json:"ssid" validate:"required"`
	Password     string `json:"password"`
	DeviceName   string `json:"device_name"`
	EnableAuth   bool   `json:"enable_auth"`
	AuthUser     string `json:"auth_user"`
	AuthPassword string `json:"auth_password"`
	EnableCloud  bool   `json:"enable_cloud"`
	EnableMQTT   bool   `json:"enable_mqtt"`
	MQTTServer   string `json:"mqtt_server"`
	Timeout      int    `json:"timeout"` // seconds
	// BeforeWrite, when set, runs after the card joined the device network and the device said what it is,
	// and before the first write. An error ends the run with nothing written.
	BeforeWrite func(context.Context, UnprovisionedDevice) error `json:"-"`
}

// ProvisioningResult contains the outcome of a provisioning operation
type ProvisioningResult struct {
	DeviceMAC  string             `json:"device_mac"`
	DeviceName string             `json:"device_name"`
	Status     ProvisioningStatus `json:"status"`
	Error      string             `json:"error,omitempty"`
	StartTime  time.Time          `json:"start_time"`
	EndTime    time.Time          `json:"end_time"`
	Duration   time.Duration      `json:"duration"`
	Steps      []ProvisioningStep `json:"steps"`
	// NotTaken names each setting beside Wi-Fi and login that was asked for and the device did not confirm.
	NotTaken []string `json:"not_taken,omitempty"`
	// NotKnown: the Wi-Fi settings were written and got no answer.
	NotKnown bool `json:"not_known,omitempty"`
}

// NameTaken says whether the device has DeviceName: false when NotTaken lists the name.
func (r *ProvisioningResult) NameTaken() bool {
	return !slices.ContainsFunc(r.NotTaken, func(entry string) bool { return strings.HasPrefix(entry, "device name (") })
}

// ProvisioningStep represents a single step in the provisioning process
type ProvisioningStep struct {
	Name        string        `json:"name"`
	Status      string        `json:"status"` // success, failed, in_progress
	StartTime   time.Time     `json:"start_time"`
	EndTime     time.Time     `json:"end_time"`
	Duration    time.Duration `json:"duration"`
	Error       string        `json:"error,omitempty"`
	Description string        `json:"description"`
}

// UnprovisionedDevice represents a Shelly device in AP mode waiting for configuration
type UnprovisionedDevice struct {
	MAC        string    `json:"mac"`
	SSID       string    `json:"ssid"`       // AP SSID (e.g., shelly1-AABBCC)
	Model      string    `json:"model"`      // Device model
	Generation int       `json:"generation"` // Gen1 or Gen2+
	IP         string    `json:"ip"`         // IP in AP mode (usually 192.168.33.1)
	Signal     int       `json:"signal"`     // WiFi signal strength
	Discovered time.Time `json:"discovered"`
	// AnsweredMAC and AnsweredModel are what the device said after the card joined it. MAC and Model above are
	// guesses from the network name.
	AnsweredMAC   string `json:"-"`
	AnsweredModel string `json:"-"`
}

// WiFiNetwork represents an available WiFi network
type WiFiNetwork struct {
	SSID      string `json:"ssid"`
	Security  string `json:"security"` // WPA2, WPA3, Open, etc.
	Signal    int    `json:"signal"`   // Signal strength (0-100)
	Channel   int    `json:"channel"`
	Frequency int    `json:"frequency"` // MHz
}

// NetworkInterfaceInfo contains information about the network interface
type NetworkInterfaceInfo struct {
	Name         string   `json:"name"`         // Interface name (e.g., wlan0, WiFi)
	Type         string   `json:"type"`         // Interface type (e.g., wireless, ethernet)
	Tooling      string   `json:"tooling"`      // Tooling used (e.g., nmcli, iwlist, netsh, mock)
	Capabilities []string `json:"capabilities"` // Supported operations
	Status       string   `json:"status"`       // Current status (up, down, connected, etc.)
}

// The states an interface reports about the card it was given, beside NetworkManager's own.
const (
	cardNotNamed = "not named"
	cardNotFound = "not found"
	cardNotWiFi  = "not a Wi-Fi card"
)

// noCardNamed says what to set when no card is named. Nothing picks a card by itself.
const noCardNamed = "no Wi-Fi card named: set network.interface (environment: SHELLY_NETWORK_INTERFACE) " +
	"to the card that provisioning may use"

// RequireCard refuses an empty card name.
func RequireCard(card string) error {
	if card == "" {
		return errors.New(noCardNamed)
	}
	return nil
}

// TaskNamedDevice is the task that gives the Wi-Fi settings to the one new device whose own network
// name the task's config holds under TaskDeviceSSID.
const (
	TaskNamedDevice = "provision_named_device"
	TaskDeviceSSID  = named.DeviceSSIDKey
)

// SettingsSentMessage is all that a finished run can claim.
const SettingsSentMessage = "Wi-Fi settings sent to the device. Not checked: whether it joined your network."

// SettingsSentResult is the result the agent reports for a finished provisioning task. notTaken is the
// run's ProvisioningResult.NotTaken.
func SettingsSentResult(notTaken []string) map[string]interface{} {
	result := map[string]interface{}{
		"wifi_settings_sent":   true,
		"seen_on_your_network": "not checked",
		"message":              SettingsSentMessage,
	}
	if len(notTaken) > 0 {
		result["not_taken"] = notTaken
		result["message"] = SettingsSentMessage + " " + notSetText(notTaken) + "."
	}
	return result
}

func notSetText(notTaken []string) string {
	return "Not set on the device: " + strings.Join(notTaken, ", ")
}

// Problem says why the interface cannot scan, or returns "" when nothing stops it. The states that stop
// a scan are a card that is not named, not there or not Wi-Fi, "unavailable" (the radio is off or
// blocked), "unmanaged" (NetworkManager does not manage the device) and "error" (the state could not be
// read). "disconnected" is not one: it is the radio on and joined to nothing, the normal state of a host
// that scans.
func (i NetworkInterfaceInfo) Problem() string {
	const radioHint = "the radio may be off or blocked: check `nmcli radio wifi` and `rfkill list`"
	switch i.Status {
	case cardNotNamed:
		return noCardNamed
	case cardNotFound:
		return fmt.Sprintf("the Wi-Fi card %s named in network.interface is not there (check `nmcli device status`; %s)", i.Name, radioHint)
	case cardNotWiFi:
		return fmt.Sprintf("%s, named in network.interface, is not a Wi-Fi card", i.Name)
	case "error":
		return "the Wi-Fi device state cannot be read with nmcli (is NetworkManager running?)"
	case "unmanaged":
		// The radio can be on: NetworkManager ignores the device, so the radio hint does not apply.
		return fmt.Sprintf("the Wi-Fi device %s is unmanaged and cannot scan (NetworkManager does not manage it: `nmcli device set %s managed yes`)", i.Name, i.Name)
	case "unavailable":
		return fmt.Sprintf("the Wi-Fi device %s is unavailable and cannot scan (%s)", i.Name, radioHint)
	}
	return ""
}

// NetworkInterface represents a system network interface abstraction
type NetworkInterface interface {
	// GetInterfaceInfo returns information about the network interface
	GetInterfaceInfo() NetworkInterfaceInfo

	// GetAvailableNetworks scans for available WiFi networks
	GetAvailableNetworks(ctx context.Context) ([]WiFiNetwork, error)

	// ConnectToNetwork joins the open network of a device
	ConnectToNetwork(ctx context.Context, ssid string) error

	// DisconnectFromNetwork removes what ConnectToNetwork added, also after a run that was killed
	DisconnectFromNetwork(ctx context.Context) error
}

// DeviceProvisioner handles communication with Shelly devices during provisioning
type DeviceProvisioner interface {
	// DiscoverUnprovisionedDevices scans for Shelly devices in AP mode
	DiscoverUnprovisionedDevices(ctx context.Context) ([]UnprovisionedDevice, error)

	// ConnectToDeviceAP connects to a Shelly device's AP
	ConnectToDeviceAP(ctx context.Context, device *UnprovisionedDevice) error

	// ConfigureWiFi configures the device's WiFi settings
	ConfigureWiFi(ctx context.Context, device UnprovisionedDevice, request ProvisioningRequest) error

	// ConfigureDevice applies additional device settings (auth, MQTT, etc.) and names those the device did
	// not take. An error ends the run before the Wi-Fi settings.
	ConfigureDevice(ctx context.Context, device UnprovisionedDevice, request ProvisioningRequest) ([]string, error)

	// RebootDevice reboots the device to apply new configuration
	RebootDevice(ctx context.Context, device UnprovisionedDevice) error
}

// ProvisioningManager orchestrates the complete provisioning workflow
type ProvisioningManager struct {
	config      *config.Config
	logger      *logging.Logger
	netIface    NetworkInterface
	provisioner DeviceProvisioner

	// Current operation state
	currentStatus  ProvisioningStatus
	currentDevice  *UnprovisionedDevice
	currentRequest *ProvisioningRequest
	currentResult  *ProvisioningResult

	// Callbacks for status updates
	statusCallback func(status ProvisioningStatus, result *ProvisioningResult)
}

// NewProvisioningManager creates a new provisioning manager
func NewProvisioningManager(cfg *config.Config, logger *logging.Logger) *ProvisioningManager {
	return &ProvisioningManager{
		config:        cfg,
		logger:        logger,
		currentStatus: StatusIdle,
	}
}

// SetNetworkInterface sets the platform-specific network interface implementation
func (pm *ProvisioningManager) SetNetworkInterface(iface NetworkInterface) {
	pm.netIface = iface
}

// SetDeviceProvisioner sets the device provisioner implementation
func (pm *ProvisioningManager) SetDeviceProvisioner(provisioner DeviceProvisioner) {
	pm.provisioner = provisioner
}

// SetStatusCallback sets a callback for provisioning status updates
func (pm *ProvisioningManager) SetStatusCallback(callback func(status ProvisioningStatus, result *ProvisioningResult)) {
	pm.statusCallback = callback
}

// GetStatus returns the current provisioning status
func (pm *ProvisioningManager) GetStatus() ProvisioningStatus {
	return pm.currentStatus
}

// GetCurrentResult returns the current provisioning result
func (pm *ProvisioningManager) GetCurrentResult() *ProvisioningResult {
	return pm.currentResult
}

// DiscoverUnprovisionedDevices discovers Shelly devices in AP mode
func (pm *ProvisioningManager) DiscoverUnprovisionedDevices(ctx context.Context) ([]UnprovisionedDevice, error) {
	if pm.provisioner == nil {
		return nil, fmt.Errorf("device provisioner not set")
	}

	pm.logger.WithFields(map[string]any{
		"component": "provisioning",
	}).Info("Starting discovery of unprovisioned devices")

	devices, err := pm.provisioner.DiscoverUnprovisionedDevices(ctx)
	if err != nil {
		pm.logger.WithFields(map[string]any{
			"component": "provisioning",
			"error":     err.Error(),
		}).Error("Failed to discover unprovisioned devices")
		return nil, err
	}

	pm.logger.WithFields(map[string]any{
		"component":     "provisioning",
		"devices_found": len(devices),
	}).Info("Discovery of unprovisioned devices completed")

	return devices, nil
}

// ProvisionDevice provisions a single Shelly device
func (pm *ProvisioningManager) ProvisionDevice(ctx context.Context, device UnprovisionedDevice, request ProvisioningRequest) (*ProvisioningResult, error) {
	if pm.netIface == nil {
		return nil, fmt.Errorf("network interface not set")
	}
	if pm.provisioner == nil {
		return nil, fmt.Errorf("device provisioner not set")
	}

	// Initialize result tracking
	result := &ProvisioningResult{
		DeviceMAC:  device.MAC,
		DeviceName: request.DeviceName,
		StartTime:  time.Now(),
		Status:     StatusIdle,
		Steps:      make([]ProvisioningStep, 0),
	}

	pm.currentDevice = &device
	pm.currentRequest = &request
	pm.currentResult = result

	// Set timeout
	timeout := time.Duration(request.Timeout) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Minute // Default timeout
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	pm.logger.WithFields(map[string]any{
		"component":   "provisioning",
		"device_mac":  device.MAC,
		"device_ssid": device.SSID,
		"target_ssid": request.SSID,
		"timeout":     timeout,
	}).Info("Starting device provisioning")

	// Execute provisioning steps
	err := pm.executeProvisioningWorkflow(ctx, device, request, result)
	if err != nil && len(result.NotTaken) > 0 {
		err = fmt.Errorf("%w. %s", err, notSetText(result.NotTaken))
	}

	// The card leaves the device network after every run, a stopped one included.
	if cleanupErr := pm.netIface.DisconnectFromNetwork(context.WithoutCancel(ctx)); cleanupErr != nil {
		pm.logger.WithFields(map[string]any{
			"component": "provisioning",
			"error":     cleanupErr.Error(),
		}).Error("Failed to leave the device network")
	}

	// Finalize result
	result.EndTime = time.Now()
	result.Duration = result.EndTime.Sub(result.StartTime)

	if err != nil {
		result.Status = StatusFailed
		result.Error = err.Error()
		pm.logger.WithFields(map[string]any{
			"component":  "provisioning",
			"device_mac": device.MAC,
			"error":      err.Error(),
			"duration":   result.Duration,
		}).Error("Device provisioning failed")
	} else {
		result.Status = StatusCompleted
		pm.logger.WithFields(map[string]any{
			"component":  "provisioning",
			"device_mac": device.MAC,
			"duration":   result.Duration,
		}).Info("Device provisioning completed successfully")
	}

	// Update status
	pm.currentStatus = result.Status
	if pm.statusCallback != nil {
		pm.statusCallback(result.Status, result)
	}

	return result, err
}

// executeProvisioningWorkflow executes the complete provisioning workflow
func (pm *ProvisioningManager) executeProvisioningWorkflow(ctx context.Context, device UnprovisionedDevice, request ProvisioningRequest, result *ProvisioningResult) error {
	steps := []struct {
		name        string
		description string
		execute     func() error
	}{
		{
			name:        "connect_to_device_ap",
			description: fmt.Sprintf("Connect to device AP: %s", device.SSID),
			execute: func() error {
				pm.updateStatus(StatusConnecting, result)
				err := pm.provisioner.ConnectToDeviceAP(ctx, &device)
				if err != nil || request.BeforeWrite == nil {
					return err
				}
				return request.BeforeWrite(ctx, device)
			},
		},
		{
			name:        "configure_device",
			description: "Configure device settings",
			execute: func() (err error) {
				result.NotTaken, err = pm.provisioner.ConfigureDevice(ctx, device, request)
				return err
			},
		},
		{
			name:        "configure_wifi",
			description: fmt.Sprintf("Configure WiFi: %s", request.SSID),
			execute: func() error {
				pm.updateStatus(StatusConfiguring, result)
				return pm.provisioner.ConfigureWiFi(ctx, device, request)
			},
		},
		{
			name:        "reboot_device",
			description: "Reboot device to apply configuration",
			execute: func() error {
				return pm.provisioner.RebootDevice(ctx, device)
			},
		},
	}

	// Execute each step
	settingsSent := false
	for _, step := range steps {
		stepResult := ProvisioningStep{
			Name:        step.name,
			Description: step.description,
			StartTime:   time.Now(),
			Status:      "in_progress",
		}

		pm.logger.WithFields(map[string]any{
			"component":  "provisioning",
			"device_mac": device.MAC,
			"step":       step.name,
		}).Debug("Executing provisioning step")

		err := step.execute()
		// A device that took the settings may be on your network before it answers the reboot.
		if step.name == "reboot_device" && settingsSent && errors.Is(err, errNoAnswer) {
			err = nil
		}
		// A run that was stopped while it waited for the answer knows no more than one that got none.
		if step.name == "configure_wifi" && (errors.Is(err, errNoAnswer) || errors.Is(err, context.Canceled)) {
			err = fmt.Errorf("%w; the device may already have the settings, so look for it on your network first", err)
			result.NotKnown = true
		}

		stepResult.EndTime = time.Now()
		stepResult.Duration = stepResult.EndTime.Sub(stepResult.StartTime)

		if err != nil {
			stepResult.Status = "failed"
			stepResult.Error = err.Error()
			result.Steps = append(result.Steps, stepResult)

			pm.logger.WithFields(map[string]any{
				"component":  "provisioning",
				"device_mac": device.MAC,
				"step":       step.name,
				"error":      err.Error(),
				"duration":   stepResult.Duration,
			}).Error("Provisioning step failed")

			if settingsSent {
				return fmt.Errorf("the Wi-Fi settings were sent, then step %s failed: %w; look for the device on your network first",
					step.name, err)
			}
			return fmt.Errorf("step %s failed: %w", step.name, err)
		}

		settingsSent = settingsSent || step.name == "configure_wifi"
		stepResult.Status = "success"
		result.Steps = append(result.Steps, stepResult)

		pm.logger.WithFields(map[string]any{
			"component":  "provisioning",
			"device_mac": device.MAC,
			"step":       step.name,
			"duration":   stepResult.Duration,
		}).Debug("Provisioning step completed successfully")
	}

	return nil
}

// updateStatus updates the current status and notifies callback
func (pm *ProvisioningManager) updateStatus(status ProvisioningStatus, result *ProvisioningResult) {
	pm.currentStatus = status
	result.Status = status

	if pm.statusCallback != nil {
		pm.statusCallback(status, result)
	}
}

// Stop stops any ongoing provisioning operation
func (pm *ProvisioningManager) Stop() {
	pm.logger.WithFields(map[string]any{
		"component": "provisioning",
	}).Info("Stopping provisioning manager")

	pm.currentStatus = StatusIdle
	pm.currentDevice = nil
	pm.currentRequest = nil
	pm.currentResult = nil
}
