// Package named holds what the agent and the manager both say about a task that sets up one new device by the
// name of its network. It imports nothing of this program, so that both can use it.
package named

// TaskType is the type of such a task.
const TaskType = "provision_named_device"

// An agent registers CapabilityReportsDevice when it reports what a new device says it is before it writes
// anything to it. The manager gives a named task to no other agent.
const CapabilityReportsDevice = "report-device-first"

// NotKnownMessage is what the page says about a task whose end nobody saw.
const NotKnownMessage = "The Wi-Fi settings may have reached the device. Look for the device on your network first. " +
	"Only if it is not there, set it up again."

// NotKnownResult is the result of a task when the Wi-Fi settings may have reached the device and nothing says
// how that ended.
func NotKnownResult() map[string]interface{} {
	return map[string]interface{}{"not_known": true, "message": NotKnownMessage}
}
