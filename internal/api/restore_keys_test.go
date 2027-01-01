package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// Every key and password here is made up.

const otherWord = "made-up-password-of-elsewhere"

// madeUpKey is a key and the text an operator writes for it.
func madeUpKey(t *testing.T, fill byte) (*seal.Key, string) {
	t.Helper()
	raw := bytes.Repeat([]byte{fill}, 32)
	key, err := seal.NewKey(raw)
	require.NoError(t, err)
	return key, base64.StdEncoding.EncodeToString(raw)
}

// encryptedConfig is cfg with a key table, and key for the server that starts on it.
func encryptedConfig(t *testing.T, cfg provider.DatabaseConfig, key *seal.Key) provider.DatabaseConfig {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	manager, err := database.NewManagerWithLogger(cfg, logger)
	require.NoError(t, err)
	require.NoError(t, manager.GetDB().AutoMigrate(&database.EncryptionKey{}))
	require.NoError(t, manager.Close())
	cfg.Key = key
	return cfg
}

func keptSettings(t *testing.T, manager *database.Manager, name string) (settings string) {
	t.Helper()
	require.NoError(t, manager.GetDB().Raw("SELECT settings FROM devices WHERE name = ?", name).Row().Scan(&settings))
	return settings
}

// assertSealed asserts that the stored settings of the cellar are under key and hold word.
func assertSealed(t *testing.T, manager *database.Manager, key *seal.Key, word string) {
	t.Helper()
	stored := keptSettings(t, manager, "cellar")
	assert.NotContains(t, stored, word)
	assert.Contains(t, string(key.OpenText([]byte(stored))), word)
}

func checkRestoreWithKeys(t *testing.T, cfg provider.DatabaseConfig, hideFile bool) {
	keyA, _ := madeUpKey(t, 1)
	keyB, textB := madeUpKey(t, 2)
	_, textC := madeUpKey(t, 3)
	other := newPutBackRig(t, encryptedConfig(t, sqliteExportConfig(t), keyB), true)
	require.NoError(t, other.manager.AddDevice(&database.Device{IP: "192.0.2.3", MAC: "AA0000000003", Type: "SHSW-1",
		Name: "cellar", Settings: `{"auth_pass":"` + otherWord + `"}`, LastSeen: time.Now()}))
	assertSealed(t, other.manager, keyB, otherWord)
	file := other.download(t, other.backUp(t, "elsewhere"))

	logFile := filepath.Join(t.TempDir(), "server.log")
	logger, err := logging.New(logging.Config{Level: "debug", Format: "json", Output: logFile})
	require.NoError(t, err)
	cfg.LogLevel = "info"
	live := encryptedConfig(t, cfg, keyA)
	rig := newPutBackRigLogging(t, live, hideFile, logger)
	ih := rig.handler.ImportHandlers
	ih.key = keyA
	staged := ih.restoreLive != ""
	addWithPassword(t, rig.manager)
	assertSealed(t, rig.manager, keyA, backupWord)
	bare := rig.backUpWithout(t, "bare")

	var answers []string
	ask := func(code int, path string, body any) map[string]any {
		t.Helper()
		rr := rig.call(t, http.MethodPost, path, body)
		answers = append(answers, rr.Body.String())
		require.Equal(t, code, rr.Code, "%s: %s", path, rr.Body.String())
		if code >= http.StatusBadRequest {
			return nil
		}
		return answerData(t, rr.Body.Bytes())
	}
	uploaded := rig.upload(t, "elsewhere.sqlite", file)
	require.Equal(t, http.StatusCreated, uploaded.Code, uploaded.Body.String())
	answers = append(answers, uploaded.Body.String())
	assert.Equal(t, keyB.ID(), answerData(t, uploaded.Body.Bytes())["other_key"])
	id, _ := answerData(t, uploaded.Body.Bytes())["backup_id"].(string)
	restored, applied := http.StatusOK, func() *database.Manager { return rig.manager }
	if staged {
		ih.SetExportBaseDir(filepath.Dir(rig.backups(t)[0].FilePath))
		restored = http.StatusAccepted
		applied = func() *database.Manager {
			require.NoError(t, rig.manager.Close())
			require.NoError(t, rig.server.Close())
			restarted, startErr := database.NewManagerWithLogger(live, logger)
			require.NoError(t, startErr)
			t.Cleanup(func() { _ = restarted.Close() })
			return restarted
		}
	}

	preview := ask(http.StatusOK, "/api/v1/import/restore-preview", map[string]any{"backup_id": id})
	assert.Equal(t, keyB.ID(), preview["other_key"])
	assert.Equal(t, true, preview["valid"], "%v", preview["errors"])

	for reason, body := range map[string]map[string]any{
		"encrypted with another key (" + keyB.ID() + ")": {"backup_id": id},
		"The old key is not the key of this backup":      {"backup_id": id, "old_key": textC},
		"The old key is not 32 random bytes":             {"backup_id": id, "old_key": textB + "!"},
	} {
		for _, dryRun := range []bool{true, false} {
			body["dry_run"] = dryRun
			ask(http.StatusUnprocessableEntity, restorePath, body)
			assert.Contains(t, answers[len(answers)-1], reason)
		}
	}
	ask(http.StatusBadRequest, restorePath, map[string]any{"backup_id": id, "old_key": []string{textB}})
	broken := httptest.NewRequest(http.MethodPost, restorePath, bytes.NewReader([]byte(`{"old_key":"`+textB+`",`)))
	broken.Header.Set("Content-Type", "application/json")
	broken.Header.Set("User-Agent", "putback-test")
	broken.Header.Set("Authorization", "Bearer admin-test-key")
	rr := httptest.NewRecorder()
	rig.router.ServeHTTP(rr, broken)
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	answers = append(answers, rr.Body.String())
	// A handler that panics while it holds the key.
	engine := ih.syncEngine
	ih.syncEngine = nil
	ask(http.StatusInternalServerError, restorePath, map[string]any{"backup_id": id, "old_key": textB})
	ih.syncEngine = engine

	assertSealed(t, rig.manager, keyA, backupWord)
	ask(http.StatusOK, restorePath, map[string]any{"backup_id": id, "old_key": textB, "dry_run": true})
	// A backup without passwords gets the saved ones, and is encrypted with this server's key.
	if !staged {
		// It has no key to give up. That is refused before the gate closes, so nothing is written first.
		listed, closed := ih.live.servers, false
		ih.live.servers = func(ctx context.Context) (int, bool, error) {
			closed = true
			return listed(ctx)
		}
		ask(http.StatusUnprocessableEntity, restorePath, map[string]any{"backup_id": bare, "without_passwords": true})
		assert.False(t, closed, "the server was closed for a restore that is refused")
		ih.live.servers = listed
		ask(restored, restorePath, map[string]any{"backup_id": bare})
		assertSealed(t, rig.manager, keyA, backupWord)
	}
	ask(restored, restorePath, map[string]any{"backup_id": id, "old_key": textB})
	if staged {
		files, readErr := os.ReadDir(restore.Dir(live.DSN))
		require.NoError(t, readErr)
		for _, entry := range files {
			held, fileErr := os.ReadFile(filepath.Join(restore.Dir(live.DSN), entry.Name()))
			require.NoError(t, fileErr)
			assert.NotContains(t, string(held), textB, entry.Name())
			assert.NotContains(t, string(held), otherWord, entry.Name())
		}
	}
	manager := applied()
	assertSealed(t, manager, keyA, otherWord)

	if !staged {
		ask(restored, restorePath, map[string]any{"backup_id": id, "without_passwords": true})
		assert.Contains(t, keptSettings(t, manager, "cellar"), seal.Lost)
		answers = append(answers, rig.call(t, http.MethodGet, restorePath, nil).Body.String())
		after := rig.download(t, rig.backUp(t, "after"))
		assert.NotContains(t, string(after), textB, "a record holds the old key")
	}
	logged, err := os.ReadFile(logFile)
	require.NoError(t, err)
	require.Contains(t, string(logged), restorePath, "the log records no request, so it shows nothing")
	require.Contains(t, string(logged), "panic", "the panic was not logged, so it shows nothing")
	assert.NotContains(t, string(logged), textB, "the log holds the old key")
	for _, answer := range answers {
		assert.NotContains(t, answer, textB)
	}
}

// With SQLite the restore is staged and applied at the next start; without a file of its own it is put
// back while the server runs.
func TestRestoreWithKeys_SQLite(t *testing.T) {
	t.Run("at the next start", func(t *testing.T) { checkRestoreWithKeys(t, sqliteExportConfig(t), false) })
	t.Run("while the server runs", func(t *testing.T) { checkRestoreWithKeys(t, sqliteExportConfig(t), true) })
}

func TestRestoreWithKeysProviders(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) { checkRestoreWithKeys(t, serverExportConfig(t, name), false) })
	}
}
