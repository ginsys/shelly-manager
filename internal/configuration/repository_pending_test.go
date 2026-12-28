package configuration

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A recompute that ends with the text the device already has changes nothing for that device, so the
// applied flag stays as it was (ginsys/shelly-manager#1112).
func TestSetDeviceDesiredConfigPending_UnchangedTextKeepsTheFlag(t *testing.T) {
	const saved = `{"a":1,"b":2}`
	read := DesiredRead{TemplateIDs: "[]", Overrides: "{}", Desired: saved}
	cases := []struct {
		name            string
		applied, mysql  bool
		text            string
		expectedApplied bool
	}{
		{name: "applied, same text", applied: true, text: saved, expectedApplied: true},
		{name: "applied, same text, no changed row", applied: true, mysql: true, text: saved, expectedApplied: true},
		{name: "applied, other value", applied: true, text: `{"a":1,"b":3}`},
		{name: "pending, same text", text: saved},
		{name: "applied, keys in another order", applied: true, text: `{"b":2,"a":1}`, expectedApplied: true},
		{name: "applied, another order and another value", applied: true, text: `{"b":3,"a":1}`},
		{name: "pending, keys in another order", text: `{"b":2,"a":1}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			db := historyDB(t)
			addHistoryDevice(t, db, 1, saved, "{}")
			require.NoError(t, db.Model(&DbDevice{}).Where("id = ?", 1).Update("config_applied", c.applied).Error)
			if c.mysql {
				zeroRowsAffected(t, db)
			}
			repo := NewGormConfigRepository(db, nil)

			require.NoError(t, repo.SetDeviceDesiredConfigPending(1, read, json.RawMessage(c.text)))

			assert.Equal(t, c.expectedApplied, deviceRow(t, db, 1).ConfigApplied)
			// The same values keep the stored text, which an apply under way compares byte for byte.
			if c.expectedApplied {
				assert.Equal(t, saved, deviceRow(t, db, 1).DesiredConfig)
			}
		})
	}

	t.Run("applied, same text, stale read", func(t *testing.T) {
		db := historyDB(t)
		addHistoryDevice(t, db, 1, saved, "{}")
		require.NoError(t, db.Model(&DbDevice{}).Where("id = ?", 1).Update("config_applied", true).Error)
		stale := read
		stale.Overrides = `{"x":1}`

		err := NewGormConfigRepository(db, nil).SetDeviceDesiredConfigPending(1, stale, json.RawMessage(saved))

		assert.ErrorIs(t, err, ErrDesiredChanged)
		assert.True(t, deviceRow(t, db, 1).ConfigApplied)
	})
}

// A template change reaches a device only where the device does not set the same value itself.
func TestUpdateTemplate_DeviceWhoseOwnSettingWinsStaysApplied(t *testing.T) {
	db := historyDB(t)
	require.NoError(t, db.AutoMigrate(&DbConfigTemplate{}))
	svc := NewConfigurationService(NewGormConfigRepository(db, nil), Engine{}, nil)
	template := &ServiceConfigTemplate{Name: "Global MQTT", Scope: "global",
		Config: json.RawMessage(`{"mqtt":{"server":"first.broker"}}`)}
	require.NoError(t, svc.CreateTemplate(template))
	addHistoryDevice(t, db, 1, "{}", `{"mqtt":{"server":"own.broker"}}`)
	addHistoryDevice(t, db, 2, "{}", "{}")
	for _, id := range []uint{1, 2} {
		require.NoError(t, svc.SetDeviceTemplates(id, []uint{template.ID}))
	}
	require.NoError(t, db.Model(&DbDevice{}).Where("id IN ?", []uint{1, 2}).Update("config_applied", true).Error)

	template.Config = json.RawMessage(`{"mqtt":{"server":"second.broker"}}`)
	require.NoError(t, svc.UpdateTemplate(template))

	assert.True(t, deviceRow(t, db, 1).ConfigApplied, "its own server wins, so nothing changed for it")
	assert.False(t, deviceRow(t, db, 2).ConfigApplied, "the new server has not reached it")
}

// The desired configuration and the applied flag change in one statement (ginsys/shelly-manager#716),
// so a read never sees the new configuration with the flag still true, and an apply's compare-and-set
// against the old configuration cannot mark the new one applied.
func TestSetDeviceDesiredConfigPending_WritesBothColumnsInOneStatement(t *testing.T) {
	db := bareDB(t)
	require.NoError(t, db.AutoMigrate(&DbDevice{}, &DesiredConfigHistory{}))
	repo := NewGormConfigRepositoryOn(db, nil)
	require.NoError(t, db.Create(&DbDevice{ID: 1, DesiredConfig: `{"a":1}`, ConfigApplied: true}).Error)

	require.NoError(t, repo.SetDeviceDesiredConfigPending(1, DesiredRead{Desired: `{"a":1}`}, json.RawMessage(`{"a":2}`)))

	var row DbDevice
	require.NoError(t, db.First(&row, 1).Error)
	assert.Equal(t, `{"a":2}`, row.DesiredConfig)
	assert.False(t, row.ConfigApplied, "the flag is cleared with the write: false is a zero value a struct update would skip")

	// An apply that pushed the old configuration cannot mark the new one applied.
	set, err := repo.SetDeviceConfigAppliedIfDesired(1, `{"a":1}`)
	require.NoError(t, err)
	assert.False(t, set)
	require.NoError(t, db.First(&row, 1).Error)
	assert.False(t, row.ConfigApplied)

	// An apply of the new configuration still can.
	set, err = repo.SetDeviceConfigAppliedIfDesired(1, `{"a":2}`)
	require.NoError(t, err)
	assert.True(t, set)
}
