package api

import (
	"strings"
	"unicode/utf8"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/provisioning"
	"github.com/ginsys/shelly-manager/internal/redact"
)

// taskRefusal says why a task may not be created, or returns "". Both routes that create a task use it.
// It trims the device's network name in config.
func taskRefusal(taskType, targetSSID string, config map[string]interface{}) string {
	// Only the agent's report says what a device is.
	delete(config, database.TaskDeviceReport)
	for key, value := range config {
		if redact.IsKey(key) && value == redact.Placeholder {
			return "A password of the task must not be " + redact.Placeholder + ", the text that hides a removed one"
		}
	}
	if refusal := loginRefusal(config); refusal != "" {
		return refusal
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

// loginRefusal refuses a login the agent would drop for its type, or would send empty. Either leaves the
// device open. No text repeats a value that was sent.
func loginRefusal(config map[string]interface{}) string {
	enable, present := config["enable_auth"]
	if _, isBool := enable.(bool); present && !isBool {
		return "enable_auth must be true or false"
	}
	for _, key := range []string{"auth_user", "auth_password"} {
		value, present := config[key]
		text, isText := value.(string)
		if present && !isText {
			return key + " must be text"
		}
		if enable == true && text == "" {
			return "A login needs both auth_user and auth_password"
		}
	}
	return ""
}
