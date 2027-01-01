package database

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/seal"
)

// withFiles is filled with stored exports: one with a made-up word, one whose own bytes begin like an
// encrypted file, and an empty one.
func withFiles(t *testing.T, target upgradeTarget, key *seal.Key) (provider.DatabaseConfig, []sealedColumn, map[string]string) {
	t.Helper()
	plain := map[string]string{
		"made-up-file":   "made-up bytes that hold " + sealWord,
		"made-up-marked": "shelly-enc:v1 " + key.ID() + " 1\nmade-up bytes of a person",
		"made-up-empty":  "",
	}
	cfg, columns := filled(t, target)
	db := openTarget(t, cfg)
	defer closeTarget(t, db)
	for id, content := range plain {
		require.NoError(t, db.Create(&ExportContent{ExportID: id, Filename: id, Content: []byte(content)}).Error)
	}
	return cfg, columns, plain
}

// storedFiles reads the stored exports as they are.
func storedFiles(t *testing.T, cfg provider.DatabaseConfig) map[string]string {
	t.Helper()
	db := openTarget(t, cfg)
	defer closeTarget(t, db)
	var files []ExportContent
	require.NoError(t, db.Find(&files).Error)
	read := map[string]string{}
	for _, file := range files {
		read[file.ExportID] = string(file.Content)
	}
	return read
}

// openedFiles asserts that every stored export is encrypted with key, and opens to what it was.
func openedFiles(t *testing.T, cfg provider.DatabaseConfig, plain map[string]string, key *seal.Key) {
	t.Helper()
	files := storedFiles(t, cfg)
	require.Len(t, files, len(plain))
	for id, content := range files {
		assert.NotContains(t, content, sealWord, id)
		data := []byte(content)
		keyID, _, sealed := seal.FileKey(data)
		require.True(t, sealed, id)
		require.Equal(t, key.ID(), keyID, id)
		got, err := key.OpenFile(bytes.Clone(data))
		require.NoError(t, err, id)
		assert.Equal(t, plain[id], string(got), id)
	}
}

// The stored exports are encrypted whole by the pass, all of them or none.
func testPassFiles(t *testing.T, target upgradeTarget, keyA, keyB, keyC *seal.Key) {
	t.Run("first key, another key, a lost key", func(t *testing.T) {
		cfg, _, plain := withFiles(t, target, keyA)
		started(t, keyed(cfg, keyA, nil, ""))
		openedFiles(t, cfg, plain, keyA)
		// A backup that the server made meanwhile is stored as it is, and stays so.
		db := openTarget(t, cfg)
		own := []byte("made-up backup of the server")
		require.NoError(t, db.Create(&ExportContent{ExportID: "made-up-own", Filename: "own", Content: own}).Error)
		closeTarget(t, db)
		started(t, keyed(cfg, keyB, keyA, ""))
		assert.Equal(t, string(own), storedFiles(t, cfg)["made-up-own"])
		db = openTarget(t, cfg)
		require.NoError(t, db.Where("export_id = ?", "made-up-own").Delete(&ExportContent{}).Error)
		closeTarget(t, db)
		openedFiles(t, cfg, plain, keyB)

		// Nothing can open them without their key, so they stay as they are.
		before := storedFiles(t, cfg)
		// That start ends after its pass, and asks for the setting to be removed.
		_, _, err := start(t, keyed(cfg, keyC, nil, keyB.ID()))
		assert.ErrorContains(t, err, removedSaid)
		assert.Equal(t, keyC.ID(), keyRow(t, cfg).KeyID)
		assert.Equal(t, before, storedFiles(t, cfg))
	})

	t.Run("an error after the files changes none", func(t *testing.T) {
		cfg, _, plain := withFiles(t, target, keyA)
		db := openTarget(t, cfg)
		require.NoError(t, db.Exec("ALTER TABLE notification_histories RENAME COLUMN error TO gone").Error)
		closeTarget(t, db)
		_, _, err := start(t, keyed(cfg, keyA, nil, ""))
		require.Error(t, err)
		assert.Equal(t, plain, storedFiles(t, cfg))
	})

	t.Run("a killed pass", func(t *testing.T) {
		cfg, _, plain := withFiles(t, target, passKey(t, 'a'))
		killedStart(t, upgradeChild{Config: cfg, Key: 'a', KillAt: "passing"})
		assert.Equal(t, plain, storedFiles(t, cfg))
		killedStart(t, upgradeChild{Config: cfg, Key: 'a', KillAt: "passed"})
		openedFiles(t, cfg, plain, keyA)
	})

	if target.name != "sqlite" {
		return
	}
	// A write that SQLite reports and does not keep: the file is read back.
	t.Run("a file that is not written", func(t *testing.T) {
		cfg, columns, plain := withFiles(t, target, keyA)
		db := openTarget(t, cfg)
		require.NoError(t, db.Exec("CREATE TRIGGER kept BEFORE UPDATE ON export_contents BEGIN SELECT RAISE(IGNORE); END").Error)
		closeTarget(t, db)
		refusedPass(t, cfg, keyed(cfg, keyA, nil, ""), columns, "The column is export_contents.content.")
		assert.Equal(t, plain, storedFiles(t, cfg))
	})
}
