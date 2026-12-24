package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A backup the server has just made can be checked and staged for a restore, whichever setting names
// the folder it was written to.
func TestServerRestoresBackupsFromTheFolderItWritesTo(t *testing.T) {
	binary := buildTestBinary(t)

	for _, tc := range []struct {
		name       string
		syncDir    string // sync.export_base_dir
		exportDir  string // SHELLY_EXPORT_OUTPUT_DIRECTORY, as the container image sets it
		wantBelow  string
		outputPath string
	}{
		{name: "only sync.export_base_dir", syncDir: "custom", wantBelow: "custom", outputPath: "./data/backups"},
		{name: "both, different folders", syncDir: "custom", exportDir: "exports", wantBelow: "custom", outputPath: "./data/backups"},
		{name: "neither", wantBelow: "data/backups", outputPath: "./data/backups"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			addr := freeAddr(t)
			_, port, err := net.SplitHostPort(addr)
			require.NoError(t, err)
			number, err := strconv.Atoi(port)
			require.NoError(t, err)

			settings := map[string]any{
				"server":    map[string]any{"host": "127.0.0.1", "port": number},
				"database":  map[string]any{"provider": "sqlite", "dsn": filepath.Join(dir, "shelly.db")},
				"discovery": map[string]any{"enable_mdns": false, "networks": []any{}},
			}
			if tc.syncDir != "" {
				settings["sync"] = map[string]any{"export_base_dir": filepath.Join(dir, tc.syncDir)}
			}
			var env []string
			if tc.exportDir != "" {
				env = append(env, "SHELLY_EXPORT_OUTPUT_DIRECTORY="+filepath.Join(dir, tc.exportDir))
			}

			cmd := exec.Command(binary, "server", "--config="+writeSettings(t, dir, settings))
			cmd.Dir, cmd.Env = dir, cleanEnv(env)
			output := &lockedBuffer{}
			cmd.Stdout, cmd.Stderr = output, output
			require.NoError(t, cmd.Start())
			done := make(chan struct{})
			go func() {
				_ = cmd.Wait()
				close(done)
			}()
			t.Cleanup(func() {
				_ = cmd.Process.Kill()
				<-done
				if t.Failed() {
					t.Logf("server output:\n%s", output.String())
				}
			})
			waitForListener(t, addr, true, 30*time.Second)

			client := &http.Client{Timeout: 30 * time.Second}
			post := func(url, body string) (int, []byte) {
				t.Helper()
				req, err := http.NewRequest("POST", "http://"+addr+url, strings.NewReader(body))
				require.NoError(t, err)
				req.Header.Set("User-Agent", "Mozilla/5.0")
				req.Header.Set("Content-Type", "application/json")
				resp, err := client.Do(req)
				require.NoError(t, err)
				defer func() { _ = resp.Body.Close() }()
				answer, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				return resp.StatusCode, answer
			}

			// As the web page asks for a backup.
			status, answer := post("/api/v1/export/backup",
				`{"name":"","format":"sqlite","config":{"output_path":"`+tc.outputPath+`","compression":true,"compression_algo":"gzip"}}`)
			require.Equal(t, http.StatusOK, status, string(answer))
			var made struct {
				Data struct {
					BackupID   string `json:"backup_id"`
					ExportID   string `json:"export_id"`
					OutputPath string `json:"output_path"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(answer, &made))
			id := made.Data.BackupID
			if id == "" {
				id = made.Data.ExportID
			}
			require.NotEmpty(t, id, string(answer))
			assert.Contains(t, filepath.ToSlash(made.Data.OutputPath), "/"+tc.wantBelow+"/", "where the backup was written")

			status, answer = post("/api/v1/import/restore-preview", `{"backup_id":"`+id+`"}`)
			assert.Equal(t, http.StatusOK, status, "check: %s", answer)
			status, answer = post("/api/v1/import/restore", `{"backup_id":"`+id+`"}`)
			assert.Equal(t, http.StatusAccepted, status, "restore: %s", answer)
		})
	}
}
