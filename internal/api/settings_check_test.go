package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// ginsys/shelly-manager#1112: the device list says what the stored reading of each device shows.

// listedChecks gives the settings_check of each device of one list answer, absent ones left out.
func listedChecks(t *testing.T, handler *Handler, query string) map[uint]json.RawMessage {
	t.Helper()
	w := serve(handler.GetDevices, "GET", "/api/v1/devices"+query, "", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Data struct {
			Devices []struct {
				ID            uint            `json:"id"`
				SettingsCheck json.RawMessage `json:"settings_check"`
			} `json:"devices"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	checks := map[uint]json.RawMessage{}
	for _, device := range body.Data.Devices {
		if device.SettingsCheck != nil {
			checks[device.ID] = device.SettingsCheck
		}
	}
	return checks
}

// sentAndRead marks a device sent at one time and stores a reading of another.
func sentAndRead(t *testing.T, db *database.Manager, id uint, sent, read time.Time, name string) {
	t.Helper()
	require.NoError(t, db.GetDB().Exec("UPDATE devices SET desired_config = ?, config_applied = ?, settings_sent_at = ? WHERE id = ?",
		`{"system":{"device":{"name":"bulk-name"}}}`, true, sent, id).Error)
	require.NoError(t, db.GetDB().Exec("UPDATE device_configs SET config = ?, sync_status = ?, last_synced = ? WHERE device_id = ?",
		`{"_metadata":{"generation":1},"name":"`+name+`"}`, "synced", read, id).Error)
}

func TestGetDevices_SaysWhatTheLastReadingShows(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	handler := exportHandler(t, db)
	// The first device answers requests and counts them: the list must send it none.
	addr, hits := countingDevice(t, "020000000010")
	drifted := deviceAt(t, db, addr, "02:00:00:00:00:10")
	agreeing := deviceAt(t, db, "192.0.2.11", "02:00:00:00:00:11")
	never := deviceAt(t, db, "192.0.2.12", "02:00:00:00:00:12")
	sent := time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)
	sentAndRead(t, db, drifted.ID, sent, sent.Add(time.Hour), "another-name")
	sentAndRead(t, db, agreeing.ID, sent, sent.Add(time.Hour), "bulk-name")

	checks := listedChecks(t, handler, "")

	require.Len(t, checks, 2, "device %d was never sent", never.ID)
	assert.JSONEq(t, `{"read_at":"2026-01-01T09:00:00Z","differs":1}`, string(checks[drifted.ID]))
	assert.JSONEq(t, `{"read_at":"2026-01-01T09:00:00Z","differs":0}`, string(checks[agreeing.ID]))

	// Each page holds the checks of its own devices.
	for page, id := range map[string]uint{"1": drifted.ID, "2": agreeing.ID} {
		got := listedChecks(t, handler, "?page_size=1&page="+page)
		require.Len(t, got, 1, "page %s", page)
		assert.Contains(t, got, id, "page %s", page)
	}
	assert.Zero(t, hits.Load(), "the list contacted a device")
}

// A send stores no reading, so its row says nothing of one until the device is read again.
func TestGetDevices_ASendHidesTheEarlierReading(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	handler := exportHandler(t, db)
	device := deviceAt(t, db, settingsDevice(t, reportedMAC, nil), storedMAC)
	read := time.Now().Add(-time.Hour)
	sentAndRead(t, db, device.ID, read.Add(-time.Hour), read, "another-name")
	require.Contains(t, listedChecks(t, handler, ""), device.ID)

	res := decodeApply(t, postApply(handler, applyBody(applyNamePatch, false, device.ID)))
	require.Equal(t, 1, res.Applied, "%+v", res)

	assert.Empty(t, listedChecks(t, handler, ""))
	require.NoError(t, db.GetDB().Exec("UPDATE device_configs SET last_synced = ? WHERE device_id = ?",
		time.Now().Add(time.Second), device.ID).Error)
	assert.Contains(t, listedChecks(t, handler, ""), device.ID)
}

// The time of a send is no edit of the device record.
func TestSetDeviceSettingsSentAt_LeavesTheVersionOfTheRecord(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	device := deviceAt(t, db, "192.0.2.10", "02:00:00:00:00:10")
	repo := configuration.NewGormConfigRepository(db.GetDB(), nil)
	before, err := repo.GetDevice(device.ID)
	require.NoError(t, err)
	at := time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)

	require.NoError(t, repo.SetDeviceSettingsSentAt(device.ID, at))

	after, err := repo.GetDevice(device.ID)
	require.NoError(t, err)
	require.NotNil(t, after.SettingsSentAt)
	assert.True(t, at.Equal(*after.SettingsSentAt))
	assert.True(t, before.UpdatedAt.Equal(after.UpdatedAt))
}
