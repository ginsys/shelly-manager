package configuration

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// ginsys/shelly-manager#1112: what the device list says of the stored reading of each device. It
// counts a reading only when it was made after the last send.

var (
	readingTime = time.Date(2026, 12, 25, 9, 12, 0, 0, time.UTC) // storeReading's
	beforeRead  = readingTime.Add(-time.Hour)
)

func listedDevice(desired string) ListedDevice {
	return ListedDevice{ID: 1, Type: "SHSW-1", DesiredConfig: desired, ConfigApplied: true, SettingsSentAt: &beforeRead}
}

// checkOf gives the entry of device 1, and nil where the list has none.
func checkOf(t *testing.T, service *Service, device ListedDevice) *SettingsCheck {
	t.Helper()
	checks, err := service.CheckKeptReadings([]ListedDevice{device})
	require.NoError(t, err)
	return checks[device.ID]
}

func wantedNames(t *testing.T, device, relay string) string {
	t.Helper()
	config := &DeviceConfiguration{System: &SystemConfiguration{Device: &TypedDeviceConfig{Name: StringPtr(device)}}}
	if relay != "" {
		config.Relay = &RelayConfig{Relays: []SingleRelayConfig{{ID: 0, Name: StringPtr(relay)}}}
	}
	return desiredJSON(t, config)
}

func TestCheckKeptReadings_GivesTheNumberOfTheSettingsTab(t *testing.T) {
	for _, reading := range []struct{ name, raw string }{{"gen1", keptGen1}, {"gen2", keptGen2}} {
		for _, wanted := range []struct {
			name, device, relay string
			differs             int
		}{{"agrees", "porch", "lamp", 0}, {"one differs", "hall", "lamp", 1}, {"two differ", "hall", "heater", 2}} {
			t.Run(reading.name+" "+wanted.name, func(t *testing.T) {
				desired := wantedNames(t, wanted.device, wanted.relay)
				service, _, db := newDriftService(t, desired)
				storeReading(t, db, reading.raw, "synced")

				got := checkOf(t, service, listedDevice(desired))

				require.NotNil(t, got)
				require.NotNil(t, got.ReadAt)
				assert.True(t, readingTime.Equal(*got.ReadAt))
				assert.Empty(t, got.Reason)
				assert.Equal(t, wanted.differs, got.Differs)
				tab, err := service.CompareKeptReading(1)
				require.NoError(t, err)
				assert.Equal(t, tab.Differs, got.Differs)
				body, err := json.Marshal(got)
				require.NoError(t, err)
				for _, value := range []string{"porch", "lamp", "hall", "heater", "name"} {
					assert.NotContains(t, string(body), value)
				}
			})
		}
	}
}

func TestCheckKeptReadings_AReadingCountsOnlyWhenItIsNewerThanTheSend(t *testing.T) {
	desired := wantedNames(t, "hall", "")
	later := readingTime.Add(time.Second)
	for name, sent := range map[string]*time.Time{
		"sent after the reading": &later, "sent as it was read": &readingTime, "no time known": nil,
	} {
		t.Run(name, func(t *testing.T) {
			service, _, db := newDriftService(t, desired)
			storeReading(t, db, keptGen1, "synced")
			device := listedDevice(desired)
			device.SettingsSentAt = sent

			assert.Nil(t, checkOf(t, service, device))
		})
	}
}

func TestCheckKeptReadings_HasNoEntryWithoutAReadingOrASend(t *testing.T) {
	desired := wantedNames(t, "hall", "")
	t.Run("no reading", func(t *testing.T) {
		service, _, _ := newDriftService(t, desired)
		assert.Nil(t, checkOf(t, service, listedDevice(desired)))
	})
	t.Run("a row that is no reading", func(t *testing.T) {
		service, _, db := newDriftService(t, desired)
		storeReading(t, db, keptGen1, "pending")
		assert.Nil(t, checkOf(t, service, listedDevice(desired)))
	})
	// The first row of a device is its reading, as on the Settings tab.
	t.Run("only a second row is a reading", func(t *testing.T) {
		service, _, db := newDriftService(t, desired)
		storeReading(t, db, keptGen1, "pending")
		storeReading(t, db, keptGen1, "synced")
		assert.Nil(t, checkOf(t, service, listedDevice(desired)))
	})
	t.Run("not marked applied", func(t *testing.T) {
		service, _, db := newDriftService(t, desired)
		storeReading(t, db, keptGen1, "synced")
		device := listedDevice(desired)
		device.ConfigApplied = false
		assert.Nil(t, checkOf(t, service, device))
	})
	for _, none := range []string{"", "{}", "null", "  ", "{ }", " null "} {
		t.Run("no saved settings "+none, func(t *testing.T) {
			service, _, db := newDriftService(t, none)
			storeReading(t, db, keptGen1, "synced")
			assert.Nil(t, checkOf(t, service, listedDevice(none)))
		})
	}
}

func TestCheckKeptReadings_SaysWhyNothingWasCompared(t *testing.T) {
	desired := wantedNames(t, "hall", "")
	stored := func(t *testing.T, reading string) *Service {
		service, _, db := newDriftService(t, desired)
		storeReading(t, db, reading, "synced")
		return service
	}
	t.Run("the reading cannot be read", func(t *testing.T) {
		service, _, db := newDriftService(t, desired)
		storeReading(t, db, keptGen1, "synced")
		require.NoError(t, db.Exec("UPDATE device_configs SET config = 5").Error)
		got := checkOf(t, service, listedDevice(desired))
		require.NotNil(t, got)
		assert.Equal(t, reasonReading, got.Reason)
	})
	t.Run("the reading cannot be parsed", func(t *testing.T) {
		got := checkOf(t, stored(t, `[1]`), listedDevice(desired))
		require.NotNil(t, got)
		assert.Equal(t, reasonReading, got.Reason)
		assert.Zero(t, got.Differs)
	})
	t.Run("the reading does not say its generation", func(t *testing.T) {
		got := checkOf(t, stored(t, `{"name":"porch"}`), listedDevice(desired))
		require.NotNil(t, got)
		assert.Equal(t, reasonGeneration, got.Reason)
	})
	t.Run("the saved settings cannot be compared, read or not", func(t *testing.T) {
		service, _, _ := newDriftService(t, `{"nothing_of_ours":1}`)
		got := checkOf(t, service, listedDevice(`{"nothing_of_ours":1}`))
		require.NotNil(t, got)
		assert.Equal(t, reasonDesired, got.Reason)
		assert.Nil(t, got.ReadAt)
	})
}

// The Settings tab reads the saved settings as a whole text, so the list compares no part of one.
func TestCheckKeptReadings_ComparesNoPartOfATextThatDoesNotParse(t *testing.T) {
	desired := wantedNames(t, "porch", "") + " x"
	service, _, db := newDriftService(t, desired)
	storeReading(t, db, keptGen1, "synced")

	got := checkOf(t, service, listedDevice(desired))

	require.NotNil(t, got)
	assert.Equal(t, reasonDesired, got.Reason)
	assert.Zero(t, got.Differs)
}

// A device that was deleted has no row to take the time, so the send must not go on.
func TestSetDeviceSettingsSentAt_RefusesADeviceThatIsGone(t *testing.T) {
	db := historyDB(t)
	addHistoryDevice(t, db, 1, "{}", "{}")
	repo := NewGormConfigRepository(db, nil)

	require.NoError(t, repo.SetDeviceSettingsSentAt(1, readingTime))
	assert.ErrorIs(t, repo.SetDeviceSettingsSentAt(99, readingTime), ErrDeviceNotFound)

	// MySQL reports no changed row where the time was already stored.
	zeroRowsAffected(t, db)
	require.NoError(t, repo.SetDeviceSettingsSentAt(1, readingTime))
}

// "Agrees" needs one setting that was compared and found equal.
func TestCheckKeptReadings_AgreesOnlyWhereASettingWasCompared(t *testing.T) {
	password := &MQTTConfiguration{Password: StringPtr("made-up")}
	// A missing section is a difference, so the Gen2 reading gets the one the password sits in.
	gen2 := strings.Replace(keptGen2, `"sys"`, `"mqtt":{"enable":true},"sys"`, 1)
	for _, reading := range []struct{ name, raw string }{{"gen1", keptGen1}, {"gen2", gen2}} {
		t.Run(reading.name+" nothing can be compared", func(t *testing.T) {
			desired := desiredJSON(t, &DeviceConfiguration{MQTT: password})
			service, _, db := newDriftService(t, desired)
			storeReading(t, db, reading.raw, "synced")

			got := checkOf(t, service, listedDevice(desired))

			require.NotNil(t, got)
			assert.Equal(t, reasonNothingCompared, got.Reason)
			assert.Zero(t, got.Differs)
		})
		t.Run(reading.name+" one equal beside one that cannot be compared", func(t *testing.T) {
			desired := desiredJSON(t, &DeviceConfiguration{
				MQTT:   password,
				System: &SystemConfiguration{Device: &TypedDeviceConfig{Name: StringPtr("porch")}},
			})
			service, _, db := newDriftService(t, desired)
			storeReading(t, db, reading.raw, "synced")

			got := checkOf(t, service, listedDevice(desired))

			require.NotNil(t, got)
			assert.Empty(t, got.Reason)
			assert.Zero(t, got.Differs)
		})
	}
}

// The list asks once for the readings of all its devices.
func TestCheckKeptReadings_AsksOnceHoweverManyDevices(t *testing.T) {
	desired := wantedNames(t, "hall", "")
	service, _, db := newDriftService(t, desired)
	storeReading(t, db, keptGen1, "synced")
	queries := 0
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("count", func(*gorm.DB) { queries++ }))
	var devices []ListedDevice
	for id := uint(1); id <= 20; id++ {
		device := listedDevice(desired)
		device.ID = id
		devices = append(devices, device)
	}

	checks, err := service.CheckKeptReadings(devices)

	require.NoError(t, err)
	require.Len(t, checks, 1)
	assert.Equal(t, 1, queries)
}
