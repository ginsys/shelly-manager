package api

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// withKeyRow gives the database of cfg the row of a made-up key, and cfg that key.
func withKeyRow(t *testing.T, cfg provider.DatabaseConfig, b byte) provider.DatabaseConfig {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	key, err := seal.NewKey(bytes.Repeat([]byte{b}, 32))
	require.NoError(t, err)
	m, err := database.NewManagerWithLogger(cfg, logger)
	require.NoError(t, err)
	require.NoError(t, m.GetDB().AutoMigrate(&database.EncryptionKey{}))
	require.NoError(t, database.WriteEncryptionKey(m.GetDB(), key))
	require.NoError(t, m.Close())
	cfg.Key = key
	return cfg
}

// An uploaded backup is stored encrypted and comes back as it was sent. With another key, after the
// first one was lost, it does not open, and the list still shows it.
func checkEncryptedUpload(t *testing.T, cfg provider.DatabaseConfig, hideFile bool) {
	file := madeElsewhere(t)
	cfg = withKeyRow(t, cfg, 1)
	var id string
	storedContent := func(t *testing.T, rig *putBackRig) []byte {
		t.Helper()
		var content database.ExportContent
		require.NoError(t, rig.manager.GetDB().Where("export_id = ?", id).Take(&content).Error)
		return content.Content
	}

	t.Run("with the key", func(t *testing.T) {
		rig := newPutBackRig(t, cfg, hideFile)
		rr := rig.upload(t, "house.sqlite.gz", file)
		require.Equal(t, http.StatusCreated, rr.Code, rr.Body.String())
		id, _ = answerData(t, rr.Body.Bytes())["backup_id"].(string)

		keyID, without, sealed := seal.FileKey(storedContent(t, rig))
		require.True(t, sealed, "the upload is stored readable")
		assert.Equal(t, cfg.Key.ID(), keyID)
		assert.False(t, without)
		assert.Equal(t, file, rig.download(t, id))
		put := rig.putBack(t, id)
		require.Equal(t, http.StatusOK, put.Code, put.Body.String())
		assert.Equal(t, []string{"kitchen"}, rig.names(t))
	})

	// What the server writes itself it stores as it is, and that still opens.
	t.Run("a backup of the server, and a damaged file", func(t *testing.T) {
		rig := newPutBackRig(t, cfg, hideFile)
		made := rig.call(t, http.MethodPost, "/api/v1/export/backup", map[string]any{"name": "own", "format": "sqlite"})
		require.Equal(t, http.StatusOK, made.Code, made.Body.String())
		ownID, _ := answerData(t, made.Body.Bytes())["export_id"].(string)
		var own database.ExportContent
		require.NoError(t, rig.manager.GetDB().Where("export_id = ?", ownID).Take(&own).Error)
		_, _, sealed := seal.FileKey(own.Content)
		assert.False(t, sealed)
		assert.Equal(t, own.Content, rig.download(t, ownID))

		// Damaged in the encrypted part, or in the first line: its end, or the id of the key.
		for what, damage := range map[string]func(file []byte){
			"the last byte":         func(file []byte) { file[len(file)-1] ^= 1 },
			"the end of the line":   func(file []byte) { file[bytes.IndexByte(file, '\n')] = ' ' },
			"an id that is no such": func(file []byte) { copy(file[len("shelly-enc:v1 "):], "made-up!") },
			// An id of the right form, which is not this server's, under a note that no file has.
			"a note that is no such": func(file []byte) {
				copy(file[len("shelly-enc:v1 "):], "0badc0de")
				file[bytes.IndexByte(file, '\n')-1] = 'x'
			},
		} {
			damaged := cfg.Key.SealFile([]byte("made-up bytes"), false)
			damage(damaged)
			require.NoError(t, rig.manager.GetDB().Model(&database.ExportContent{}).
				Where("export_id = ?", ownID).Update("content", damaged).Error)
			got := rig.call(t, http.MethodGet, "/api/v1/export/backup/"+ownID+"/download", nil)
			assert.Equal(t, http.StatusUnprocessableEntity, got.Code, what)
			assert.Contains(t, got.Body.String(), "This file is damaged or is no backup.", what)
			assert.NotContains(t, got.Body.String(), "made-up!", what)
			assert.NotContains(t, got.Body.String(), "0badc0de", what)
		}

		removed := rig.call(t, http.MethodDelete, "/api/v1/export/backup/"+ownID, nil)
		require.Less(t, removed.Code, 300, removed.Body.String())
	})

	lost := cfg
	lost.Key, lost.LostKeyID = nil, cfg.Key.ID()
	other, err := seal.NewKey(bytes.Repeat([]byte{2}, 32))
	require.NoError(t, err)
	lost.Key = other
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	// That start removes what the lost key encrypted, and ends to have the setting removed.
	_, err = database.NewManagerWithLogger(lost, logger)
	require.Error(t, err)
	lost.LostKeyID = ""

	t.Run("after the key was lost", func(t *testing.T) {
		rig := newPutBackRig(t, lost, hideFile)
		reason := "This backup was encrypted with key " + cfg.Key.ID() + ", which is not the key of this server. It cannot be opened."

		got := rig.call(t, http.MethodGet, "/api/v1/export/backup/"+id+"/download", nil)
		assert.Equal(t, http.StatusUnprocessableEntity, got.Code)
		assert.Contains(t, got.Body.String(), reason)
		put := rig.putBack(t, id)
		assert.Equal(t, http.StatusUnprocessableEntity, put.Code)
		assert.Contains(t, put.Body.String(), reason+" Nothing was changed.")

		list := rig.call(t, http.MethodGet, "/api/v1/export/backups", nil)
		require.Equal(t, http.StatusOK, list.Code, list.Body.String())
		assert.Contains(t, list.Body.String(), id)
	})
}

// A database without a key reads no stored content as an encrypted file.
func TestUpload_WithoutAKeyNothingIsOpened(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	rr := rig.upload(t, "house.sqlite.gz", madeElsewhere(t))
	require.Equal(t, http.StatusCreated, rr.Code, rr.Body.String())
	id, _ := answerData(t, rr.Body.Bytes())["backup_id"].(string)

	key, err := seal.NewKey(bytes.Repeat([]byte{1}, 32))
	require.NoError(t, err)
	marked := key.SealFile([]byte("made-up bytes"), true)
	require.NoError(t, rig.manager.GetDB().Model(&database.ExportContent{}).
		Where("export_id = ?", id).Update("content", marked).Error)
	assert.Equal(t, marked, rig.download(t, id))
	list := rig.call(t, http.MethodGet, "/api/v1/export/backups", nil)
	assert.NotContains(t, list.Body.String(), `"without_passwords":true`)
}

// A backup without passwords says so in the list, also where it is stored encrypted.
func TestUpload_EncryptedWithoutPasswords(t *testing.T) {
	other := newPutBackRig(t, sqliteExportConfig(t), true)
	addKitchen(t, other.manager)
	made := other.call(t, http.MethodPost, "/api/v1/export/backup", map[string]any{
		"name": "elsewhere", "format": "sqlite", "include_passwords": false,
	})
	require.Equal(t, http.StatusOK, made.Code, made.Body.String())
	madeID, _ := answerData(t, made.Body.Bytes())["export_id"].(string)
	file := other.download(t, madeID)

	rig := newPutBackRig(t, withKeyRow(t, sqliteExportConfig(t), 1), true)
	rr := rig.upload(t, "house.sqlite", file)
	require.Equal(t, http.StatusCreated, rr.Code, rr.Body.String())
	list := rig.call(t, http.MethodGet, "/api/v1/export/backups", nil)
	assert.Contains(t, list.Body.String(), `"without_passwords":true`)
}

// SQLite that cannot back itself up keeps an upload in the database, as a server database does.
func TestUpload_Encrypted(t *testing.T) {
	checkEncryptedUpload(t, sqliteExportConfig(t), true)
}

func TestExportStoreProviders_EncryptedUpload(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			checkEncryptedUpload(t, serverExportConfig(t, name), false)
		})
	}
}
