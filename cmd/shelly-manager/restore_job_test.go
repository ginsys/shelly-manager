package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/deploytest"
)

// The command and variables of restore-job.yaml put a backup back that a server with the rendered settings
// made. The image's /app and the volume's /data are directories of this test.
func TestKubernetesRestoreJob(t *testing.T) {
	root := t.TempDir()
	app, data := filepath.Join(root, "app"), filepath.Join(root, "volume")
	require.NoError(t, os.MkdirAll(filepath.Join(app, "configs"), 0o700))
	example, err := os.ReadFile("../../configs/shelly-manager.yaml")
	require.NoError(t, err)
	// The image holds this file, and no other configuration.
	require.NoError(t, os.WriteFile(filepath.Join(app, "configs", "shelly-manager.yaml"), example, 0o600))
	require.NoError(t, os.Mkdir(data, 0o700))
	// A path of the image starts a value, or follows "=" in a flag.
	imagePath := regexp.MustCompile(`(^|=)/(app|data)/`)
	inImage := func(value string) string {
		return imagePath.ReplaceAllStringFunc(value, func(found string) string {
			flag, path, _ := strings.Cut(found, "/")
			if path == "data/" {
				return flag + data + "/"
			}
			return flag + app + "/"
		})
	}

	binary := buildTestBinary(t)
	addr := freeAddr(t)
	settings, env := renderedSettings(t, kubernetesParams)
	_, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	number, err := strconv.Atoi(port)
	require.NoError(t, err)
	section(settings, "server")["host"] = "127.0.0.1"
	section(settings, "server")["port"] = number
	live := filepath.Join(data, "shelly.db")
	section(settings, "database")["dsn"] = live
	section(settings, "sync")["export_base_dir"] = filepath.Join(data, "exports")
	discovery := section(settings, "discovery")
	discovery["enabled"], discovery["enable_mdns"], discovery["enable_ssdp"], discovery["networks"] = false, false, false, []any{}

	server := exec.Command(binary, "server", "--config="+writeSettings(t, root, settings)) // #nosec G204 -- this test's binary
	server.Dir, server.Env = root, cleanEnv(env)
	output := &lockedBuffer{}
	server.Stdout, server.Stderr = output, output
	require.NoError(t, server.Start())
	stopped := false
	t.Cleanup(func() {
		if !stopped {
			_ = server.Process.Kill()
			_ = server.Wait()
		}
		if t.Failed() {
			t.Logf("server output:\n%s", output.String())
		}
	})
	waitForListener(t, addr, true, 30*time.Second)

	client := &http.Client{Timeout: 30 * time.Second}
	call := func(method, url, body string) ([]byte, http.Header) {
		t.Helper()
		req, reqErr := http.NewRequest(method, "http://"+addr+url, strings.NewReader(body))
		require.NoError(t, reqErr)
		req.Header.Set("User-Agent", "Mozilla/5.0")
		req.Header.Set("Authorization", "Bearer "+adminKey)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, doErr := client.Do(req)
		require.NoError(t, doErr)
		defer func() { _ = resp.Body.Close() }()
		text, readErr := io.ReadAll(resp.Body)
		require.NoError(t, readErr)
		require.Equal(t, http.StatusOK, resp.StatusCode, "%s %s: %s", method, url, text)
		return text, resp.Header
	}

	// The guides tell the administrator to back up on the Backup Management page, to download the file, and
	// to note its name. The request is the page's, with the directory its form proposes.
	var made struct {
		Data struct {
			ExportID string `json:"export_id"`
		}
	}
	text, _ := call("POST", "/api/v1/export/backup",
		`{"format":"sqlite","config":{"output_path":"./data/backups","compression":true,"compression_algo":"gzip"}}`)
	require.NoError(t, json.Unmarshal(text, &made))
	require.NotEmpty(t, made.Data.ExportID, "%s", text)
	var record struct {
		Data struct {
			FilePath string `json:"file_path"`
		}
	}
	text, _ = call("GET", "/api/v1/export/history/"+made.Data.ExportID, "")
	require.NoError(t, json.Unmarshal(text, &record))
	name := filepath.Base(record.Data.FilePath)
	require.Equal(t, filepath.Join(data, "exports", "data", "backups", name), record.Data.FilePath)
	downloaded, header := call("GET", "/api/v1/export/backup/"+made.Data.ExportID+"/download", "")
	_, disposition, err := mime.ParseMediaType(header.Get("Content-Disposition"))
	require.NoError(t, err)
	assert.Equal(t, name, disposition["filename"], "the download has the name of the file on the volume")
	assert.NotEmpty(t, downloaded)

	require.NoError(t, server.Process.Signal(syscall.SIGTERM))
	require.NoError(t, server.Wait())
	stopped = true

	// A change after the backup, which the restore must undo.
	query := func(statement string) (int, error) {
		db, openErr := sql.Open("sqlite", live)
		require.NoError(t, openErr)
		defer func() { require.NoError(t, db.Close()) }()
		var n int
		if scanErr := db.QueryRow(statement).Scan(&n); scanErr != nil && scanErr != sql.ErrNoRows {
			return 0, scanErr
		}
		return n, nil
	}
	_, err = query("CREATE TABLE made_after_the_backup (id INTEGER)")
	require.NoError(t, err)
	changed := func() int {
		n, countErr := query("SELECT COUNT(*) FROM sqlite_master WHERE name = 'made_after_the_backup'")
		require.NoError(t, countErr)
		return n
	}

	job := deploytest.RestoreJob(t)
	container := deploytest.Object(job.Get("spec", "template", "spec", "containers", 0).(map[string]any))
	require.Equal(t, []any{"/app/shelly-manager"}, container.Get("command"))
	var jobEnv []string
	entries, _ := container.Get("env").([]any)
	for _, e := range entries {
		entry := deploytest.Object(e.(map[string]any))
		key, _ := entry.Get("name").(string)
		value, _ := entry.Get("value").(string)
		jobEnv = append(jobEnv, key+"="+inImage(value))
	}
	run := func(file string) (string, error) {
		var args []string
		list, _ := container.Get("args").([]any)
		for _, a := range list {
			args = append(args, inImage(strings.ReplaceAll(a.(string), "BACKUP-FILE-NAME", file)))
		}
		cmd := exec.Command(binary, args...) // #nosec G204 -- this test's binary
		cmd.Dir, cmd.Env = app, cleanEnv(jobEnv)
		out, runErr := cmd.CombinedOutput()
		return string(out), runErr
	}

	out, err := run("BACKUP-FILE-NAME")
	require.Error(t, err, "the Job as shipped names no backup: %s", out)
	assert.Contains(t, out, "cannot read the backup")
	assert.Equal(t, 1, changed(), "a refused restore changed the database")

	out, err = run(name)
	require.NoError(t, err, out)
	assert.Contains(t, out, "Restored "+name+" into "+live)
	assert.Equal(t, 0, changed(), "the database is not the backup's: %s", out)
	assert.FileExists(t, live+".pre-restore")

	out, err = run(name)
	require.NoError(t, err, out)
	assert.Contains(t, out, "already holds this backup")
}
