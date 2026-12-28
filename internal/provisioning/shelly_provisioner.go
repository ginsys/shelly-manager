package provisioning

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/netguard"
)

// ShellyProvisioner implements DeviceProvisioner for Shelly devices
type ShellyProvisioner struct {
	logger     *logging.Logger
	httpClient *http.Client
	netIface   NetworkInterface
	// login is the login this run has set on a first generation device, which then asks for it.
	login *url.Userinfo
}

// NewShellyProvisioner creates a new Shelly device provisioner. Its requests to a device leave through
// the named card only.
func NewShellyProvisioner(logger *logging.Logger, netIface NetworkInterface, card string) *ShellyProvisioner {
	return &ShellyProvisioner{
		logger:   logger,
		netIface: netIface,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
			// No proxy, and no connection is kept: every device answers at the same address.
			Transport: &http.Transport{DialContext: netguard.DialOnDevice(card), DisableKeepAlives: true},
			// A request goes to the device address it was given and nowhere else: a redirect
			// is returned as a response, never followed.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// shellyAPPattern is what the network of a new Shelly device is called, in small letters.
var shellyAPPattern = regexp.MustCompile(`^shelly[a-zA-Z0-9\-_]*$`)

// ScanSession looks once, for a session: the new devices it sees, and whether the network wifi is listed. A
// rescan the card was refused is a failure here, as the list may be an old one; right after another scan it is
// not.
func (sp *ShellyProvisioner) ScanSession(ctx context.Context, wifi string) ([]UnprovisionedDevice, bool, error) {
	if sp.netIface == nil {
		return nil, false, fmt.Errorf("network interface not available")
	}
	networks, err := sp.netIface.GetAvailableNetworks(ctx)
	if err != nil {
		return nil, false, err
	}
	if card, ok := sp.netIface.(interface{ RescanRefusal() string }); ok && card.RescanRefusal() != "" {
		return nil, false, errors.New(card.RescanRefusal())
	}
	var devices []UnprovisionedDevice
	seen := false
	for _, network := range networks {
		seen = seen || network.SSID == wifi
		if !shellyAPPattern.MatchString(strings.ToLower(network.SSID)) {
			continue
		}
		if device, err := sp.identifyShellyDevice(ctx, network); err == nil {
			devices = append(devices, *device)
		}
	}
	return devices, seen, nil
}

// DiscoverUnprovisionedDevices scans for Shelly devices in AP mode
func (sp *ShellyProvisioner) DiscoverUnprovisionedDevices(ctx context.Context) ([]UnprovisionedDevice, error) {
	if sp.netIface == nil {
		return nil, fmt.Errorf("network interface not available")
	}

	sp.logger.WithFields(map[string]any{
		"component": "shelly_provisioner",
	}).Info("Scanning for Shelly devices in AP mode")

	// Get network interface information
	interfaceInfo := sp.netIface.GetInterfaceInfo()
	sp.logger.WithFields(map[string]any{
		"component":      "shelly_provisioner",
		"interface_name": interfaceInfo.Name,
		"interface_type": interfaceInfo.Type,
		"tooling":        interfaceInfo.Tooling,
		"capabilities":   interfaceInfo.Capabilities,
		"status":         interfaceInfo.Status,
	}).Info("Using network interface for WiFi scanning")

	// Also log interface details to stdout for user visibility
	fmt.Printf("Network Interface Details:\n")
	fmt.Printf("  - Interface: %s (%s)\n", interfaceInfo.Name, interfaceInfo.Type)
	fmt.Printf("  - Tooling: %s\n", interfaceInfo.Tooling)
	fmt.Printf("  - Status: %s\n", interfaceInfo.Status)
	fmt.Printf("  - Capabilities: %v\n", interfaceInfo.Capabilities)

	// Get available WiFi networks
	sp.logger.WithFields(map[string]any{
		"component": "shelly_provisioner",
	}).Info("Initiating WiFi network scan")

	fmt.Printf("\nInitiating WiFi network scan...\n")

	// Add context timeout info
	deadline, hasDeadline := ctx.Deadline()
	if hasDeadline {
		sp.logger.WithFields(map[string]any{
			"component": "shelly_provisioner",
			"timeout":   time.Until(deadline),
		}).Debug("Context deadline set for network scan")
	}

	networks, err := sp.netIface.GetAvailableNetworks(ctx)
	if err != nil {
		fmt.Printf("❌ WiFi scan failed: %v\n", err)
		sp.logger.WithFields(map[string]any{
			"component":  "shelly_provisioner",
			"error":      err.Error(),
			"error_type": fmt.Sprintf("%T", err),
		}).Error("WiFi network scan failed with detailed error")
		return nil, fmt.Errorf("failed to scan WiFi networks: %w", err)
	}

	sp.logger.WithFields(map[string]any{
		"component":      "shelly_provisioner",
		"networks_found": len(networks),
	}).Info("WiFi network scan completed")

	fmt.Printf("✅ WiFi scan completed - found %d networks\n", len(networks))

	// Show all discovered networks for better visibility
	if len(networks) > 0 {
		fmt.Printf("\nDiscovered WiFi Networks:\n")
		for _, network := range networks {
			fmt.Printf("  📶 %s (Signal: %d%%, Security: %s)\n",
				network.SSID, network.Signal,
				func() string {
					if network.Security == "" {
						return "Open"
					}
					return network.Security
				}())
		}
		fmt.Printf("\n")
	} else {
		fmt.Printf("No WiFi networks detected by the interface\n\n")
	}

	var devices []UnprovisionedDevice

	fmt.Printf("Analyzing networks for Shelly devices...\n")
	shellyNetworksFound := 0

	sp.logger.WithFields(map[string]any{
		"component":      "shelly_provisioner",
		"total_networks": len(networks),
		"regex_pattern":  shellyAPPattern.String(),
	}).Debug("Starting Shelly device analysis")

	for i, network := range networks {
		sp.logger.WithFields(map[string]any{
			"component":     "shelly_provisioner",
			"network_index": i,
			"ssid":          network.SSID,
			"ssid_lower":    strings.ToLower(network.SSID),
			"signal":        network.Signal,
			"security":      network.Security,
		}).Debug("Evaluating network for Shelly pattern")

		matchesPattern := shellyAPPattern.MatchString(strings.ToLower(network.SSID))
		sp.logger.WithFields(map[string]any{
			"component":       "shelly_provisioner",
			"ssid":            network.SSID,
			"matches_pattern": matchesPattern,
		}).Debug("Pattern matching result")

		if matchesPattern {
			shellyNetworksFound++
			fmt.Printf("🔍 Found potential Shelly device: %s (Signal: %d%%)\n", network.SSID, network.Signal)

			sp.logger.WithFields(map[string]any{
				"component": "shelly_provisioner",
				"ssid":      network.SSID,
			}).Debug("Attempting to identify Shelly device")

			device, err := sp.identifyShellyDevice(ctx, network)
			if err != nil {
				sp.logger.WithFields(map[string]any{
					"component":    "shelly_provisioner",
					"ssid":         network.SSID,
					"error":        err.Error(),
					"error_detail": fmt.Sprintf("%+v", err),
				}).Warn("Failed to identify Shelly device with detailed error")
				fmt.Printf("  ❌ Failed to identify device: %v\n", err)
				continue
			}

			if device != nil {
				devices = append(devices, *device)
				sp.logger.WithFields(map[string]any{
					"component":    "shelly_provisioner",
					"device_mac":   device.MAC,
					"device_ssid":  device.SSID,
					"device_model": device.Model,
				}).Info("Discovered unprovisioned Shelly device")
				fmt.Printf("  ✅ Identified: %s (Gen%d, Model: %s)\n", device.SSID, device.Generation, device.Model)
			}
		}
	}

	if shellyNetworksFound == 0 {
		fmt.Printf("No Shelly device access points detected\n")
	}

	fmt.Printf("\nScan Summary:\n")
	fmt.Printf("  - Total networks scanned: %d\n", len(networks))
	fmt.Printf("  - Potential Shelly APs found: %d\n", shellyNetworksFound)
	fmt.Printf("  - Identified Shelly devices: %d\n", len(devices))

	return devices, nil
}

// identifyShellyDevice attempts to identify a Shelly device from its AP
func (sp *ShellyProvisioner) identifyShellyDevice(ctx context.Context, network WiFiNetwork) (*UnprovisionedDevice, error) {
	sp.logger.WithFields(map[string]any{
		"component": "shelly_provisioner",
		"ssid":      network.SSID,
		"signal":    network.Signal,
		"security":  network.Security,
		"frequency": network.Frequency,
		"channel":   network.Channel,
	}).Debug("Starting Shelly device identification")

	// Extract potential MAC from SSID (e.g., shelly1-AABBCC)
	parts := strings.Split(network.SSID, "-")
	sp.logger.WithFields(map[string]any{
		"component":   "shelly_provisioner",
		"ssid":        network.SSID,
		"parts_count": len(parts),
		"parts":       parts,
	}).Debug("SSID split into parts")

	if len(parts) < 2 {
		sp.logger.WithFields(map[string]any{
			"component":   "shelly_provisioner",
			"ssid":        network.SSID,
			"parts_count": len(parts),
			"expected":    ">=2",
		}).Debug("Invalid SSID format - insufficient parts")
		return nil, fmt.Errorf("invalid Shelly SSID format: %s", network.SSID)
	}

	macSuffix := parts[len(parts)-1]
	sp.logger.WithFields(map[string]any{
		"component":      "shelly_provisioner",
		"ssid":           network.SSID,
		"mac_suffix":     macSuffix,
		"mac_suffix_len": len(macSuffix),
		"expected_len":   6,
	}).Debug("Extracted MAC suffix from SSID")

	// A name ends in the last half of the MAC address or in the whole of it.
	_, hexErr := hex.DecodeString(macSuffix)
	wholeMAC := len(macSuffix) == 12 && hexErr == nil

	if len(macSuffix) != 6 && !wholeMAC {
		sp.logger.WithFields(map[string]any{
			"component":      "shelly_provisioner",
			"ssid":           network.SSID,
			"mac_suffix":     macSuffix,
			"mac_suffix_len": len(macSuffix),
			"expected_len":   6,
		}).Debug("Invalid MAC suffix length")
		return nil, fmt.Errorf("invalid MAC suffix in SSID: %s", network.SSID)
	}

	// Convert MAC suffix to full MAC format (assuming standard Shelly MAC patterns)
	fullMAC := fmt.Sprintf("%s:%s:%s:%s:%s:%s",
		macSuffix[0:2], macSuffix[2:4], macSuffix[4:6],
		"00", "00", "00") // Placeholder - real MAC would be detected during connection
	if wholeMAC {
		u := strings.ToUpper(macSuffix)
		fullMAC = strings.Join([]string{u[0:2], u[2:4], u[4:6], u[6:8], u[8:10], u[10:12]}, ":")
	}

	// Determine model from SSID prefix
	model := sp.getModelFromSSID(network.SSID)
	generation := sp.getGenerationFromModel(model)

	sp.logger.WithFields(map[string]any{
		"component":      "shelly_provisioner",
		"ssid":           network.SSID,
		"detected_model": model,
		"detected_gen":   generation,
		"mac_suffix":     macSuffix,
	}).Debug("Device identification completed")

	device := &UnprovisionedDevice{
		MAC:        fullMAC,
		SSID:       network.SSID,
		Model:      model,
		Generation: generation,
		IP:         "192.168.33.1", // Standard Shelly AP IP
		Signal:     network.Signal,
		Discovered: time.Now(),
	}

	sp.logger.WithFields(map[string]any{
		"component":     "shelly_provisioner",
		"device_mac":    device.MAC,
		"device_ssid":   device.SSID,
		"device_model":  device.Model,
		"device_gen":    device.Generation,
		"device_ip":     device.IP,
		"device_signal": device.Signal,
	}).Debug("Created UnprovisionedDevice object")

	sp.logger.WithFields(map[string]any{
		"component": "shelly_provisioner",
		"ssid":      network.SSID,
		"success":   true,
	}).Debug("Device identification successful")

	return device, nil
}

// getModelFromSSID extracts device model from SSID
func (sp *ShellyProvisioner) getModelFromSSID(ssid string) string {
	ssidLower := strings.ToLower(ssid)

	// Common Shelly device patterns
	if strings.Contains(ssidLower, "shelly1") {
		return "SHSW-1"
	}
	if strings.Contains(ssidLower, "shellyplus1") {
		return "SPSW-001X16EU"
	}
	if strings.Contains(ssidLower, "shellydimmer") {
		return "SHDM-1"
	}
	if strings.Contains(ssidLower, "shellyplug") {
		return "SHPLG-S"
	}
	if strings.Contains(ssidLower, "shellyht") {
		return "SHHT-1"
	}
	if strings.Contains(ssidLower, "shelly25") {
		return "SHSW-25"
	}
	if strings.Contains(ssidLower, "shellyem") {
		return "SHEM"
	}

	// Generic fallback
	return "SHSW-1"
}

// getGenerationFromModel determines device generation from model
func (sp *ShellyProvisioner) getGenerationFromModel(model string) int {
	// Gen2+ devices typically have "Plus" in the name or newer model numbers
	modelUpper := strings.ToUpper(model)
	if strings.Contains(modelUpper, "PLUS") ||
		strings.HasPrefix(modelUpper, "SPSW-") ||
		strings.HasPrefix(modelUpper, "SNSN-") ||
		strings.HasPrefix(modelUpper, "SPSH-") {
		return 2
	}
	return 1
}

// ConnectToDeviceAP connects to a Shelly device's AP
// The device's own answer then sets device.Generation: its name does not tell it for every model.
func (sp *ShellyProvisioner) ConnectToDeviceAP(ctx context.Context, device *UnprovisionedDevice) error {
	sp.login = nil
	if sp.netIface == nil {
		return fmt.Errorf("network interface not available")
	}

	sp.logger.WithFields(map[string]any{
		"component":   "shelly_provisioner",
		"device_mac":  device.MAC,
		"device_ssid": device.SSID,
	}).Info("Connecting to device AP")

	// Connect to the device AP
	err := sp.netIface.ConnectToNetwork(ctx, device.SSID)
	if err != nil {
		return fmt.Errorf("failed to connect to device AP %s: %w", device.SSID, err)
	}

	// Wait a moment for connection to stabilize
	time.Sleep(2 * time.Second)

	// Verify the connection by asking the device what it is
	said, err := sp.askDevice(ctx, device.IP)
	if err != nil {
		return fmt.Errorf("device not reachable after connecting to AP: %w", err)
	}
	device.Generation, device.AnsweredMAC, device.AnsweredModel = said.generation, said.mac, said.model

	sp.logger.WithFields(map[string]any{
		"component":   "shelly_provisioner",
		"device_ssid": device.SSID,
		"device_ip":   device.IP,
	}).Info("Successfully connected to device AP")

	return nil
}

// ConfigureWiFi configures the device's WiFi settings
func (sp *ShellyProvisioner) ConfigureWiFi(ctx context.Context, device UnprovisionedDevice, request ProvisioningRequest) error {
	sp.logger.WithFields(map[string]any{
		"component":   "shelly_provisioner",
		"device_mac":  device.MAC,
		"target_ssid": request.SSID,
	}).Info("Configuring device WiFi settings")

	if device.Generation == 1 {
		return sp.configureGen1WiFi(ctx, device, request)
	} else {
		return sp.configureGen2WiFi(ctx, device, request)
	}
}

// configureGen1WiFi configures WiFi for Gen1 devices
func (sp *ShellyProvisioner) configureGen1WiFi(ctx context.Context, device UnprovisionedDevice, request ProvisioningRequest) error {
	// Gen1 devices use /settings/sta endpoint
	return sp.writeGen1(ctx, device, "/settings/sta", url.Values{
		"enabled": {"1"},
		"ssid":    {request.SSID},
		"key":     {request.Password},
	})
}

// configureGen2WiFi configures WiFi for Gen2+ devices
func (sp *ShellyProvisioner) configureGen2WiFi(ctx context.Context, device UnprovisionedDevice, request ProvisioningRequest) error {
	return sp.callRPC(ctx, device, "WiFi.SetConfig", map[string]interface{}{
		"config": map[string]interface{}{
			"sta": map[string]interface{}{
				"enable": true,
				"ssid":   request.SSID,
				"pass":   request.Password,
			},
		},
	})
}

// ConfigureDevice applies the settings beside the Wi-Fi ones and returns one entry for each that the
// device did not take. A login that was asked for and not confirmed is an error instead: the run ends
// before the Wi-Fi settings, so the device does not join your network without it.
func (sp *ShellyProvisioner) ConfigureDevice(ctx context.Context, device UnprovisionedDevice, request ProvisioningRequest) ([]string, error) {
	sp.logger.WithFields(map[string]any{
		"component":  "shelly_provisioner",
		"device_mac": device.MAC,
	}).Info("Configuring additional device settings")

	// A login without a user or a password would leave the device open: refused before the first write.
	if request.EnableAuth && (request.AuthUser == "" || request.AuthPassword == "") {
		return nil, errors.New("a login needs a user and a password; no Wi-Fi settings were sent")
	}

	var notTaken []string
	note := func(setting string, err error) {
		if err == nil {
			return
		}
		notTaken = append(notTaken, setting+" ("+whyNotTaken(err)+")")
		sp.logger.WithFields(map[string]any{
			"component":  "shelly_provisioner",
			"device_mac": device.MAC,
			"setting":    setting,
			"error":      err.Error(),
		}).Warn("The device did not take a setting")
	}

	// Set device name if provided
	if request.DeviceName != "" {
		note("device name", sp.setDeviceName(ctx, device, request.DeviceName))
	}

	// Configure authentication if requested
	if request.EnableAuth {
		if err := sp.configureAuth(ctx, device, request.AuthUser, request.AuthPassword); err != nil {
			return notTaken, loginError(err)
		}
	}

	// Configure MQTT if requested
	if request.EnableMQTT && request.MQTTServer != "" {
		note("MQTT", sp.configureMQTT(ctx, device, request.MQTTServer))
	}

	// Switch the cloud on only when asked: a run that does not ask leaves it as it is
	if request.EnableCloud {
		note("cloud", sp.configureCloud(ctx, device))
	}

	return notTaken, nil
}

// errNotSupported marks a setting that this program cannot write to a device of that generation.
var errNotSupported = errors.New("not supported on this device generation")

// whyNotTaken says why a setting did not reach a device. A stopped run is like no answer: the request may
// have arrived.
func whyNotTaken(err error) string {
	switch {
	case errors.Is(err, errNotSupported):
		return errNotSupported.Error()
	case errors.Is(err, errNoAnswer), errors.Is(err, context.Canceled):
		return "no answer, it may be set"
	}
	return "the device refused it"
}

// loginError says what a login that was not confirmed means for the device.
func loginError(err error) error {
	const kept = "no Wi-Fi settings were sent, so the device still has its own network"
	switch {
	case errors.Is(err, errNotSupported):
		return fmt.Errorf("a login cannot be set on a second or later generation device yet; %s", kept)
	case errors.Is(err, errNoAnswer), errors.Is(err, context.Canceled):
		return fmt.Errorf("the device did not confirm the login; it may have taken it, so reset the device "+
			"before trying again; %s: %w", kept, err)
	}
	return fmt.Errorf("the device refused the login; %s: %w", kept, err)
}

// setDeviceName sets the device name
func (sp *ShellyProvisioner) setDeviceName(ctx context.Context, device UnprovisionedDevice, name string) error {
	if device.Generation == 1 {
		return sp.writeGen1(ctx, device, "/settings", url.Values{"name": {name}})
	}
	return sp.callRPC(ctx, device, "Sys.SetConfig", map[string]interface{}{
		"config": map[string]interface{}{"device": map[string]interface{}{"name": name}},
	})
}

// configureAuth configures device authentication
func (sp *ShellyProvisioner) configureAuth(ctx context.Context, device UnprovisionedDevice, user, password string) error {
	if device.Generation != 1 {
		return errNotSupported
	}
	err := sp.writeGen1(ctx, device, "/settings/login", url.Values{
		"enabled":  {"1"},
		"username": {user},
		"password": {password},
	})
	if err == nil {
		sp.login = url.UserPassword(user, password)
	}
	return err
}

// configureMQTT configures MQTT settings
func (sp *ShellyProvisioner) configureMQTT(ctx context.Context, device UnprovisionedDevice, server string) error {
	if device.Generation != 1 {
		return errNotSupported
	}
	return sp.writeGen1(ctx, device, "/settings", url.Values{"mqtt_server": {server}, "mqtt_enable": {"1"}})
}

// configureCloud switches the cloud connection on
func (sp *ShellyProvisioner) configureCloud(ctx context.Context, device UnprovisionedDevice) error {
	if device.Generation != 1 {
		return errNotSupported
	}
	return sp.writeGen1(ctx, device, "/settings/cloud", url.Values{"enabled": {"1"}})
}

// RebootDevice reboots the device to apply new configuration
func (sp *ShellyProvisioner) RebootDevice(ctx context.Context, device UnprovisionedDevice) error {
	sp.logger.WithFields(map[string]any{
		"component":  "shelly_provisioner",
		"device_mac": device.MAC,
	}).Info("Rebooting device to apply configuration")

	if device.Generation == 1 {
		return sp.send(ctx, "GET", fmt.Sprintf("http://%s/reboot", device.IP), "", "", nil)
	}
	return sp.callRPC(ctx, device, "Shelly.Reboot", nil)
}

// maxDeviceAnswer is the most of a device's answer that is read.
const maxDeviceAnswer = 64 << 10

// deviceAnswer is what a device says about itself.
type deviceAnswer struct {
	generation int
	mac, model string
}

// askDevice asks the device at ip what it is. Every generation answers GET /shelly with "mac": the second
// and later ones with "gen" and "model", the first one with "type" and no "gen".
func (sp *ShellyProvisioner) askDevice(ctx context.Context, ip string) (deviceAnswer, error) {
	var none deviceAnswer
	req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://%s/shelly", ip), nil)
	if err != nil {
		return none, err
	}

	resp, err := sp.httpClient.Do(req)
	if err != nil {
		return none, sendError(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return none, fmt.Errorf("device returned status %d", resp.StatusCode)
	}

	var about struct {
		Gen   int    `json:"gen"`
		Type  string `json:"type"`
		MAC   string `json:"mac"`
		Model string `json:"model"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, maxDeviceAnswer)).Decode(&about)
	switch {
	case err == nil && about.Gen >= 2:
		return deviceAnswer{generation: about.Gen, mac: about.MAC, model: about.Model}, nil
	case err == nil && about.Type != "":
		return deviceAnswer{generation: 1, mac: about.MAC, model: about.Type}, nil
	}
	return none, errors.New("the device does not say which generation it is, so no settings were sent")
}

// errNoAnswer marks a request that got no answer: the device may or may not have acted on it.
var errNoAnswer = errors.New("the device gave no answer")

type unanswered struct{ error }

func (u unanswered) Unwrap() []error { return []error{u.error, errNoAnswer} }

// sendError says why a request to a device got no answer. net/http quotes some of what a device sent,
// a header for one, in its own errors. So only a network error of this host is passed on.
func sendError(err error) error {
	// A stop of the run is not the device's silence. A deadline is, and keeps the text below.
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("request failed: the run was stopped: %w", context.Canceled)
	}
	var netErr *net.OpError
	if errors.As(err, &netErr) {
		return unanswered{fmt.Errorf("request failed: %w", netErr)}
	}
	return unanswered{errors.New("request failed: the device sent no usable answer in time")}
}

// writeGen1 writes settings of a first generation device: a form, with 1 or 0 for a flag.
func (sp *ShellyProvisioner) writeGen1(ctx context.Context, device UnprovisionedDevice, path string, values url.Values) error {
	return sp.send(ctx, "POST", "http://"+device.IP+path, "application/x-www-form-urlencoded", values.Encode(), nil)
}

// callRPC calls a method of a second or later generation device. Such a device answers with status 200 and a
// "result" member (null for some methods) or refuses in an "error" member. Only the error's number is passed
// on, never the device's text.
func (sp *ShellyProvisioner) callRPC(ctx context.Context, device UnprovisionedDevice, method string, params interface{}) error {
	request := map[string]interface{}{"id": 1, "method": method}
	if params != nil {
		request["params"] = params
	}
	body, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("failed to marshal request data: %w", err)
	}

	return sp.send(ctx, "POST", "http://"+device.IP+"/rpc", "application/json", string(body), func(answer io.Reader) error {
		raw, err := io.ReadAll(io.LimitReader(answer, maxDeviceAnswer))
		if err != nil {
			return sendError(err)
		}
		var reply struct {
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code int `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &reply) != nil || (reply.Result == nil && reply.Error == nil) {
			return unanswered{errors.New("the device sent an answer that cannot be read")}
		}
		if reply.Error != nil {
			return fmt.Errorf("device refused the request with error %d", reply.Error.Code)
		}
		return nil
	})
}

// send makes one request to a Shelly device. read, when given, judges the body of an accepted answer.
func (sp *ShellyProvisioner) send(ctx context.Context, method, target, contentType, body string, read func(io.Reader) error) error {
	req, err := http.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if sp.login != nil {
		password, _ := sp.login.Password()
		req.SetBasicAuth(sp.login.Username(), password)
	}

	sp.logger.WithFields(map[string]any{
		"component": "shelly_provisioner",
		"method":    method,
		"url":       target,
	}).Debug("Making device request")

	// A device can echo what it was sent, passwords included, in a body or a header. So no text it sent
	// reaches an error: only the status or an error number, or what sendError passes on.
	resp, err := sp.httpClient.Do(req)
	if err != nil {
		return sendError(err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			// Log error if possible but continue
			_ = err
		}
	}()

	// Any answer but 2xx is a refusal: a redirect is not followed, so a 3xx is not a success.
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("device returned error %d", resp.StatusCode)
	}
	if read != nil {
		if err := read(resp.Body); err != nil {
			return err
		}
	}

	sp.logger.WithFields(map[string]any{
		"component": "shelly_provisioner",
		"method":    method,
		"url":       target,
		"status":    resp.StatusCode,
	}).Debug("Device request completed successfully")

	return nil
}
