package named

import "time"

// An agent registers CapabilitySession when it can look for new devices for a session. The manager gives session
// work to no other agent.
const CapabilitySession = "provisioning-session"

// RunLimit is the longest one setup of a device may take.
const RunLimit = 5 * time.Minute

// DeviceSSIDKey is the config key of a task for the network name of the device it sets up.
const DeviceSSIDKey = "device_ssid"

// SessionWork is what the answer to a poll tells the agent of a running session.
type SessionWork struct {
	// Scan asks for one look for new devices. WiFi is the network the session puts them on.
	Scan bool   `json:"scan"`
	WiFi string `json:"wifi,omitempty"`
	// PollAfterSeconds is how soon the agent asks again.
	PollAfterSeconds int `json:"poll_after_seconds"`
}

// ScannedDevice is a new device a scan saw: its network name and the model the name stands for.
type ScannedDevice struct {
	Network string `json:"network"`
	Model   string `json:"model"`
}

// ScanReport is what one scan of a session saw, or why it failed.
type ScanReport struct {
	Devices  []ScannedDevice `json:"devices,omitempty"`
	WiFiSeen bool            `json:"wifi_seen"`
	Failure  string          `json:"failure,omitempty"`
}
