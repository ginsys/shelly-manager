//go:build linux

package provisioning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// LinuxNetworkInterface implements NetworkInterface for Linux systems using NetworkManager. It steers one
// Wi-Fi card, the one it is given by name, and changes no profile it did not add itself.
type LinuxNetworkInterface struct {
	logger *logging.Logger
	card   string
	// profileUUID is the profile this run added and has not deleted yet.
	profileUUID string
	// rescanRefusal is what nmcli wrote when it refused the last rescan, unless that is rescanTooSoon.
	rescanRefusal string
}

// rescanTooSoon is nmcli's refusal of a rescan right after another one: the list is then a recent one.
const rescanTooSoon = "Scanning not allowed immediately following previous scan"

// RescanRefusal says why the last scan could not ask for a new list, or returns "".
func (ni *LinuxNetworkInterface) RescanRefusal() string { return ni.rescanRefusal }

// nmcliCommand builds an nmcli command that runs in the C.UTF-8 locale. nmcli translates its states and
// messages, and this file compares them in English. Plain C would also print every non-ASCII character of
// a profile or network name as "?", so the locale keeps UTF-8. Every nmcli call of the file goes through it.
func nmcliCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "nmcli", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C.UTF-8")
	return cmd
}

// ownProcessGroup keeps a Ctrl-C at the terminal, which signals the whole foreground process group, from
// ending cmd. Its context still ends it.
func ownProcessGroup(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

// NewLinuxNetworkInterface creates a new Linux network interface manager
func NewLinuxNetworkInterface(logger *logging.Logger, card string) *LinuxNetworkInterface {
	return &LinuxNetworkInterface{
		logger: logger,
		card:   card,
	}
}

// GetInterfaceInfo returns information about the Linux network interface
func (ni *LinuxNetworkInterface) GetInterfaceInfo() NetworkInterfaceInfo {
	// A hung nmcli ends in the "error" state, never in a status command that waits for ever.
	ctx, cancel := context.WithTimeout(context.Background(), interfaceInfoTimeout)
	defer cancel()
	return ni.interfaceInfo(ctx)
}

// interfaceInfoTimeout bounds the nmcli state read of GetInterfaceInfo. A variable so a test can shorten it.
var interfaceInfoTimeout = 10 * time.Second

// interfaceInfo reads the NetworkManager state of the named card with nmcli.
func (ni *LinuxNetworkInterface) interfaceInfo(ctx context.Context) NetworkInterfaceInfo {
	info := NetworkInterfaceInfo{
		Name:         ni.card,
		Type:         "wireless",
		Tooling:      "nmcli (NetworkManager)",
		Capabilities: []string{"scan", "connect", "disconnect", "monitor"},
		Status:       cardNotFound,
	}
	if ni.card == "" {
		info.Status, info.Capabilities = cardNotNamed, []string{"none"}
		return info
	}

	cmd := nmcliCommand(ctx, "-t", "-f", "DEVICE,TYPE,STATE", "device", "status")
	output, err := cmd.Output()
	if err != nil {
		ni.logger.WithFields(map[string]any{
			"component": "network_interface",
			"error":     err.Error(),
		}).Warn("Failed to get network device information")
		info.Status = "error"
		return info
	}

	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) < 3 || fields[0] != ni.card {
			continue
		}
		info.Status = cardNotWiFi
		if fields[1] == "wifi" {
			info.Status = fields[2] // NetworkManager's own state, passed through
		}
		break
	}

	if info.Status == cardNotFound || info.Status == cardNotWiFi {
		info.Capabilities = []string{"none"}
	}

	return info
}

// sayStopped replaces an error that a stop of the run caused: the stop ends nmcli, and "signal: killed"
// reads like a failure of the network or the device. A deadline keeps its error.
func sayStopped(ctx context.Context, err *error) {
	if *err != nil && errors.Is(ctx.Err(), context.Canceled) {
		*err = fmt.Errorf("the run was stopped: %w", context.Canceled)
	}
}

// GetAvailableNetworks scans for available WiFi networks using nmcli
func (ni *LinuxNetworkInterface) GetAvailableNetworks(ctx context.Context) (networks []WiFiNetwork, err error) {
	defer sayStopped(ctx, &err)
	ni.logger.WithFields(map[string]any{
		"component": "network_interface",
		"platform":  "linux",
	}).Debug("Scanning for available WiFi networks")

	// A device that cannot scan is an error, not an empty list, and is not asked to rescan.
	info := ni.interfaceInfo(ctx)
	ni.logger.WithFields(map[string]any{
		"component": "network_interface",
		"device":    info.Name,
		"state":     info.Status,
	}).Debug("NetworkManager device state")
	if problem := info.Problem(); problem != "" {
		return nil, errors.New(problem)
	}

	// Request a fresh scan
	scanCmd := nmcliCommand(ctx, "device", "wifi", "rescan", "ifname", ni.card)
	scanOutput, scanErr := scanCmd.CombinedOutput()
	ni.rescanRefusal = ""
	if scanErr != nil && !strings.Contains(string(scanOutput), rescanTooSoon) {
		// With no output, the error is all there is to say.
		ni.rescanRefusal = "the Wi-Fi card did not rescan: " + cmp.Or(strings.TrimSpace(string(scanOutput)), scanErr.Error())
	}
	if scanErr != nil {
		ni.logger.WithFields(map[string]any{
			"component":   "network_interface",
			"command":     "nmcli device wifi rescan",
			"error":       scanErr.Error(),
			"output":      string(scanOutput),
			"exit_status": scanCmd.ProcessState.ExitCode(),
		}).Warn("Failed to trigger WiFi rescan - detailed error info")
	} else {
		ni.logger.WithFields(map[string]any{
			"component": "network_interface",
			"command":   "nmcli device wifi rescan",
			"output":    string(scanOutput),
		}).Debug("WiFi rescan command completed successfully")
	}

	// Wait a moment for scan to complete
	time.Sleep(2 * time.Second)

	// Get the list of networks
	cmd := nmcliCommand(ctx, "-t", "-f", "SSID,SECURITY,SIGNAL,CHAN,FREQ", "device", "wifi", "list", "ifname", ni.card)
	// Only stdout is the list: what nmcli warns about goes to stderr, and a warning can look like a network.
	output, err := cmd.Output()
	ni.logger.WithFields(map[string]any{
		"component":    "network_interface",
		"command":      "nmcli -t -f SSID,SECURITY,SIGNAL,CHAN,FREQ device wifi list",
		"raw_output":   string(output),
		"output_lines": len(strings.Split(string(output), "\n")),
		"error":        err,
	}).Debug("WiFi network list command output")

	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			output = append(output, exit.Stderr...)
		}
		return nil, fmt.Errorf("failed to list WiFi networks: %w (output: %s)", err, string(output))
	}

	networks, parseErr := ni.parseNetworkList(string(output))
	ni.logger.WithFields(map[string]any{
		"component":       "network_interface",
		"raw_output_len":  len(output),
		"networks_parsed": len(networks),
		"parse_error":     parseErr,
	}).Debug("Network parsing completed")

	return networks, parseErr
}

// parseNetworkList parses nmcli output into WiFiNetwork structs
func (ni *LinuxNetworkInterface) parseNetworkList(output string) ([]WiFiNetwork, error) {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	networks := make([]WiFiNetwork, 0, len(lines))
	seen := make(map[string]bool)

	ni.logger.WithFields(map[string]any{
		"component":  "network_interface",
		"raw_output": output,
		"line_count": len(lines),
	}).Debug("Starting network list parsing")

	for i, line := range lines {
		ni.logger.WithFields(map[string]any{
			"component":    "network_interface",
			"line_index":   i,
			"line_content": line,
		}).Debug("Processing network line")

		if line == "" {
			ni.logger.WithFields(map[string]any{
				"component":  "network_interface",
				"line_index": i,
			}).Debug("Skipping empty line")
			continue
		}

		parts := splitTerse(line)
		ni.logger.WithFields(map[string]any{
			"component":   "network_interface",
			"line_index":  i,
			"parts_count": len(parts),
			"parts":       parts,
		}).Debug("Line split into parts")

		if len(parts) < 5 {
			ni.logger.WithFields(map[string]any{
				"component":   "network_interface",
				"line_index":  i,
				"parts_count": len(parts),
				"expected":    5,
			}).Debug("Skipping line with insufficient parts")
			continue
		}

		ssid := strings.TrimSpace(parts[0])
		ni.logger.WithFields(map[string]any{
			"component":    "network_interface",
			"line_index":   i,
			"ssid":         ssid,
			"already_seen": seen[ssid],
		}).Debug("Processing SSID")

		if ssid == "" || seen[ssid] {
			ni.logger.WithFields(map[string]any{
				"component":  "network_interface",
				"line_index": i,
				"ssid":       ssid,
				"reason": func() string {
					if ssid == "" {
						return "empty_ssid"
					}
					return "duplicate_ssid"
				}(),
			}).Debug("Skipping SSID")
			continue // Skip empty SSIDs or duplicates
		}
		seen[ssid] = true

		security := strings.TrimSpace(parts[1])
		signalStr := strings.TrimSpace(parts[2])
		channelStr := strings.TrimSpace(parts[3])
		freqStr := strings.TrimSpace(parts[4])

		signal, _ := strconv.Atoi(signalStr)
		channel, _ := strconv.Atoi(channelStr)
		frequency, _ := strconv.Atoi(freqStr)

		network := WiFiNetwork{
			SSID:      ssid,
			Security:  security,
			Signal:    signal,
			Channel:   channel,
			Frequency: frequency,
		}

		networks = append(networks, network)
	}

	ni.logger.WithFields(map[string]any{
		"component":      "network_interface",
		"networks_found": len(networks),
	}).Debug("WiFi network scan completed")

	return networks, nil
}

// splitTerse splits a line of `nmcli -t`, where a colon or a backslash inside a value has a backslash before it.
func splitTerse(line string) []string {
	var parts []string
	var part strings.Builder
	escaped := false
	for _, r := range line {
		switch {
		case escaped:
			part.WriteRune(r)
			escaped = false
		case r == '\\':
			escaped = true
		case r == ':':
			parts = append(parts, part.String())
			part.Reset()
		default:
			part.WriteRune(r)
		}
	}
	return append(parts, part.String())
}

// ownProfileName is the name of the one profile this interface adds and deletes.
func (ni *LinuxNetworkInterface) ownProfileName() string {
	return "shelly-provisioner-" + ni.card
}

// uuidPattern finds the UUID that "nmcli connection add" prints. Only its shape is read, not the sentence.
var uuidPattern = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

// ConnectToNetwork joins the open network of a device on the named card, through a profile of its own.
// The profile is never saved to disk, never the default route and never a source of DNS servers.
func (ni *LinuxNetworkInterface) ConnectToNetwork(ctx context.Context, ssid string) (err error) {
	ni.logger.WithFields(map[string]any{
		"component": "network_interface",
		"device":    ni.card,
		"ssid":      ssid,
	}).Info("Connecting to WiFi network")

	defer sayStopped(ctx, &err)
	if problem := ni.interfaceInfo(ctx).Problem(); problem != "" {
		return errors.New(problem)
	}
	// A run that was killed leaves its profile behind.
	if leftoverErr := ni.DisconnectFromNetwork(ctx); leftoverErr != nil {
		return leftoverErr
	}
	defer func() {
		if err != nil {
			// DisconnectFromNetwork logs its own failure; the connect error is the one to return.
			_ = ni.DisconnectFromNetwork(context.WithoutCancel(ctx))
		}
	}()

	// A stop signal must not end nmcli here: NetworkManager can still finish an add whose nmcli was killed,
	// after the cleanup has looked for it. The deferred cleanup removes the profile once the add is done.
	addCtx, cancelAdd := context.WithTimeout(context.WithoutCancel(ctx), profileCleanupTimeout)
	defer cancelAdd()
	output, err := ownProcessGroup(nmcliCommand(addCtx, "connection", "add", "save", "no", "type", "wifi",
		"ifname", ni.card, "con-name", ni.ownProfileName(), "ssid", ssid, "autoconnect", "no",
		"connection.stable-id", ownStableID,
		"ipv4.never-default", "yes", "ipv4.ignore-auto-routes", "yes", "ipv4.ignore-auto-dns", "yes",
		"ipv4.route-metric", "20000", "ipv6.method", "disabled")).CombinedOutput()
	if err != nil {
		return fmt.Errorf("failed to add a profile for network %s: %w (%s)", ssid, err, strings.TrimSpace(string(output)))
	}
	ni.profileUUID = uuidPattern.FindString(string(output))
	if ni.profileUUID == "" {
		return fmt.Errorf("nmcli added a profile for network %s and printed no UUID", ssid)
	}

	// "connection up" returns once the card has its address, so nothing polls afterwards.
	output, err = nmcliCommand(ctx, "connection", "up", "uuid", ni.profileUUID, "ifname", ni.card).CombinedOutput()
	if err != nil {
		return fmt.Errorf("failed to connect to network %s: %w (%s)", ssid, err, strings.TrimSpace(string(output)))
	}

	ni.logger.WithFields(map[string]any{
		"component": "network_interface",
		"ssid":      ssid,
	}).Info("Successfully connected to WiFi network")

	return nil
}

// profileCleanupTimeout bounds the add and the removal of the own profile, which a stop signal does not end.
const profileCleanupTimeout = 30 * time.Second

// ownStableID is the connection.stable-id of the own profile, one of the marks a left-over is known by.
const ownStableID = "shelly-provisioner"

// DisconnectFromNetwork deletes the profile this interface added. With none in hand it deletes what a
// killed run left: a profile with the own name, bound to the named card and with the own stable id.
// An owner's profile that only shares the name is kept.
func (ni *LinuxNetworkInterface) DisconnectFromNetwork(ctx context.Context) error {
	if ni.card == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, profileCleanupTimeout)
	defer cancel()

	if uuid := ni.profileUUID; uuid != "" {
		// Forgotten before the delete: when that fails, the next call finds the profile by its name.
		ni.profileUUID = ""
		return ni.deleteProfile(ctx, uuid)
	}

	output, err := nmcliCommand(ctx, "-t", "-f", "NAME,UUID", "connection", "show").Output()
	if err != nil {
		return fmt.Errorf("failed to list NetworkManager profiles: %w", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		name, uuid, _ := strings.Cut(line, ":")
		if name != ni.ownProfileName() {
			continue
		}
		own, err := ni.hasOwnMarks(ctx, uuid)
		if err != nil {
			return err
		}
		if !own {
			continue
		}
		if err := ni.deleteProfile(ctx, uuid); err != nil {
			return err
		}
	}
	return nil
}

// hasOwnMarks reports whether a profile is bound to the named card and carries the own stable id.
func (ni *LinuxNetworkInterface) hasOwnMarks(ctx context.Context, uuid string) (bool, error) {
	for _, mark := range [][2]string{{"connection.interface-name", ni.card}, {"connection.stable-id", ownStableID}} {
		output, err := nmcliCommand(ctx, "-g", mark[0], "connection", "show", "uuid", uuid).Output()
		if err != nil {
			return false, fmt.Errorf("failed to read %s of profile %s: %w", mark[0], uuid, err)
		}
		if strings.TrimSpace(string(output)) != mark[1] {
			return false, nil
		}
	}
	return true, nil
}

func (ni *LinuxNetworkInterface) deleteProfile(ctx context.Context, uuid string) error {
	output, err := ownProcessGroup(nmcliCommand(ctx, "connection", "delete", "uuid", uuid)).CombinedOutput()
	if err != nil {
		ni.logger.WithFields(map[string]any{
			"component": "network_interface",
			"error":     err.Error(),
			"output":    string(output),
			"remove":    "nmcli connection delete uuid " + uuid,
		}).Error("Failed to delete the provisioning profile")
		return fmt.Errorf("failed to delete profile %s: %w", uuid, err)
	}
	return nil
}

// CreateNetworkInterface creates a platform-specific network interface
func CreateNetworkInterface(logger *logging.Logger, card string) NetworkInterface {
	return NewLinuxNetworkInterface(logger, card)
}
