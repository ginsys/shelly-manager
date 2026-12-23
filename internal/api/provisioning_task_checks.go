package api

import (
	"strings"
	"unicode/utf8"

	"github.com/ginsys/shelly-manager/internal/provisioning"
	"github.com/ginsys/shelly-manager/internal/redact"
)

// taskRefusal says why a task may not be created, or returns "". Both routes that create a task use it.
// It trims the device's network name in config.
func taskRefusal(taskType, targetSSID string, config map[string]interface{}) string {
	for key, value := range config {
		if redact.IsKey(key) && value == redact.Placeholder {
			return "A password of the task must not be " + redact.Placeholder + ", the text that hides a removed one"
		}
	}
	switch taskType {
	case "provision_device", "discover_devices":
		return ""
	case provisioning.TaskNamedDevice:
	default:
		return "Unknown task type: use provision_device, discover_devices or " + provisioning.TaskNamedDevice
	}

	device, _ := config[provisioning.TaskDeviceSSID].(string)
	device = strings.TrimSpace(device)
	if device == "" || len(device) > 32 {
		return "The device's network name must be 1 to 32 bytes long"
	}
	config[provisioning.TaskDeviceSSID] = device
	if targetSSID == "" || len(targetSSID) > 32 {
		return "The Wi-Fi network name must be 1 to 32 bytes long"
	}
	if value, present := config["password"]; present {
		password, isText := value.(string)
		length := utf8.RuneCountInString(password)
		if !isText || (password != "" && (length < 8 || length > 63)) {
			return "The Wi-Fi password must be 8 to 63 characters long, or empty for an open network"
		}
	}
	return ""
}
