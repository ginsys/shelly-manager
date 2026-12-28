package service

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// madeUpDevice is a device that the read of one test meets.
type madeUpDevice struct {
	gen      int
	version  string
	settings string // what a first-generation device answers at /settings
	broken   bool   // the settings cannot be read
}

func (d madeUpDevice) serve(t *testing.T) string {
	t.Helper()
	info := fmt.Sprintf(`{"type":"SHPLG-S","mac":"68C63A123456","auth":false,"fw":%q}`, d.version)
	if d.gen == 2 {
		info = fmt.Sprintf(`{"id":"plug","mac":"68C63A123456","gen":2,"model":"SNPL-00112EU","ver":%q}`, d.version)
	}
	if d.settings == "" {
		d.settings = `{"name":"porch"}`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/shelly" {
			_, _ = fmt.Fprint(w, info)
			return
		}
		var body [512]byte
		n, _ := r.Body.Read(body[:])
		if r.URL.Path == "/rpc" && strings.Contains(string(body[:n]), "Shelly.GetDeviceInfo") {
			_, _ = fmt.Fprintf(w, `{"id":1,"result":%s}`, info)
			return
		}
		switch {
		case d.broken:
			w.WriteHeader(http.StatusInternalServerError)
		case r.URL.Path == "/rpc":
			_, _ = fmt.Fprint(w, `{"id":1,"result":{"sys":{"device":{"name":"porch"}}}}`)
		default:
			_, _ = fmt.Fprint(w, d.settings)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL[len("http://"):]
}

const (
	oldVersion = "20190516-000000/v1.5.0"
	newVersion = "20230913-000000/v1.14.0"
)

var lastSeen = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// storedDevice stores a record of the device with the firmware version stored.
func storedDevice(t *testing.T, device madeUpDevice, stored string) (*ShellyService, *database.Manager, *database.Device) {
	t.Helper()
	db := createTestDB(t)
	record := createTestDevice(t, db, device.serve(t))
	record.Firmware, record.Status, record.LastSeen = stored, "online", lastSeen
	record.Settings = fmt.Sprintf(`{"gen":%d,"auth_enabled":false}`, device.gen)
	require.NoError(t, saveDevice(db, record))
	record, err := db.GetDevice(record.ID)
	require.NoError(t, err)
	return NewService(db, createTestConfig()), db, record
}

// ginsys/shelly-manager#1107: only a search stored the version, so an update by hand did not show.
func TestImportDeviceConfig_StoresTheFirmwareTheDeviceHasNow(t *testing.T) {
	for name, device := range map[string]madeUpDevice{
		"first generation":  {gen: 1, version: newVersion},
		"second generation": {gen: 2, version: newVersion},
		// The device names the keys of its own settings.
		"a setting spelled like the reading's own key": {gen: 1, version: newVersion, settings: `{"_METADATA":"custom"}`},
	} {
		t.Run(name, func(t *testing.T) {
			service, db, before := storedDevice(t, device, oldVersion)

			_, err := service.ImportDeviceConfig(before.ID)
			require.NoError(t, err)

			after, err := db.GetDevice(before.ID)
			require.NoError(t, err)
			assert.Equal(t, newVersion, after.Firmware)
		})
	}
}

func TestImportDeviceConfig_LeavesTheRecordAsItWas(t *testing.T) {
	for name, test := range map[string]struct {
		device madeUpDevice
		stored string
		fails  bool
	}{
		"the same version": {device: madeUpDevice{gen: 1, version: newVersion}, stored: newVersion},
		"no version":       {device: madeUpDevice{gen: 1}, stored: oldVersion},
		"a failed read":    {device: madeUpDevice{gen: 1, version: newVersion, broken: true}, stored: oldVersion, fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			service, db, before := storedDevice(t, test.device, test.stored)

			_, err := service.ImportDeviceConfig(before.ID)
			assert.Equal(t, test.fails, err != nil, "%v", err)

			after, err := db.GetDevice(before.ID)
			require.NoError(t, err)
			assert.Equal(t, before, after)
		})
	}
}

// noFirmwareWrite is a database that cannot store a firmware version. It notes what it was asked.
type noFirmwareWrite struct {
	database.DatabaseInterface
	asked []string
}

func (d *noFirmwareWrite) UpdateDeviceFirmware(id uint, firmware string) error {
	d.asked = append(d.asked, fmt.Sprintf("%d %s", id, firmware))
	return errors.New("made-up failure")
}

func TestImportDeviceConfig_SucceedsWhereTheFirmwareCannotBeStored(t *testing.T) {
	service, db, before := storedDevice(t, madeUpDevice{gen: 1, version: newVersion}, oldVersion)
	failing := &noFirmwareWrite{DatabaseInterface: db}
	service.DB = failing
	log := filepath.Join(t.TempDir(), "service.log")
	logger, err := logging.New(logging.Config{Level: "warn", Format: "text", Output: log})
	require.NoError(t, err)
	service.logger = logger

	config, err := service.ImportDeviceConfig(before.ID)
	require.NoError(t, err)
	assert.NotNil(t, config)
	assert.Equal(t, []string{fmt.Sprintf("%d %s", before.ID, newVersion)}, failing.asked)
	written, err := os.ReadFile(log)
	require.NoError(t, err)
	assert.Contains(t, string(written), "Could not store the firmware version of the device")
}
