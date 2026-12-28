package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ginsys/shelly-manager/internal/database"
)

// versionedDevice starts a made-up device of the given generation that runs version. Its settings
// cannot be read where broken is true.
func versionedDevice(t *testing.T, gen int, version string, broken bool) string {
	t.Helper()
	info := fmt.Sprintf(`{"type":"SHPLG-S","mac":"68C63A123456","auth":false,"fw":%q}`, version)
	if gen == 2 {
		info = fmt.Sprintf(`{"id":"plug","mac":"68C63A123456","gen":2,"model":"SNPL-00112EU","ver":%q}`, version)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/shelly" {
			_, _ = fmt.Fprint(w, info)
			return
		}
		var body [512]byte
		n, _ := r.Body.Read(body[:])
		switch {
		case r.URL.Path == "/rpc" && strings.Contains(string(body[:n]), "Shelly.GetDeviceInfo"):
			_, _ = fmt.Fprintf(w, `{"id":1,"result":%s}`, info)
		case broken:
			w.WriteHeader(http.StatusInternalServerError)
		case r.URL.Path == "/rpc":
			_, _ = fmt.Fprint(w, `{"id":1,"result":{"sys":{"device":{"name":"porch"}}}}`)
		default:
			_, _ = fmt.Fprint(w, `{"name":"porch"}`)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL[len("http://"):]
}

// readVersioned reads a made-up device that runs reported and whose record holds stored. It returns
// the record before and after the read, and the error of the read.
func readVersioned(t *testing.T, gen int, stored, reported string, broken bool) (before, after *database.Device, err error) {
	t.Helper()
	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	device := createTestDevice(t, db, versionedDevice(t, gen, reported, broken))
	device.Firmware = stored
	device.Settings = fmt.Sprintf(`{"gen":%d,"auth_enabled":false}`, gen)
	if err = saveDevice(db, device); err != nil {
		t.Fatal(err)
	}
	if before, err = db.GetDevice(device.ID); err != nil {
		t.Fatal(err)
	}
	_, readErr := service.ImportDeviceConfig(device.ID)
	if after, err = db.GetDevice(device.ID); err != nil {
		t.Fatal(err)
	}
	return before, after, readErr
}

const (
	oldVersion = "20190516-000000/v1.5.0"
	newVersion = "20230913-000000/v1.14.0"
)

// ginsys/shelly-manager#1107: only a search stored the version, so an update by hand did not show.
func TestImportDeviceConfig_StoresTheFirmwareTheDeviceHasNow(t *testing.T) {
	for _, gen := range []int{1, 2} {
		t.Run(fmt.Sprintf("generation %d", gen), func(t *testing.T) {
			_, after, err := readVersioned(t, gen, oldVersion, newVersion, false)
			if err != nil {
				t.Fatal(err)
			}
			if after.Firmware != newVersion {
				t.Errorf("the record holds firmware %q, want %q", after.Firmware, newVersion)
			}
		})
	}
}

func TestImportDeviceConfig_TheSameFirmwareKeepsTheRecordAsItWas(t *testing.T) {
	before, after, err := readVersioned(t, 1, newVersion, newVersion, false)
	if err != nil {
		t.Fatal(err)
	}
	if !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("updated_at moved from %s to %s", before.UpdatedAt, after.UpdatedAt)
	}
}

func TestImportDeviceConfig_NoFirmwareKeepsTheStoredOne(t *testing.T) {
	_, after, err := readVersioned(t, 1, oldVersion, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if after.Firmware != oldVersion {
		t.Errorf("the record holds firmware %q, want %q", after.Firmware, oldVersion)
	}
}

func TestImportDeviceConfig_AFailedReadStoresNoFirmware(t *testing.T) {
	_, after, err := readVersioned(t, 1, oldVersion, newVersion, true)
	if err == nil {
		t.Fatal("the read did not fail")
	}
	if after.Firmware != oldVersion {
		t.Errorf("the record holds firmware %q, want %q", after.Firmware, oldVersion)
	}
}
