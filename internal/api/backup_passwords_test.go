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
	"os"
	"path/filepath"
	stdsync "sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/logging"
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

// Until a restore keeps the saved passwords, it takes no file without them: not to check it, not to
// stage it and not to put it back.
func TestRestoreRefusesABackupWithoutPasswords_AtTheNextStart(t *testing.T) {
	rg := newStageRig(t)
	path := filepath.Join(rg.dir, goodBackupName)
	markedFile(t, path, "backup-1")
	rg.record(t, "bare", "backup", path, true)

	for _, body := range []string{`{"backup_id":"bare","dry_run":true}`, `{"backup_id":"bare"}`} {
		rr := rg.do(t, http.MethodPost, restorePath, body)
		require.Equal(t, http.StatusUnprocessableEntity, rr.Code, rr.Body.String())
		assert.Equal(t, restore.ErrNoPasswords.Reason, errorMessage(t, rr))
	}
	pending, err := restore.Pending(rg.live)
	require.NoError(t, err)
	assert.Nil(t, pending)

	preview := rg.do(t, http.MethodPost, "/api/v1/import/restore-preview", `{"backup_id":"bare"}`)
	require.Equal(t, http.StatusOK, preview.Code, preview.Body.String())
	answer := answerData(t, preview.Body.Bytes())
	assert.Equal(t, false, answer["valid"])
	assert.Equal(t, []any{restore.ErrNoPasswords.Reason}, answer["errors"])
}

func checkPutBackWithoutPasswords(t *testing.T, cfg provider.DatabaseConfig, hideFile bool) {
	rig := newPutBackRig(t, cfg, hideFile)
	addKitchen(t, rig.manager)
	made := rig.call(t, http.MethodPost, "/api/v1/export/backup",
		map[string]any{"name": "Bare", "format": "sqlite", "include_passwords": false})
	require.Equal(t, http.StatusOK, made.Code, made.Body.String())
	id, _ := answerData(t, made.Body.Bytes())["export_id"].(string)
	rig.changeDevices(t)

	preview := rig.call(t, http.MethodPost, "/api/v1/import/restore-preview", map[string]any{"backup_id": id})
	require.Equal(t, http.StatusOK, preview.Code, preview.Body.String())
	answer := answerData(t, preview.Body.Bytes())
	assert.Equal(t, false, answer["valid"])
	assert.Equal(t, []any{restore.ErrNoPasswords.Reason}, answer["errors"])

	rr := rig.putBack(t, id)
	require.Equal(t, http.StatusUnprocessableEntity, rr.Code, rr.Body.String())
	assert.Equal(t, restore.ErrNoPasswords.Reason, errorMessage(t, rr))
	assert.Equal(t, []string{"hall"}, rig.names(t))
	assert.Len(t, rig.backups(t), 1, "no copy of what is there was made for a refused restore")
}

func TestRestoreRefusesABackupWithoutPasswords_AtOnce(t *testing.T) {
	checkPutBackWithoutPasswords(t, sqliteExportConfig(t), true)
}
