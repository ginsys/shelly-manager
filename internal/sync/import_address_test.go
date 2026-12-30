package sync

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// An import stores no new device address that the device routes would refuse, and answers an
// address that another device holds as invalid data (ginsys/shelly-manager#952).

type addressFixture struct {
	db     *database.Manager
	engine *SyncEngine
}

func newAddressFixture(t *testing.T) addressFixture {
	t.Helper()
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	require.NoError(t, db.GetDB().AutoMigrate(&configuration.DeviceConfig{}, &configuration.ConfigTemplate{}))
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	return addressFixture{db: db, engine: NewSyncEngine(db, logger)}
}

func (f addressFixture) store(t *testing.T, mac, ip string) {
	t.Helper()
	require.NoError(t, f.db.AddDevice(&database.Device{IP: ip, MAC: mac, Type: "switch", Name: "stored"}))
}

// addresses returns the stored address of every device, by MAC.
func (f addressFixture) addresses(t *testing.T) map[string]string {
	t.Helper()
	var devices []database.Device
	require.NoError(t, f.db.GetDB().Find(&devices).Error)
	found := map[string]string{}
	for _, device := range devices {
		found[device.MAC] = device.IP
	}
	return found
}

func (f addressFixture) apply(force bool, devices ...DeviceData) (*ImportApplyResult, error) {
	return f.engine.ApplyImport(context.Background(), &ExportData{Devices: devices},
		ImportOptions{ForceOverwrite: force})
}

func archivedDevice(mac, ip string) DeviceData {
	return DeviceData{MAC: mac, IP: ip, Type: "switch", Name: "archived"}
}

func TestImportRefusesANewBadAddress(t *testing.T) {
	for _, address := range []string{"192.0.2.1/x", "http://192.0.2.1", "user@192.0.2.1"} {
		t.Run(address, func(t *testing.T) {
			f := newAddressFixture(t)
			data := &ExportData{
				Devices: []DeviceData{
					archivedDevice("AABBCCDD0001", "192.0.2.10"),
					archivedDevice("AABBCCDD0002", address),
				},
				Templates: []TemplateData{{Name: "beside", Config: map[string]interface{}{}}},
			}

			_, err := f.engine.ApplyImport(context.Background(), data, ImportOptions{})

			require.ErrorIs(t, err, ErrInvalidImportData)
			assert.Contains(t, err.Error(), "device AABBCCDD0002: ip ")
			assert.Contains(t, err.Error(), "is not a valid device address")
			assert.NotContains(t, err.Error(), "192.0.2.1")
			assert.Empty(t, f.addresses(t))
			var templates int64
			require.NoError(t, f.db.GetDB().Model(&configuration.ConfigTemplate{}).Count(&templates).Error)
			assert.Zero(t, templates)
		})
	}
}

func TestForcedImportRefusesAChangeToABadAddress(t *testing.T) {
	f := newAddressFixture(t)
	f.store(t, "AABBCCDD0001", "192.0.2.10")

	_, err := f.apply(true, archivedDevice("AABBCCDD0001", "192.0.2.1/x"))

	require.ErrorIs(t, err, ErrInvalidImportData)
	assert.Equal(t, map[string]string{"AABBCCDD0001": "192.0.2.10"}, f.addresses(t))
}

// An address that the archive does not change is no reason to refuse, as on the device routes.
func TestForcedImportAcceptsAnUnchangedBadAddress(t *testing.T) {
	f := newAddressFixture(t)
	f.store(t, "AABBCCDD0001", "192.0.2.1/x")

	result, err := f.apply(true, archivedDevice("AABBCCDD0001", "192.0.2.1/x"))

	require.NoError(t, err)
	assert.Equal(t, 1, result.Imported)
	assert.Equal(t, map[string]string{"AABBCCDD0001": "192.0.2.1/x"}, f.addresses(t))
}

// The way out of a refused archive: add the device with the MAC as it is printed, then import
// without force_overwrite. A scan stores a MAC without colons.
func TestImportSkipsADeviceAddedForARefusedRecord(t *testing.T) {
	f := newAddressFixture(t)
	require.NoError(t, f.db.AddDevice(&database.Device{
		IP: "192.0.2.40", MAC: "68C63A123456",
		Settings: `{"auth_enabled":false,"gen":1,"model":"Unknown"}`,
	}))

	result, err := f.apply(false,
		archivedDevice("68C63A123456", "http://192.0.2.1"),
		archivedDevice("AABBCCDD0002", "192.0.2.10"))

	require.NoError(t, err)
	assert.Equal(t, 1, result.Skipped)
	assert.Equal(t, map[string]string{"68C63A123456": "192.0.2.40", "AABBCCDD0002": "192.0.2.10"}, f.addresses(t))
}

func TestImportRestoresOneEmptyAddress(t *testing.T) {
	f := newAddressFixture(t)

	_, err := f.apply(false, archivedDevice("AABBCCDD0001", ""))

	require.NoError(t, err)
	assert.Equal(t, map[string]string{"AABBCCDD0001": ""}, f.addresses(t))
}

// Any number of devices may have no address (ginsys/shelly-manager#1153).
func TestImportRestoresSeveralEmptyAddresses(t *testing.T) {
	f := newAddressFixture(t)
	f.store(t, "AABBCCDD0001", "")
	// An older server on the same database stores an empty text, not NULL.
	require.NoError(t, f.db.GetDB().Exec("UPDATE devices SET ip = ''").Error)

	_, err := f.apply(false, archivedDevice("AABBCCDD0002", ""), archivedDevice("AABBCCDD0003", ""))

	require.NoError(t, err)
	assert.Equal(t, map[string]string{"AABBCCDD0001": "", "AABBCCDD0002": "", "AABBCCDD0003": ""}, f.addresses(t))
}

func TestImportRefusesAnAddressAnotherDeviceHolds(t *testing.T) {
	t.Run("two new records", func(t *testing.T) {
		f := newAddressFixture(t)

		_, err := f.apply(false,
			archivedDevice("AABBCCDD0001", "192.0.2.10"),
			archivedDevice("AABBCCDD0002", "192.0.2.10"))

		require.ErrorIs(t, err, ErrInvalidImportData)
		assert.Contains(t, err.Error(), "device AABBCCDD0002: ip is already used by device AABBCCDD0001")
		assert.Empty(t, f.addresses(t))
	})
	t.Run("an overwrite", func(t *testing.T) {
		f := newAddressFixture(t)
		f.store(t, "AABBCCDD0001", "192.0.2.10")
		f.store(t, "AABBCCDD0009", "192.0.2.30")

		_, err := f.apply(true, archivedDevice("AABBCCDD0001", "192.0.2.30"))

		require.ErrorIs(t, err, ErrInvalidImportData)
		assert.Equal(t, map[string]string{"AABBCCDD0001": "192.0.2.10", "AABBCCDD0009": "192.0.2.30"}, f.addresses(t))
	})
}

// An empty archived address means that none is known, so an overwrite keeps the stored one.
func TestForcedImportWithNoAddressKeepsTheStoredOne(t *testing.T) {
	f := newAddressFixture(t)
	f.store(t, "AABBCCDD0001", "192.0.2.10")

	result, err := f.apply(true, archivedDevice("AABBCCDD0001", ""))

	require.NoError(t, err)
	assert.Equal(t, 1, result.Imported)
	assert.Equal(t, map[string]string{"AABBCCDD0001": "192.0.2.10"}, f.addresses(t))
}

func TestForcedImportRefusesAnAddressThatAKeptOneHolds(t *testing.T) {
	f := newAddressFixture(t)
	f.store(t, "AABBCCDD0001", "192.0.2.10")
	f.store(t, "AABBCCDD0002", "192.0.2.20")

	_, err := f.apply(true,
		archivedDevice("AABBCCDD0001", ""),
		archivedDevice("AABBCCDD0002", "192.0.2.10"))

	require.ErrorIs(t, err, ErrInvalidImportData)
	assert.Equal(t, map[string]string{"AABBCCDD0001": "192.0.2.10", "AABBCCDD0002": "192.0.2.20"}, f.addresses(t))
}
