package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	stdsync "sync"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/api/middleware"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/gate"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/sync"
)

// putBackRig is a whole server, routes and middleware, on a database without a file of its own.
type putBackRig struct {
	router  http.Handler
	handler *Handler
	manager *database.Manager
	server  *database.Manager
	forgot  int
}

func newPutBackRig(t *testing.T, cfg provider.DatabaseConfig, hideFile bool) *putBackRig {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	return newPutBackRigLogging(t, cfg, hideFile, logger)
}

func newPutBackRigLogging(t *testing.T, cfg provider.DatabaseConfig, hideFile bool, logger *logging.Logger) *putBackRig {
	t.Helper()
	server, err := database.NewManagerWithLogger(cfg, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })
	// The server's heartbeat reads the hooks of its handle, and a test adds hooks. So the handlers work
	// on a second handle without a heartbeat, and only the server list is that of the listed server.
	manager, err := database.NewManagerKeepingRestore(cfg, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })

	root := t.TempDir()
	engine := backupEngine(t, manager, hideFile, root, logger)
	rig := &putBackRig{manager: manager, server: server}
	rig.handler = NewHandlerWithLogger(manager, testShellyService(t, manager), testNotificationHandler(t, manager), nil, logger)
	t.Cleanup(rig.handler.WaitBackground)
	rig.handler.ExportHandlers = NewSyncHandlers(engine, logger)
	rig.handler.ExportHandlers.SetExportBaseDir(root)
	rig.handler.ImportHandlers = NewImportHandlers(engine, logger)
	rig.handler.ImportHandlers.SetPutBack(manager, rig.handler.Gate(), func() { rig.forgot++ })
	rig.handler.ImportHandlers.live.servers = server.OtherServers
	if !hideFile { // as a server is wired; a SQLite database stands in for another kind where it is hidden
		rig.handler.ImportHandlers.SetRestoreDatabase(cfg)
	}
	rig.handler.SetAdminAPIKey("admin-test-key")
	rig.handler.ShareAdminKey()
	rig.router = SetupRoutesWithLogger(rig.handler, logger)
	return rig
}

func (rig *putBackRig) call(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var sent []byte
	if body != nil {
		var err error
		sent, err = json.Marshal(body)
		require.NoError(t, err)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(sent))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "putback-test")
	req.Header.Set("Authorization", "Bearer admin-test-key")
	rr := httptest.NewRecorder()
	rig.router.ServeHTTP(rr, req)
	return rr
}

// backUp makes a backup of what is there, and returns its id.
func (rig *putBackRig) backUp(t *testing.T, name string) string {
	t.Helper()
	rr := rig.call(t, http.MethodPost, "/api/v1/export/backup", map[string]any{"name": name, "format": "sqlite"})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	id, _ := answerData(t, rr.Body.Bytes())["export_id"].(string)
	return id
}

func (rig *putBackRig) putBack(t *testing.T, id string) *httptest.ResponseRecorder {
	t.Helper()
	return rig.call(t, http.MethodPost, restorePath, map[string]any{"backup_id": id})
}

func (rig *putBackRig) names(t *testing.T) []string {
	t.Helper()
	devices, err := rig.manager.GetDevices()
	require.NoError(t, err)
	names := []string{}
	for _, device := range devices {
		names = append(names, device.Name)
	}
	sort.Strings(names)
	return names
}

func (rig *putBackRig) backups(t *testing.T) []database.ExportHistory {
	t.Helper()
	var records []database.ExportHistory
	require.NoError(t, rig.manager.GetDB().Order("id").Find(&records).Error)
	return records
}

// changeDevices removes the kitchen and adds a hall.
func (rig *putBackRig) changeDevices(t *testing.T) {
	t.Helper()
	require.NoError(t, rig.manager.GetDB().Exec("DELETE FROM devices").Error)
	require.NoError(t, rig.manager.AddDevice(&database.Device{IP: "192.0.2.2", MAC: "AA0000000002", Type: "SHSW-1", Name: "hall", Status: "online", Settings: "{}", LastSeen: time.Now()}))
}

func errorMessage(t *testing.T, rr *httptest.ResponseRecorder) string {
	t.Helper()
	var answer struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &answer), rr.Body.String())
	return answer.Error.Message
}

func checkPutBack(t *testing.T, cfg provider.DatabaseConfig, hideFile bool) {
	rig := newPutBackRig(t, cfg, hideFile)
	addKitchen(t, rig.manager)
	id := rig.backUp(t, "Monday")
	rig.changeDevices(t)

	preview := rig.call(t, http.MethodPost, "/api/v1/import/restore-preview", map[string]any{"backup_id": id})
	require.Equal(t, http.StatusOK, preview.Code, preview.Body.String())
	assert.Equal(t, map[string]any{"devices": 1.0, "templates": 0.0, "devices_only_here": 1.0, "devices_only_in_file": 1.0},
		answerData(t, preview.Body.Bytes())["content"])
	assert.Equal(t, []string{"hall"}, rig.names(t), "a check changes nothing")

	rr := rig.putBack(t, id)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, "Before putting back Monday", answerData(t, rr.Body.Bytes())["kept_as"])
	assert.Equal(t, []string{"kitchen"}, rig.names(t))
	assert.Equal(t, 1, rig.forgot)

	status := rig.call(t, http.MethodGet, restorePath, nil)
	require.Equal(t, http.StatusOK, status.Code, status.Body.String())
	last, _ := answerData(t, status.Body.Bytes())["last_result"].(map[string]any)
	assert.Equal(t, "applied", last["status"])
	assert.Equal(t, "Monday", last["name"])

	// The copy made before it gives back what was there.
	backups := rig.backups(t)
	require.Len(t, backups, 2)
	assert.Equal(t, "Before putting back Monday", backups[1].Name)
	rr = rig.putBack(t, backups[1].ExportID)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, []string{"hall"}, rig.names(t))
}

func TestPutBack_DatabaseWithoutOwnFile(t *testing.T) {
	checkPutBack(t, sqliteExportConfig(t), true)
}

func TestPutBackProviders(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			checkPutBack(t, serverExportConfig(t, name), false)
		})
		t.Run(name+" without passwords", func(t *testing.T) {
			checkPutBackWithoutPasswords(t, serverExportConfig(t, name), false)
		})
		t.Run(name+" without passwords, nothing changed", func(t *testing.T) {
			checkPutBackKeepsAll(t, serverExportConfig(t, name))
		})
	}
}

// The file is SQLite and the saved rows are a database server's: where nothing changed, they read the
// same, and every password is kept, also one of a template that names no server.
func checkPutBackKeepsAll(t *testing.T, cfg provider.DatabaseConfig) {
	rig := newPutBackRig(t, cfg, false)
	addWithPassword(t, rig.manager)
	rig.elsewhere(t)
	only := &configuration.ConfigTemplate{Name: "only", Scope: "device_type", DeviceType: "SHSW-1", Generation: 2,
		IsDefault: true, Variables: json.RawMessage(`[{"name":"room","default_value":"cellar"}]`),
		Config: json.RawMessage(`{"mqtt":{"pass":"made-up-only-1219"}}`)}
	require.NoError(t, rig.manager.GetDB().Create(only).Error)
	require.NoError(t, rig.manager.GetDB().Model(&database.Device{}).Where("name = ?", "cellar").
		UpdateColumn("template_ids", fmt.Sprintf("[%d]", only.ID)).Error)
	id := rig.backUpWithout(t, "Bare")

	rr := rig.putBack(t, id)

	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Empty(t, answerData(t, rr.Body.Bytes())["need_password"])
}

func TestPutBack_Refusals(t *testing.T) {
	wait := gateWait
	gateWait = 50 * time.Millisecond
	t.Cleanup(func() { gateWait = wait })

	for name, c := range map[string]struct {
		arrange func(t *testing.T, rig *putBackRig, cfg provider.DatabaseConfig, id string)
		status  int
		message string
	}{
		"another server": {func(t *testing.T, _ *putBackRig, cfg provider.DatabaseConfig, _ string) {
			newPutBackRig(t, cfg, true)
		}, http.StatusConflict, "Stop the other Shelly Manager servers first: 2 run on this database. Nothing was changed."},
		"a running setup": {func(t *testing.T, rig *putBackRig, _ provider.DatabaseConfig, _ string) {
			running := true
			require.NoError(t, rig.manager.GetDB().Create(&database.ProvisioningSession{Running: &running}).Error)
		}, http.StatusConflict, "End the setup of new devices first. Nothing was changed."},
		"a device still being configured": {func(t *testing.T, rig *putBackRig, _ provider.DatabaseConfig, _ string) {
			require.NoError(t, rig.manager.GetDB().Create(&database.ProvisioningSessionDevice{
				Network: "shelly1-123456", State: database.SessionDone, JoinSince: time.Now().UnixMilli()}).Error)
		}, http.StatusConflict,
			"Devices that just got the Wi-Fi are still being configured. Try again in a few minutes. Nothing was changed."},
		"a setup whose report is not on its row yet": {func(t *testing.T, rig *putBackRig, _ provider.DatabaseConfig, _ string) {
			db, session := rig.manager.GetDB(), &database.ProvisioningSession{}
			require.NoError(t, db.Create(session).Error)
			require.NoError(t, db.Create(&database.ProvisioningTask{TaskID: "made-up-task", Status: "completed",
				UpdatedAt: time.Now()}).Error)
			require.NoError(t, db.Create(&database.ProvisioningSessionDevice{SessionID: session.ID,
				Network: "shelly1-123456", MAC: "AA0000000009", State: database.SessionSettingUp,
				TaskID: "made-up-task"}).Error)
		}, http.StatusConflict,
			"Devices that just got the Wi-Fi are still being configured. Try again in a few minutes. Nothing was changed."},
		"something running": {func(t *testing.T, rig *putBackRig, _ provider.DatabaseConfig, _ string) {
			leave, ok := rig.handler.Gate().Enter()
			require.True(t, ok)
			t.Cleanup(leave)
		}, http.StatusConflict, "Something is still running. Try again when it has ended. Nothing was changed."},
		"this server is not listed": {func(t *testing.T, rig *putBackRig, _ provider.DatabaseConfig, _ string) {
			// The handlers' handle listed no server; the heartbeat would list a deleted row again.
			rig.handler.ImportHandlers.live.servers = rig.manager.OtherServers
		}, http.StatusConflict, "This server is not listed on the database. Try again in a moment. Nothing was changed."},
		"a second put back": {func(_ *testing.T, rig *putBackRig, _ provider.DatabaseConfig, _ string) {
			rig.handler.ImportHandlers.live.running = true
		}, http.StatusConflict, "A backup is already being put back. Nothing was changed."},
		"no backup": {func(t *testing.T, rig *putBackRig, _ provider.DatabaseConfig, id string) {
			require.NoError(t, rig.manager.GetDB().Model(&database.ExportContent{}).Where("export_id = ?", id).
				Update("content", []byte("not a database")).Error)
		}, http.StatusUnprocessableEntity, "This file is damaged or is no backup. Nothing was changed."},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := sqliteExportConfig(t)
			rig := newPutBackRig(t, cfg, true)
			addKitchen(t, rig.manager)
			id := rig.backUp(t, "Monday")
			rig.changeDevices(t)
			c.arrange(t, rig, cfg, id)

			rr := rig.putBack(t, id)

			assert.Equal(t, c.status, rr.Code, rr.Body.String())
			assert.Equal(t, c.message, errorMessage(t, rr))
			assert.Equal(t, []string{"hall"}, rig.names(t))
			assert.Len(t, rig.backups(t), 1, "no copy is made for a put back that does not start")
			assert.Zero(t, rig.forgot)
		})
	}
}

func TestPutBack_ARefusedRow(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	addKitchen(t, rig.manager)
	old := rig.backUp(t, "old")
	id := rig.backUp(t, "Monday")
	// A backup that the next cleanup drops.
	require.NoError(t, rig.manager.GetDB().Model(&database.ExportHistory{}).Where("export_id = ?", old).
		Update("created_at", time.Now().AddDate(0, 0, -31)).Error)
	rig.changeDevices(t)
	require.NoError(t, rig.manager.GetDB().Exec("CREATE TRIGGER refuse BEFORE INSERT ON devices BEGIN SELECT RAISE(ABORT, 'no'); END").Error)

	rr := rig.putBack(t, id)

	const message = "The database did not take a row of devices. The server log says why. Nothing was changed."
	assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, rr.Body.String())
	assert.Equal(t, message, errorMessage(t, rr))
	assert.Equal(t, []string{"hall"}, rig.names(t))
	assert.Len(t, rig.backups(t), 2, "no copy stays, and no older backup is dropped for it")
	assert.Zero(t, rig.forgot)
	last := rig.lastResult(t)
	assert.Equal(t, "failed", last["status"])
	assert.Equal(t, message, last["error"])
	assert.Nil(t, last["kept_as"])
}

func (rig *putBackRig) lastResult(t *testing.T) map[string]any {
	t.Helper()
	last, _ := answerData(t, rig.call(t, http.MethodGet, restorePath, nil).Body.Bytes())["last_result"].(map[string]any)
	return last
}

const (
	notKnown   = "It is not known whether the backup was put back: look at the devices before you try again."
	unknownEnd = notKnown + " What was there was kept as 'Before putting back Monday'."
)

// An error that is no refused row can come after the database has committed.
func TestPutBack_AnEndThatIsNotKnown(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	addKitchen(t, rig.manager)
	id := rig.backUp(t, "Monday")
	rig.changeDevices(t)
	require.NoError(t, rig.manager.GetDB().Exec("CREATE TRIGGER refuse BEFORE DELETE ON devices BEGIN SELECT RAISE(ABORT, 'no'); END").Error)

	rr := rig.putBack(t, id)

	assert.Equal(t, http.StatusInternalServerError, rr.Code, rr.Body.String())
	assert.Equal(t, unknownEnd, errorMessage(t, rr))
	assert.Len(t, rig.backups(t), 2, "the copy stays")
	assert.Equal(t, 1, rig.forgot, "the rows may be other rows now")
	assert.Equal(t, "Before putting back Monday", rig.lastResult(t)["kept_as"])
	assert.Equal(t, "unknown", rig.lastResult(t)["status"])
	assert.Equal(t, notKnown, rig.lastResult(t)["error"])
}

// The work goes on without the browser, so it needs an end of its own, wherever it hangs.
func TestPutBack_ItsOwnDeadline(t *testing.T) {
	limit := putBackLimit
	putBackLimit = 8 * time.Second
	t.Cleanup(func() { putBackLimit = limit })

	for name, c := range map[string]struct{ statement, message string }{
		"emptying a table": {"DELETE FROM `devices`", unknownEnd},
		"writing a row":    {"INSERT INTO `devices`", unknownEnd},
		"making the copy":  {"", "A copy of what is there now could not be made. Nothing was changed."},
	} {
		t.Run(name, func(t *testing.T) {
			rig := newPutBackRig(t, sqliteExportConfig(t), true)
			addKitchen(t, rig.manager)
			id := rig.backUp(t, "Monday")
			rig.changeDevices(t)
			var ended error // why the context of the statement that hangs ended
			hang := func(tx *gorm.DB) {
				select {
				case <-tx.Statement.Context.Done():
				case <-time.After(30 * time.Second):
				}
				ended = tx.Statement.Context.Err()
			}
			written, read := rig.manager.GetDB().Callback().Raw(), rig.manager.GetDB().Callback().Row()
			if c.statement != "" {
				require.NoError(t, written.Before("gorm:raw").Register("test:hang", func(tx *gorm.DB) {
					if strings.HasPrefix(tx.Statement.SQL.String(), c.statement) {
						hang(tx)
					}
				}))
			} else { // the copy reads the tables row by row
				require.NoError(t, read.Before("gorm:row").Register("test:hang", func(tx *gorm.DB) {
					if tx.Statement.Table == "devices" {
						hang(tx)
					}
				}))
			}
			start := time.Now()

			rr := rig.putBack(t, id)

			assert.ErrorIs(t, ended, context.DeadlineExceeded)
			assert.Less(t, time.Since(start), 25*time.Second)
			assert.Equal(t, http.StatusInternalServerError, rr.Code, rr.Body.String())
			assert.Equal(t, c.message, errorMessage(t, rr))
			require.NoError(t, written.Remove("test:hang"))
			require.NoError(t, read.Remove("test:hang"))
			assert.Equal(t, []string{"hall"}, rig.names(t))
			assert.Equal(t, http.StatusOK, rig.call(t, http.MethodGet, "/api/v1/devices", nil).Code, "the gate is open again")
		})
	}
}

// A statement without the deadline could keep the gate closed for good.
func TestPutBack_EveryStatementHasTheDeadline(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	addKitchen(t, rig.manager)
	id := rig.backUp(t, "Monday")
	var without []string
	note := func(tx *gorm.DB) {
		if leave, open := rig.handler.Gate().Enter(); open {
			leave()
			return
		}
		if _, limited := tx.Statement.Context.Deadline(); !limited {
			without = append(without, tx.Statement.SQL.String())
		}
	}
	callbacks := rig.manager.GetDB().Callback()
	require.NoError(t, callbacks.Raw().After("gorm:raw").Register("test:note", note))
	require.NoError(t, callbacks.Query().After("gorm:query").Register("test:note", note))
	require.NoError(t, callbacks.Row().After("gorm:row").Register("test:note", note))
	require.NoError(t, callbacks.Create().After("gorm:create").Register("test:note", note))
	require.NoError(t, callbacks.Update().After("gorm:update").Register("test:note", note))
	require.NoError(t, callbacks.Delete().After("gorm:delete").Register("test:note", note))

	require.Equal(t, http.StatusOK, rig.putBack(t, id).Code)

	assert.Empty(t, without)
}

func TestPutBack_NeedsTheAdminKey(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	addKitchen(t, rig.manager)
	id := rig.backUp(t, "Monday")
	rig.changeDevices(t)

	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, restorePath, `{"backup_id":"` + id + `"}`},
		{http.MethodPost, restorePath, `{"backup_id":"` + id + `","dry_run":true}`},
		{http.MethodPost, "/api/v1/import/restore-preview", `{"backup_id":"` + id + `"}`},
		{http.MethodGet, restorePath, ""},
	} {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "putback-test")
		rr := httptest.NewRecorder()
		rig.router.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code, c.method+" "+c.path)
	}
	assert.Equal(t, []string{"hall"}, rig.names(t))
	assert.Len(t, rig.backups(t), 1)
}

// A server that puts a backup back at once has no staged restore to cancel.
func TestPutBack_NothingToCancel(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)

	rr := rig.call(t, http.MethodDelete, restorePath, nil)

	assert.Equal(t, http.StatusNotImplemented, rr.Code, rr.Body.String())
	assert.Equal(t, "Nothing is staged to cancel: a backup is put back at once.", errorMessage(t, rr))
}

func TestPutBack_ADamagedFileIsTheLastResult(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	addKitchen(t, rig.manager)
	id := rig.backUp(t, "Monday")
	require.Equal(t, http.StatusOK, rig.putBack(t, id).Code)
	require.NoError(t, rig.manager.GetDB().Model(&database.ExportContent{}).Where("export_id = ?", id).
		Update("content", []byte("not a database")).Error)

	dry := rig.call(t, http.MethodPost, restorePath, map[string]any{"backup_id": id, "dry_run": true})
	require.Equal(t, http.StatusUnprocessableEntity, dry.Code, dry.Body.String())
	assert.Equal(t, "applied", rig.lastResult(t)["status"], "a dry run changes no result")

	require.Equal(t, http.StatusUnprocessableEntity, rig.putBack(t, id).Code)

	assert.Equal(t, "failed", rig.lastResult(t)["status"])
	assert.Equal(t, "This file is damaged or is no backup. Nothing was changed.", rig.lastResult(t)["error"])
}

// A SQLite database in memory or named by a URI has no file to replace, and takes no live put back.
func TestPutBack_SQLiteWithoutAFile(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	addKitchen(t, rig.manager)
	id := rig.backUp(t, "Monday")
	for _, name := range []string{"sqlite", "SQLite3", " Sqlite "} { // as the server itself reads the setting
		rig.handler.ImportHandlers.SetRestoreDatabase(provider.DatabaseConfig{Provider: name, DSN: "file::memory:"})

		rr := rig.putBack(t, id)

		assert.Equal(t, http.StatusNotImplemented, rr.Code, "%q: %s", name, rr.Body.String())
		assert.Equal(t, "Restore is not available for this database", errorMessage(t, rr))
	}
}

// The copy made first may push old backups out of the list, but not the one that is put back.
func TestPutBack_TheCopyKeepsTheBackupInUse(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	addKitchen(t, rig.manager)
	id := rig.backUp(t, "old")
	require.NoError(t, rig.manager.GetDB().Model(&database.ExportHistory{}).Where("export_id = ?", id).
		Update("created_at", time.Now().AddDate(0, 0, -31)).Error)

	rr := rig.putBack(t, id)

	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	backups := rig.backups(t)
	require.Len(t, backups, 2)
	assert.Equal(t, id, backups[0].ExportID)
}

func TestPutBack_ACopyThatIsTooLarge(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	addKitchen(t, rig.manager)
	id := rig.backUp(t, "Monday")
	rig.changeDevices(t)
	random := make([]byte, 45<<20) // compresses to more than the 32 MiB that the database keeps
	_, err := rand.Read(random)
	require.NoError(t, err)
	require.NoError(t, rig.manager.GetDB().Exec("INSERT INTO config_templates (name, scope, config) VALUES ('big', 'global', ?)",
		[]byte(`{"a":"`+base64.StdEncoding.EncodeToString(random)+`"}`)).Error)

	rr := rig.putBack(t, id)

	assert.Equal(t, http.StatusInternalServerError, rr.Code, rr.Body.String())
	assert.Equal(t, "A copy of what is there now could not be made. Nothing was changed.", errorMessage(t, rr))
	assert.Equal(t, []string{"hall"}, rig.names(t))
	assert.Zero(t, rig.forgot)
	backups := rig.backups(t)
	assert.Contains(t, backups[len(backups)-1].ErrorMessage, sync.ErrExportTooLarge.Error(), "refused for its size")
}

// A file made while a search ran holds that search as running.
func TestPutBack_ASearchThatRanWhenTheFileWasMade(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	db := rig.manager.GetDB()
	claimed, err := database.ClaimDeviceSearch(db, &database.DeviceSearch{RunID: "then"}, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	require.True(t, claimed)
	id := rig.backUp(t, "during a search")
	require.NoError(t, db.Exec("DELETE FROM device_searches").Error)

	rr := rig.putBack(t, id)

	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	search, err := database.LastDeviceSearch(db)
	require.NoError(t, err)
	assert.Equal(t, "then", search.RunID)
	assert.Equal(t, database.SearchStopped, search.Status(time.Now()))
	claimed, err = database.ClaimDeviceSearch(db, &database.DeviceSearch{RunID: "now"}, time.Now())
	require.NoError(t, err)
	assert.True(t, claimed)
}

// While the gate is closed, everything that uses the database is told to wait; the health checks and
// the status of the put back answer.
func TestPutBack_ClosedGate(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	open, err := rig.handler.Gate().Close(context.Background())
	require.NoError(t, err)

	rr := rig.call(t, http.MethodGet, "/api/v1/devices", nil)
	assert.Equal(t, http.StatusServiceUnavailable, rr.Code)
	assert.Equal(t, "A backup is being put back. Try again in a moment.", errorMessage(t, rr))
	for _, path := range []string{"/livez", "/healthz", "/readyz", "/version", "/api/v1/version", restorePath} {
		assert.Equal(t, http.StatusOK, rig.call(t, http.MethodGet, path, nil).Code, path)
	}
	testMode := httptest.NewRecorder()
	SetupTestModeRoutes(rig.handler, logging.GetDefault()).ServeHTTP(testMode, httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil))
	assert.Equal(t, http.StatusServiceUnavailable, testMode.Code, "the test-mode router holds the gate too")
	open()
	assert.Equal(t, http.StatusOK, rig.call(t, http.MethodGet, "/api/v1/devices", nil).Code)
}

// Other requests beside a put back that is really at work, and not only a gate closed by the test.
func TestPutBack_WhileOneRuns(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	addKitchen(t, rig.manager)
	id := rig.backUp(t, "Monday")
	rig.changeDevices(t)
	inside, release := make(chan struct{}), make(chan struct{})
	var once stdsync.Once
	require.NoError(t, rig.manager.GetDB().Callback().Raw().Before("gorm:raw").Register("test:hold", func(tx *gorm.DB) {
		if strings.HasPrefix(tx.Statement.SQL.String(), "DELETE FROM `devices`") {
			once.Do(func() {
				close(inside)
				<-release
			})
		}
	}))
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- rig.putBack(t, id) }()
	select {
	case <-inside:
	case rr := <-done:
		t.Fatalf("the put back ended before it emptied a table: %s", rr.Body.String())
	}

	assert.Equal(t, http.StatusServiceUnavailable, rig.call(t, http.MethodGet, "/api/v1/devices", nil).Code)
	second := rig.putBack(t, id)
	assert.Equal(t, http.StatusConflict, second.Code, second.Body.String())
	assert.Equal(t, "A backup is already being put back. Nothing was changed.", errorMessage(t, second))
	status := rig.call(t, http.MethodGet, restorePath, nil)
	assert.Equal(t, true, answerData(t, status.Body.Bytes())["running"])

	close(release)
	first := <-done
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	assert.Equal(t, []string{"kitchen"}, rig.names(t))
	assert.Equal(t, http.StatusOK, rig.call(t, http.MethodGet, "/api/v1/devices", nil).Code)
}

// A check of the devices goes on after its request is answered, and holds the gate until it ends.
func TestPutBack_GateWaitsForACheckOfTheDevices(t *testing.T) {
	handler, db := checkHandler(t)
	reading, release := make(chan struct{}), make(chan struct{})
	var once stdsync.Once
	address := readOnlyDevice(t, 1, "020000000031", "plug", func() {
		once.Do(func() { close(reading) })
		<-release
	})
	deviceAt(t, db, address, "02:00:00:00:00:31")
	start(t, handler.CheckDevicesHandler, "/api/v1/devices/check")
	<-reading

	short, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := handler.Gate().Close(short)
	assert.ErrorIs(t, err, gate.ErrBusy)

	close(release)
	handler.WaitBackground()
	open, err := handler.Gate().Close(context.Background())
	require.NoError(t, err)
	open()
}

// A request that timed out is answered, but its handler goes on: the gate waits for the handler.
func TestPutBack_GateWaitsForAHandlerPastItsDeadline(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	security := middleware.DefaultSecurityConfig()
	security.RequestTimeout = 20 * time.Millisecond
	router := mux.NewRouter()
	routes := router.PathPrefix("/").Subrouter()
	protect(routes, rig.handler, logging.GetDefault(), security, middleware.DefaultValidationConfig())
	release, done := make(chan struct{}), make(chan struct{})
	routes.HandleFunc("/slow", func(http.ResponseWriter, *http.Request) {
		defer close(done)
		<-release
	})
	req := httptest.NewRequest(http.MethodGet, "/slow", nil)
	req.Header.Set("User-Agent", "putback-test")
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	require.Equal(t, http.StatusRequestTimeout, rr.Code)

	short, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := rig.handler.Gate().Close(short)
	assert.ErrorIs(t, err, gate.ErrBusy)

	close(release)
	<-done
	open, err := rig.handler.Gate().Close(context.Background())
	require.NoError(t, err)
	open()
}
