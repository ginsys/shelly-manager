package sync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	syncpkg "sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// writerPlugin writes below the export directory, as the file and directory plugins do: a file of
// size bytes, or with tree a marked directory that holds one.
type writerPlugin struct {
	MockPlugin
	size     int
	tree     bool
	root     string
	sawModes []os.FileMode
	mu       syncpkg.Mutex
}

func (p *writerPlugin) SetBaseDir(dir string) { p.root = dir }

func (p *writerPlugin) Export(_ context.Context, _ *ExportData, config ExportConfig) (*ExportResult, error) {
	dir, _ := config.Config["output_path"].(string)
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(p.root, dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.sawModes = append(p.sawModes, info.Mode().Perm())
	p.mu.Unlock()

	id := uuid.NewString()
	path := filepath.Join(dir, "out-"+id+".txt")
	if p.tree {
		path = filepath.Join(dir, "tree")
		if err := os.MkdirAll(path, 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(path, ExportDirMarker), nil, 0o600); err != nil {
			return nil, err
		}
	}
	file := path
	if p.tree {
		file = filepath.Join(path, "data.txt")
	}
	// Random bytes, so that a zip is not smaller than the limit the test sets.
	data := []byte(strings.Repeat(uuid.NewString(), p.size/36+1))[:p.size]
	if p.tree {
		for i := range data {
			data[i] = byte(uuid.New()[0])
		}
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		return nil, err
	}
	return &ExportResult{Success: true, ExportID: id, PluginName: "writer", Format: "txt",
		OutputPath: path, FileSize: int64(p.size), CreatedAt: time.Now()}, nil
}

func writerEngine(t *testing.T, manager *database.Manager, plugin *writerPlugin) (*SyncEngine, string) {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	root := t.TempDir()
	engine := NewSyncEngine(manager, logger)
	engine.SetExportBaseDir(root)
	plugin.name, plugin.formats = "writer", []string{"txt"}
	require.NoError(t, engine.RegisterPlugin(plugin))
	return engine, root
}

func testEngine(t *testing.T, plugin *writerPlugin) (*SyncEngine, *database.Manager, string) {
	t.Helper()
	manager, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	engine, root := writerEngine(t, manager, plugin)
	return engine, manager, root
}

func writerRequest(outputPath string) ExportRequest {
	config := map[string]interface{}{}
	if outputPath != "" {
		config["output_path"] = outputPath
	}
	return ExportRequest{PluginName: "writer", Format: "txt", Config: config, Output: OutputConfig{Type: "file"}}
}

func storedExport(t *testing.T, engine *SyncEngine, outputPath string) string {
	t.Helper()
	result, err := engine.ExportAndStore(context.Background(), writerRequest(outputPath), "test")
	require.NoError(t, err)
	return result.ExportID
}

func counts(t *testing.T, manager *database.Manager, id string) (records, contents int64) {
	t.Helper()
	require.NoError(t, manager.GetDB().Model(&database.ExportHistory{}).Where("export_id = ?", id).Count(&records).Error)
	require.NoError(t, manager.GetDB().Model(&database.ExportContent{}).Where("export_id = ?", id).Count(&contents).Error)
	return records, contents
}

func assertCounts(t *testing.T, manager *database.Manager, id string, records, contents int64) {
	t.Helper()
	gotRecords, gotContents := counts(t, manager, id)
	assert.Equal(t, [2]int64{records, contents}, [2]int64{gotRecords, gotContents}, "records and contents of %s", id)
}

func TestExportAndStore_WithoutOutputPathKeepsNoFile(t *testing.T) {
	plugin := &writerPlugin{size: 100}
	engine, manager, root := testEngine(t, plugin)

	result, err := engine.ExportAndStore(context.Background(), writerRequest(""), "test")
	require.NoError(t, err)
	assert.Empty(t, result.OutputPath)
	assert.Equal(t, []os.FileMode{0o700}, plugin.sawModes, "an export can hold credentials")
	left, err := os.ReadDir(root)
	require.NoError(t, err)
	assert.Empty(t, left)
	record, err := engine.GetExportHistory(context.Background(), result.ExportID)
	require.NoError(t, err)
	assert.Empty(t, record.FilePath)
	assert.EqualValues(t, 100, record.FileSize)
	content, err := engine.GetExportContent(context.Background(), result.ExportID)
	require.NoError(t, err)
	assert.Len(t, content.Content, 100)
	assert.Regexp(t, `^out-[0-9a-f-]{36}\.txt$`, content.Filename)
	assertCounts(t, manager, result.ExportID, 1, 1)
}

// Above the limit an export that has a file on this server succeeds without stored content, and says so.
func TestExportAndStore_AboveTheLimitWithAFile(t *testing.T) {
	for name, tree := range map[string]bool{"a file": false, "a directory": true} {
		t.Run(name, func(t *testing.T) {
			engine, manager, root := testEngine(t, &writerPlugin{size: 4096, tree: tree})
			engine.storeLimit = 1024

			result, err := engine.ExportAndStore(context.Background(), writerRequest(filepath.Join(root, "kept")), "test")
			require.NoError(t, err)
			require.Len(t, result.Warnings, 1)
			assert.Contains(t, result.Warnings[0], "only this server can serve it")
			assert.Contains(t, result.Warnings[0], "1024 bytes")
			assert.FileExists(t, filepath.Join(result.OutputPath, map[bool]string{true: "data.txt"}[tree]))
			record, err := engine.GetExportHistory(context.Background(), result.ExportID)
			require.NoError(t, err)
			assert.Equal(t, result.OutputPath, record.FilePath)
			assertCounts(t, manager, result.ExportID, 1, 0)
		})
	}
}

// With no other place to keep it, an export above the limit is refused and leaves nothing behind.
func TestExportAndStore_AboveTheLimitWithoutAFile(t *testing.T) {
	engine, manager, root := testEngine(t, &writerPlugin{size: 4096})
	engine.storeLimit = 1024

	result, err := engine.ExportAndStore(context.Background(), writerRequest(""), "test")
	require.ErrorIs(t, err, ErrExportTooLarge)
	assert.Contains(t, err.Error(), "it is 4096 bytes, above the limit of 1024 bytes")
	left, err := os.ReadDir(root)
	require.NoError(t, err)
	assert.Empty(t, left)
	record, err := engine.GetExportHistory(context.Background(), result.ExportID)
	require.NoError(t, err)
	require.NotNil(t, record, "the failed export is in the history")
	assert.False(t, record.Success)
	assert.Empty(t, record.FilePath)
	assertCounts(t, manager, result.ExportID, 1, 0)
}

// The next temporary export removes what a killed process left, an hour later at the earliest, and
// only directories that this program names. A link is not followed.
func TestExportAndStore_RemovesLeftoversOfAKilledProcess(t *testing.T) {
	engine, _, root := testEngine(t, &writerPlugin{size: 100})
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "kept"), nil, 0o600))
	old := time.Now().Add(-2 * time.Hour)
	for _, name := range []string{".export-123", ".export-456", ".export-mine", "export-789"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, name, ".backup-copy-1"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(root, name, ".backup-copy-1", "shelly.db"), nil, 0o600))
	}
	require.NoError(t, os.Symlink(outside, filepath.Join(root, ".export-1000")))
	require.NoError(t, os.Chtimes(outside, old, old))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".export-111"), nil, 0o600))
	for _, name := range []string{".export-111", ".export-123", ".export-mine", "export-789"} {
		require.NoError(t, os.Chtimes(filepath.Join(root, name), old, old))
	}

	storedExport(t, engine, "")

	left, err := os.ReadDir(root)
	require.NoError(t, err)
	names := make([]string, len(left))
	for i, entry := range left {
		names[i] = entry.Name()
	}
	assert.ElementsMatch(t, []string{".export-1000", ".export-111", ".export-456", ".export-mine", "export-789"}, names)
	assert.FileExists(t, filepath.Join(outside, "kept"))
}

// noOwnFile is a database manager whose provider makes no backup file itself, as PostgreSQL's.
type noOwnFile struct{ *database.Manager }

func (m noOwnFile) GetProvider() provider.DatabaseProvider {
	return struct{ provider.DatabaseProvider }{m.Manager.GetProvider()}
}

// A copy above the size the database keeps says what the person can do.
func TestExportAndStore_ACopyAboveTheLimitSaysWhatToDo(t *testing.T) {
	manager, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	engine := NewSyncEngine(noOwnFile{manager}, logger)
	engine.SetExportBaseDir(t.TempDir())
	engine.storeLimit = 1024
	plugin := &writerPlugin{size: 4096}
	plugin.name, plugin.formats = "backup", []string{"txt"}
	require.NoError(t, engine.RegisterPlugin(plugin))
	request := writerRequest("kept")
	request.PluginName = "backup"

	_, err = engine.ExportAndStore(context.Background(), request, "test")

	require.ErrorIs(t, err, ErrExportTooLarge)
	assert.Contains(t, err.Error(), "Use Gzip compression, or a backup of the database itself, made by whoever runs it")
}

// A plugin that names a path and writes under no export directory is recorded as before.
func TestExportAndStore_APluginThatWritesNoFile(t *testing.T) {
	engine, manager, _ := testEngine(t, &writerPlugin{})
	require.NoError(t, engine.RegisterPlugin(&pathOnlyPlugin{MockPlugin{name: "path-only", formats: []string{"txt"}}}))
	request := writerRequest("")
	request.PluginName = "path-only"

	result, err := engine.ExportAndStore(context.Background(), request, "test")
	require.NoError(t, err)
	assert.Equal(t, "/nowhere/config.xml", result.OutputPath)
	records, contents := counts(t, manager, result.ExportID)
	assert.Equal(t, [2]int64{1, 0}, [2]int64{records, contents})
}

type pathOnlyPlugin struct{ MockPlugin }

func (p *pathOnlyPlugin) Export(context.Context, *ExportData, ExportConfig) (*ExportResult, error) {
	return &ExportResult{Success: true, ExportID: uuid.NewString(), OutputPath: "/nowhere/config.xml"}, nil
}

// linkPlugin hands back a link below the export directory that leads to a file outside it.
type linkPlugin struct {
	MockPlugin
	root, target string
}

func (p *linkPlugin) SetBaseDir(dir string) { p.root = dir }

func (p *linkPlugin) Export(context.Context, *ExportData, ExportConfig) (*ExportResult, error) {
	path := filepath.Join(p.root, "link.txt")
	if err := os.Symlink(p.target, path); err != nil {
		return nil, err
	}
	return &ExportResult{Success: true, ExportID: uuid.NewString(), OutputPath: path}, nil
}

// Only what lies below the export directory is stored: a link out of it is not followed.
func TestExportAndStore_ALinkOutOfTheExportDirectoryIsNotStored(t *testing.T) {
	engine, manager, root := testEngine(t, &writerPlugin{})
	target := filepath.Join(t.TempDir(), "other")
	require.NoError(t, os.WriteFile(target, []byte("not an export"), 0o600))
	require.NoError(t, engine.RegisterPlugin(&linkPlugin{MockPlugin: MockPlugin{name: "link", formats: []string{"txt"}}, target: target}))
	request := writerRequest(filepath.Join(root, "link.txt"))
	request.PluginName = "link"

	result, err := engine.ExportAndStore(context.Background(), request, "test")
	require.ErrorContains(t, err, "path escapes from parent")
	var stored int64
	require.NoError(t, manager.GetDB().Model(&database.ExportContent{}).Count(&stored).Error)
	assert.Zero(t, stored)
	require.NotNil(t, result)
	assert.False(t, result.Success)
}

// The GitOps plugin writes through a relative link that stays inside the export directory.
func TestExportAndStore_ALinkInsideTheExportDirectoryIsStored(t *testing.T) {
	engine, _, root := testEngine(t, &writerPlugin{})
	require.NoError(t, engine.RegisterPlugin(&linkPlugin{MockPlugin: MockPlugin{name: "link", formats: []string{"txt"}}, target: "real"}))
	require.NoError(t, os.Mkdir(filepath.Join(root, "real"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "real", ExportDirMarker), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "real", "data.txt"), []byte("an export"), 0o600))
	request := writerRequest(filepath.Join(root, "link.txt"))
	request.PluginName = "link"

	result, err := engine.ExportAndStore(context.Background(), request, "test")
	require.NoError(t, err)
	content, err := engine.GetExportContent(context.Background(), result.ExportID)
	require.NoError(t, err)
	require.NotNil(t, content)
	assert.Equal(t, "link.txt.zip", content.Filename)
}

// A recorded path that runs through a file names nothing on this server, so there is nothing to remove.
func TestDeleteExport_APathThroughAFile(t *testing.T) {
	for name, below := range map[string]string{"the parent": "sub", "a higher directory": "sub/inner"} {
		t.Run(name, func(t *testing.T) {
			engine, manager, root := testEngine(t, &writerPlugin{size: 10})
			id := storedExport(t, engine, filepath.Join(root, below))
			require.NoError(t, os.RemoveAll(filepath.Join(root, "sub")))
			require.NoError(t, os.WriteFile(filepath.Join(root, "sub"), nil, 0o600))

			require.NoError(t, engine.DeleteExport(context.Background(), id, func(string) string { return root }))
			assertCounts(t, manager, id, 0, 0)
		})
	}
}

// A file the server cannot look at may still be there, so its record stays.
func TestDeleteExport_AFileThatCannotBeInspected(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root searches any directory")
	}
	ctx := context.Background()
	engine, manager, root := testEngine(t, &writerPlugin{size: 10})
	closed := filepath.Join(root, "closed")
	id := storedExport(t, engine, filepath.Join(closed, "inner"))
	require.NoError(t, os.Chmod(closed, 0o600))
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })

	require.Error(t, engine.DeleteExport(ctx, id, func(string) string { return root }))
	assertCounts(t, manager, id, 1, 1)
}

// The cleanup counts and removes exports with stored content only, and never touches a file.
func TestExportCleanup(t *testing.T) {
	engine, manager, root := testEngine(t, &writerPlugin{size: 10})
	engine.keepCount = 2
	db := manager.GetDB()
	old := time.Now().Add(-40 * 24 * time.Hour)
	require.NoError(t, db.Create(&database.ExportHistory{ExportID: "without-content", CreatedAt: old}).Error)
	require.NoError(t, db.Create(&database.ExportContent{ExportID: "without-record", Content: []byte("x")}).Error)

	first := storedExport(t, engine, filepath.Join(root, "kept"))
	firstRecord, err := engine.GetExportHistory(context.Background(), first)
	require.NoError(t, err)
	second := storedExport(t, engine, "")
	third := storedExport(t, engine, "")

	assertCounts(t, manager, first, 0, 0)
	assert.FileExists(t, firstRecord.FilePath)
	assertCounts(t, manager, second, 1, 1)
	assertCounts(t, manager, third, 1, 1)
	assertCounts(t, manager, "without-content", 1, 0)
	assertCounts(t, manager, "without-record", 0, 0)

	require.NoError(t, db.Model(&database.ExportHistory{}).Where("export_id = ?", third).Update("created_at", old).Error)
	fourth := storedExport(t, engine, "")
	assertCounts(t, manager, third, 0, 0)
	assertCounts(t, manager, second, 1, 1)
	assertCounts(t, manager, fourth, 1, 1)
}

func TestDeleteExport(t *testing.T) {
	ctx := context.Background()
	engine, manager, root := testEngine(t, &writerPlugin{size: 10})
	under := func(string) string { return root }
	filePath := func(id string) string {
		record, err := engine.GetExportHistory(ctx, id)
		require.NoError(t, err)
		return record.FilePath
	}

	require.ErrorIs(t, engine.DeleteExport(ctx, "unknown", under), ErrExportNotFound)

	id := storedExport(t, engine, filepath.Join(root, "kept"))
	path := filePath(id)
	require.NoError(t, engine.DeleteExport(ctx, id, under))
	assert.NoFileExists(t, path)
	assertCounts(t, manager, id, 0, 0)

	// A file outside the download directory is not the delete's to remove.
	id = storedExport(t, engine, filepath.Join(root, "kept"))
	path = filePath(id)
	elsewhere := t.TempDir()
	require.NoError(t, engine.DeleteExport(ctx, id, func(string) string { return elsewhere }))
	assert.FileExists(t, path)
	assertCounts(t, manager, id, 0, 0)

	if os.Geteuid() == 0 {
		t.Skip("root removes a file from a read-only directory")
	}
	id = storedExport(t, engine, filepath.Join(root, "locked"))
	require.NoError(t, os.Chmod(filepath.Join(root, "locked"), 0o500))
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, "locked"), 0o700) })
	require.Error(t, engine.DeleteExport(ctx, id, under))
	assertCounts(t, manager, id, 1, 1)
}

// The stated limit is one that each database takes, so an export of exactly that size is stored.
func TestExportStoreProviders_LargestExport(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			manager := providerImportManager(t, name)
			engine, _ := writerEngine(t, manager, &writerPlugin{size: maxStoredExport})

			id := storedExport(t, engine, "")
			content, err := engine.GetExportContent(context.Background(), id)
			require.NoError(t, err)
			require.NotNil(t, content)
			assert.Len(t, content.Content, maxStoredExport)
		})
	}
}

// Two servers that export and clean up at the same time on one database both succeed.
func TestExportStoreProviders_ConcurrentCleanup(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			manager := providerImportManager(t, name)
			var wg syncpkg.WaitGroup
			for range 2 {
				engine, _ := writerEngine(t, manager, &writerPlugin{size: 2048})
				engine.keepCount = 3
				wg.Go(func() {
					for i := range 30 {
						_, err := engine.ExportAndStore(context.Background(), writerRequest(""), "test")
						assert.NoError(t, err, fmt.Sprintf("export %d", i))
						assert.NoError(t, engine.CleanupExports(context.Background(), ""), "cleanup %d", i)
					}
				})
			}
			wg.Wait()
			var records, contents int64
			require.NoError(t, manager.GetDB().Model(&database.ExportHistory{}).Count(&records).Error)
			require.NoError(t, manager.GetDB().Model(&database.ExportContent{}).Count(&contents).Error)
			assert.Equal(t, records, contents)
			assert.LessOrEqual(t, contents, int64(3))
		})
	}
}
