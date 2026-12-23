package sync

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// What a forced import writes over a device that another writer also writes
// (ginsys/shelly-manager#957).

type forcedImport struct {
	db     *database.Manager
	device *database.Device
}

func newForcedImport(t *testing.T) forcedImport {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	db, err := database.NewManagerFromPathWithLogger(filepath.Join(t.TempDir(), "forced.db"), logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.GetDB().AutoMigrate(&configuration.DeviceConfig{}))

	device := &database.Device{
		IP: "192.0.2.29", MAC: "aabbccdd0958", Type: "switch", Name: "stored", LastSeen: time.Now(),
		Settings: `{"gen":1}`,
	}
	require.NoError(t, db.AddDevice(device))
	return forcedImport{db: db, device: device}
}

func (f forcedImport) run(t *testing.T, ip string) error {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	_, err = NewSyncEngine(f.db, logger).ApplyImport(context.Background(), &ExportData{Devices: []DeviceData{{
		MAC: f.device.MAC, IP: ip, Type: "switch", Name: "archived", Settings: map[string]interface{}{"gen": 1},
	}}}, ImportOptions{ForceOverwrite: true})
	return err
}

// renameAfterQuery gives the device another MAC right after the n-th read of the devices table, as
// another server's save would. It runs in the import's own transaction, so the reads after it see it.
func (f forcedImport) renameAfterQuery(t *testing.T, n int) {
	t.Helper()
	queries := 0
	require.NoError(t, f.db.GetDB().Callback().Query().After("gorm:query").
		Register("test:rename-the-device", func(tx *gorm.DB) {
			if tx.Statement.Table != "devices" {
				return
			}
			if queries++; queries == n {
				err := tx.Session(&gorm.Session{NewDB: true}).
					Exec("UPDATE devices SET mac = ? WHERE id = ?", "aabbccdd9999", f.device.ID).Error
				assert.NoError(t, err)
			}
		}))
}

// The import moves updated_at past the stored one, even where the clock has not: a writer that read
// the row before the import must find it changed.
func TestForcedImport_MovesTheDeviceVersion(t *testing.T) {
	f := newForcedImport(t)
	ahead := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	require.NoError(t, f.db.GetDB().Model(&database.Device{}).Where("id = ?", f.device.ID).
		UpdateColumn("updated_at", ahead).Error)

	require.NoError(t, f.run(t, f.device.IP))

	stored, err := f.db.GetDevice(f.device.ID)
	require.NoError(t, err)
	assert.Equal(t, "archived", stored.Name)
	assert.True(t, stored.UpdatedAt.After(ahead), "updated_at went from %v to %v", ahead, stored.UpdatedAt)
}

// A device whose MAC changed after the import looked it up is another device: it is not written.
func TestForcedImport_LeavesADeviceThatGotAnotherMAC(t *testing.T) {
	cases := map[string]struct {
		// afterQuery is the read of the devices table after which the MAC changes: the first is the
		// address release, the second the import's own lookup.
		afterQuery int
		archivedIP string
		refused    bool
	}{
		"before the address release writes": {afterQuery: 1, archivedIP: "192.0.2.30"},
		"before the import writes":          {afterQuery: 2, archivedIP: "192.0.2.29", refused: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newForcedImport(t)
			f.renameAfterQuery(t, tc.afterQuery)

			err := f.run(t, tc.archivedIP)

			if tc.refused {
				// The archived address is still the renamed device's, so the whole import is undone.
				require.ErrorIs(t, err, ErrInvalidImportData)
			} else {
				require.NoError(t, err)
			}
			stored, err := f.db.GetDevice(f.device.ID)
			require.NoError(t, err)
			assert.Equal(t, "192.0.2.29", stored.IP)
			assert.Equal(t, "stored", stored.Name)
		})
	}
}
