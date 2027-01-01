package api

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// keyedManager is a database with a key row, opened with its key. Every value is made up.
func keyedManager(t *testing.T) *database.Manager {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	cfg := provider.DatabaseConfig{Provider: "sqlite", DSN: filepath.Join(t.TempDir(), "keyed.db"), LogLevel: "silent"}
	m, err := database.NewManagerWithLogger(cfg, logger)
	require.NoError(t, err)
	key, err := seal.NewKey(bytes.Repeat([]byte{9}, 32))
	require.NoError(t, err)
	require.NoError(t, m.GetDB().AutoMigrate(&database.EncryptionKey{}))
	require.NoError(t, database.WriteEncryptionKey(m.GetDB(), key))
	require.NoError(t, m.Close())
	cfg.Key = key
	m, err = database.NewManagerWithLogger(cfg, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	return m
}

// readable names each column of the database that holds a password of the walk as it was typed.
func (walk *secretWalk) readable(db *gorm.DB) []string {
	t := walk.t
	t.Helper()
	tables, err := db.Migrator().GetTables()
	require.NoError(t, err)
	var found []string
	for _, table := range tables {
		rows, err := db.Raw("SELECT * FROM " + table).Rows()
		require.NoError(t, err, table)
		columns, err := rows.Columns()
		require.NoError(t, err, table)
		for rows.Next() {
			values := make([]any, len(columns))
			into := make([]any, len(columns))
			for i := range values {
				into[i] = &values[i]
			}
			require.NoError(t, rows.Scan(into...), table)
			for i, value := range values {
				var text []byte
				switch v := value.(type) {
				case string:
					text = []byte(v)
				case []byte:
					text = v
				}
				for _, place := range walk.shown(unpack(t, text)) {
					found = append(found, table+"."+columns[i]+": "+place)
				}
			}
		}
		require.NoError(t, rows.Err(), table)
		require.NoError(t, rows.Close(), table)
	}
	slices.Sort(found)
	return slices.Compact(found)
}

// A password that the product writes is in no column of a database with a key.
func TestNoStoredColumnHoldsAPassword(t *testing.T) {
	t.Chdir(t.TempDir())
	manager := keyedManager(t)
	h, logger := guardWalkHandlerOn(t, manager, walkKey, "")
	walk := secretWalkOver(t, h, logger)
	db := manager.GetDB()
	repo := configuration.NewGormConfigRepository(db, logger)

	// Each step is checked on its own, so that a failure names the write.
	check := func(step string) {
		t.Helper()
		assert.Empty(t, walk.readable(db), "readable after %s", step)
	}
	device := func() (stored configuration.DbDevice) {
		t.Helper()
		require.NoError(t, db.First(&stored, 1).Error)
		return stored
	}
	read := func() configuration.DesiredRead {
		d := device()
		return configuration.DesiredRead{TemplateIDs: d.TemplateIDs, Overrides: d.Overrides, Desired: d.DesiredConfig}
	}
	holding := func(place string) string { return `{"mqtt":{"pass":"` + walk.password(place) + `"}}` }

	walk.fill(h)
	var settings string
	require.NoError(t, db.Raw("SELECT settings FROM devices WHERE id = 1").Row().Scan(&settings))
	require.Contains(t, settings, "enc:v1:", "control: the key is not in use")
	check("the seeding")

	// The devices file, imported again with every password of it changed: it replaces the template and
	// the device, which rewrites the device_configs row.
	code, file := walk.call("POST", "/api/v1/devices-file", `{"format":"json","include_passwords":true}`)
	require.Equal(t, 200, code, file)
	var changed []string
	for _, place := range slices.Clone(walk.places) {
		old := planted + place + plantedEnd
		if strings.Contains(file, old) {
			file = strings.ReplaceAll(file, old, walk.password(place+"-again"))
			changed = append(changed, place)
		}
	}
	require.NotEmpty(t, changed, "control: the devices file holds no password")
	body, err := json.Marshal(map[string]any{"file": file, "replace_devices": []string{walkMAC},
		"replace_templates": []string{"Global"}})
	require.NoError(t, err)
	report := walk.seed("POST", "/devices-file/import", string(body))
	t.Logf("import: %d passwords changed, report %v", len(changed), report)
	check("the devices file import")

	stored, err := manager.GetDevice(1)
	require.NoError(t, err)
	require.NoError(t, manager.UpdateDeviceSettings(1, `{"auth":{"password":"`+walk.password("login-save")+`"}}`, stored.UpdatedAt))
	check("the save of a login")

	require.NoError(t, repo.UpdateDeviceOverrides(1, json.RawMessage(holding("overrides"))))
	require.Contains(t, device().Overrides, "overrides-word")
	check("the save of overrides")

	require.NoError(t, repo.SetDeviceDesiredConfigPending(1, read(), json.RawMessage(holding("recompute"))))
	require.Contains(t, device().DesiredConfig, "recompute-word")
	check("the recompute")

	write := configuration.DesiredWrite(read())
	write.Overrides, write.Desired = holding("rollback-overrides"), holding("rollback-desired")
	require.NoError(t, repo.RollbackDeviceDesired(1, read(), write, 1))
	require.Contains(t, device().DesiredConfig, "rollback-desired")
	check("the rollback")

	row := database.ProvisioningSessionDevice{SessionID: 1, Network: "made-up", State: database.SessionSending,
		Claim: "made-up", Chosen: `{"name":"Kitchen","wifiPassword":"` + walk.password("choice") + `"}`}
	require.NoError(t, db.Create(&row).Error)
	require.NoError(t, database.NewProvisionerStore(db).NameJoined(t.Context(), row, "made-up", 1))
	var held database.ProvisioningSessionDevice
	require.NoError(t, db.First(&held, row.ID).Error)
	require.Contains(t, held.Chosen, "choice-word")
	require.NotContains(t, held.Chosen, "Kitchen", "control: the name was not taken out")
	check("the naming of a joined device")

	walk.seed("POST", "/provisioner/agents/register",
		`{"id":"a2","hostname":"host2","metadata":{"token":"`+walk.password("agent")+`"}}`)
	check("the registration of an agent")
}
