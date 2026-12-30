package testutil

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
)

func TestTestConfig(t *testing.T) {
	cfg := TestConfig()

	if cfg == nil {
		t.Fatal("TestConfig should return a config")
	}

	// Verify server configuration
	if cfg.Server.Port != 8080 {
		t.Errorf("Expected server port 8080, got %d", cfg.Server.Port)
	}

	if cfg.Server.Host != "127.0.0.1" {
		t.Errorf("Expected server host 127.0.0.1, got %s", cfg.Server.Host)
	}

	// Verify database configuration
	if cfg.Database.Path != ":memory:" {
		t.Errorf("Expected database path :memory:, got %s", cfg.Database.Path)
	}

	// Verify discovery configuration
	if len(cfg.Discovery.Networks) == 0 {
		t.Error("Expected discovery networks to be configured")
	}

	if cfg.Discovery.Networks[0] != "127.0.0.0/30" {
		t.Errorf("Expected first network 127.0.0.0/30, got %s", cfg.Discovery.Networks[0])
	}

	if cfg.Discovery.Timeout != 2 {
		t.Errorf("Expected discovery timeout 2, got %d", cfg.Discovery.Timeout)
	}

	if cfg.Discovery.EnableMDNS {
		t.Error("Expected mDNS to be disabled: a test config sends no multicast")
	}
}

func TestTestDatabase(t *testing.T) {
	db, cleanup := TestDatabase(t)
	defer cleanup()

	if db == nil {
		t.Fatal("TestDatabase should return a database manager")
	}

	pragma := func(name string) string {
		t.Helper()
		var value string
		if err := db.GetDB().Raw("PRAGMA " + name).Scan(&value).Error; err != nil {
			t.Fatalf("Failed to read PRAGMA %s: %v", name, err)
		}
		return value
	}
	// The product's settings, also in the fast test mode, except synchronous: 0 (OFF) means no disk syncs.
	for name, want := range map[string]string{
		"synchronous": "0", "journal_mode": "wal", "cache_size": "-64000", "busy_timeout": "5000", "foreign_keys": "1",
	} {
		if got := pragma(name); got != want {
			t.Fatalf("Expected PRAGMA %s %s, got %s", name, want, got)
		}
	}

	// Verify database is functional
	testDevice := &database.Device{
		IP:       "192.168.1.200",
		MAC:      "BB:CC:DD:EE:FF:00",
		Type:     "test",
		Name:     "Test DB Device",
		Firmware: "test-firmware",
		Status:   "online",
		LastSeen: time.Now(),
		Settings: `{"test":true}`,
	}

	// Add device
	err := db.AddDevice(testDevice)
	if err != nil {
		t.Fatalf("Failed to add test device: %v", err)
	}

	// Retrieve devices
	devices, err := db.GetDevices()
	if err != nil {
		t.Fatalf("Failed to get devices: %v", err)
	}

	if len(devices) != 1 {
		t.Errorf("Expected 1 device, got %d", len(devices))
	}

	if devices[0].IP != testDevice.IP {
		t.Errorf("Expected device IP %s, got %s", testDevice.IP, devices[0].IP)
	}

	// A new connection gets synchronous=OFF from the DSN only. This is checked last, because the
	// settings that belong to a connection, such as busy_timeout, are lost with the old one.
	sqlDB, err := db.GetDB().DB()
	if err != nil {
		t.Fatalf("Failed to get the connection pool: %v", err)
	}
	sqlDB.SetMaxIdleConns(0) // closes the open connection, the next query opens a new one
	if got := pragma("synchronous"); got != "0" {
		t.Fatalf("Expected PRAGMA synchronous 0 on a new connection, got %s", got)
	}
}

// TestDatabase hands out a copy of one database. A test must not be able to tell it from a new one.
// The test mode changes the schema a new database gets, so both are checked, whichever the run is in.
func TestTestDatabaseIsLikeANewOne(t *testing.T) {
	for name, mode := range map[string]string{"test mode": "true", "product mode": ""} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SHELLY_SECURITY_VALIDATION_TEST_MODE", mode)
			copied, cleanup := TestDatabase(t)
			defer cleanup()
			fresh, err := openTestDatabase(filepath.Join(t.TempDir(), "new.db"))
			if err != nil {
				t.Fatalf("Failed to create a new database: %v", err)
			}
			defer func() { _ = fresh.Close() }()

			want, got := databaseContents(t, fresh), databaseContents(t, copied)
			if len(got) != len(want) {
				t.Errorf("A new database has %d schema objects, the copy %d", len(want), len(got))
			}
			for name := range want {
				if got[name] != want[name] {
					t.Errorf("The copy differs from a new database in %s:\nnew:  %s\ncopy: %s", name, want[name], got[name])
				}
			}

			// The template itself is a finished database: opening an empty file would also end in a
			// database like a new one, by running every upgrade step again.
			template, err := testDatabaseTemplate()
			if err != nil {
				t.Fatalf("Failed to create the template: %v", err)
			}
			file := filepath.Join(t.TempDir(), "template.db")
			if err = os.WriteFile(file, template, 0o600); err != nil {
				t.Fatalf("Failed to write the template: %v", err)
			}
			raw, err := gorm.Open(sqlite.Open(file), &gorm.Config{})
			if err != nil {
				t.Fatalf("Failed to open the template: %v", err)
			}
			sqlDB, err := raw.DB()
			if err != nil {
				t.Fatalf("Failed to get the connection pool: %v", err)
			}
			defer func() { _ = sqlDB.Close() }()
			var finished, expected int64
			if err := raw.Table("schema_steps").Count(&finished).Error; err != nil {
				t.Fatalf("The template records no upgrade step: %v", err)
			}
			if err := fresh.GetDB().Table("schema_steps").Count(&expected).Error; err != nil {
				t.Fatalf("Failed to count the upgrade steps: %v", err)
			}
			if expected == 0 || finished != expected {
				t.Errorf("The template records %d finished upgrade steps, a new database %d", finished, expected)
			}
			// A server row left in the template would look alive or not by the template's age: the next
			// open removes an old one.
			var servers int64
			if err := raw.Table("running_servers").Count(&servers).Error; err != nil {
				t.Fatalf("Failed to count the template's servers: %v", err)
			}
			if servers != 0 {
				t.Errorf("The template keeps %d running servers", servers)
			}
		})
	}
}

// databaseContents names every table, index and trigger with its definition, and each table's rows.
func databaseContents(t *testing.T, db *database.Manager) map[string]string {
	t.Helper()
	var objects []struct{ Type, Name, SQL string }
	if err := db.GetDB().Raw("SELECT type, name, COALESCE(sql, '') AS sql FROM sqlite_master").Scan(&objects).Error; err != nil {
		t.Fatalf("Failed to read the schema: %v", err)
	}
	found := map[string]string{}
	for _, object := range objects {
		// GORM writes a table's foreign keys in the order of a Go map, so two new databases differ there.
		parts := strings.Split(strings.TrimSuffix(object.SQL, ")"), ",CONSTRAINT ")
		slices.Sort(parts[1:])
		value := strings.Join(parts, ",CONSTRAINT ")
		if object.Type == "table" {
			var rows []map[string]any
			if err := db.GetDB().Table(object.Name).Find(&rows).Error; err != nil {
				t.Fatalf("Failed to read the rows of %s: %v", object.Name, err)
			}
			for _, row := range rows {
				// The times, and the id a server gives itself, differ between any two databases.
				delete(row, "finished_at")
				delete(row, "renewed_at")
				if object.Name == "running_servers" {
					delete(row, "id")
				}
				// Every database has the row of the scheduled check, made when the database was.
				if object.Name == "drift_detection_schedules" {
					delete(row, "created_at")
					delete(row, "updated_at")
				}
			}
			value = fmt.Sprintf("rows %v: %s", rows, value)
		}
		found[object.Type+" "+object.Name] = value
	}
	if len(found) == 0 {
		t.Fatal("The database has no schema")
	}
	return found
}

func TestTestDevice(t *testing.T) {
	device := TestDevice()

	if device == nil {
		t.Fatal("TestDevice should return a device")
	}

	// Verify device properties
	if device.IP != "127.0.0.1:1" {
		t.Errorf("Expected IP 127.0.0.1:1, got %s", device.IP)
	}

	if device.MAC != "A4:CF:12:34:56:78" {
		t.Errorf("Expected MAC A4:CF:12:34:56:78, got %s", device.MAC)
	}

	if device.Type != "Smart Plug" {
		t.Errorf("Expected type Smart Plug, got %s", device.Type)
	}

	if device.Name != "Test Device" {
		t.Errorf("Expected name Test Device, got %s", device.Name)
	}

	if device.Firmware != "20231219-134356" {
		t.Errorf("Expected firmware 20231219-134356, got %s", device.Firmware)
	}

	if device.Status != "online" {
		t.Errorf("Expected status online, got %s", device.Status)
	}

	if device.LastSeen.IsZero() {
		t.Error("LastSeen should be set")
	}

	if device.Settings == "" {
		t.Error("Settings should not be empty")
	}

	// Verify settings is valid JSON
	var settings map[string]interface{}
	err := json.Unmarshal([]byte(device.Settings), &settings)
	if err != nil {
		t.Errorf("Settings should be valid JSON: %v", err)
	}

	if settings["model"] != "SHPLG-S" {
		t.Errorf("Expected model SHPLG-S in settings, got %v", settings["model"])
	}
}

func TestMockShellyServer(t *testing.T) {
	SkipIfNoSocketPermissions(t)
	server := MockShellyServer()
	defer server.Close()

	if server == nil {
		t.Fatal("MockShellyServer should return a server")
	}

	// Test /shelly endpoint
	resp, err := http.Get(server.URL + "/shelly")
	if err != nil {
		t.Fatalf("Failed to get /shelly: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("Expected status 200, got %d", resp.StatusCode)
	}

	var shellyResp map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&shellyResp)
	if err != nil {
		t.Fatalf("Failed to decode shelly response: %v", err)
	}

	// Verify response fields
	if shellyResp["type"] != "SHPLG-S" {
		t.Errorf("Expected type SHPLG-S, got %v", shellyResp["type"])
	}

	if shellyResp["mac"] != "A4CF12345678" {
		t.Errorf("Expected MAC A4CF12345678, got %v", shellyResp["mac"])
	}

	if shellyResp["auth"] != true {
		t.Errorf("Expected auth true, got %v", shellyResp["auth"])
	}

	if shellyResp["fw"] != "20231219-134356" {
		t.Errorf("Expected firmware 20231219-134356, got %v", shellyResp["fw"])
	}

	// Test /status endpoint
	statusResp, err := http.Get(server.URL + "/status")
	if err != nil {
		t.Fatalf("Failed to get /status: %v", err)
	}
	defer func() { _ = statusResp.Body.Close() }()

	if statusResp.StatusCode != http.StatusOK {
		t.Errorf("Expected status 200, got %d", statusResp.StatusCode)
	}

	var statusData map[string]interface{}
	err = json.NewDecoder(statusResp.Body).Decode(&statusData)
	if err != nil {
		t.Fatalf("Failed to decode status response: %v", err)
	}

	// Verify status fields
	if wifi, ok := statusData["wifi_sta"].(map[string]interface{}); ok {
		if wifi["connected"] != true {
			t.Error("Expected WiFi to be connected")
		}
		if wifi["ssid"] != "TestNetwork" {
			t.Errorf("Expected SSID TestNetwork, got %v", wifi["ssid"])
		}
		if wifi["ip"] != "192.168.1.100" {
			t.Errorf("Expected IP 192.168.1.100, got %v", wifi["ip"])
		}
	} else {
		t.Error("Expected wifi_sta in status response")
	}

	if relays, ok := statusData["relays"].([]interface{}); ok {
		if len(relays) == 0 {
			t.Error("Expected at least one relay")
		}
	} else {
		t.Error("Expected relays array in status response")
	}

	if meters, ok := statusData["meters"].([]interface{}); ok {
		if len(meters) == 0 {
			t.Error("Expected at least one meter")
		}
	} else {
		t.Error("Expected meters array in status response")
	}
}

func TestMockShellyGen2Server(t *testing.T) {
	SkipIfNoSocketPermissions(t)
	server := MockShellyGen2Server()
	defer server.Close()

	if server == nil {
		t.Fatal("MockShellyGen2Server should return a server")
	}

	// Test /shelly endpoint
	resp, err := http.Get(server.URL + "/shelly")
	if err != nil {
		t.Fatalf("Failed to get /shelly: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("Expected status 200, got %d", resp.StatusCode)
	}

	var gen2Resp map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&gen2Resp)
	if err != nil {
		t.Fatalf("Failed to decode Gen2 response: %v", err)
	}

	// Verify Gen2 response fields
	if gen2Resp["id"] != "shellyplusht-08b61fcb7f3c" {
		t.Errorf("Expected id shellyplusht-08b61fcb7f3c, got %v", gen2Resp["id"])
	}

	if gen2Resp["mac"] != "08B61FCB7F3C" {
		t.Errorf("Expected MAC 08B61FCB7F3C, got %v", gen2Resp["mac"])
	}

	if gen2Resp["model"] != "SNSN-0013A" {
		t.Errorf("Expected model SNSN-0013A, got %v", gen2Resp["model"])
	}

	if gen2Resp["gen"] != float64(2) { // JSON numbers are float64
		t.Errorf("Expected generation 2, got %v", gen2Resp["gen"])
	}

	if gen2Resp["auth_en"] != false {
		t.Errorf("Expected auth_en false, got %v", gen2Resp["auth_en"])
	}

	if gen2Resp["app"] != "PlusHT" {
		t.Errorf("Expected app PlusHT, got %v", gen2Resp["app"])
	}
}

func TestTempDir(t *testing.T) {
	// Test TempDir creation
	dir := TempDir(t)

	if dir == "" {
		t.Fatal("TempDir should return a directory path")
	}

	// Verify directory exists
	stat, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("TempDir should create a directory: %v", err)
	}

	if !stat.IsDir() {
		t.Error("TempDir should create a directory")
	}

	// Verify directory is writable
	testFile := filepath.Join(dir, "test.txt")
	err = os.WriteFile(testFile, []byte("test"), 0644)
	if err != nil {
		t.Errorf("Should be able to write to temp directory: %v", err)
	}

	// Verify file was created
	if _, err := os.Stat(testFile); err != nil {
		t.Errorf("Test file should exist: %v", err)
	}

	// Note: Cleanup is handled by t.Cleanup() in TempDir function
}

func TestCreateTestConfigFile(t *testing.T) {
	cfg := TestConfig()
	configFile := CreateTestConfigFile(t, cfg)

	if configFile == "" {
		t.Fatal("CreateTestConfigFile should return a file path")
	}

	// Verify file exists
	stat, err := os.Stat(configFile)
	if err != nil {
		t.Fatalf("Config file should exist: %v", err)
	}

	if stat.IsDir() {
		t.Error("Config file should not be a directory")
	}

	// Verify file contents
	content, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatalf("Should be able to read config file: %v", err)
	}

	contentStr := string(content)

	// Verify expected content
	expectedStrings := []string{
		"server:",
		"port: 8080",
		"host: 127.0.0.1",
		"database:",
		"path: \":memory:\"",
		"discovery:",
		"networks:",
		"- 127.0.0.0/30",
		"timeout: 2",
		"enable_mdns: false",
	}

	for _, expected := range expectedStrings {
		if !strings.Contains(contentStr, expected) {
			t.Errorf("Config file should contain '%s'", expected)
		}
	}

	// Verify YAML structure
	if !strings.HasPrefix(contentStr, "server:") {
		t.Error("Config file should start with server section")
	}
}

func TestAssertNoError(t *testing.T) {
	// Test with nil error (should pass)
	t.Run("nil error", func(t *testing.T) {
		// This should not panic or fail
		AssertNoError(t, nil)
	})

	// Note: We can't easily test the failure case of AssertNoError
	// because it calls t.Fatalf which terminates the test.
	// The function works correctly - it fails the test when given an error.
}

func TestAssertError(t *testing.T) {
	// Test with actual error (should pass)
	t.Run("actual error", func(t *testing.T) {
		// This should not panic or fail
		AssertError(t, io.EOF)
	})

	// Note: We can't easily test the failure case of AssertError
	// because it calls t.Fatal which terminates the test.
	// The function works correctly - it fails the test when given nil error.
}

func TestAssertEqual(t *testing.T) {
	// Test with equal values (should pass)
	t.Run("equal strings", func(t *testing.T) {
		AssertEqual(t, "hello", "hello")
	})

	t.Run("equal integers", func(t *testing.T) {
		AssertEqual(t, 42, 42)
	})

	t.Run("equal booleans", func(t *testing.T) {
		AssertEqual(t, true, true)
	})

	// Note: We can't easily test the failure cases of AssertEqual
	// because it calls t.Fatalf which terminates the test.
	// The function works correctly - it fails the test when values don't match.
}

// Integration tests combining multiple testutil functions
func TestTestutilIntegration(t *testing.T) {
	// Create test config
	cfg := TestConfig()
	AssertEqual(t, 8080, cfg.Server.Port)

	// Create test database
	db, cleanup := TestDatabase(t)
	defer cleanup()

	// Create test device and add to database
	device := TestDevice()
	AssertNoError(t, db.AddDevice(device))

	// Verify device was added
	devices, err := db.GetDevices()
	AssertNoError(t, err)
	AssertEqual(t, 1, len(devices))
	AssertEqual(t, device.IP, devices[0].IP)

	// Create temp directory for files
	_ = TempDir(t) // Create temp directory but don't need to use it further

	// Create config file
	configFile := CreateTestConfigFile(t, cfg)

	// Verify config file exists in temp directory structure
	if !strings.Contains(configFile, os.TempDir()) {
		t.Error("Config file should be in a temp directory")
	}

	// Test mock servers
	SkipIfNoSocketPermissions(t)
	gen1Server := MockShellyServer()
	defer gen1Server.Close()

	gen2Server := MockShellyGen2Server()
	defer gen2Server.Close()

	// Verify servers respond correctly
	resp1, err := http.Get(gen1Server.URL + "/shelly")
	AssertNoError(t, err)
	defer func() { _ = resp1.Body.Close() }()
	AssertEqual(t, http.StatusOK, resp1.StatusCode)

	resp2, err := http.Get(gen2Server.URL + "/shelly")
	AssertNoError(t, err)
	defer func() { _ = resp2.Body.Close() }()
	AssertEqual(t, http.StatusOK, resp2.StatusCode)
}

// Benchmark testutil functions
func BenchmarkTestConfig(b *testing.B) {
	for i := 0; i < b.N; i++ {
		cfg := TestConfig()
		_ = cfg
	}
}

func BenchmarkTestDevice(b *testing.B) {
	for i := 0; i < b.N; i++ {
		device := TestDevice()
		_ = device
	}
}

func BenchmarkMockShellyServer(b *testing.B) {
	for i := 0; i < b.N; i++ {
		server := MockShellyServer()
		server.Close()
	}
}

// Test error conditions and edge cases
func TestTestutilEdgeCases(t *testing.T) {
	// Skip in environments without socket permissions
	SkipIfNoSocketPermissions(t)
	// Test multiple temp directories don't conflict
	dir1 := TempDir(t)
	dir2 := TempDir(t)

	if dir1 == dir2 {
		t.Error("Multiple TempDir calls should return different directories")
	}

	// Test multiple test devices have same properties but different instances
	device1 := TestDevice()
	device2 := TestDevice()

	if device1 == device2 {
		t.Error("TestDevice should return different instances")
	}

	AssertEqual(t, device1.IP, device2.IP)   // Same properties
	AssertEqual(t, device1.MAC, device2.MAC) // Same properties

	// Test multiple config instances
	cfg1 := TestConfig()
	cfg2 := TestConfig()

	if cfg1 == cfg2 {
		t.Error("TestConfig should return different instances")
	}

	AssertEqual(t, cfg1.Server.Port, cfg2.Server.Port) // Same properties

	// Test multiple mock servers don't conflict
	server1 := MockShellyServer()
	server2 := MockShellyServer()
	defer server1.Close()
	defer server2.Close()

	if server1.URL == server2.URL {
		t.Error("Multiple mock servers should have different URLs")
	}

	// Both should work independently
	resp1, err := http.Get(server1.URL + "/shelly")
	AssertNoError(t, err)
	_ = resp1.Body.Close()

	resp2, err := http.Get(server2.URL + "/shelly")
	AssertNoError(t, err)
	_ = resp2.Body.Close()
}

// Test concurrent usage
func TestTestutilConcurrency(t *testing.T) {
	done := make(chan bool, 5)

	for i := 0; i < 5; i++ {
		go func(id int) {
			defer func() { done <- true }()

			// Use testutil functions concurrently
			cfg := TestConfig()
			device := TestDevice()
			tempDir := TempDir(t)

			// Verify they work
			if cfg.Server.Port != 8080 {
				t.Errorf("Concurrent TestConfig %d failed", id)
			}
			if device.IP != "127.0.0.1:1" {
				t.Errorf("Concurrent TestDevice %d failed", id)
			}
			if tempDir == "" {
				t.Errorf("Concurrent TempDir %d failed", id)
			}
		}(i)
	}

	// Wait for all goroutines
	for i := 0; i < 5; i++ {
		select {
		case <-done:
			// Success
		case <-time.After(5 * time.Second):
			t.Error("Concurrent test timed out")
			return
		}
	}
}

// Test loopback validation functions
func TestLoopbackAddressValidation(t *testing.T) {
	testCases := []struct {
		address  string
		expected bool
		desc     string
	}{
		{"127.0.0.1", true, "Loopback"},
		{"127.0.0.1:1", true, "Loopback with port"},
		{"127.0.0.3", true, "Loopback range"},
		{"[::1]:80", true, "IPv6 loopback with port"},
		{"192.0.2.1", false, "TEST-NET-1 still leaves the host"},
		{"203.0.113.1", false, "TEST-NET-3 still leaves the host"},
		{"192.168.1.1", false, "Private network"},
		{"8.8.8.8", false, "Public address"},
		{"localhost", false, "A name is not an address"},
		{"", false, "Empty"},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			result := IsLoopbackAddress(tc.address)
			if result != tc.expected {
				t.Errorf("IsLoopbackAddress(%s) = %v, expected %v", tc.address, result, tc.expected)
			}
		})
	}
}

func TestAssertLoopbackAddress(t *testing.T) {
	// A loopback address must not fail, and the shared test address is one.
	t.Run("loopback", func(t *testing.T) {
		AssertLoopbackAddress(t, TestNetworkAddress())
	})

	// Note: We can't easily test the failure case of AssertLoopbackAddress
	// because it calls t.Fatalf which terminates the test.
}
