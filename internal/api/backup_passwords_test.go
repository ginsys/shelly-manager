package api

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	stdsync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/notification"
)

const backupWord = "made-up-password-1219"

func addWithPassword(t *testing.T, manager *database.Manager) {
	t.Helper()
	require.NoError(t, manager.AddDevice(&database.Device{IP: "192.0.2.3", MAC: "AA0000000003", Type: "SHSW-1",
		Name: "cellar", Status: "online", Settings: `{"auth_pass":"` + backupWord + `"}`, LastSeen: time.Now()}))
}

// unpacked is the database that the bytes of a backup file hold.
func unpacked(t *testing.T, file []byte) []byte {
	t.Helper()
	var in io.Reader
	switch {
	case bytes.HasPrefix(file, []byte{0x1f, 0x8b}):
		reader, err := gzip.NewReader(bytes.NewReader(file))
		require.NoError(t, err)
		in = reader
	case bytes.HasPrefix(file, []byte("PK")):
		archive, err := zip.NewReader(bytes.NewReader(file), int64(len(file)))
		require.NoError(t, err)
		require.Len(t, archive.File, 1)
		reader, err := archive.File[0].Open()
		require.NoError(t, err)
		in = reader
	default:
		return file
	}
	plain, err := io.ReadAll(in)
	require.NoError(t, err)
	return plain
}

// makeBackup asks for a backup and returns its id and the database in the file it gives.
func makeBackup(t *testing.T, server exportServer, body map[string]any) (string, []byte) {
	t.Helper()
	body["format"] = "sqlite"
	rr := callAPI(t, server, http.MethodPost, "/api/v1/export/backup", body)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	id, _ := answerData(t, rr.Body.Bytes())["export_id"].(string)
	got := callAPI(t, server, http.MethodGet, "/api/v1/export/backup/"+id+"/download", nil)
	require.Equal(t, http.StatusOK, got.Code, got.Body.String())
	return id, unpacked(t, got.Body.Bytes())
}

// listedWithout says for each backup of the list whether the list says that it holds no passwords.
func listedWithout(t *testing.T, server exportServer) map[string]bool {
	t.Helper()
	rr := callAPI(t, server, http.MethodGet, "/api/v1/export/backups?page_size=100", nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var answer struct {
		Data struct {
			Backups []struct {
				BackupID         string `json:"backup_id"`
				WithoutPasswords bool   `json:"without_passwords"`
			} `json:"backups"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &answer))
	without := map[string]bool{}
	for _, backup := range answer.Data.Backups {
		without[backup.BackupID] = backup.WithoutPasswords
	}
	return without
}

func checkWithoutPasswords(t *testing.T, cfg provider.DatabaseConfig, hideFile bool) {
	server, manager := newBackupServer(t, cfg, hideFile)
	addWithPassword(t, manager)

	for name, c := range map[string]struct {
		body map[string]any
		kept bool
	}{
		"left out of the request": {map[string]any{}, true},
		"asked with":              {map[string]any{"include_passwords": true}, true},
		"asked without":           {map[string]any{"include_passwords": false}, false},
	} {
		id, file := makeBackup(t, server, c.body)
		assert.Equal(t, c.kept, bytes.Contains(file, []byte(backupWord)), "%s: the password in the file", name)
		assert.Equal(t, !c.kept, restore.HoldsNoPasswords(file), "%s: the mark of the file", name)
		assert.Equal(t, !c.kept, listedWithout(t, server)[id], "%s: the list", name)
	}

	devices, err := manager.GetDevices()
	require.NoError(t, err)
	require.Len(t, devices, 1)
	assert.Contains(t, devices[0].Settings, backupWord, "the live database changed")
}

// The plugin's configuration is no second way to ask: a request that tries it is told, and gets no file.
func TestBackupWithoutPasswords_RefusesTheFieldInConfig(t *testing.T) {
	server, manager := newBackupServer(t, sqliteExportConfig(t), false)
	addWithPassword(t, manager)

	for name, body := range map[string]map[string]any{
		"only the config says it": {"config": map[string]any{"include_passwords": false}},
		"both say it": {"include_passwords": false,
			"config": map[string]any{"include_passwords": true}},
	} {
		body["format"] = "sqlite"
		rr := callAPI(t, server, http.MethodPost, "/api/v1/export/backup", body)
		assert.Equal(t, http.StatusBadRequest, rr.Code, "%s: %s", name, rr.Body.String())
		assert.Contains(t, rr.Body.String(), "include_passwords stands beside config, not in it.", name)
	}
	assert.Empty(t, listedWithout(t, server), "a refused request made a backup")
}

func TestBackupWithoutPasswords(t *testing.T) {
	for name, hideFile := range map[string]bool{"a database with a file of its own": false, "without": true} {
		t.Run(name, func(t *testing.T) { checkWithoutPasswords(t, sqliteExportConfig(t), hideFile) })
	}
}

// The list reads the start of each file, however it is packed and wherever it lies.
func TestBackupList_SaysWhichHoldsNoPasswords(t *testing.T) {
	for name, hideFile := range map[string]bool{"files": false, "stored content": true} {
		t.Run(name, func(t *testing.T) {
			server, manager := newBackupServer(t, sqliteExportConfig(t), hideFile)
			// Names that do not compress, so that the first bytes of a packed file end inside its data.
			for i := range 300 {
				noise := make([]byte, 60)
				_, err := rand.Read(noise)
				require.NoError(t, err)
				require.NoError(t, manager.AddDevice(&database.Device{IP: fmt.Sprintf("10.9.%d.%d", i/250, i%250+1), MAC: fmt.Sprintf("BB%010d", i),
					Type: "SHSW-1", Name: fmt.Sprintf("%x", noise), Settings: "{}", LastSeen: time.Now()}))
			}
			want := map[string]bool{}
			for _, algo := range []string{"", "gzip", "zip"} {
				for _, include := range []bool{false, true} {
					id, _ := makeBackup(t, server, map[string]any{"include_passwords": include,
						"config": map[string]any{"compression": algo != "", "compression_algo": algo}})
					want[id] = !include
				}
			}
			assert.Equal(t, want, listedWithout(t, server))

			// A record that names a file outside the backup directory is not read.
			outside := filepath.Join(t.TempDir(), "outside.sqlite")
			markedFile(t, outside)
			require.NoError(t, manager.GetDB().Create(&database.ExportHistory{ExportID: "outside", PluginName: "backup",
				Format: "sqlite", Success: true, FilePath: outside}).Error)
			assert.False(t, listedWithout(t, server)["outside"])

			// A file that is gone gives no tag and does not fail the list.
			require.NoError(t, os.RemoveAll(server.root))
			if !hideFile {
				for id := range want {
					want[id] = false
				}
			}
			want["outside"] = false
			assert.Equal(t, want, listedWithout(t, server))
		})
	}
}

// The private copy of a backup without passwords holds every password until it is done. It lies where
// what a killed run left is removed, also where the file is written elsewhere.
func TestBackupWithoutPasswords_CopyLiesWhereLeftoversAreRemoved(t *testing.T) {
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	// No heartbeat reads the hooks of this handle while the test adds its own.
	manager, err := database.NewManagerKeepingRestore(sqliteExportConfig(t), logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })
	root := t.TempDir()
	server := serveBackups(t, manager, false, root, logger)
	addWithPassword(t, manager)

	left := filepath.Join(root, ".backup-copy-111")
	require.NoError(t, os.MkdirAll(left, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(left, "shelly.db"), []byte("made up"), 0o600))
	old := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(left, old, old))

	var mu stdsync.Mutex
	seen := map[string]bool{}
	look := func(*gorm.DB) {
		copies, _ := filepath.Glob(filepath.Join(root, ".backup-copy-*"))
		mu.Lock()
		defer mu.Unlock()
		for _, path := range copies {
			seen[path] = true
		}
	}
	require.NoError(t, manager.GetDB().Callback().Query().Before("gorm:query").Register("test:look", look))
	require.NoError(t, manager.GetDB().Callback().Row().Before("gorm:row").Register("test:look", look))

	makeBackup(t, server, map[string]any{"include_passwords": false, "config": map[string]any{"output_path": "kept"}})

	assert.NoDirExists(t, left)
	delete(seen, left)
	assert.NotEmpty(t, seen, "no private copy was below the backup directory")
	for path := range seen {
		assert.NoDirExists(t, path)
	}
}

// The list of backups that a file without passwords brings back is the one an ordinary file brings:
// with SQLite a made and an uploaded backup are files, and their entries are in the copy.
func TestBackupWithoutPasswords_KeepsTheListOfBackups(t *testing.T) {
	file := madeElsewhere(t)
	rig := newPutBackRig(t, sqliteExportConfig(t), false)
	addKitchen(t, rig.manager)
	rig.backUp(t, "made here")
	uploaded := rig.upload(t, "brought along.sqlite.gz", file)
	require.Equal(t, http.StatusCreated, uploaded.Code, uploaded.Body.String())

	made := rig.call(t, http.MethodPost, "/api/v1/export/backup",
		map[string]any{"name": "bare", "format": "sqlite", "include_passwords": false})
	require.Equal(t, http.StatusOK, made.Code, made.Body.String())
	id, _ := answerData(t, made.Body.Bytes())["export_id"].(string)

	path := filepath.Join(t.TempDir(), "without.sqlite")
	require.NoError(t, os.WriteFile(path, unpacked(t, rig.download(t, id)), 0o600))
	db, err := sql.Open(sqlite.DriverName, path)
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	for _, name := range []string{"made here", "brought along"} {
		var entries int
		require.NoError(t, db.QueryRow("SELECT count(*) FROM export_histories WHERE name = ?", name).Scan(&entries))
		assert.Equal(t, 1, entries, name)
	}
}

// markedFile writes a SQLite file that carries the mark of a backup without passwords.
func markedFile(t *testing.T, path string, names ...string) {
	t.Helper()
	sqliteFile(t, path, names...)
	db, err := sql.Open(sqlite.DriverName, path)
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	_, err = db.Exec(fmt.Sprintf("PRAGMA application_id = %d", restore.NoPasswordsMark))
	require.NoError(t, err)
}

// backUpWithout makes a backup without passwords, and returns its id.
func (rig *putBackRig) backUpWithout(t *testing.T, name string) string {
	t.Helper()
	rr := rig.call(t, http.MethodPost, "/api/v1/export/backup",
		map[string]any{"name": name, "format": "sqlite", "include_passwords": false})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	id, _ := answerData(t, rr.Body.Bytes())["export_id"].(string)
	return id
}

func (rig *putBackRig) changeSettings(t *testing.T, device, settings string) {
	t.Helper()
	require.NoError(t, rig.manager.GetDB().Model(&database.Device{}).Where("name = ?", device).
		UpdateColumn("settings", settings).Error)
}

// elsewhere are made-up passwords outside a device's row: a template, a channel and the stored
// configuration of the cellar.
func (rig *putBackRig) elsewhere(t *testing.T) {
	t.Helper()
	db := rig.manager.GetDB()
	var cellar database.Device
	require.NoError(t, db.Where("name = ?", "cellar").First(&cellar).Error)
	require.NoError(t, db.Create(&configuration.DeviceConfig{DeviceID: cellar.ID,
		Config: json.RawMessage(`{"mqtt":{"server":"broker.test:1883","pass":"made-up-typed-1219"}}`)}).Error)
	require.NoError(t, db.Create(&configuration.ConfigTemplate{Name: "base", Scope: "global",
		Config: json.RawMessage(`{"mqtt":{"server":"broker.test:1883","pass":"made-up-template-1219"}}`)}).Error)
	require.NoError(t, db.Create(&notification.NotificationChannel{Name: "ops", Type: "webhook",
		Config: json.RawMessage(`{"url":"https://hooks.test/made-up-channel-1219"}`)}).Error)
}

// A password step that fails leaves no copy of what is there behind.
func TestRestoreBackupWithoutPasswords_AFailedStepLeavesNoCopy(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	addWithPassword(t, rig.manager)
	id := rig.backUpWithout(t, "Bare")
	// The stored file gets something that the password step refuses.
	path := filepath.Join(t.TempDir(), "with-trigger.db")
	require.NoError(t, os.WriteFile(path, unpacked(t, rig.download(t, id)), 0o600))
	db, err := sql.Open(sqlite.DriverName, path)
	require.NoError(t, err)
	_, err = db.Exec("CREATE TRIGGER extra AFTER UPDATE ON devices BEGIN SELECT 1; END")
	require.NoError(t, err)
	require.NoError(t, db.Close())
	changed, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, rig.manager.GetDB().Model(&database.ExportContent{}).Where("export_id = ?", id).
		UpdateColumns(map[string]any{"content": changed, "filename": "changed.sqlite"}).Error)

	rr := rig.putBack(t, id)

	assert.Equal(t, http.StatusInternalServerError, rr.Code, rr.Body.String())
	assert.Len(t, rig.backups(t), 1, "a copy was made for a restore that did nothing")
}

// A preview, a dry run and the restore itself name what will need a password, and a restore at the
// next start keeps the ones saved when it was staged.
func TestRestoreBackupWithoutPasswords_AtTheNextStart(t *testing.T) {
	cfg := sqliteExportConfig(t)
	rig := newPutBackRig(t, cfg, false)
	rig.handler.ImportHandlers.SetRestoreDatabase(cfg)
	addWithPassword(t, rig.manager)
	id := rig.backUpWithout(t, "Bare")
	addKitchen(t, rig.manager)
	rig.changeSettings(t, "kitchen", `{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"made-up-kitchen-1219"}`)
	addedLater := rig.backUpWithout(t, "Later")
	rig.changeSettings(t, "cellar", `{"auth_pass":"made-up-new-password-1219"}`)
	require.NoError(t, rig.manager.GetDB().Where("name = ?", "kitchen").Delete(&database.Device{}).Error)
	// The staged route reads no backup outside the backup directory.
	rig.handler.ImportHandlers.SetExportBaseDir(filepath.Dir(rig.backups(t)[0].FilePath))

	need := []any{"Device kitchen (AA0000000001): login password"}
	for _, call := range []struct {
		path string
		body map[string]any
		code int
	}{
		{"/api/v1/import/restore-preview", map[string]any{"backup_id": addedLater}, http.StatusOK},
		{restorePath, map[string]any{"backup_id": addedLater, "dry_run": true}, http.StatusOK},
		{restorePath, map[string]any{"backup_id": addedLater}, http.StatusAccepted},
	} {
		rr := rig.call(t, http.MethodPost, call.path, call.body)
		require.Equal(t, call.code, rr.Code, "%s: %s", call.path, rr.Body.String())
		assert.Equal(t, need, answerData(t, rr.Body.Bytes())["need_password"], call.path)
	}
	none := rig.call(t, http.MethodPost, restorePath, map[string]any{"backup_id": id})
	require.Equal(t, http.StatusAccepted, none.Code, none.Body.String())
	assert.Equal(t, []any{}, answerData(t, none.Body.Bytes())["need_password"])

	// A present database that cannot be read: the check and the restore say so, and name no path.
	damaged := filepath.Join(t.TempDir(), "damaged.db")
	require.NoError(t, os.WriteFile(damaged, []byte("SQLite format 3\x00 and then no database"), 0o600))
	rig.handler.ImportHandlers.SetRestoreDatabase(provider.DatabaseConfig{Provider: "sqlite", DSN: damaged})
	refused := rig.call(t, http.MethodPost, restorePath, map[string]any{"backup_id": id})
	assert.Equal(t, http.StatusUnprocessableEntity, refused.Code, refused.Body.String())
	checked := rig.call(t, http.MethodPost, "/api/v1/import/restore-preview", map[string]any{"backup_id": id})
	assert.Equal(t, false, answerData(t, checked.Body.Bytes())["valid"], checked.Body.String())
	for _, answer := range []string{refused.Body.String(), checked.Body.String()} {
		assert.Contains(t, answer, "its passwords cannot be kept")
		assert.NotContains(t, answer, filepath.Dir(damaged))
	}
	rig.handler.ImportHandlers.SetRestoreDatabase(cfg)

	require.NoError(t, rig.manager.Close())
	restarted, err := database.NewManagerWithLogger(cfg, rig.handler.logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = restarted.Close() })
	devices, err := restarted.GetDevices()
	require.NoError(t, err)
	require.Len(t, devices, 1)
	assert.Equal(t, `{"auth_pass":"made-up-new-password-1219"}`, devices[0].Settings)
}

func checkPutBackWithoutPasswords(t *testing.T, cfg provider.DatabaseConfig, hideFile bool) {
	rig := newPutBackRig(t, cfg, hideFile)
	addWithPassword(t, rig.manager)
	addKitchen(t, rig.manager)
	rig.changeSettings(t, "kitchen", `{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"made-up-kitchen-1219"}`)
	rig.elsewhere(t)
	id := rig.backUpWithout(t, "Bare")
	// A password of the kitchen that is no longer here: only its row goes.
	require.NoError(t, rig.manager.GetDB().Where("name = ?", "kitchen").Delete(&database.Device{}).Error)

	// The template sends to another server now: the password saved for that one stays out of the file.
	require.NoError(t, rig.manager.GetDB().Model(&configuration.ConfigTemplate{}).Where("name = ?", "base").
		UpdateColumn("config", `{"mqtt":{"server":"other.test:1883","pass":"made-up-other-1219"}}`).Error)

	need := []any{"Device kitchen (AA0000000001): login password", "Template base: mqtt.pass"}
	preview := rig.call(t, http.MethodPost, "/api/v1/import/restore-preview", map[string]any{"backup_id": id})
	require.Equal(t, http.StatusOK, preview.Code, preview.Body.String())
	assert.Equal(t, true, answerData(t, preview.Body.Bytes())["valid"], preview.Body.String())
	assert.Equal(t, need, answerData(t, preview.Body.Bytes())["need_password"])
	dry := rig.call(t, http.MethodPost, restorePath, map[string]any{"backup_id": id, "dry_run": true})
	require.Equal(t, http.StatusOK, dry.Code, dry.Body.String())
	assert.Equal(t, need, answerData(t, dry.Body.Bytes())["need_password"])

	// Changed after the preview: the restore keeps the password that is saved when it runs.
	rig.changeSettings(t, "cellar", `{"auth_pass":"made-up-new-password-1219"}`)
	rr := rig.putBack(t, id)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	answer := answerData(t, rr.Body.Bytes())
	assert.Equal(t, need, answer["need_password"])
	settings := map[string]string{}
	devices, err := rig.manager.GetDevices()
	require.NoError(t, err)
	for _, device := range devices {
		settings[device.Name] = device.Settings
	}
	assert.Equal(t, map[string]string{
		"cellar":  `{"auth_pass":"made-up-new-password-1219"}`,
		"kitchen": `{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"enc:lost"}`,
	}, settings)
	for column, want := range map[string]string{
		"device_configs":        "made-up-typed-1219",
		"config_templates":      `{"mqtt":{"pass":"enc:lost","server":"broker.test:1883"}}`,
		"notification_channels": "made-up-channel-1219",
	} {
		var saved string
		require.NoError(t, rig.manager.GetDB().Table(column).Select("config").Row().Scan(&saved))
		assert.Contains(t, saved, want, column)
		assert.NotContains(t, saved, "made-up-other-1219", column)
	}
	// Nothing is sent to the kitchen device: the request is refused in plain words.
	var kitchen database.Device
	require.NoError(t, rig.manager.GetDB().Where("name = ?", "kitchen").First(&kitchen).Error)
	// A made-up device answers at its address, and counts the logins it gets.
	var logins atomic.Int32
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			logins.Add(1)
		}
		_, _ = w.Write([]byte(`{"type":"SHSW-1","mac":"AA0000000001","auth":true,"fw":"1.14.0"}`))
	}))
	t.Cleanup(device.Close)
	require.NoError(t, rig.manager.GetDB().Model(&database.Device{}).Where("id = ?", kitchen.ID).
		UpdateColumn("ip", strings.TrimPrefix(device.URL, "http://")).Error)
	sent := deviceRequest(rig.handler.ControlDevice, http.MethodPost, kitchen.ID, `{"action":"on"}`)
	assert.Equal(t, http.StatusUnprocessableEntity, sent.Code, sent.Body.String())
	assert.Contains(t, sent.Body.String(), "login password: This password is not saved here. Type it again.")
	assert.Zero(t, logins.Load())

	// The copy that was made of what was there holds its passwords.
	kept, _ := answer["kept_as"].(string)
	var copied database.ExportHistory
	require.NoError(t, rig.manager.GetDB().Where("name = ?", kept).First(&copied).Error)
	file := unpacked(t, rig.download(t, copied.ExportID))
	assert.False(t, restore.HoldsNoPasswords(file), "the copy of what was there is without passwords")
	assert.True(t, bytes.Contains(file, []byte("made-up-new-password-1219")), "the copy lacks the password")
}

func TestRestoreBackupWithoutPasswords_AtOnce(t *testing.T) {
	checkPutBackWithoutPasswords(t, sqliteExportConfig(t), true)
}
