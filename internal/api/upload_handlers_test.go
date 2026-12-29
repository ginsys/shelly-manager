package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/sync"
)

const uploadPath = "/api/v1/import/backup-file"

func uploadRequest(t *testing.T, filename string, content []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", filename)
	require.NoError(t, err)
	_, err = part.Write(content)
	require.NoError(t, err)
	require.NoError(t, form.Close())
	req := httptest.NewRequest(http.MethodPost, uploadPath, &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("User-Agent", "upload-test")
	req.Header.Set("Authorization", "Bearer admin-test-key")
	return req
}

func (rig *putBackRig) upload(t *testing.T, filename string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	rig.router.ServeHTTP(rr, uploadRequest(t, filename, content))
	return rr
}

func (rig *putBackRig) download(t *testing.T, id string) []byte {
	t.Helper()
	rr := rig.call(t, http.MethodGet, "/api/v1/export/backup/"+id+"/download", nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	return rr.Body.Bytes()
}

// madeElsewhere is a backup file that the page made on another database, which holds the kitchen.
func madeElsewhere(t *testing.T) []byte {
	t.Helper()
	other := newPutBackRig(t, sqliteExportConfig(t), true)
	addKitchen(t, other.manager)
	made := other.call(t, http.MethodPost, "/api/v1/export/backup", map[string]any{
		"name": "elsewhere", "format": "sqlite",
		"config": map[string]any{"compression": true, "compression_algo": "gzip"},
	})
	require.Equal(t, http.StatusOK, made.Code, made.Body.String())
	id, _ := answerData(t, made.Body.Bytes())["export_id"].(string)
	return other.download(t, id)
}

// checkUploadPutBack uploads file into a database that is put back while the server runs.
func checkUploadPutBack(t *testing.T, cfg provider.DatabaseConfig, hideFile bool, file []byte) {
	rig := newPutBackRig(t, cfg, hideFile)
	rig.changeDevices(t)

	rr := rig.upload(t, "My house.sqlite.gz", file)

	require.Equal(t, http.StatusCreated, rr.Code, rr.Body.String())
	id, _ := answerData(t, rr.Body.Bytes())["backup_id"].(string)
	assert.Equal(t, []string{"hall"}, rig.names(t), "an upload changes nothing")
	records := rig.backups(t)
	require.Len(t, records, 1)
	assert.Equal(t, "My house", records[0].Name)
	assert.Equal(t, "Uploaded from a file", records[0].Description)
	assert.Equal(t, "backup", records[0].PluginName)
	assert.Equal(t, 1, records[0].RecordCount)
	assert.Equal(t, file, rig.download(t, id))
	list := rig.call(t, http.MethodGet, "/api/v1/export/backups", nil)
	assert.Contains(t, list.Body.String(), `"description":"Uploaded from a file"`)

	put := rig.putBack(t, id)
	require.Equal(t, http.StatusOK, put.Code, put.Body.String())
	assert.Equal(t, []string{"kitchen"}, rig.names(t))
}

func TestUpload_DatabaseWithoutOwnFile(t *testing.T) {
	checkUploadPutBack(t, sqliteExportConfig(t), true, madeElsewhere(t))
}

func TestUploadProviders(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			checkUploadPutBack(t, serverExportConfig(t, name), false, madeElsewhere(t))
		})
	}
}

// With SQLite the upload is a file in the backup directory, which a restore stages as any other.
func TestUpload_SQLite(t *testing.T) {
	file := madeElsewhere(t)
	cfg := sqliteExportConfig(t)
	rig := newPutBackRig(t, cfg, false)
	rig.changeDevices(t)

	rr := rig.upload(t, "house.sqlite.gz", file)

	require.Equal(t, http.StatusCreated, rr.Code, rr.Body.String())
	id, _ := answerData(t, rr.Body.Bytes())["backup_id"].(string)
	records := rig.backups(t)
	require.Len(t, records, 1)
	assert.Regexp(t, backupFileName, filepath.Base(records[0].FilePath))
	assert.True(t, strings.HasSuffix(records[0].FilePath, ".sqlite.gz"), records[0].FilePath)
	var stored int64
	require.NoError(t, rig.manager.GetDB().Model(&database.ExportContent{}).Count(&stored).Error)
	assert.Zero(t, stored)
	assert.Equal(t, file, rig.download(t, id))

	staged := rig.call(t, http.MethodPost, restorePath, map[string]any{"backup_id": id})
	require.Equal(t, http.StatusAccepted, staged.Code, staged.Body.String())
	pending, err := restore.Pending(cfg.DSN)
	require.NoError(t, err)
	require.NotNil(t, pending)

	removed := rig.call(t, http.MethodDelete, "/api/v1/export/backup/"+id, nil)
	require.Less(t, removed.Code, 300, removed.Body.String())
	assert.NoFileExists(t, records[0].FilePath)

	// What the next start does with what was staged.
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	require.True(t, restore.ApplyPending(cfg.DSN, logger))
	devices, err := openRestored(t, cfg.DSN).GetDevices()
	require.NoError(t, err)
	require.Len(t, devices, 1)
	assert.Equal(t, "kitchen", devices[0].Name)
}

// The configured directory can hold a link followed by "..". The entry names where the file is.
func TestUpload_ADirectoryBehindALink(t *testing.T) {
	base := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(base, "other", "data"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(base, "other", "data"), filepath.Join(base, "link")))
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	manager, err := database.NewManagerWithLogger(sqliteExportConfig(t), logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })
	engine := backupEngine(t, manager, false, base+"/link/../backups", logger)
	sent := filepath.Join(base, "sent.sqlite")
	require.NoError(t, os.WriteFile(sent, []byte("made up"), 0o600))

	_, err = engine.StoreUpload(context.Background(), sync.Upload{Path: sent, Name: "house"})

	require.NoError(t, err)
	var record database.ExportHistory
	require.NoError(t, manager.GetDB().First(&record).Error)
	assert.Equal(t, filepath.Join(base, "backups"), filepath.Dir(record.FilePath))
	assert.FileExists(t, record.FilePath)
}

// A failure of the server while the file comes in is answered as one while it is opened is.
func TestUpload_TheServerCannotTakeTheFile(t *testing.T) {
	for name, broken := range map[string]func(t *testing.T){
		"no temporary directory": func(t *testing.T) {
			t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "gone"))
		},
		"a directory it cannot write to": func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Skip("root writes anywhere")
			}
			old := syscall.Umask(0o200)
			t.Cleanup(func() { syscall.Umask(old) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			rig := newPutBackRig(t, sqliteExportConfig(t), false)
			broken(t)

			rr := rig.upload(t, "house.sqlite", []byte("made up"))

			require.Equal(t, http.StatusInternalServerError, rr.Code, rr.Body.String())
			assert.Contains(t, rr.Body.String(), "The server could not open this file as a backup; its log says why. Nothing was added.")
			assert.Empty(t, rig.backups(t))
		})
	}
}

// changedFile is a whole backup file with further statements run on it.
func changedFile(t *testing.T, statements ...string) []byte {
	t.Helper()
	packed, err := gzip.NewReader(bytes.NewReader(madeElsewhere(t)))
	require.NoError(t, err)
	plain, err := io.ReadAll(packed)
	require.NoError(t, err)
	dir := t.TempDir()
	path := filepath.Join(dir, "change.db")
	require.NoError(t, os.WriteFile(path, plain, 0o600))
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	for _, statement := range statements {
		require.NoError(t, db.Exec(statement).Error)
	}
	out := filepath.Join(dir, "out.sqlite")
	require.NoError(t, db.Exec("VACUUM INTO ?", out).Error)
	pool, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, pool.Close())
	content, err := os.ReadFile(out)
	require.NoError(t, err)
	return content
}

func TestUpload_Refusals(t *testing.T) {
	const larger = "This file is larger than 32 MiB, the most the page takes. Nothing was added."
	const damaged = "This file is damaged or is no backup. Nothing was added."
	const byCommand = " To put it back, stop the server and run this on the server itself: shelly-manager restore <file>"
	cases := map[string]struct {
		content func(t *testing.T) []byte
		status  int
		message string
	}{
		"no database": {func(*testing.T) []byte { return []byte("made up, no database") }, http.StatusUnprocessableEntity, damaged},
		// Above the limit of every other route, and at the limit of this one: read, and then refused as a file.
		"as large as allowed": {func(*testing.T) []byte { return make([]byte, 32<<20) }, http.StatusUnprocessableEntity, damaged},
		"one byte too large":  {func(*testing.T) []byte { return make([]byte, 32<<20+1) }, http.StatusRequestEntityTooLarge, larger},
		"far too large":       {func(*testing.T) []byte { return make([]byte, 40<<20) }, http.StatusRequestEntityTooLarge, larger},
		"a column is missing": {func(t *testing.T) []byte { return changedFile(t, "ALTER TABLE devices DROP COLUMN firmware") },
			http.StatusUnprocessableEntity, "This file is not a whole backup, or it is from a version before 0.7.0-beta.0. Nothing was added."},
		"a trigger": {func(t *testing.T) []byte {
			return changedFile(t, "CREATE TRIGGER t AFTER INSERT ON devices BEGIN DELETE FROM config_templates; END")
		}, http.StatusUnprocessableEntity, "This file holds something a backup never holds. Nothing was added."},
		"a newer version": {func(t *testing.T) []byte {
			return changedFile(t, "INSERT INTO schema_steps (number, name, finished_at) VALUES (999, 'later', 0)")
		}, http.StatusUnprocessableEntity, "This file is from a newer version of Shelly Manager. Nothing was added."},
		// Step 9 is not recorded, so the upgrade runs it, and an index has the name of its table.
		"an upgrade step fails": {func(t *testing.T) []byte {
			return changedFile(t, "DELETE FROM schema_steps WHERE number = 9", "DROP TABLE base_templates",
				"CREATE INDEX base_templates ON devices(id)")
		}, http.StatusUnprocessableEntity, "The server could not open this file as a backup; its log says why. Nothing was added."},
	}
	for kind, hideFile := range map[string]bool{"stored in the database": true, "a file of SQLite": false} {
		for name, c := range cases {
			t.Run(kind+"/"+name, func(t *testing.T) {
				content := c.content(t)
				rig := newPutBackRig(t, sqliteExportConfig(t), hideFile)
				temporary := t.TempDir()
				t.Setenv("TMPDIR", temporary)

				rr := rig.upload(t, "house.sqlite", content)

				want := c.message
				if !hideFile && c.status == http.StatusRequestEntityTooLarge {
					want += byCommand
				}
				assert.Equal(t, c.status, rr.Code, rr.Body.String())
				assert.Equal(t, want, errorMessage(t, rr))
				assertNothingAdded(t, rig, temporary)
			})
		}
	}
}

// A file that lacks an upgrade step is accepted: the step runs on the copy that is checked. It is also
// the control of the case above, whose file differs by the index only.
func TestUpload_AFileWithoutAStep(t *testing.T) {
	file := changedFile(t, "DELETE FROM schema_steps WHERE number = 9", "DROP TABLE base_templates")
	rig := newPutBackRig(t, sqliteExportConfig(t), true)

	rr := rig.upload(t, "house.sqlite", file)

	require.Equal(t, http.StatusCreated, rr.Code, rr.Body.String())
}

// assertNothingAdded checks that there is no entry, no file in the backup directory and nothing left
// of what the upload made to read the file.
func assertNothingAdded(t *testing.T, rig *putBackRig, temporary string) {
	t.Helper()
	assert.Empty(t, rig.backups(t))
	assert.Empty(t, filesIn(t, rig.handler.ExportHandlers.exportBaseDir))
	assert.Empty(t, filesIn(t, temporary))
}

// unread fails the test when the body of a request is read.
type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) {
	u.t.Error("the body was read")
	return 0, io.EOF
}

func TestUpload_NeedsTheAdminKey(t *testing.T) {
	for name, header := range map[string]string{"no key": "", "a wrong key": "Bearer other"} {
		t.Run(name, func(t *testing.T) {
			rig := newPutBackRig(t, sqliteExportConfig(t), true)
			req := httptest.NewRequest(http.MethodPost, uploadPath, unread{t})
			req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
			req.Header.Set("User-Agent", "upload-test")
			req.Header.Set("Authorization", header)
			rr := httptest.NewRecorder()

			rig.router.ServeHTTP(rr, req)

			assert.Equal(t, http.StatusUnauthorized, rr.Code, rr.Body.String())
			assert.Empty(t, rig.backups(t))
		})
	}
}

func TestUpload_OneAtATime(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	rig.handler.ImportHandlers.uploading.Lock()
	defer rig.handler.ImportHandlers.uploading.Unlock()

	rr := rig.upload(t, "house.sqlite", []byte("made up"))

	assert.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	assert.Equal(t, "Another file is being uploaded. Try again when it is done. Nothing was added.", errorMessage(t, rr))
}

// A request that ends before the file is stored leaves no entry and no file.
func TestUpload_AnEndedRequest(t *testing.T) {
	for kind, hideFile := range map[string]bool{"stored in the database": true, "a file of SQLite": false} {
		t.Run(kind, func(t *testing.T) {
			file := madeElsewhere(t)
			rig := newPutBackRig(t, sqliteExportConfig(t), hideFile)
			path := filepath.Join(t.TempDir(), "sent")
			require.NoError(t, os.WriteFile(path, file, 0o600))
			ended, end := context.WithCancel(context.Background())
			end()

			_, err := rig.handler.ImportHandlers.syncEngine.StoreUpload(ended, sync.Upload{Path: path, Packing: ".gz", Name: "house"})

			require.ErrorIs(t, err, context.Canceled)
			assert.Empty(t, rig.backups(t))
			assert.Empty(t, filesIn(t, rig.handler.ExportHandlers.exportBaseDir))
		})
	}
}

// The whole request is limited too, not only the field of the file, and also where it says no length.
func TestUpload_LimitsTheWholeRequest(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	require.NoError(t, form.WriteField("other", strings.Repeat("a", 33<<20)))
	part, err := form.CreateFormFile("file", "house.sqlite")
	require.NoError(t, err)
	_, err = part.Write([]byte("made up"))
	require.NoError(t, err)
	require.NoError(t, form.Close())
	req := uploadRequest(t, "house.sqlite", nil)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Body = io.NopCloser(&body)
	req.ContentLength = -1
	rr := httptest.NewRecorder()

	rig.router.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	assert.Empty(t, rig.backups(t))
}

func TestUpload_OtherRoutesKeepTheirLimit(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)

	rr := rig.call(t, http.MethodPost, "/api/v1/export/backup", map[string]any{"name": strings.Repeat("a", 10<<20)})

	assert.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
}

// The bound is 1 GiB: the answer is checked with the error itself, not with a file that large.
func TestUpload_UnpacksTooLarge(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	rr := httptest.NewRecorder()

	rig.handler.ImportHandlers.refuseUploadError(rr, uploadRequest(t, "house.sqlite", nil),
		&restore.CheckError{Reason: "made up", TooLarge: true})

	assert.Equal(t, http.StatusUnprocessableEntity, rr.Code)
	assert.Equal(t, "This file unpacks to more than 1 GiB. Nothing was added.", errorMessage(t, rr))
}

func TestUploadName(t *testing.T) {
	for sent, want := range map[string]string{
		"house.sqlite":                   "house",
		"House.SQLITE.GZ":                "House",
		`C:\made\up\house.sqlite.zip`:    "house",
		"ho\u202eus\x00e\n.db":           "house",
		".sqlite":                        "Uploaded backup",
		"":                               "Uploaded backup",
		strings.Repeat("é", 150) + ".db": strings.Repeat("é", 100),
		"bad\xffbytes.sqlite":            "badbytes",
	} {
		assert.Equal(t, want, uploadName(sent), "%q", sent)
	}
}
