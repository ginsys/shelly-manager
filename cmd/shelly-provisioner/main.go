package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/ginsys/shelly-manager/internal/agentkey"
	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/provisioning"
	"github.com/ginsys/shelly-manager/internal/provisioning/named"
	"github.com/ginsys/shelly-manager/internal/security/secrets"
	"github.com/ginsys/shelly-manager/internal/version"
)

// Global variables
var (
	provisioningManager *provisioning.ProvisioningManager
	shellyProvisioner   *provisioning.ShellyProvisioner
	netInterface        provisioning.NetworkInterface
	apiClient           *provisioning.APIClient
	cfg                 *config.Config
	logger              *logging.Logger
	configFile          string
	apiURL              string
	apiKey              string
	// agentID is set once in initApp: the id the key derives, or a pid-based one for an agent with no seed.
	agentID string
	// agentKey is the agent's signing key, nil when no seed is set.
	agentKey *agentkey.Key
)

// pendingRetry is how often an agent whose key waits for the operator asks again, whatever provision_interval says.
const pendingRetry = 30 * time.Second

// noInit marks a command that runs without loading the config: it prints one value and nothing else.
const noInit = "noinit"

// Root command
var rootCmd = &cobra.Command{
	Use:     "shelly-provisioner",
	Version: version.Version, // adds --version, which cobra answers before any config is loaded
	Short:   "Shelly device provisioning agent",
	Long: `A specialized provisioning agent for discovering and configuring 
Shelly smart home devices in AP mode and connecting them to WiFi networks.

This agent is designed to run on systems with WiFi interfaces and can
operate as a standalone tool or as an agent connected to the main
shelly-manager API server.`,
}

// needCard refuses a command that would steer a Wi-Fi card when none is named.
func needCard(*cobra.Command, []string) error {
	return provisioning.RequireCard(cfg.Network.Interface)
}

// Agent command - run as a service connected to main API
var agentCmd = &cobra.Command{
	Use:     "agent",
	PreRunE: needCard,
	Short:   "Run as provisioning agent connected to main API",
	Long: `Run as a provisioning agent that connects to the main shelly-manager
API server and polls for provisioning tasks. This mode is intended for
deployment on WiFi-capable hosts that can manage device provisioning
while the main API server runs in a container environment.`,
	Run: func(cmd *cobra.Command, args []string) {
		runAgent()
	},
}

// Scan AP command - scan for devices in AP mode
var scanAPCmd = &cobra.Command{
	Use:     "scan-ap",
	PreRunE: needCard,
	Short:   "Scan for Shelly devices in AP mode",
	Long: `Scan for unprovisioned Shelly devices broadcasting WiFi networks
in AP mode. This command identifies devices that need provisioning.`,
	Run: func(cmd *cobra.Command, args []string) {
		scanForAPDevices()
	},
}

// Provision command - provision specific devices
var provisionCmd = &cobra.Command{
	Use:     "provision <ssid> [password]",
	PreRunE: needCard,
	Short:   "Provision discovered devices to join WiFi network",
	Long: `Provision unprovisioned Shelly devices to join a specific WiFi network.
Devices must be in AP mode and accessible via WiFi interface.`,
	Args: cobra.RangeArgs(1, 2),
	Run: func(cmd *cobra.Command, args []string) {
		targetSSID := args[0]
		targetPassword := ""
		if len(args) > 1 {
			targetPassword = args[1]
		}
		provisionDevices(cmd, targetSSID, targetPassword)
	},
}

// Status command - check agent health and connectivity
var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Check agent status and connectivity",
	Long: `Check the provisioning agent status, including network interface
availability, API server connectivity (if configured), and system health.`,
	Run: func(cmd *cobra.Command, args []string) {
		checkStatus()
	},
}

// Seed command - make a new agent seed
var seedCmd = &cobra.Command{
	Use:         "seed",
	Short:       "Print a new agent seed (a secret: put it in the secret store, never in a log)",
	Annotations: map[string]string{noInit: "1"},
	Run: func(cmd *cobra.Command, args []string) {
		seed, err := agentkey.NewSeed()
		if err != nil {
			log.Fatalf("Failed to make a seed: %v", err)
		}
		fmt.Println(seed)
	},
}

// Fingerprint command - print the fingerprint a seed makes
var fingerprintCmd = &cobra.Command{
	Use:         "fingerprint",
	Short:       "Print the fingerprint of the agent seed, for the operator to compare",
	Annotations: map[string]string{noInit: "1"},
	Run: func(cmd *cobra.Command, args []string) {
		// The seed is found where the agent finds it: the config file, then the variable or its _FILE form. No other
		// secret is read, so another secret's unreadable file does not stop a command that needs the seed alone.
		// With no config file anywhere (and none named with --config) the environment alone holds it.
		fileSeed := ""
		loaded, err := config.LoadWithName(configFile, "shelly-provisioner")
		var notFound viper.ConfigFileNotFoundError
		switch {
		case err == nil:
			fileSeed = loaded.Provisioning.AgentSeed
		case configFile == "" && errors.As(err, &notFound):
		default:
			log.Fatal("Failed to load config: ", err)
		}
		seed, err := secrets.OverrideIfPresent(fileSeed, "SHELLY_PROVISIONING_AGENT_SEED")
		if err != nil {
			log.Fatalf("Failed to read secrets: %v", err)
		}
		key, err := keyFromSeed(seed)
		if err != nil {
			log.Fatal(err)
		}
		if key == nil {
			log.Fatal("No seed: set provisioning.agent_seed, SHELLY_PROVISIONING_AGENT_SEED or SHELLY_PROVISIONING_AGENT_SEED_FILE (shelly-provisioner seed makes one)")
		}
		fmt.Println(key.Readable())
	},
}

// keyFromSeed makes the agent's key, or returns nil for no seed. A malformed seed is an error that names the
// setting and never carries the value.
func keyFromSeed(seed string) (*agentkey.Key, error) {
	if seed == "" {
		return nil, nil
	}
	key, err := agentkey.FromSeed(seed)
	if err != nil {
		return nil, fmt.Errorf("invalid provisioning.agent_seed (SHELLY_PROVISIONING_AGENT_SEED): %w", err)
	}
	return key, nil
}

// nextPollDelay is how long the agent waits after an attempt: 30 seconds for a key that waits for the operator,
// the poll interval after anything else (a rejection, an error, a poll).
func nextPollDelay(err error, pollInterval time.Duration) time.Duration {
	var notEnrolled *provisioning.NotEnrolledError
	if errors.As(err, &notEnrolled) && notEnrolled.Status == "pending" {
		return pendingRetry
	}
	return pollInterval
}

// sessionPollDelay shortens the wait while a session runs, as the manager asked.
func sessionPollDelay(delay time.Duration, work *named.SessionWork) time.Duration {
	if work == nil || work.PollAfterSeconds <= 0 {
		return delay
	}
	return min(delay, time.Duration(work.PollAfterSeconds)*time.Second)
}

// scanForSession looks once for new devices and tells the manager, also when the look failed.
func scanForSession(ctx context.Context, wifi string) error {
	var report named.ScanReport
	// A card tool that hangs may not hold the agent: another takes over from one that is silent for twice this.
	scanCtx, cancel := context.WithTimeout(ctx, named.RunLimit)
	defer cancel()
	devices, seen, err := shellyProvisioner.ScanSession(scanCtx, wifi)
	if err != nil {
		report.Failure = err.Error()
	}
	report.WiFiSeen = seen
	for _, device := range devices {
		report.Devices = append(report.Devices, named.ScannedDevice{Network: device.SSID, Model: device.Model})
	}
	return apiClient.ReportScan(report)
}

// isNotEnrolled is an answer of the enrolment, which the client already logged: not a failure to warn about.
func isNotEnrolled(err error) bool {
	var notEnrolled *provisioning.NotEnrolledError
	return errors.As(err, &notEnrolled)
}

// logCardProblem logs why the named card cannot be used. The agent runs on: the card can come back.
func logCardProblem() {
	if problem := netInterface.GetInterfaceInfo().Problem(); problem != "" {
		logger.WithFields(map[string]any{
			"problem":   problem,
			"component": "agent",
		}).Warn("The Wi-Fi card cannot be used")
	}
}

// runAgent runs the provisioning agent service
func runAgent() {
	if apiURL == "" {
		log.Fatal("API URL required for agent mode. Use --api-url flag or set via config.")
	}

	logger.WithFields(map[string]any{
		"api_url":   apiURL,
		"component": "agent",
	}).Info("Starting provisioning agent")

	fmt.Printf("Starting provisioning agent...\n")
	fmt.Printf("API Server: %s\n", apiURL)
	fmt.Printf("Agent ID: %s\n", agentID)

	// Set up signal handling for graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		<-sigCh
		logger.WithFields(map[string]any{
			"component": "agent",
		}).Info("Received shutdown signal, stopping agent")
		fmt.Println("\nReceived shutdown signal, stopping agent...")
		cancel()
	}()

	// Main agent loop
	pollInterval := 30 * time.Second
	if cfg.Provisioning.ProvisionInterval > 0 {
		pollInterval = time.Duration(cfg.Provisioning.ProvisionInterval) * time.Second
	}

	fmt.Printf("Agent polling every %v\n", pollInterval)
	logger.WithFields(map[string]any{
		"poll_interval": pollInterval,
		"component":     "agent",
	}).Info("Agent started successfully")

	logCardProblem()

	// A run that was killed may have left its profile on the card.
	if err := netInterface.DisconnectFromNetwork(ctx); err != nil {
		logger.WithFields(map[string]any{
			"error":     err.Error(),
			"component": "agent",
		}).Warn("Failed to remove a left-over provisioning profile")
	}

	// Initial registration attempt
	err := registerWithAPI()
	if err != nil && !isNotEnrolled(err) {
		logger.WithFields(map[string]any{
			"error":     err.Error(),
			"component": "agent",
		}).Warn("Failed to register with API server")
		fmt.Printf("Warning: Failed to register with API server: %v\n", err)
	}

	// One timer, not a ticker: the wait after an attempt depends on its answer (nextPollDelay).
	timer := time.NewTimer(nextPollDelay(err, pollInterval))
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			logger.WithFields(map[string]any{
				"component": "agent",
			}).Info("Agent shutdown complete")
			fmt.Println("Agent shutdown complete")
			return
		case <-timer.C:
			err = pollForTasks(ctx)
			if err != nil && !isNotEnrolled(err) {
				logger.WithFields(map[string]any{
					"error":     err.Error(),
					"component": "agent",
				}).Warn("Failed to poll for tasks")
			}
			timer.Reset(sessionPollDelay(nextPollDelay(err, pollInterval), apiClient.SessionWork()))
		}
	}
}

// scanForAPDevices scans for devices in AP mode
func scanForAPDevices() {
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, 60*time.Second)
	defer cancel()

	fmt.Println("Scanning for Shelly devices in AP mode...")
	logger.WithFields(map[string]any{
		"component": "scan",
	}).Info("Starting AP mode device scan")

	devices, err := shellyProvisioner.DiscoverUnprovisionedDevices(ctx)
	if err != nil {
		logger.WithFields(map[string]any{
			"error":     err.Error(),
			"component": "scan",
		}).Error("Failed to scan for AP devices")
		fmt.Printf("Error: Failed to scan for devices: %v\n", err)
		return
	}

	if len(devices) == 0 {
		fmt.Println("No unprovisioned Shelly devices found in AP mode")
		logger.WithFields(map[string]any{
			"devices_found": 0,
			"component":     "scan",
		}).Info("Scan completed - no devices found")
		return
	}

	fmt.Printf("\nFound %d unprovisioned devices:\n", len(devices))
	fmt.Println(strings.Repeat("-", 80))

	for _, device := range devices {
		fmt.Printf("MAC: %-18s  SSID: %s\n", device.MAC, device.SSID)
		fmt.Printf("Model: %-15s  Generation: %d\n", device.Model, device.Generation)
		fmt.Printf("IP: %-15s  Signal: %d%%\n", device.IP, device.Signal)
		fmt.Printf("Discovered: %s\n", device.Discovered.Format("2006-01-02 15:04:05"))
		fmt.Println(strings.Repeat("-", 80))
	}

	logger.WithFields(map[string]any{
		"devices_found": len(devices),
		"component":     "scan",
	}).Info("Scan completed successfully")
}

// provisionDevices provisions discovered devices
func provisionDevices(cmd *cobra.Command, targetSSID, targetPassword string) {
	// A stop signal ends the run, and the run still removes its profile.
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, 10*time.Minute)
	defer cancel()

	logger.WithFields(map[string]any{
		"target_ssid": targetSSID,
		"component":   "provision",
	}).Info("Starting device provisioning")

	fmt.Printf("Searching for unprovisioned Shelly devices...\n")

	devices, err := shellyProvisioner.DiscoverUnprovisionedDevices(ctx)
	if err != nil {
		logger.WithFields(map[string]any{
			"error":     err.Error(),
			"component": "provision",
		}).Error("Failed to discover devices for provisioning")
		fmt.Printf("Error: Failed to discover devices: %v\n", err)
		return
	}

	if len(devices) == 0 {
		fmt.Println("No unprovisioned Shelly devices found")
		logger.WithFields(map[string]any{
			"devices_found": 0,
			"component":     "provision",
		}).Info("No devices found for provisioning")
		return
	}

	fmt.Printf("Found %d unprovisioned devices. Starting provisioning...\n", len(devices))

	// Get additional configuration from flags
	deviceName, _ := cmd.Flags().GetString("name")
	enableAuth, _ := cmd.Flags().GetBool("enable-auth")
	authUser, _ := cmd.Flags().GetString("auth-user")
	authPassword, _ := cmd.Flags().GetString("auth-password")
	enableCloud, _ := cmd.Flags().GetBool("enable-cloud")
	enableMQTT, _ := cmd.Flags().GetBool("enable-mqtt")
	mqttServer, _ := cmd.Flags().GetString("mqtt-server")
	timeout, _ := cmd.Flags().GetInt("timeout")

	successCount := 0
	failCount := 0

	for i, device := range devices {
		fmt.Printf("\n[%d/%d] Provisioning device: %s (%s)\n",
			i+1, len(devices), device.SSID, device.Model)

		// Create provisioning request
		request := provisioning.ProvisioningRequest{
			SSID:         targetSSID,
			Password:     targetPassword,
			DeviceName:   deviceName,
			EnableAuth:   enableAuth,
			AuthUser:     authUser,
			AuthPassword: authPassword,
			EnableCloud:  enableCloud,
			EnableMQTT:   enableMQTT,
			MQTTServer:   mqttServer,
			Timeout:      timeout,
		}

		// If no device name specified, generate one
		if request.DeviceName == "" {
			request.DeviceName = fmt.Sprintf("Shelly-%s", device.MAC[len(device.MAC)-6:])
		}

		result, err := provisioningManager.ProvisionDevice(ctx, device, request)
		if err != nil {
			logger.WithFields(map[string]any{
				"device_mac": device.MAC,
				"error":      err.Error(),
				"component":  "provision",
			}).Error("Device provisioning failed")
			fmt.Printf("❌ Provisioning failed: %v\n", err)
			if result != nil {
				fmt.Printf("   Steps completed: %d/%d\n",
					countSuccessfulSteps(result.Steps), len(result.Steps))
			}
			failCount++
			continue
		}

		message := fmt.Sprint(provisioning.SettingsSentResult(result.NotTaken)["message"])
		logger.WithFields(map[string]any{
			"device_mac":  device.MAC,
			"device_name": result.DeviceName,
			"duration":    result.Duration,
			"component":   "provision",
		}).Info(message)

		fmt.Printf("✅ %s\n", message)
		if result.NameTaken() {
			fmt.Printf("   Device Name: %s\n", result.DeviceName)
		}
		fmt.Printf("   Duration: %s\n", result.Duration.String())
		fmt.Printf("   Steps: %d/%d successful\n",
			countSuccessfulSteps(result.Steps), len(result.Steps))

		successCount++
	}

	logger.WithFields(map[string]any{
		"successful": successCount,
		"failed":     failCount,
		"total":      len(devices),
		"component":  "provision",
	}).Info("Provisioning operation completed")

	fmt.Printf("\nProvisioning Summary:\n")
	fmt.Printf("✅ Successful: %d\n", successCount)
	fmt.Printf("❌ Failed: %d\n", failCount)
	fmt.Printf("📊 Total: %d\n", len(devices))
}

// checkStatus checks agent status and connectivity
func checkStatus() {
	fmt.Println("Shelly Provisioner Status")
	fmt.Println(strings.Repeat("=", 50))

	// Check network interface availability
	if netInterface != nil {
		info := netInterface.GetInterfaceInfo()
		if problem := info.Problem(); problem != "" {
			// A device that cannot scan is not asked to: the one failure line says why.
			fmt.Printf("❌ Network Interface: %s\n", problem)
			logger.WithFields(map[string]any{
				"device":    info.Name,
				"state":     info.Status,
				"component": "status",
			}).Warn("Network interface cannot scan")
		} else {
			fmt.Printf("✅ Network Interface: %s (%s)\n", info.Name, info.Status)
			checkScanning()
		}
	} else {
		fmt.Printf("❌ Network Interface: Not available\n")
	}

	// Check API connectivity if configured
	if apiURL != "" {
		fmt.Printf("📡 API Server: %s\n", apiURL)
		if err := testAPIConnectivity(); err != nil {
			fmt.Printf("❌ API Connectivity: Failed (%v)\n", err)
			logger.WithFields(map[string]any{
				"api_url":   apiURL,
				"error":     err.Error(),
				"component": "status",
			}).Warn("API connectivity test failed")
		} else {
			fmt.Printf("✅ API Connectivity: Working\n")
		}
	} else {
		fmt.Printf("⚠️  API Server: Not configured (standalone mode)\n")
	}

	// Show configuration summary
	fmt.Printf("\nConfiguration:\n")
	fmt.Printf("  Config File: %s\n", getConfigFilePath())
	fmt.Printf("  Agent ID: %s\n", agentID)

	if cfg != nil {
		fmt.Printf("  Poll Interval: %ds\n", cfg.Provisioning.ProvisionInterval)
	}

	logger.WithFields(map[string]any{
		"component": "status",
	}).Info("Status check completed")
}

// checkScanning tests WiFi scanning. A scan that works but sees nothing is a warning, not a tick.
func checkScanning() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	networks, err := netInterface.GetAvailableNetworks(ctx)
	switch {
	case err != nil:
		fmt.Printf("❌ WiFi Scanning: Failed (%v)\n", err)
		logger.WithFields(map[string]any{
			"error":     err.Error(),
			"component": "status",
		}).Warn("WiFi scanning test failed")
	case len(networks) == 0:
		fmt.Printf("⚠️  WiFi Scanning: No networks listed (nothing in range, or the rescan was refused: see the log)\n")
	default:
		fmt.Printf("✅ WiFi Scanning: Working (%d networks found)\n", len(networks))
	}
}

// Helper functions
func countSuccessfulSteps(steps []provisioning.ProvisioningStep) int {
	count := 0
	for _, step := range steps {
		if step.Status == "success" {
			count++
		}
	}
	return count
}

func generateAgentID() string {
	hostname, _ := os.Hostname()
	return fmt.Sprintf("provisioner-%s-%d", hostname, os.Getpid())
}

func getConfigFilePath() string {
	if configFile != "" {
		return configFile
	}
	return "default (./configs/shelly-provisioner.yaml)"
}

func getActualConfigPath(configFile string) string {
	if configFile != "" {
		return configFile
	}
	// Return the expected default path
	return "./configs/shelly-provisioner.yaml"
}

// registrationDetails is what the agent tells the manager about itself when it registers.
func registrationDetails() (hostname string, capabilities []string, metadata map[string]string) {
	hostname, _ = os.Hostname()
	capabilities = []string{"wifi-provisioning", "device-discovery", "shelly-gen1", "shelly-gen2",
		named.CapabilityReportsDevice, named.CapabilitySession}
	metadata = map[string]string{
		"version":  version.Version,
		"platform": "golang",
	}
	return hostname, capabilities, metadata
}

func registerWithAPI() error {
	if apiClient == nil {
		return fmt.Errorf("API client not initialized")
	}

	return apiClient.RegisterAgent(registrationDetails())
}

func pollForTasks(ctx context.Context) error {
	if apiClient == nil {
		return fmt.Errorf("API client not initialized")
	}
	// Register first when the start-up attempt failed or the manager lost the registration (a restart).
	if err := apiClient.EnsureRegistered(registrationDetails()); err != nil {
		return err
	}
	// Results that an earlier poll could not send go first.
	if err := sendReports(); err != nil {
		return err
	}

	tasks, err := apiClient.PollTasks()
	if err != nil {
		return err
	}

	if len(tasks) == 0 {
		if work := apiClient.SessionWork(); work != nil && work.Scan {
			return scanForSession(ctx, work.WiFi)
		}
		return nil // No tasks available
	}

	logger.WithFields(map[string]any{
		"task_count": len(tasks),
		"component":  "agent",
	}).Info("Received provisioning tasks from API server")

	// Every task runs, also when a result cannot be sent: a claimed task is not handed out again. The run of a
	// task that was started again replaces the result that is held for it.
	for _, task := range tasks {
		if outcome, err := processTask(ctx, task); err != nil {
			logger.WithFields(map[string]any{
				"task_id":   task.ID,
				"task_type": task.Type,
				"error":     err.Error(),
				"component": "agent",
			}).Error("Failed to process task")

			unsent[task.ID] = report{status: "failed", result: outcome, failure: err.Error()}
		} else {
			logger.WithFields(map[string]any{
				"task_id":   task.ID,
				"task_type": task.Type,
				"component": "agent",
			}).Info("Task completed successfully")

			// A provisioning run says what it could not check.
			unsent[task.ID] = report{status: "completed", result: outcome}
		}
		_ = sendReport(task.ID) // one that waits is held and logged
	}

	return nil
}

func testAPIConnectivity() error {
	if apiClient == nil {
		return fmt.Errorf("API client not initialized")
	}

	return apiClient.TestConnectivity()
}

// processTask processes a single provisioning task from the API server and returns what to report as its
// result, nil for a task that reports none.
func processTask(ctx context.Context, task *provisioning.ProvisioningTask) (map[string]interface{}, error) {
	logger.WithFields(map[string]any{
		"task_id":     task.ID,
		"task_type":   task.Type,
		"device_mac":  task.DeviceMAC,
		"target_ssid": task.TargetSSID,
		"component":   "agent",
	}).Info("Processing provisioning task")

	switch task.Type {
	case "provision_device", provisioning.TaskNamedDevice:
		return processDeviceProvisioningTask(ctx, task)
	case "discover_devices":
		return nil, processDeviceDiscoveryTask(ctx, task)
	default:
		return nil, fmt.Errorf("unknown task type: %s", task.Type)
	}
}

// runLimit is named.RunLimit; a test shortens it.
var runLimit = named.RunLimit

// processDeviceProvisioningTask handles device provisioning tasks
func processDeviceProvisioningTask(ctx context.Context, task *provisioning.ProvisioningTask) (map[string]interface{}, error) {
	if task.TargetSSID == "" {
		return nil, fmt.Errorf("target SSID is required for provisioning task")
	}
	// A task from before the API refused this form. Read as "no login" it would leave the device open.
	if enable, present := task.Config["enable_auth"]; present {
		if _, isBool := enable.(bool); !isBool {
			return nil, errors.New("enable_auth must be true or false; nothing was sent to the device")
		}
	}

	// First discover available devices. A card tool that hangs may not hold the agent.
	lookCtx, cancel := context.WithTimeout(ctx, runLimit)
	defer cancel()
	// A named task has one limit over the look and the setup: another agent takes over from one that is silent
	// for twice it.
	setupCtx := ctx
	if task.Type == provisioning.TaskNamedDevice {
		setupCtx = lookCtx
	}
	devices, err := provisioningManager.DiscoverUnprovisionedDevices(lookCtx)
	if err != nil {
		return nil, fmt.Errorf("failed to discover devices: %w", err)
	}

	byName := task.Type == provisioning.TaskNamedDevice
	if len(devices) == 0 && !byName {
		return nil, fmt.Errorf("no unprovisioned devices found")
	}

	var targetDevice provisioning.UnprovisionedDevice
	var found bool
	if byName {
		// The one device with this network name, and never another in its place
		name, _ := task.Config[provisioning.TaskDeviceSSID].(string)
		for _, device := range devices {
			if name != "" && device.SSID == name {
				targetDevice = device
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("no new device with the network name %q is in range", name)
		}
	} else if task.DeviceMAC != "" {
		// Find specific device by MAC
		for _, device := range devices {
			if device.MAC == task.DeviceMAC {
				targetDevice = device
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("device with MAC %s not found", task.DeviceMAC)
		}
	} else {
		// Use the first available device
		if len(devices) > 0 {
			targetDevice = devices[0]
			found = true
		}
	}

	if !found {
		return nil, fmt.Errorf("no suitable device found")
	}

	// Create provisioning request from task config
	request := provisioning.ProvisioningRequest{
		SSID:    task.TargetSSID,
		Timeout: int(runLimit / time.Second),
	}

	// Extract additional configuration from task
	if task.Config != nil {
		if password, ok := task.Config["password"].(string); ok {
			request.Password = password
		}
		if deviceName, ok := task.Config["device_name"].(string); ok {
			request.DeviceName = deviceName
		}
		if enableAuth, ok := task.Config["enable_auth"].(bool); ok {
			request.EnableAuth = enableAuth
		}
		if authUser, ok := task.Config["auth_user"].(string); ok {
			request.AuthUser = authUser
		}
		if authPassword, ok := task.Config["auth_password"].(string); ok {
			request.AuthPassword = authPassword
		}
		if timeout, ok := task.Config["timeout"].(float64); ok {
			request.Timeout = int(timeout)
		}
	}

	// A named task writes a name only when it holds one. Any other task gets one.
	if request.DeviceName == "" && !byName {
		request.DeviceName = fmt.Sprintf("Shelly-%s", targetDevice.MAC[len(targetDevice.MAC)-6:])
	}

	// A named task writes nothing before the manager has what the device says it is.
	var notReported error
	if byName {
		// The manager keeps the request after the run, so the callback holds the id and not the task.
		id := task.ID
		request.BeforeWrite = func(ctx context.Context, device provisioning.UnprovisionedDevice) error {
			notReported = reportDevice(ctx, id, device)
			return notReported
		}
	}

	// Execute provisioning
	result, err := provisioningManager.ProvisionDevice(setupCtx, targetDevice, request)
	if notReported != nil {
		return nil, notReported // the page shows it as written
	}
	if err != nil {
		var unknown map[string]interface{}
		if byName && result != nil && result.NotKnown {
			unknown = named.NotKnownResult()
		}
		return unknown, fmt.Errorf("device provisioning failed: %w", err)
	}

	outcome := provisioning.SettingsSentResult(result.NotTaken)
	logger.WithFields(map[string]any{
		"task_id":     task.ID,
		"device_mac":  targetDevice.MAC,
		"device_name": result.DeviceName,
		"duration":    result.Duration,
		"component":   "agent",
	}).Info(fmt.Sprint(outcome["message"]))

	return outcome, nil
}

// reportDevice sends the manager what a named task's device says it is. Without an address in it nothing is
// sent, and nothing is written to the device.
func reportDevice(ctx context.Context, taskID string, device provisioning.UnprovisionedDevice) error {
	if raw, err := hex.DecodeString(device.AnsweredMAC); err != nil || len(raw) != 6 {
		return errors.New("The device did not say its hardware address. No settings were sent to the device.") //nolint:staticcheck // the page shows it as written
	}
	return apiClient.ReportDevice(ctx, taskID, provisioning.DeviceReport{
		MAC: device.AnsweredMAC, Model: device.AnsweredModel, Generation: device.Generation,
	})
}

// processDeviceDiscoveryTask handles device discovery tasks
func processDeviceDiscoveryTask(ctx context.Context, task *provisioning.ProvisioningTask) error {
	devices, err := shellyProvisioner.DiscoverUnprovisionedDevices(ctx)
	if err != nil {
		return fmt.Errorf("device discovery failed: %w", err)
	}

	logger.WithFields(map[string]any{
		"task_id":       task.ID,
		"devices_found": len(devices),
		"component":     "agent",
	}).Info("Device discovery completed")

	if len(devices) == 0 {
		return nil
	}

	// Convert UnprovisionedDevice to DiscoveredDevice and report to API server
	discoveredDevices := make([]*provisioning.DiscoveredDevice, 0, len(devices))
	for _, device := range devices {
		discoveredDevice := &provisioning.DiscoveredDevice{
			MAC:        device.MAC,
			SSID:       device.SSID,
			Model:      device.Model,
			Generation: device.Generation,
			IP:         device.IP,
			Signal:     device.Signal,
			Discovered: device.Discovered,
		}
		discoveredDevices = append(discoveredDevices, discoveredDevice)
	}

	// Nothing is kept to send later, so a task whose devices the manager did not confirm must not read as done.
	if err := apiClient.ReportDiscoveredDevices(task.ID, discoveredDevices); err != nil {
		return fmt.Errorf("devices were found, and the manager did not confirm that it has them: "+
			"look at the discovered devices, or start the task again: %w", err)
	}
	logger.WithFields(map[string]any{
		"task_id":      task.ID,
		"device_count": len(discoveredDevices),
		"component":    "agent",
	}).Info("Successfully reported discovered devices to API server")

	return nil
}

// Initialize configuration and services
func initApp() {
	var err error

	// Load configuration
	cfg, err = config.LoadWithName(configFile, "shelly-provisioner")
	if err != nil {
		log.Fatal("Failed to load config: ", err)
	}

	// Apply secret overrides (env and *_FILE). A *_FILE that cannot be read stops the start.
	if err = secrets.ApplyToConfig(cfg); err != nil {
		log.Fatalf("Failed to read secrets: %v", err)
	}

	// The seed makes the key and the id. With no seed the agent keeps the pid-based id and the shared key alone.
	if err = cfg.ValidateProvisioningEnrolment(); err != nil {
		log.Fatal(err)
	}
	if agentKey, err = keyFromSeed(cfg.Provisioning.AgentSeed); err != nil {
		log.Fatal(err)
	}
	agentID = generateAgentID()
	if agentKey != nil {
		agentID = agentKey.ID()
	}

	// Initialize logger from config
	logger, err = logging.New(logging.Config{
		Level:  cfg.Logging.Level,
		Format: cfg.Logging.Format,
		Output: cfg.Logging.Output,
	})
	if err != nil {
		log.Fatal("Failed to initialize logger:", err)
	}

	// Set as default logger
	logging.SetDefault(logger)

	// Log configuration load with the actual path used
	actualConfigFile := getActualConfigPath(configFile)
	logger.LogConfigLoad(actualConfigFile, nil)

	// Use config file values for API URL and key if not provided via flags
	if apiURL == "" && cfg.API.URL != "" {
		apiURL = cfg.API.URL
		logger.WithFields(map[string]any{
			"api_url":   apiURL,
			"source":    "config_file",
			"component": "app",
		}).Info("Using API URL from config file")
	}
	if apiKey == "" && cfg.API.Key != "" {
		apiKey = cfg.API.Key
		logger.WithFields(map[string]any{
			"source":    "config_file",
			"component": "app",
		}).Info("Using API key from config file")
	}

	// Initialize provisioning manager
	provisioningManager = provisioning.NewProvisioningManager(cfg, logger)

	// Create platform-specific network interface
	netInterface = provisioning.CreateNetworkInterface(logger, cfg.Network.Interface)
	provisioningManager.SetNetworkInterface(netInterface)

	// Create Shelly device provisioner
	shellyProvisioner = provisioning.NewShellyProvisioner(logger, netInterface, cfg.Network.Interface)
	provisioningManager.SetDeviceProvisioner(shellyProvisioner)

	// Initialize API client if API URL is provided
	if apiURL != "" {
		apiClient = provisioning.NewAPIClient(apiURL, apiKey, agentID, logger)
		if agentKey != nil {
			apiClient.SetKey(agentKey, cfg.Provisioning.Enrolment == config.EnrolmentStrict)
		}
		logger.WithFields(map[string]any{
			"api_url":   apiURL,
			"agent_id":  agentID,
			"component": "app",
		}).Info("API client initialized")
		if apiKey == "" {
			logger.WithFields(map[string]any{
				"api_url":   apiURL,
				"component": "app",
			}).Warn("No API key set (--api-key, api.key or SHELLY_API_KEY): a manager with an admin key refuses the agent routes with 401")
		}
	}

	logger.WithFields(map[string]any{
		"agent_id":  agentID,
		"component": "app",
	}).Info("Shelly Provisioner initialized")

	fmt.Printf("Shelly Provisioner initialized\n")
	fmt.Printf("Agent ID: %s\n", agentID)
	if agentKey != nil {
		// The operator compares this with the one the manager lists before approving the agent.
		logger.WithFields(map[string]any{"fingerprint": agentKey.Readable(), "component": "app"}).Info("Agent key fingerprint")
		fmt.Printf("Agent fingerprint: %s\n", agentKey.Readable())
	}
	if apiClient != nil {
		fmt.Printf("API client: Configured for %s\n", apiURL)
	}
}

func init() {
	// Add persistent flags
	rootCmd.PersistentFlags().StringVar(&configFile, "config", "",
		"config file (default is ./configs/shelly-provisioner.yaml)")
	rootCmd.PersistentFlags().StringVar(&apiURL, "api-url", "",
		"main API server URL (required for agent mode)")
	rootCmd.PersistentFlags().StringVar(&apiKey, "api-key", "",
		"API authentication key")

	// Add provisioning command flags
	provisionCmd.Flags().String("name", "", "Device name (auto-generated if not specified)")
	provisionCmd.Flags().Bool("enable-auth", false, "Enable device authentication")
	provisionCmd.Flags().String("auth-user", "admin", "Authentication username")
	provisionCmd.Flags().String("auth-password", "", "Authentication password")
	provisionCmd.Flags().Bool("enable-cloud", false, "Enable cloud connectivity")
	provisionCmd.Flags().Bool("enable-mqtt", false, "Enable MQTT")
	provisionCmd.Flags().String("mqtt-server", "", "MQTT server address")
	provisionCmd.Flags().Int("timeout", 300, "Provisioning timeout in seconds")

	// Add subcommands
	rootCmd.AddCommand(agentCmd)
	rootCmd.AddCommand(scanAPCmd)
	rootCmd.AddCommand(provisionCmd)
	rootCmd.AddCommand(statusCmd)
	rootCmd.AddCommand(seedCmd)
	rootCmd.AddCommand(fingerprintCmd)
}

func main() {
	// Initialize before running commands, except the two that print one value and read no config
	rootCmd.PersistentPreRun = func(cmd *cobra.Command, args []string) {
		if cmd.Annotations[noInit] == "" {
			initApp()
		}
	}

	if err := rootCmd.Execute(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}
