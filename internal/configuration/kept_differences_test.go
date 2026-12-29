package configuration

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// ginsys/shelly-manager#1112: the page of the settings that differ.

// storeReadingFor stores a reading of one device, made at readingTime.
func storeReadingFor(t *testing.T, db *gorm.DB, id uint, reading string) {
	t.Helper()
	at := readingTime
	require.NoError(t, db.Create(&DeviceConfig{
		DeviceID: id, Config: json.RawMessage(reading), LastSynced: &at, SyncStatus: "synced",
	}).Error)
}

// sentDevice is marked applied and was read after its last send.
func sentDevice(id uint, desired string) ListedDevice {
	device := listedDevice(desired)
	device.ID = id
	return device
}

// waitingDevice has saved settings that no send confirmed.
func waitingDevice(id uint, desired string) ListedDevice {
	return ListedDevice{ID: id, Type: "SHSW-1", DesiredConfig: desired}
}

func keptDifferences(t *testing.T, service *Service, devices ...ListedDevice) ([]DeviceDifferences, int) {
	t.Helper()
	found, notCompared, err := service.KeptDifferences(devices)
	require.NoError(t, err)
	return found, notCompared
}

func TestKeptDifferences_GivesTheDriftedAndTheWaitingWithTheLinesThatDiffer(t *testing.T) {
	desired := wantedNames(t, "hall", "heater")
	service, _, db := newDriftService(t, desired)
	storeReadingFor(t, db, 1, keptGen1)
	storeReadingFor(t, db, 2, keptGen1)

	found, notCompared := keptDifferences(t, service, sentDevice(1, desired), waitingDevice(2, desired))

	require.Len(t, found, 2)
	assert.Zero(t, notCompared)
	for i, kind := range []string{KindDrifted, KindNotSent} {
		got := found[i]
		assert.Equal(t, uint(i+1), got.ID)
		assert.Equal(t, kind, got.Kind)
		assert.False(t, got.BeforeSend)
		require.NotNil(t, got.ReadAt)
		assert.True(t, readingTime.Equal(*got.ReadAt))
		assert.Equal(t, 2, got.Differs)
		require.Len(t, got.Lines, 2)
		for _, line := range got.Lines {
			assert.Equal(t, LineDiffers, line.State)
		}
	}
	listed := checkOf(t, service, sentDevice(1, desired))
	require.NotNil(t, listed)
	assert.Equal(t, listed.Differs, found[0].Differs)
}

func TestKeptDifferences_SaysWhyAWaitingDeviceShowsNoLine(t *testing.T) {
	desired := wantedNames(t, "porch", "")
	for _, c := range []struct {
		name, desired, reading, reason string
		read                           bool
	}{
		{name: "no reading", desired: desired},
		{name: "nothing differs", desired: desired, reading: keptGen1, read: true},
		{name: "the reading cannot be compared", desired: desired, reading: `[1]`, reason: reasonReading, read: true},
		{name: "the saved settings cannot be read", desired: `{"nothing_of_ours":1}`, reading: keptGen1, reason: reasonDesired, read: true},
		{name: "neither is there to compare", desired: `{"nothing_of_ours":1}`, reason: reasonDesired},
		{
			name: "nothing can be compared", reading: keptGen1, reason: reasonNothingCompared, read: true,
			desired: desiredJSON(t, &DeviceConfiguration{MQTT: &MQTTConfiguration{Password: StringPtr("made-up")}}),
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			service, _, db := newDriftService(t, c.desired)
			if c.reading != "" {
				storeReadingFor(t, db, 1, c.reading)
			}

			found, notCompared := keptDifferences(t, service, waitingDevice(1, c.desired))

			require.Len(t, found, 1)
			assert.Zero(t, notCompared)
			assert.Equal(t, KindNotSent, found[0].Kind)
			assert.Equal(t, c.reason, found[0].Reason)
			assert.Equal(t, c.read, found[0].ReadAt != nil)
			assert.Empty(t, found[0].Lines)
			assert.Zero(t, found[0].Differs)
		})
	}
}

// A send that failed half-way may have changed the device since it was read.
func TestKeptDifferences_SaysThatAReadingIsFromBeforeTheLastSend(t *testing.T) {
	desired := wantedNames(t, "hall", "")
	for name, c := range map[string]struct {
		sent   time.Time
		before bool
	}{
		"read before the send": {readingTime.Add(time.Second), true},
		"read as it was sent":  {readingTime, true},
		"read after the send":  {beforeRead, false},
	} {
		t.Run(name, func(t *testing.T) {
			service, _, db := newDriftService(t, desired)
			storeReadingFor(t, db, 1, keptGen1)
			device := waitingDevice(1, desired)
			device.SettingsSentAt = &c.sent

			found, _ := keptDifferences(t, service, device)

			require.Len(t, found, 1)
			assert.Equal(t, c.before, found[0].BeforeSend)
			assert.Equal(t, 1, found[0].Differs)
		})
	}
}

func TestKeptDifferences_LeavesOutWhatHasNoDifferenceAndCountsWhatWasNotCompared(t *testing.T) {
	differs := wantedNames(t, "hall", "")
	later := readingTime.Add(time.Second)
	sentSinceTheReading := sentDevice(1, differs)
	sentSinceTheReading.SettingsSentAt = &later
	noSavedSettings := waitingDevice(1, "{}")
	appliedWithoutSettings := sentDevice(1, "{}")
	for name, c := range map[string]struct {
		device      ListedDevice
		reading     string
		notCompared int
	}{
		"in sync":                      {sentDevice(1, wantedNames(t, "porch", "")), keptGen1, 0},
		"no saved settings":            {noSavedSettings, keptGen1, 0},
		"applied, no saved settings":   {appliedWithoutSettings, keptGen1, 0},
		"drifted before its last send": {sentSinceTheReading, keptGen1, 1},
		"sent and never read":          {sentDevice(1, differs), "", 1},
		"the reading not comparable":   {sentDevice(1, differs), `[1]`, 1},
		"the settings not readable":    {sentDevice(1, `{"nothing_of_ours":1}`), keptGen1, 1},
	} {
		t.Run(name, func(t *testing.T) {
			service, _, db := newDriftService(t, c.device.DesiredConfig)
			if c.reading != "" {
				storeReadingFor(t, db, 1, c.reading)
			}

			found, notCompared := keptDifferences(t, service, c.device)

			assert.Empty(t, found)
			assert.Equal(t, c.notCompared, notCompared)
		})
	}
}

// The age of a reading is said also where the saved settings give nothing to compare it with.
func TestKeptDifferences_DatesTheReadingBesideSettingsThatCannotBeRead(t *testing.T) {
	const unreadable = `{"nothing_of_ours":1}`
	service, _, db := newDriftService(t, unreadable)
	storeReadingFor(t, db, 1, keptGen1)
	device := waitingDevice(1, unreadable)
	sent := readingTime.Add(time.Second)
	device.SettingsSentAt = &sent

	found, _ := keptDifferences(t, service, device)

	require.Len(t, found, 1)
	require.NotNil(t, found[0].ReadAt)
	assert.True(t, found[0].BeforeSend)
}

// A broker address typed with a login in front leaves the server without it, however it is split.
func TestKeptDifferences_GivesNoLoginOfABrokerAddress(t *testing.T) {
	for name, c := range map[string]struct{ saved, reading string }{
		"a second generation reading": {
			"someone:90901@broker.example:1883",
			`{"_metadata":{"generation":2},"mqtt":{"server":"other:90902@broker.example:1883"}}`,
		},
		"a first generation reading": {
			"broker.example:1883",
			`{"_metadata":{"generation":1},"mqtt":{"server":"other:90902@broker.example:1883"}}`,
		},
		"a saved address without a port": {
			"someone:90901@broker.example",
			`{"_metadata":{"generation":1},"mqtt":{"server":"broker.example:1883"}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			desired := desiredJSON(t, &DeviceConfiguration{MQTT: &MQTTConfiguration{Server: StringPtr(c.saved)}})
			service, _, db := newDriftService(t, desired)
			storeReadingFor(t, db, 1, c.reading)

			found, _ := keptDifferences(t, service, waitingDevice(1, desired))

			require.Len(t, found, 1)
			require.NotEmpty(t, found[0].Lines)
			answered, err := json.Marshal(found[0].Lines)
			require.NoError(t, err)
			assert.NotContains(t, string(answered), "9090")
			assert.NotContains(t, string(answered), "other")
			assert.NotContains(t, string(answered), "someone")
			assert.Contains(t, string(answered), "********@broker.example")
		})
	}
}

// What a send writes of such an address reads back as what is saved, so the device is not drifted.
func TestKeptDifferences_ReadsBackASentBrokerAddressWithALogin(t *testing.T) {
	apart, joined := 1883, "someone@broker.example:1883"
	for name, saved := range map[string]*MQTTConfiguration{
		"the port apart":                  {Server: StringPtr("someone@broker.example"), Port: &apart},
		"the port in the address":         {Server: StringPtr(joined)},
		"a password, the port apart":      {Server: StringPtr("someone:90901@broker.example"), Port: &apart},
		"a password, the port in address": {Server: StringPtr("someone:90901@broker.example:1883")},
	} {
		for _, generation := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s, generation %d", name, generation), func(t *testing.T) {
				converter := ConfigConverter(NewGen1Converter(nil))
				if generation == 2 {
					converter = NewGen2Converter(nil)
				}
				written, err := converter.ToAPIConfig(&DeviceConfiguration{MQTT: saved}, "SHSW-1")
				require.NoError(t, err)

				assertReadsBackAsSaved(t, saved, generation, written)
			})
		}
	}
	// A device set up on its own web page holds the address as it was typed, without brackets.
	for name, saved := range map[string]*MQTTConfiguration{
		"a password, the port apart":  {Server: StringPtr("someone:90901@broker.example"), Port: &apart},
		"no password, the port apart": {Server: StringPtr("someone@broker.example"), Port: &apart},
	} {
		t.Run("typed on the device: "+name, func(t *testing.T) {
			typed := fmt.Sprintf(`{"mqtt":{"server":"%s:%d"}}`, *saved.Server, apart)

			assertReadsBackAsSaved(t, saved, 2, []byte(typed))
		})
	}
	// Neither side cuts an address with an IPv6 host behind a login.
	t.Run("an IPv6 host behind a login, generation 2", func(t *testing.T) {
		saved := &MQTTConfiguration{Server: StringPtr("someone:90901@[2001:db8::1]:1883")}
		written, err := NewGen2Converter(nil).ToAPIConfig(&DeviceConfiguration{MQTT: saved}, "SHSW-1")
		require.NoError(t, err)

		assertReadsBackAsSaved(t, saved, 2, written)
	})
}

func assertReadsBackAsSaved(t *testing.T, saved *MQTTConfiguration, generation int, written []byte) {
	t.Helper()
	reading := map[string]any{}
	require.NoError(t, json.Unmarshal(written, &reading))
	reading["_metadata"] = map[string]any{"generation": generation}
	read, err := json.Marshal(reading)
	require.NoError(t, err)
	desired := desiredJSON(t, &DeviceConfiguration{MQTT: saved})
	service, _, db := newDriftService(t, desired)
	storeReadingFor(t, db, 1, string(read))

	found, notCompared := keptDifferences(t, service, sentDevice(1, desired))

	assert.Empty(t, found)
	assert.Zero(t, notCompared)
}

// One read gives the readings of all devices.
func TestKeptDifferences_AsksOnceHoweverManyDevices(t *testing.T) {
	desired := wantedNames(t, "hall", "")
	service, _, db := newDriftService(t, desired)
	var devices []ListedDevice
	for id := uint(1); id <= 20; id += 2 {
		storeReadingFor(t, db, id, keptGen1)
		storeReadingFor(t, db, id+1, keptGen1)
		devices = append(devices, sentDevice(id, desired), waitingDevice(id+1, desired))
	}
	queries := 0
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("count", func(*gorm.DB) { queries++ }))

	found, _ := keptDifferences(t, service, devices...)

	require.Len(t, found, 20)
	assert.Equal(t, 1, queries)
}
