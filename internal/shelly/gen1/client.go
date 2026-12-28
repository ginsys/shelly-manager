package gen1

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/netguard"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

// Client implements the shelly.Client interface for Gen1 devices
type Client struct {
	ip         string
	httpClient *http.Client
	config     *clientConfig
	logger     *logging.Logger
	generation int
}

// clientConfig holds configuration for the Gen1 client
type clientConfig struct {
	username      string
	password      string
	timeout       time.Duration
	retryAttempts int
	retryDelay    time.Duration
	skipTLSVerify bool
	userAgent     string
}

// ClientOption represents a configuration option for Gen1 client
type ClientOption func(*clientConfig)

// WithAuth sets authentication credentials
func WithAuth(username, password string) ClientOption {
	return func(c *clientConfig) {
		c.username = username
		c.password = password
	}
}

// WithTimeout sets the HTTP timeout
func WithTimeout(timeout time.Duration) ClientOption {
	return func(c *clientConfig) {
		c.timeout = timeout
	}
}

// WithRetry configures retry behavior
func WithRetry(attempts int, delay time.Duration) ClientOption {
	return func(c *clientConfig) {
		c.retryAttempts = attempts
		c.retryDelay = delay
	}
}

// WithSkipTLSVerify disables TLS certificate verification
func WithSkipTLSVerify(skip bool) ClientOption {
	return func(c *clientConfig) {
		c.skipTLSVerify = skip
	}
}

// WithUserAgent sets the user agent string
func WithUserAgent(userAgent string) ClientOption {
	return func(c *clientConfig) {
		c.userAgent = userAgent
	}
}

// NewClient creates a new Gen1 Shelly client
func NewClient(ip string, opts ...ClientOption) *Client {
	cfg := &clientConfig{
		timeout:       10 * time.Second,
		retryAttempts: 3,
		retryDelay:    1 * time.Second,
		userAgent:     "shelly-manager/1.0",
	}

	for _, opt := range opts {
		opt(cfg)
	}

	transport := &http.Transport{
		DialContext: netguard.DialContext,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: cfg.skipTLSVerify,
		},
	}

	return &Client{
		ip: ip,
		httpClient: &http.Client{
			Timeout:   cfg.timeout,
			Transport: transport,
			// A request goes to the device address it was given and nowhere else: a redirect
			// is returned as a response, never followed.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		config:     cfg,
		logger:     logging.GetDefault(),
		generation: 1,
	}
}

// GetInfo retrieves device information
func (c *Client) GetInfo(ctx context.Context) (*shelly.DeviceInfo, error) {
	url := fmt.Sprintf("http://%s/shelly", c.ip)

	var rawInfo struct {
		Type       string `json:"type"`
		MAC        string `json:"mac"`
		Auth       bool   `json:"auth"`
		FW         string `json:"fw"`
		LongID     int    `json:"longid"`
		NumOutputs int    `json:"num_outputs"`
		NumMeters  int    `json:"num_meters"`
		NumRollers int    `json:"num_rollers"`
	}

	if err := c.getJSON(ctx, url, &rawInfo); err != nil {
		return nil, err
	}

	info := &shelly.DeviceInfo{
		ID:         fmt.Sprintf("shelly%s-%s", rawInfo.Type, rawInfo.MAC),
		MAC:        rawInfo.MAC,
		Model:      rawInfo.Type,
		Type:       rawInfo.Type,
		Generation: 1,
		FW:         rawInfo.FW,
		Version:    rawInfo.FW,
		Auth:       rawInfo.Auth,
		AuthEn:     rawInfo.Auth,
		IP:         c.ip,
		Discovered: time.Now(),
	}

	return info, nil
}

// GetStatus retrieves the current device status
func (c *Client) GetStatus(ctx context.Context) (*shelly.DeviceStatus, error) {
	url := fmt.Sprintf("http://%s/status", c.ip)

	var rawStatus map[string]interface{}
	if err := c.getJSON(ctx, url, &rawStatus); err != nil {
		return nil, err
	}

	status := &shelly.DeviceStatus{
		Raw: rawStatus,
	}

	// Parse common fields
	if temp, ok := rawStatus["temperature"].(float64); ok {
		status.Temperature = temp
	}

	if overtemp, ok := rawStatus["overtemperature"].(bool); ok {
		status.Overtemperature = overtemp
	}

	if uptime, ok := rawStatus["uptime"].(float64); ok {
		status.Uptime = int(uptime)
	}

	if hasUpdate, ok := rawStatus["has_update"].(bool); ok {
		status.HasUpdate = hasUpdate
	}

	// Parse WiFi status
	if wifiData, ok := rawStatus["wifi_sta"].(map[string]interface{}); ok {
		status.WiFiStatus = &shelly.WiFiStatus{}
		if connected, ok := wifiData["connected"].(bool); ok {
			status.WiFiStatus.Connected = connected
		}
		if ssid, ok := wifiData["ssid"].(string); ok {
			status.WiFiStatus.SSID = ssid
		}
		if ip, ok := wifiData["ip"].(string); ok {
			status.WiFiStatus.IP = ip
		}
		if rssi, ok := wifiData["rssi"].(float64); ok {
			status.WiFiStatus.RSSI = int(rssi)
		}
	}

	// Parse relays/switches
	if relays, ok := rawStatus["relays"].([]interface{}); ok {
		for i, relay := range relays {
			if relayData, ok := relay.(map[string]interface{}); ok {
				sw := shelly.SwitchStatus{
					ID: i,
				}
				if ison, ok := relayData["ison"].(bool); ok {
					sw.Output = ison
				}
				if source, ok := relayData["source"].(string); ok {
					sw.Source = source
				}
				status.Switches = append(status.Switches, sw)
			}
		}
	}

	// Parse meters
	if meters, ok := rawStatus["meters"].([]interface{}); ok {
		for i, meter := range meters {
			if meterData, ok := meter.(map[string]interface{}); ok {
				m := shelly.MeterStatus{
					ID: i,
				}
				if power, ok := meterData["power"].(float64); ok {
					m.Power = power
				}
				if total, ok := meterData["total"].(float64); ok {
					m.Total = total / 60 // Watt-minutes to Watt-hours
				}
				if isValid, ok := meterData["is_valid"].(bool); ok {
					m.IsValid = isValid
				}
				status.Meters = append(status.Meters, m)
			}
		}
	}

	return status, nil
}

// GetConfig retrieves device configuration
func (c *Client) GetConfig(ctx context.Context) (*shelly.DeviceConfig, error) {
	url := fmt.Sprintf("http://%s/settings", c.ip)

	var rawConfig map[string]interface{}
	if err := c.getJSON(ctx, url, &rawConfig); err != nil {
		return nil, err
	}

	rawJSON, _ := json.Marshal(rawConfig)

	config := &shelly.DeviceConfig{
		Raw: rawJSON,
	}

	// Parse basic settings
	if name, ok := rawConfig["name"].(string); ok {
		config.Name = name
	}

	if tz, ok := rawConfig["timezone"].(string); ok {
		config.Timezone = tz
	}

	if lat, ok := rawConfig["lat"].(float64); ok {
		config.Lat = lat
	}

	if lng, ok := rawConfig["lng"].(float64); ok {
		config.Lng = lng
	}

	// Parse WiFi settings
	if wifiData, ok := rawConfig["wifi_sta"].(map[string]interface{}); ok {
		config.WiFi = &shelly.WiFiConfig{}
		if enabled, ok := wifiData["enabled"].(bool); ok {
			config.WiFi.Enable = enabled
		}
		if ssid, ok := wifiData["ssid"].(string); ok {
			config.WiFi.SSID = ssid
		}
		if ipv4Method, ok := wifiData["ipv4_method"].(string); ok {
			config.WiFi.IPV4Mode = ipv4Method
		}
		if ip, ok := wifiData["ip"].(string); ok {
			config.WiFi.IP = ip
		}
		if netmask, ok := wifiData["mask"].(string); ok {
			config.WiFi.Netmask = netmask
		}
		if gw, ok := wifiData["gw"].(string); ok {
			config.WiFi.Gateway = gw
		}
		if dns, ok := wifiData["dns"].(string); ok {
			config.WiFi.DNS = dns
		}
	}

	// Parse cloud settings
	if cloudData, ok := rawConfig["cloud"].(map[string]interface{}); ok {
		config.Cloud = &shelly.CloudConfig{}
		if enabled, ok := cloudData["enabled"].(bool); ok {
			config.Cloud.Enable = enabled
		}
	}

	// Parse relay settings
	if relays, ok := rawConfig["relays"].([]interface{}); ok {
		for i, relay := range relays {
			if relayData, ok := relay.(map[string]interface{}); ok {
				sw := shelly.SwitchConfig{
					ID: i,
				}
				if name, ok := relayData["name"].(string); ok {
					sw.Name = name
				}
				if autoOn, ok := shelly.WholeNumber(relayData["auto_on"]); ok {
					sw.AutoOn = autoOn
				}
				if autoOff, ok := shelly.WholeNumber(relayData["auto_off"]); ok {
					sw.AutoOff = autoOff
				}
				config.Switches = append(config.Switches, sw)
			}
		}
	}

	return config, nil
}

// SetConfig updates device configuration
func (c *Client) SetConfig(ctx context.Context, config map[string]interface{}) error {
	url := fmt.Sprintf("http://%s/settings", c.ip)
	return c.postForm(ctx, url, config)
}

// SetAuth sets authentication credentials
func (c *Client) SetAuth(ctx context.Context, username, password string) error {
	url := fmt.Sprintf("http://%s/settings/login", c.ip)
	params := map[string]interface{}{
		"enabled":  true,
		"username": username,
		"password": password,
	}
	return c.postForm(ctx, url, params)
}

// ResetAuth disables authentication
func (c *Client) ResetAuth(ctx context.Context) error {
	url := fmt.Sprintf("http://%s/settings/login", c.ip)
	params := map[string]interface{}{
		"enabled": false,
	}
	return c.postForm(ctx, url, params)
}

// SetSwitch controls a switch/relay
func (c *Client) SetSwitch(ctx context.Context, channel int, on bool) error {
	url := fmt.Sprintf("http://%s/relay/%d", c.ip, channel)
	params := map[string]interface{}{
		"turn": map[bool]string{true: "on", false: "off"}[on],
	}
	return c.postForm(ctx, url, params)
}

// SetBrightness controls light brightness (for dimmers and lights)
func (c *Client) SetBrightness(ctx context.Context, channel int, brightness int) error {
	// Ensure brightness is within valid range
	if brightness < 0 {
		brightness = 0
	} else if brightness > 100 {
		brightness = 100
	}

	url := fmt.Sprintf("http://%s/light/%d", c.ip, channel)
	params := map[string]interface{}{
		"turn":       "on",
		"brightness": brightness,
	}
	return c.postForm(ctx, url, params)
}

// SetColorRGB sets RGB color for RGBW devices
func (c *Client) SetColorRGB(ctx context.Context, channel int, r, g, b uint8) error {
	url := fmt.Sprintf("http://%s/color/%d", c.ip, channel)
	params := map[string]interface{}{
		"turn":  "on",
		"red":   r,
		"green": g,
		"blue":  b,
	}
	return c.postForm(ctx, url, params)
}

// SetColorTemp sets color temperature for CCT lights
func (c *Client) SetColorTemp(ctx context.Context, channel int, temp int) error {
	// Temp is typically in Kelvin (2700-6500K)
	if temp < 2700 {
		temp = 2700
	} else if temp > 6500 {
		temp = 6500
	}

	url := fmt.Sprintf("http://%s/light/%d", c.ip, channel)
	params := map[string]interface{}{
		"turn": "on",
		"temp": temp,
	}
	return c.postForm(ctx, url, params)
}

// Reboot reboots the device
func (c *Client) Reboot(ctx context.Context) error {
	url := fmt.Sprintf("http://%s/reboot", c.ip)
	return c.postForm(ctx, url, nil)
}

// FactoryReset performs a factory reset of the device
func (c *Client) FactoryReset(ctx context.Context) error {
	url := fmt.Sprintf("http://%s/settings/factory_reset", c.ip)
	return c.postForm(ctx, url, nil)
}

// CheckUpdate checks for firmware updates
func (c *Client) CheckUpdate(ctx context.Context) (*shelly.UpdateInfo, error) {
	url := fmt.Sprintf("http://%s/ota", c.ip)

	var result struct {
		Status       string `json:"status"`
		HasUpdate    bool   `json:"has_update"`
		NewVersion   string `json:"new_version"`
		OldVersion   string `json:"old_version"`
		ReleaseNotes string `json:"release_notes"`
	}

	if err := c.getJSON(ctx, url, &result); err != nil {
		return nil, err
	}
	if result.OldVersion == "" {
		return nil, fmt.Errorf("%w: it named no installed version", shelly.ErrInvalidResponse)
	}

	return &shelly.UpdateInfo{
		HasUpdate:    result.HasUpdate,
		NewVersion:   result.NewVersion,
		OldVersion:   result.OldVersion,
		ReleaseNotes: result.ReleaseNotes,
		// The reference defines neither "pending" nor "updating"; its example has "pending" beside
		// has_update, a newer version that waits. So only "updating" counts as being installed.
		Updating: result.Status == "updating",
	}, nil
}

// RequestUpdateCheck asks the device to look for newer firmware. /ota then tells what it found.
// Firmware before 1.10.0 has no such call.
func (c *Client) RequestUpdateCheck(ctx context.Context) error {
	var result map[string]interface{}
	return c.getJSON(ctx, fmt.Sprintf("http://%s/ota/check", c.ip), &result)
}

// PerformUpdate asks the device, once, to install the firmware it offers. A lost or bad answer is no
// reason to ask again: the device may be installing it.
func (c *Client) PerformUpdate(ctx context.Context) error {
	url := fmt.Sprintf("http://%s/ota", c.ip)
	return c.postValuesRetrying(ctx, 0, url, map[string][]string{"update": {"true"}})
}

// PerformUpdateFrom asks the device, once, to install the file at fileURL. It is not repeated, for the
// reason that PerformUpdate is not.
func (c *Client) PerformUpdateFrom(ctx context.Context, fileURL string) error {
	url := fmt.Sprintf("http://%s/ota", c.ip)
	return c.postValuesRetrying(ctx, 0, url, map[string][]string{"url": {fileURL}})
}

// GetMetrics retrieves device performance metrics
func (c *Client) GetMetrics(ctx context.Context) (*shelly.DeviceMetrics, error) {
	// Get device status for metrics
	status, err := c.GetStatus(ctx)
	if err != nil {
		return nil, err
	}

	metrics := &shelly.DeviceMetrics{
		Timestamp: time.Now(),
		Uptime:    status.Uptime,
	}

	// Calculate RAM usage if available
	if status.RAMTotal > 0 && status.RAMFree > 0 {
		used := status.RAMTotal - status.RAMFree
		metrics.RAMUsage = float64(used) / float64(status.RAMTotal) * 100
	}

	// Calculate FS usage if available
	if status.FSSize > 0 && status.FSFree > 0 {
		used := status.FSSize - status.FSFree
		metrics.FSUsage = float64(used) / float64(status.FSSize) * 100
	}

	// Add temperature
	metrics.Temperature = status.Temperature

	// Add WiFi RSSI
	if status.WiFiStatus != nil {
		metrics.WiFiRSSI = status.WiFiStatus.RSSI
	}

	return metrics, nil
}

// GetEnergyData reads the meter of a channel from the meters list of /status; only some models
// also serve /meter/<n>. A channel without a meter, or a meter without a total, gives
// ErrOperationNotSupported: the power of a Shelly 1 is a number the user set, not a measurement.
func (c *Client) GetEnergyData(ctx context.Context, channel int) (*shelly.EnergyData, error) {
	url := fmt.Sprintf("http://%s/status", c.ip)

	var status struct {
		Meters []struct {
			Power   *float64 `json:"power"`
			Total   *float64 `json:"total"` // Watt-minutes
			Voltage *float64 `json:"voltage"`
			Current *float64 `json:"current"`
			PF      *float64 `json:"pf"`
		} `json:"meters"`
	}

	if err := c.getJSON(ctx, url, &status); err != nil {
		return nil, err
	}
	if channel < 0 || channel >= len(status.Meters) || status.Meters[channel].Total == nil {
		return nil, shelly.ErrOperationNotSupported
	}
	meter := status.Meters[channel]

	return &shelly.EnergyData{
		Timestamp:   time.Now(),
		Power:       meter.Power,
		Total:       shelly.Divided(meter.Total, 60000), // Watt-minutes to kWh
		Voltage:     meter.Voltage,
		Current:     meter.Current,
		PowerFactor: meter.PF,
	}, nil
}

// SetRelaySettings updates relay-specific settings
func (c *Client) SetRelaySettings(ctx context.Context, channel int, settings map[string]interface{}) error {
	url := fmt.Sprintf("http://%s/settings/relay/%d", c.ip, channel)
	return c.postForm(ctx, url, settings)
}

// GetRelaySettings reads relay-specific settings with GET /settings/relay/<channel>.
func (c *Client) GetRelaySettings(ctx context.Context, channel int) (map[string]interface{}, error) {
	url := fmt.Sprintf("http://%s/settings/relay/%d", c.ip, channel)
	var result map[string]interface{}
	if err := c.getJSON(ctx, url, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// SetMaxPower sets the maximum power limit for PM devices
func (c *Client) SetMaxPower(ctx context.Context, maxPower float64) error {
	url := fmt.Sprintf("http://%s/settings/max_power", c.ip)
	params := map[string]interface{}{
		"max_power": maxPower,
	}
	return c.postForm(ctx, url, params)
}

// SetLightSettings updates light-specific settings for dimmers
func (c *Client) SetLightSettings(ctx context.Context, channel int, settings map[string]interface{}) error {
	url := fmt.Sprintf("http://%s/settings/light/%d", c.ip, channel)
	return c.postForm(ctx, url, settings)
}

// GetLightSettings reads light-specific settings with GET /settings/light/<channel>.
func (c *Client) GetLightSettings(ctx context.Context, channel int) (map[string]interface{}, error) {
	url := fmt.Sprintf("http://%s/settings/light/%d", c.ip, channel)
	var result map[string]interface{}
	if err := c.getJSON(ctx, url, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// GetLightStatus retrieves the status of a light channel
func (c *Client) GetLightStatus(ctx context.Context, channel int) (map[string]interface{}, error) {
	url := fmt.Sprintf("http://%s/light/%d", c.ip, channel)
	var result map[string]interface{}
	if err := c.getJSON(ctx, url, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// CalibrateDimmer starts dimmer calibration
func (c *Client) CalibrateDimmer(ctx context.Context, channel int) error {
	url := fmt.Sprintf("http://%s/settings/light/%d/calibration", c.ip, channel)
	params := map[string]interface{}{
		"calibrate": true,
	}
	return c.postForm(ctx, url, params)
}

// SetWhiteChannel controls white channel for RGBW devices
func (c *Client) SetWhiteChannel(ctx context.Context, channel int, brightness int, temp int) error {
	url := fmt.Sprintf("http://%s/white/%d", c.ip, channel)
	params := map[string]interface{}{
		"turn":       "on",
		"brightness": brightness,
	}
	if temp > 0 {
		params["temp"] = temp
	}
	return c.postForm(ctx, url, params)
}

// SetColorSettings updates color-specific settings with POST /settings/color/<channel>.
func (c *Client) SetColorSettings(ctx context.Context, channel int, settings map[string]interface{}) error {
	url := fmt.Sprintf("http://%s/settings/color/%d", c.ip, channel)
	return c.postForm(ctx, url, settings)
}

// GetColorSettings reads color-specific settings with GET /settings/color/<channel>.
func (c *Client) GetColorSettings(ctx context.Context, channel int) (map[string]interface{}, error) {
	url := fmt.Sprintf("http://%s/settings/color/%d", c.ip, channel)
	var result map[string]interface{}
	if err := c.getJSON(ctx, url, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// SetWhiteSettings updates white channel settings with POST /settings/white/<channel>.
func (c *Client) SetWhiteSettings(ctx context.Context, channel int, settings map[string]interface{}) error {
	url := fmt.Sprintf("http://%s/settings/white/%d", c.ip, channel)
	return c.postForm(ctx, url, settings)
}

// GetWhiteSettings reads white channel settings with GET /settings/white/<channel>.
func (c *Client) GetWhiteSettings(ctx context.Context, channel int) (map[string]interface{}, error) {
	url := fmt.Sprintf("http://%s/settings/white/%d", c.ip, channel)
	var result map[string]interface{}
	if err := c.getJSON(ctx, url, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// SetInputSettings configures input behavior
func (c *Client) SetInputSettings(ctx context.Context, input int, settings map[string]interface{}) error {
	url := fmt.Sprintf("http://%s/settings/input/%d", c.ip, input)
	return c.postForm(ctx, url, settings)
}

// GetInputSettings reads input settings with GET /settings/input/<input>. Only the Shelly i3
// has this route.
func (c *Client) GetInputSettings(ctx context.Context, input int) (map[string]interface{}, error) {
	url := fmt.Sprintf("http://%s/settings/input/%d", c.ip, input)
	var result map[string]interface{}
	if err := c.getJSON(ctx, url, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// GetInputStatus retrieves input status
func (c *Client) GetInputStatus(ctx context.Context, input int) (map[string]interface{}, error) {
	url := fmt.Sprintf("http://%s/input/%d", c.ip, input)
	var result map[string]interface{}
	if err := c.getJSON(ctx, url, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// SetLEDSettings configures LED indicator behavior
func (c *Client) SetLEDSettings(ctx context.Context, settings map[string]interface{}) error {
	url := fmt.Sprintf("http://%s/settings/led", c.ip)
	return c.postForm(ctx, url, settings)
}

// SetNightMode configures night mode settings
func (c *Client) SetNightMode(ctx context.Context, settings map[string]interface{}) error {
	url := fmt.Sprintf("http://%s/settings/night_mode", c.ip)
	return c.postForm(ctx, url, settings)
}

// SetWarmUp configures a Dimmer's warm-up with POST /settings/warm_up
func (c *Client) SetWarmUp(ctx context.Context, settings map[string]interface{}) error {
	url := fmt.Sprintf("http://%s/settings/warm_up", c.ip)
	return c.postForm(ctx, url, settings)
}

// SetSchedule configures scheduled operations
func (c *Client) SetSchedule(ctx context.Context, schedule map[string]interface{}) error {
	url := fmt.Sprintf("http://%s/settings/schedules", c.ip)
	return c.postForm(ctx, url, schedule)
}

// GetSchedules retrieves configured schedules
func (c *Client) GetSchedules(ctx context.Context) ([]interface{}, error) {
	url := fmt.Sprintf("http://%s/settings/schedules", c.ip)
	var result map[string]interface{}
	if err := c.getJSON(ctx, url, &result); err != nil {
		return nil, err
	}
	if schedules, ok := result["schedules"].([]interface{}); ok {
		return schedules, nil
	}
	return nil, nil
}

// SetCoIoTSettings configures CoIoT (CoAP) settings
func (c *Client) SetCoIoTSettings(ctx context.Context, settings map[string]interface{}) error {
	url := fmt.Sprintf("http://%s/settings/coiot", c.ip)
	return c.postForm(ctx, url, settings)
}

// SetMQTTSettings configures MQTT settings
func (c *Client) SetMQTTSettings(ctx context.Context, settings map[string]interface{}) error {
	url := fmt.Sprintf("http://%s/settings/mqtt", c.ip)
	return c.postForm(ctx, url, settings)
}

// GetRelayPower retrieves power consumption for a relay (1PM devices)
func (c *Client) GetRelayPower(ctx context.Context, channel int) (float64, error) {
	url := fmt.Sprintf("http://%s/relay/%d", c.ip, channel)
	var result map[string]interface{}
	if err := c.getJSON(ctx, url, &result); err != nil {
		return 0, err
	}
	if power, ok := result["power"].(float64); ok {
		return power, nil
	}
	return 0, nil
}

// TestConnection tests the connection to the device
func (c *Client) TestConnection(ctx context.Context) error {
	// GetInfo is sufficient to test connection and returns auth errors
	_, err := c.GetInfo(ctx)
	return err
}

// GetGeneration returns the device generation
func (c *Client) GetGeneration() int {
	return c.generation
}

// GetIP returns the device IP address
func (c *Client) GetIP() string {
	return c.ip
}

// CloseIdleConnections closes the keep-alive connections of this client. A client that lives for
// one request calls it when it is done, because its transport is private and has no idle timeout.
func (c *Client) CloseIdleConnections() {
	c.httpClient.CloseIdleConnections()
}

// Helper methods for HTTP operations

func (c *Client) getJSON(ctx context.Context, url string, result interface{}) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}

	// Add authentication if configured
	if c.config.username != "" && c.config.password != "" {
		req.SetBasicAuth(c.config.username, c.config.password)
	}

	req.Header.Set("User-Agent", c.config.userAgent)

	// Retry logic
	var lastErr error
	for attempt := 0; attempt <= c.config.retryAttempts; attempt++ {
		if attempt > 0 && !shelly.SleepContext(ctx, c.config.retryDelay) {
			// The context ended while waiting: stop with the last attempt's failure (never nil here,
			// every path that reaches the next attempt sets it).
			return lastErr
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			// A transport error never replaces a DeviceError: an earlier attempt that got an HTTP
			// answer proves the device was reachable, and callers read that from the error type.
			var answered *shelly.DeviceError
			if !errors.As(lastErr, &answered) {
				lastErr = err
			}
			continue
		}
		defer func() {
			if err := resp.Body.Close(); err != nil {
				// Log error if possible but continue
				_ = err
			}
		}()

		if resp.StatusCode == http.StatusUnauthorized {
			return shelly.ErrAuthRequired
		}

		if resp.StatusCode != http.StatusOK {
			lastErr = &shelly.DeviceError{
				IP:         c.ip,
				Generation: c.generation,
				Operation:  "GET " + url,
				StatusCode: resp.StatusCode,
			}
			continue
		}

		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			// A body that stalls until the deadline does not undo an earlier HTTP answer.
			var answered *shelly.DeviceError
			if shelly.IsUnanswered(err) && errors.As(lastErr, &answered) {
				return lastErr
			}
			return &shelly.DeviceError{
				IP:         c.ip,
				Generation: c.generation,
				Operation:  "GET " + url,
				Err:        err,
			}
		}

		return nil
	}

	return lastErr
}

func (c *Client) postForm(ctx context.Context, endpoint string, params map[string]interface{}) error {
	// Convert params to URL-encoded form data
	formData := make(url.Values)
	for key, value := range params {
		switch v := value.(type) {
		case string:
			formData.Set(key, v)
		case bool:
			formData.Set(key, fmt.Sprintf("%t", v))
		case int:
			formData.Set(key, fmt.Sprintf("%d", v))
		case float64:
			formData.Set(key, fmt.Sprintf("%g", v))
		case []string:
			// A list goes out as one comma-separated parameter, the form schedule_rules takes.
			formData.Set(key, strings.Join(v, ","))
		case []interface{}:
			// The same list as decoded JSON.
			items := make([]string, len(v))
			for i, item := range v {
				items[i] = fmt.Sprint(item)
			}
			formData.Set(key, strings.Join(items, ","))
		default:
			formData.Set(key, fmt.Sprintf("%v", v))
		}
	}
	return c.postValues(ctx, endpoint, formData)
}

// postValues posts an already built form. A key that holds several values goes out once per value,
// which postForm's map cannot express.
func (c *Client) postValues(ctx context.Context, endpoint string, formData url.Values) error {
	return c.postValuesRetrying(ctx, c.config.retryAttempts, endpoint, formData)
}

// postValuesRetrying is postValues that sends again up to retries times.
func (c *Client) postValuesRetrying(ctx context.Context, retries int, endpoint string, formData url.Values) error {
	// Retry logic
	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		if attempt > 0 && !shelly.SleepContext(ctx, c.config.retryDelay) {
			return lastErr
		}

		req, err := http.NewRequestWithContext(ctx, "POST", endpoint, strings.NewReader(encodeForm(formData)))
		if err != nil {
			return err
		}

		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("User-Agent", c.config.userAgent)

		// Add authentication if configured
		if c.config.username != "" && c.config.password != "" {
			req.SetBasicAuth(c.config.username, c.config.password)
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			// A transport error never replaces a DeviceError, as in getJSON.
			var answered *shelly.DeviceError
			if !errors.As(lastErr, &answered) {
				lastErr = err
			}
			continue
		}
		defer func() {
			if err := resp.Body.Close(); err != nil {
				// Log error if possible but continue
				_ = err
			}
		}()

		if resp.StatusCode == http.StatusUnauthorized {
			return shelly.ErrAuthRequired
		}

		if resp.StatusCode != http.StatusOK {
			lastErr = &shelly.DeviceError{
				IP:         c.ip,
				Generation: c.generation,
				Operation:  "POST " + endpoint,
				StatusCode: resp.StatusCode,
			}
			continue
		}

		// Gen1 devices typically return a simple JSON response for POST
		var result map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			// Some endpoints return plain text, that's OK
			return nil
		}

		// Check for error in response
		if errMsg, ok := result["error"].(string); ok && errMsg != "" {
			return &shelly.DeviceError{
				IP:         c.ip,
				Generation: c.generation,
				Operation:  "POST " + endpoint,
				Message:    errMsg,
			}
		}

		return nil
	}

	return lastErr
}

// GetRelayStatus gets specific relay status
func (c *Client) GetRelayStatus(ctx context.Context, channel int) (map[string]interface{}, error) {
	url := fmt.Sprintf("http://%s/relay/%d", c.ip, channel)
	var result map[string]interface{}
	if err := c.getJSON(ctx, url, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// SetMeterResetCounters resets energy counters for devices with metering
func (c *Client) SetMeterResetCounters(ctx context.Context, channel int) error {
	url := fmt.Sprintf("http://%s/meter/%d/reset", c.ip, channel)
	return c.postForm(ctx, url, nil)
}

// GetWiFiNetworks scans for available WiFi networks
func (c *Client) GetWiFiNetworks(ctx context.Context) ([]interface{}, error) {
	url := fmt.Sprintf("http://%s/wifiscan", c.ip)
	var result map[string]interface{}
	if err := c.getJSON(ctx, url, &result); err != nil {
		return nil, err
	}
	if wifiList, ok := result["wifilist"].([]interface{}); ok {
		return wifiList, nil
	}
	return nil, nil
}

// SetWiFiConfig configures WiFi settings
func (c *Client) SetWiFiConfig(ctx context.Context, config map[string]interface{}) error {
	url := fmt.Sprintf("http://%s/settings/sta", c.ip)
	return c.postForm(ctx, url, config)
}

// SetAPConfig configures the access point: POST /settings/ap takes enabled and key only, because
// the device does not let its access point SSID be changed.
func (c *Client) SetAPConfig(ctx context.Context, config map[string]interface{}) error {
	url := fmt.Sprintf("http://%s/settings/ap", c.ip)
	return c.postForm(ctx, url, config)
}

// SetCloudConfig configures cloud connectivity
func (c *Client) SetCloudConfig(ctx context.Context, enabled bool, server string) error {
	url := fmt.Sprintf("http://%s/settings/cloud", c.ip)
	params := map[string]interface{}{
		"enabled": enabled,
	}
	if server != "" {
		params["server"] = server
	}
	return c.postForm(ctx, url, params)
}

// SetTimezone sets the device timezone
func (c *Client) SetTimezone(ctx context.Context, timezone string) error {
	url := fmt.Sprintf("http://%s/settings", c.ip)
	params := map[string]interface{}{
		"timezone": timezone,
	}
	return c.postForm(ctx, url, params)
}

// SetLocation sets the device location coordinates
func (c *Client) SetLocation(ctx context.Context, lat, lng float64) error {
	url := fmt.Sprintf("http://%s/settings", c.ip)
	params := map[string]interface{}{
		"lat": lat,
		"lng": lng,
	}
	return c.postForm(ctx, url, params)
}

// SetDeviceName sets the device name
func (c *Client) SetDeviceName(ctx context.Context, name string) error {
	url := fmt.Sprintf("http://%s/settings", c.ip)
	params := map[string]interface{}{
		"name": name,
	}
	return c.postForm(ctx, url, params)
}

// GetSystemInfo gets extended system information
func (c *Client) GetSystemInfo(ctx context.Context) (map[string]interface{}, error) {
	url := fmt.Sprintf("http://%s/status", c.ip)
	var result map[string]interface{}
	if err := c.getJSON(ctx, url, &result); err != nil {
		return nil, err
	}
	return result, nil
}
