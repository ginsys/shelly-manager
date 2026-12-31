package database

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/database/seal"
)

const madeUpWord = "made-up-word-1219"

// seedWord writes the word at a secret place of every sealed column of every table, into a stored
// export file, an old delivery error and a row that is deleted again.
func seedWord(t *testing.T, db *gorm.DB) {
	t.Helper()
	seed(t, db)
	write := func(table, column string, value any) {
		t.Helper()
		require.NoError(t, db.Exec("UPDATE "+table+" SET "+column+" = ?", value).Error, table+"."+column)
	}
	for _, model := range baseModels() {
		parsed, err := schema.Parse(model, &sync.Map{}, schema.NamingStrategy{})
		require.NoError(t, err)
		for _, field := range parsed.Fields {
			if field.DBName == "" || !seal.Sealed(field) {
				continue
			}
			value := `{"pass":"` + madeUpWord + `"}`
			switch kind := field.IndirectFieldType.Kind(); {
			case parsed.Table+"."+field.DBName == "config_histories.changes":
				value = `[{"path":"wifi.password","expected":"` + madeUpWord + `","actual":"` + madeUpWord + `"}]`
			// A list of texts has no named place; an address with an @ is secret wherever it stands.
			case field.IndirectFieldType == reflect.TypeOf([]string(nil)):
				value = `["` + madeUpWord + `@example.test"]`
			case kind == reflect.Slice && field.IndirectFieldType != reflect.TypeOf(json.RawMessage{}):
				value = "[" + value + "]"
			}
			write(parsed.Table, field.DBName, value)
		}
	}
	write("notification_histories", "error", "failed to send webhook: Post "+madeUpWord)
	write("export_contents", "content", []byte(madeUpWord))
	require.NoError(t, db.Exec("INSERT INTO devices (id, mac, name, settings, created_at, updated_at) VALUES (9, 'gone', '', ?, ?, ?)",
		`{"pass":"`+madeUpWord+`"}`, seededTime, seededTime).Error)
	require.NoError(t, db.Exec("DELETE FROM devices WHERE id = 9").Error)
}

// fileOf is the raw backup file of a database that has a backup of its own.
func fileOf(t *testing.T, manager *Manager) []byte {
	t.Helper()
	backups, ok := manager.GetProvider().(provider.BackupProvider)
	require.True(t, ok)
	file := filepath.Join(t.TempDir(), "backup.sqlite")
	out, err := os.Create(file)
	require.NoError(t, err)
	_, err = backups.CreateBackup(context.Background(), provider.BackupConfig{BackupPath: file, Output: out})
	require.NoError(t, err)
	require.NoError(t, out.Close())
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	return data
}

func contentOf(t *testing.T, db *gorm.DB) map[string][]string {
	t.Helper()
	content := map[string][]string{}
	for _, model := range baseModels() {
		table, rows := tableContent(t, db, model)
		content[table] = rows
	}
	return content
}

func TestCopyToSQLite_WithoutPasswords(t *testing.T) {
	for _, source := range copySources() {
		t.Run(source.name, func(t *testing.T) {
			db := openServer(t, source.open(t)).GetDB()
			seedWord(t, db)
			before := contentOf(t, db)

			// The control: the same search finds the word in a copy that keeps the passwords.
			kept, err := copyOf(t, db)
			require.NoError(t, err)
			full := fileOf(t, kept)
			require.True(t, bytes.Contains(full, []byte(madeUpWord)))
			assert.False(t, restore.HoldsNoPasswords(full))

			copied, err := copyOf(t, db)
			require.NoError(t, err)
			require.NoError(t, RemovePasswords(context.Background(), copied.GetDB()))
			for table, rows := range contentOf(t, copied.GetDB()) {
				for _, row := range rows {
					assert.NotContains(t, row, madeUpWord, table)
				}
			}
			without := fileOf(t, copied)
			assert.False(t, bytes.Contains(without, []byte(madeUpWord)), "the file holds the word")
			assert.True(t, restore.HoldsNoPasswords(without), "the file is not marked")
			assert.Equal(t, before, contentOf(t, db), "the live database changed")

			for _, model := range baseModels() {
				rows := reflect.New(reflect.SliceOf(reflect.TypeOf(model).Elem()))
				assert.NoError(t, copied.GetDB().Find(rows.Interface()).Error, "%T", model)
			}
		})
	}
}

// A typed configuration reads back after a removal: no mark stands where its type takes none.
func TestRemovePasswords_TypedConfigurationReads(t *testing.T) {
	// The first is what a template and an override hold, the hidden action addresses among it.
	for _, types := range [][2]any{
		{new(configuration.DeviceConfiguration), new(configuration.DeviceConfiguration)},
		{new(configuration.TypedConfiguration), new(configuration.TypedConfiguration)},
	} {
		typed, back := types[0], types[1]
		fill(reflect.ValueOf(typed).Elem(), "Configuration", 1)
		text, err := json.Marshal(typed)
		require.NoError(t, err)

		without := seal.Remove(text, seal.Rules{})
		require.NotEqual(t, string(text), string(without), "%T", typed)
		assert.NoError(t, json.Unmarshal(without, back), "%T: %s", typed, without)
	}
}

// The names in an agent's metadata are the agent's own: a name that takes a list elsewhere holds a text
// here, so its mark is a text too and the agent reads.
func TestRemovePasswords_AnAgentsNamesStayTexts(t *testing.T) {
	source := openServer(t, copySources()[0].open(t))
	require.NoError(t, source.GetDB().Create(&ProvisionerAgent{AgentID: "made-up-names", LastSeen: seededTime,
		RegisteredAt: seededTime, Metadata: map[string]string{"urls": "office", "secret_urls": "desk"}}).Error)
	copied, err := copyOf(t, source.GetDB())
	require.NoError(t, err)
	require.NoError(t, RemovePasswords(context.Background(), copied.GetDB()))
	var agent ProvisionerAgent
	require.NoError(t, copied.GetDB().First(&agent, "agent_id = ?", "made-up-names").Error)
	assert.Equal(t, map[string]string{"urls": seal.Lost, "secret_urls": seal.Lost}, agent.Metadata)
}

// A file without passwords that is put in place by hand is a live database. Its later backups hold
// passwords again, so a server start takes the mark away.
func TestServerStartForgetsTheNoPasswordsMark(t *testing.T) {
	source := openServer(t, copySources()[0].open(t))
	copied, err := copyOf(t, source.GetDB())
	require.NoError(t, err)
	require.NoError(t, RemovePasswords(context.Background(), copied.GetDB()))
	marked := fileOf(t, copied)
	require.True(t, restore.HoldsNoPasswords(marked), "the file is not marked")
	live := filepath.Join(t.TempDir(), "shelly.db")
	require.NoError(t, os.WriteFile(live, marked, 0o600))

	server := openServer(t, provider.DatabaseConfig{Provider: "sqlite", DSN: live})
	require.NoError(t, server.GetDB().Create(&Device{MAC: "AABBCCDDEEFF", Settings: `{"pass":"` + madeUpWord + `"}`}).Error)

	backup := fileOf(t, server)
	require.True(t, bytes.Contains(backup, []byte(madeUpWord)))
	assert.False(t, restore.HoldsNoPasswords(backup), "a backup with passwords says it has none")
}
