package database

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ginsys/shelly-manager#1123: the devices that sessions set up, to be named.
func checkSetUpDevices(t *testing.T, target upgradeTarget) {
	b := newSessionBench(t, target)
	db := b.db.GetDB()

	device := func(ip, mac, name string) Device {
		t.Helper()
		d := Device{IP: ip, MAC: mac, Name: name, Type: "Plug", Settings: "{}", LastSeen: b.now}
		require.NoError(t, db.Create(&d).Error)
		// Only the reading of a device writes this column.
		require.NoError(t, db.Table("devices").Where("id = ?", d.ID).Update("hostname", "host-"+name).Error)
		return d
	}
	row := func(session uint, network, mac, model, state string, device uint) {
		t.Helper()
		require.NoError(t, db.Create(&ProvisioningSessionDevice{
			SessionID: session, Network: network, MAC: mac, Model: model, State: state, DeviceID: device,
		}).Error)
	}
	first := device("192.0.2.1", "020000000001", "first")
	second := device("192.0.2.2", "02000000000B", "second")
	other := device("192.0.2.3", "020000000003", "other")
	// A row an earlier step left in the typed form.
	require.NoError(t, db.Model(&Device{}).Where("id = ?", second.ID).
		UpdateColumn("mac", "02:00:00:00:00:0B").Error)

	row(1, "shelly-1", "02:00:00:00:00:01", "old model", SessionConfigured, first.ID)
	row(1, "shelly-2", "02000000000b", "plug", SessionConfigured, second.ID)
	row(1, "shelly-3", "020000000009", "gone", SessionConfigured, other.ID+100)
	// SQLite can give the number of a deleted device to a new one.
	row(1, "shelly-4", "020000000004", "reused number", SessionConfigured, other.ID)
	row(2, "shelly-5", "020000000003", "no device", SessionNotSeen, 0)
	row(2, "shelly-6", "", "gone, no address", SessionConfigured, other.ID+200)
	row(2, "shelly-1", "020000000001", "new model", SessionPartly, first.ID)

	got, err := b.store.SetUpDevices(context.Background())
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, []uint{first.ID, second.ID}, []uint{got[0].DeviceID, got[1].DeviceID}, "the newest setup first")
	assert.Equal(t, []string{"new model", SessionPartly}, []string{got[0].Model, got[0].State}, "of its newest setup")
	assert.Equal(t, []string{"first", "host-first"}, []string{got[0].Name, got[0].Hostname})
	stored := Device{}
	require.NoError(t, db.First(&stored, first.ID).Error)
	assert.True(t, stored.UpdatedAt.Equal(got[0].UpdatedAt), "the version of the record")
}

func TestProvisioningSession_SetUpDevices(t *testing.T) {
	checkSetUpDevices(t, sqliteUpgradeTargets()[0])
}

func TestProvisioningSessionProviders_SetUpDevices(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) { checkSetUpDevices(t, target) })
	}
}
