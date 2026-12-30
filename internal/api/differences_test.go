package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// ginsys/shelly-manager#1112: the settings that differ, for every device at once.

type differencesBody struct {
	Data struct {
		Devices []struct {
			ID      uint   `json:"id"`
			Name    string `json:"name"`
			Kind    string `json:"kind"`
			Differs int    `json:"differs"`
			Schema  string `json:"schema"`
			Lines   []struct {
				Path   string `json:"path"`
				Secret bool   `json:"secret"`
			} `json:"lines"`
		} `json:"devices"`
		Schemas     map[string]json.RawMessage `json:"schemas"`
		NotCompared int                        `json:"not_compared"`
	} `json:"data"`
}

func allDifferences(t *testing.T, handler *Handler) (differencesBody, string) {
	t.Helper()
	w := serve(handler.GetDeviceDifferences, "GET", "/api/v1/devices/differences", "", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body differencesBody
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	return body, w.Body.String()
}

var differencesSent = time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)

// readDevice stores a device that was sent and then read under name.
func readDevice(t *testing.T, db *database.Manager, addr, mac, name string) *database.Device {
	t.Helper()
	device := deviceAt(t, db, addr, mac)
	sentAndRead(t, db, device.ID, differencesSent, differencesSent.Add(time.Hour), name)
	return device
}

func TestGetDeviceDifferences_GivesTheLinesAndASchemaForTheirNames(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	handler := exportHandler(t, db)
	// The first device answers requests and counts them: the answer must send it none.
	addr, hits := countingDevice(t, "020000000010")
	drifted := readDevice(t, db, addr, "02:00:00:00:00:10", "another-name")
	waiting := readDevice(t, db, "192.0.2.11", "02:00:00:00:00:11", "another-name")
	require.NoError(t, db.GetDB().Exec("UPDATE devices SET config_applied = ? WHERE id = ?", false, waiting.ID).Error)
	readDevice(t, db, "192.0.2.12", "02:00:00:00:00:12", "bulk-name")

	got, _ := allDifferences(t, handler)

	require.Len(t, got.Data.Devices, 2)
	assert.Zero(t, got.Data.NotCompared)
	for i, want := range []struct {
		device *database.Device
		kind   string
	}{{drifted, "drifted"}, {waiting, "not_sent"}} {
		entry := got.Data.Devices[i]
		assert.Equal(t, want.device.ID, entry.ID)
		assert.Equal(t, want.device.Name, entry.Name)
		assert.Equal(t, want.kind, entry.Kind)
		assert.Equal(t, 1, entry.Differs)
		require.Len(t, entry.Lines, 1)
		assert.Equal(t, "system.device.name", entry.Lines[0].Path)
		// The schema is the one the Settings tab asks for this device.
		w := serve(handler.GetConfigurationSchema, "GET",
			"/api/v1/config/schema?device_id="+strconv.Itoa(int(entry.ID)), "", "")
		var tab struct {
			Data json.RawMessage `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tab))
		require.Contains(t, got.Data.Schemas, entry.Schema)
		assert.JSONEq(t, string(tab.Data), string(got.Data.Schemas[entry.Schema]))
	}
	assert.Len(t, got.Data.Schemas, 1, "two devices of one model share one schema")
	assert.Zero(t, hits.Load(), "the answer contacted a device")
}

// ginsys/shelly-manager#1190: the answer names what a send leaves out for the model of a device.
func TestGetDeviceDifferences_NamesWhatTheModelDoesNotHave(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	handler := exportHandler(t, db)
	device := readDevice(t, db, "192.0.2.10", "02:00:00:00:00:10", "another-name")
	require.NoError(t, db.GetDB().Exec(
		"UPDATE devices SET type = ?, settings = ?, config_applied = ?, desired_config = ? WHERE id = ?",
		"SHSW-1", `{"model":"SHSW-1","gen":1}`, false,
		`{"led":{"power_indication":false},"system":{"device":{"name":"bulk-name"}}}`, device.ID).Error)

	got, raw := allDifferences(t, handler)

	require.Len(t, got.Data.Devices, 1, raw)
	assert.Equal(t, 1, got.Data.Devices[0].Differs)
	assert.Contains(t, raw, `"not_sent":{"model":["LED Indicator"]}`)
}

// No password or key is compared, so beside a setting that differs the answer has no line and no
// value of one, saved or read.
func TestGetDeviceDifferences_HoldsNoValueOfASecret(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	handler := exportHandler(t, db)
	device := readDevice(t, db, "192.0.2.10", "02:00:00:00:00:10", "bulk-name")
	require.NoError(t, db.GetDB().Exec("UPDATE devices SET desired_config = ? WHERE id = ?",
		`{"system":{"device":{"name":"bulk-name"}},"mqtt":{"user":"other","pass":"made-up-mqtt"},`+
			`"auth":{"pass":"made-up-login"},"wifi":{"password":"made-up-wifi","ap":{"key":"made-up-key","pass":"made-up-ap-pass"}}}`,
		device.ID).Error)
	require.NoError(t, db.GetDB().Exec("UPDATE device_configs SET config = ? WHERE device_id = ?",
		`{"_metadata":{"generation":1},"name":"bulk-name","mqtt":{"user":"shelly"},"login":{"enabled":false},`+
			`"wifi_sta":{"enabled":true,"ssid":"made-up","key":"reported-wifi"},`+
			`"wifi_ap":{"enabled":false,"ssid":"made-up-ap","key":"reported-ap"}}`,
		device.ID).Error)

	got, body := allDifferences(t, handler)

	require.Len(t, got.Data.Devices, 1)
	require.Len(t, got.Data.Devices[0].Lines, 1)
	assert.Equal(t, "mqtt.user", got.Data.Devices[0].Lines[0].Path)
	for _, value := range []string{
		"made-up-mqtt", "made-up-login", "made-up-wifi", "made-up-key", "made-up-ap-pass", "reported-wifi", "reported-ap",
	} {
		assert.NotContains(t, body, value)
	}
}

// The answer holds what the device list holds, so the same callers get it.
func TestGetDeviceDifferences_HasTheAccessRuleOfTheDeviceList(t *testing.T) {
	for name, keys := range map[string][2]string{
		"no key set": {"", ""}, "admin key": {"admin-secret", ""}, "admin and agent key": {"admin-secret", "agent-secret"},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := guardWalkHandler(t, keys[0], keys[1])
			router := mux.NewRouter()
			registerAPIRoutes(router.PathPrefix("/api/v1").Subrouter(), h)
			for _, bearer := range []string{"", "wrong", "agent-secret", "admin-secret"} {
				header := http.Header{}
				if bearer != "" {
					header.Set("Authorization", "Bearer "+bearer)
				}
				list := serveGuardRoute(router, "GET", "/api/v1/devices", header)
				got := serveGuardRoute(router, "GET", "/api/v1/devices/differences", header)
				assert.Equal(t, list, got, "bearer %q", bearer)
			}
		})
	}
}

func TestGetDeviceDifferences_ReadsTheDatabaseAsOftenForTwentyDevicesAsForOne(t *testing.T) {
	queriesFor := func(devices int) int {
		db, cleanup := testutil.TestDatabase(t)
		defer cleanup()
		handler := exportHandler(t, db)
		for i := range devices {
			readDevice(t, db, "192.0.2."+strconv.Itoa(10+i), "02:00:00:00:01:"+strconv.Itoa(10+i), "another-name")
		}
		queries := 0
		count := func(*gorm.DB) { queries++ }
		require.NoError(t, db.GetDB().Callback().Query().Before("gorm:query").Register("count", count))
		require.NoError(t, db.GetDB().Callback().Row().Before("gorm:row").Register("count", count))
		require.NoError(t, db.GetDB().Callback().Raw().Before("gorm:raw").Register("count", count))
		got, _ := allDifferences(t, handler)
		require.Len(t, got.Data.Devices, devices)
		return queries
	}
	one := queriesFor(1)
	assert.Positive(t, one)
	assert.Equal(t, one, queriesFor(20))
}
