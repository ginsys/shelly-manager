package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/glebarez/sqlite"

	"github.com/ginsys/shelly-manager/internal/database/restore"

	"github.com/ginsys/shelly-manager/internal/testutil"
)

// restoreRig is a SQLite installation in a temporary directory, run by the built program.
type restoreRig struct {
	binary, dir, config, live, addr string
}

func newRestoreRig(t *testing.T, binary string) *restoreRig {
	t.Helper()
	addr := freeAddr(t)
	cmd, _ := serverCommand(t, binary, addr, "")
	return &restoreRig{binary: binary, dir: cmd.Dir, config: cmd.Args[2], live: filepath.Join(cmd.Dir, "server.db"), addr: addr}
}

// run runs the program on the rig's configuration, without the caller's SHELLY_ variables.
func (r *restoreRig) run(t *testing.T, env []string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(r.binary, append([]string{"--config", r.config}, args...)...) // #nosec G204 -- this test's binary
	cmd.Dir = r.dir
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "SHELLY_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(append(cmd.Env, noSearchByItself), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// move sets the configured database path to path.
func (r *restoreRig) move(t *testing.T, path string) {
	t.Helper()
	config, err := os.ReadFile(r.config)
	if err != nil || !strings.Contains(string(config), r.live) {
		t.Fatalf("no database path in the configuration: %v\n%s", err, config)
	}
	if err := os.WriteFile(r.config, []byte(strings.ReplaceAll(string(config), r.live, path)), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	r.live = path
}

func (r *restoreRig) restore(t *testing.T, backup string) string {
	t.Helper()
	out, err := r.run(t, nil, "restore", backup)
	if err != nil {
		t.Fatalf("restore: %v\n%s", err, out)
	}
	return out
}

// server starts the server. stop ends it with sig and waits for it.
func (r *restoreRig) server(t *testing.T) (cmd *exec.Cmd, stop func(sig syscall.Signal)) {
	t.Helper()
	cmd = exec.Command(r.binary, "--config", r.config, "server") // #nosec G204 -- this test's binary
	cmd.Dir = r.dir
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "SHELLY_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, noSearchByItself)
	output := &lockedBuffer{}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	ended := false
	stop = func(sig syscall.Signal) {
		if ended {
			return
		}
		ended = true
		_ = cmd.Process.Signal(sig)
		_ = cmd.Wait()
	}
	t.Cleanup(func() {
		stop(syscall.SIGKILL)
		if t.Failed() {
			t.Logf("server output:\n%s", output.String())
		}
	})
	waitForListener(t, r.addr, true, 30*time.Second)
	return cmd, stop
}

func (r *restoreRig) addDevice(t *testing.T, name string, n int) {
	t.Helper()
	body := `{"ip":"192.0.2.` + strconv.Itoa(n) + `","mac":"AA:BB:CC:00:00:0` + strconv.Itoa(n) +
		`","type":"SHSW-1","name":"` + name + `","settings":"{\"gen\":1}"}`
	req, err := http.NewRequest(http.MethodPost, "http://"+r.addr+"/api/v1/devices", strings.NewReader(body))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("add %s: %v", name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if answer, _ := io.ReadAll(resp.Body); resp.StatusCode > 299 {
		t.Fatalf("add %s: %d %s", name, resp.StatusCode, answer)
	}
}

// backedUp runs a server that stores one device, stops it, and writes a backup of the database.
func (r *restoreRig) backedUp(t *testing.T) string {
	t.Helper()
	_, stop := r.server(t)
	r.addDevice(t, "before-backup", 1)
	stop(syscall.SIGTERM)
	backup := filepath.Join(r.dir, "backup.sqlite")
	sqliteExec(t, r.live, "VACUUM INTO '"+backup+"'")
	return backup
}

// snapshot is every file under the rig's directory with its content.
func (r *restoreRig) snapshot(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(r.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			files[path+"/"] = ""
			return nil
		}
		if fi, statErr := os.Stat(path); statErr == nil && fi.IsDir() {
			files[path] = "a linked directory"
			return nil
		}
		data, err := os.ReadFile(path) // #nosec G304 -- a file of this test
		files[path] = string(data)
		return err
	})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	return files
}

// refused runs restore and wants a failure that says want and leaves every file as it was.
func (r *restoreRig) refused(t *testing.T, backup, want string) string {
	t.Helper()
	before := r.snapshot(t)
	out, err := r.run(t, nil, "restore", backup)
	if err == nil {
		t.Fatalf("restore succeeded:\n%s", out)
	}
	if !strings.Contains(out, want) {
		t.Errorf("want %q in the output:\n%s", want, out)
	}
	after := r.snapshot(t)
	for path, content := range after {
		if was, ok := before[path]; !ok {
			t.Errorf("the refusal made %s", path)
		} else if was != content {
			t.Errorf("the refusal changed %s", path)
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			t.Errorf("the refusal removed %s", path)
		}
	}
	return out
}

func (r *restoreRig) devices(t *testing.T) string {
	t.Helper()
	out, err := r.run(t, nil, "list")
	if err != nil {
		t.Fatalf("list: %v\n%s", err, out)
	}
	return out
}

func sqliteExec(t *testing.T, path string, statements ...string) {
	t.Helper()
	db, err := sql.Open(sqlite.DriverName, path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = db.Close() }()
	for _, s := range statements {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

func TestRestoreCommand(t *testing.T) {
	binary := buildTestBinary(t)

	t.Run("a killed server's database goes back, and the previous one is kept", func(t *testing.T) {
		r := newRestoreRig(t, binary)
		backup := r.backedUp(t)
		_, stop := r.server(t)
		r.addDevice(t, "after-backup", 2)
		stop(syscall.SIGKILL)
		if err := os.WriteFile(r.live+"-journal", []byte("a journal"), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}

		out := r.restore(t, backup)

		side := " (with " + r.live + ".pre-restore-wal and " + r.live + ".pre-restore-journal)."
		for _, want := range []string{r.live, "before the restore is kept as " + r.live + ".pre-restore" + side} {
			if !strings.Contains(out, want) {
				t.Errorf("want %q in the output:\n%s", want, out)
			}
		}
		for _, kept := range []string{".pre-restore", ".pre-restore-wal", ".pre-restore-journal"} {
			if _, err := os.Stat(r.live + kept); err != nil {
				t.Errorf("not kept: %v", err)
			}
		}
		// Staged under the same name, as a second backup from another directory would be.
		if err := restore.Stage(context.Background(), r.live, backup, filepath.Base(backup), false); err != nil {
			t.Fatalf("stage: %v", err)
		}
		out = r.restore(t, backup)
		for _, want := range []string{"already holds this backup: it was not changed", "staged earlier is dropped", r.live + ".pre-restore", "was left as it is"} {
			if !strings.Contains(out, want) {
				t.Errorf("a repeated command: want %q in the output:\n%s", want, out)
			}
		}
		if strings.Contains(out, "before the restore") {
			t.Errorf("a repeated command cannot know what the kept file is from:\n%s", out)
		}
		_, stop = r.server(t)
		stop(syscall.SIGTERM)
		list := r.devices(t)
		if !strings.Contains(list, "before-backup") || strings.Contains(list, "after-backup") {
			t.Errorf("want the backup's devices only:\n%s", list)
		}
	})

	t.Run("a database in memory with options refuses", func(t *testing.T) {
		r := newRestoreRig(t, binary)
		backup := r.backedUp(t)
		r.move(t, ":memory:?cache=shared")
		r.refused(t, backup, "plain file")
	})

	t.Run("a running server refuses", func(t *testing.T) {
		r := newRestoreRig(t, binary)
		backup := r.backedUp(t)
		server, _ := r.server(t)
		// Stopped, so that its own writes do not move the files between the two readings.
		if err := server.Process.Signal(syscall.SIGSTOP); err != nil {
			t.Fatalf("stop: %v", err)
		}
		defer func() { _ = server.Process.Signal(syscall.SIGCONT) }()

		r.refused(t, backup, "stop the server")
	})

	t.Run("a server on a linked path shuts out the command on the real path", func(t *testing.T) {
		r := newRestoreRig(t, binary)
		backup := r.backedUp(t)
		file, link := r.live, filepath.Join(r.dir, "link.db")
		if err := os.Symlink(file, link); err != nil {
			t.Fatalf("link: %v", err)
		}
		r.move(t, link)
		server, _ := r.server(t)
		if err := server.Process.Signal(syscall.SIGSTOP); err != nil {
			t.Fatalf("stop: %v", err)
		}
		defer func() { _ = server.Process.Signal(syscall.SIGCONT) }()
		r.move(t, file)

		r.refused(t, backup, "stop the server")
	})

	t.Run("a backup that cannot be restored refuses", func(t *testing.T) {
		r := newRestoreRig(t, binary)
		backup := r.backedUp(t)
		data, err := os.ReadFile(backup)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		damaged := filepath.Join(r.dir, "damaged.sqlite")
		text := filepath.Join(r.dir, "text.sqlite")
		for path, content := range map[string][]byte{damaged: data[:len(data)/2+100], text: []byte("not a database")} {
			if err := os.WriteFile(path, content, 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
		}
		foreign := filepath.Join(r.dir, "foreign.sqlite")
		sqliteExec(t, foreign, "CREATE TABLE other (id INTEGER)")

		r.refused(t, damaged, "damaged")
		r.refused(t, text, "not a SQLite database")
		r.refused(t, foreign, "devices")
		r.refused(t, filepath.Join(r.dir, "none.sqlite"), "none.sqlite")
		r.refused(t, r.live, "is the database itself")
		// Going back to a kept database is done by hand: its -wal is not read from a backup.
		if err := os.WriteFile(r.live+".pre-restore", data, 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		r.refused(t, r.live+".pre-restore", "by hand")
		if err := os.Remove(r.live + ".pre-restore"); err != nil {
			t.Fatalf("remove: %v", err)
		}
		// Any backup with changes beside it would lose them.
		for _, side := range []string{"-wal", "-journal"} {
			copied := filepath.Join(r.dir, "copied"+side+".sqlite")
			for path, content := range map[string][]byte{copied: data, copied + side: []byte("changes")} {
				if err := os.WriteFile(path, content, 0o600); err != nil {
					t.Fatalf("write: %v", err)
				}
			}
			r.refused(t, copied, copied+side)
		}

		// Staging removes its own leftovers, so it must never be given one of them as the backup.
		if err := os.MkdirAll(restore.Dir(r.live), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		for _, name := range []string{"staged.sqlite", "staged.sqlite.tmp"} {
			leftover := filepath.Join(restore.Dir(r.live), name)
			if err := os.WriteFile(leftover, data, 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			r.refused(t, leftover, "copy it elsewhere")
			if err := os.Remove(leftover); err != nil {
				t.Fatalf("remove: %v", err)
			}
		}

		// A link says where the database is: the leftovers and the side files are beside the target.
		snapshot := filepath.Join(r.dir, "snapshot.sqlite")
		leftover := filepath.Join(restore.Dir(r.live), "staged.sqlite.tmp")
		plain, linked := filepath.Join(r.dir, "plain.sqlite"), filepath.Join(r.dir, "linked.sqlite")
		for path, content := range map[string][]byte{
			snapshot: data, snapshot + "-wal": []byte("changes"), leftover: data,
			plain: data, linked + "-wal": []byte("changes"),
		} {
			if err := os.WriteFile(path, content, 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
		}
		for link, target := range map[string]string{
			"latest.sqlite": snapshot, "staged-link.sqlite": leftover, "linked.sqlite": plain,
		} {
			if err := os.Symlink(target, filepath.Join(r.dir, link)); err != nil {
				t.Fatalf("link: %v", err)
			}
		}
		r.refused(t, filepath.Join(r.dir, "latest.sqlite"), snapshot+"-wal")
		// Changes saved beside the link count as well.
		r.refused(t, linked, linked+"-wal")
		r.refused(t, filepath.Join(r.dir, "staged-link.sqlite"), "copy it elsewhere")
		// Staging below removes the target of the second one.
		if err := os.Remove(filepath.Join(r.dir, "staged-link.sqlite")); err != nil {
			t.Fatalf("remove: %v", err)
		}

		// The keep step writes this file, and would write over a backup of that name.
		unfinished := r.live + ".pre-restore.tmp"
		if err := os.WriteFile(unfinished, data, 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		r.refused(t, unfinished, "copy it elsewhere")
		if err := os.Remove(unfinished); err != nil {
			t.Fatalf("remove: %v", err)
		}

		if err := restore.Stage(context.Background(), r.live, backup, "from-the-web-page", false); err != nil {
			t.Fatalf("stage: %v", err)
		}
		r.refused(t, damaged, "from-the-web-page is still staged")

		// The database path itself as a link, set up last: nothing after it can restore.
		if err := os.Rename(r.live, r.live+".real"); err != nil {
			t.Fatalf("rename: %v", err)
		}
		if err := os.Symlink(r.live+".real", r.live); err != nil {
			t.Fatalf("link: %v", err)
		}
		// A server on the link leaves its lock file beside the target; the one above ran before the link.
		if err := os.WriteFile(r.live+".real.lock", nil, 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		r.refused(t, backup, "is a link")
	})

	t.Run("PostgreSQL and MySQL refuse", func(t *testing.T) {
		for _, provider := range []string{"postgresql", "mysql"} {
			r := newRestoreRig(t, binary)
			config := "database:\n  provider: " + provider + "\n  dsn: \"" + provider + "://u:not-for-output@127.0.0.1:1/db\"\n"
			if err := os.WriteFile(r.config, []byte(config), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			out := r.refused(t, r.config, "SQLite")
			if strings.Contains(out, "not-for-output") {
				t.Errorf("the output shows the password:\n%s", out)
			}
		}
	})

	t.Run("a damaged and a newer database are restored over", func(t *testing.T) {
		for name, spoil := range map[string]func(*restoreRig){
			"damaged": func(r *restoreRig) {
				if err := os.WriteFile(r.live, []byte(strings.Repeat("damaged ", 1000)), 0o600); err != nil {
					t.Fatalf("write: %v", err)
				}
			},
			"newer": func(r *restoreRig) { sqliteExec(t, r.live, "UPDATE server_requirement SET oldest_step = 999") },
		} {
			r := newRestoreRig(t, binary)
			backup := r.backedUp(t)
			spoil(r)

			// A secret that cannot be read stops a server, and must not stop a restore.
			out, err := r.run(t, []string{"SHELLY_SECURITY_ADMIN_API_KEY_FILE=" + filepath.Join(r.dir, "no-key")}, "restore", backup)
			if err != nil {
				t.Fatalf("%s: %v\n%s", name, err, out)
			}

			_, stop := r.server(t)
			stop(syscall.SIGTERM)
			if list := r.devices(t); !strings.Contains(list, "before-backup") {
				t.Errorf("%s: %s", name, list)
			}
		}
	})

	t.Run("after an interrupted restore the kept copy is named as that one's", func(t *testing.T) {
		r := newRestoreRig(t, binary)
		backup := r.backedUp(t)
		if err := os.MkdirAll(restore.Dir(r.live), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		for path, content := range map[string]string{
			r.live + ".pre-restore":                            "the original",
			filepath.Join(restore.Dir(r.live), "pending.json"): `{"backup_id":"earlier","sha256":"x","kept":true}`,
		} {
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
		}

		out := r.restore(t, backup)

		if !strings.Contains(out, "The copy that an interrupted restore made is kept as "+r.live+".pre-restore") {
			t.Errorf("output:\n%s", out)
		}
	})

	t.Run("a link's own name says how the backup is packed", func(t *testing.T) {
		r := newRestoreRig(t, binary)
		data, err := os.ReadFile(r.backedUp(t))
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		var packed bytes.Buffer
		gz := gzip.NewWriter(&packed)
		if _, err = gz.Write(data); err != nil {
			t.Fatalf("pack: %v", err)
		}
		if err = gz.Close(); err != nil {
			t.Fatalf("pack: %v", err)
		}
		blob, link := filepath.Join(r.dir, "blob"), filepath.Join(r.dir, "latest.sqlite.gz")
		if err = os.WriteFile(blob, packed.Bytes(), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		if err = os.Symlink(blob, link); err != nil {
			t.Fatalf("link: %v", err)
		}

		r.restore(t, link)
	})

	t.Run("a path through a linked directory and .. is refused", func(t *testing.T) {
		r := newRestoreRig(t, binary)
		sub := filepath.Join(r.dir, "other", "sub")
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.Symlink(sub, filepath.Join(r.dir, "link")); err != nil {
			t.Fatalf("link: %v", err)
		}
		// link/.. is the parent of the link's target, "other". Not filepath.Join, which would drop it.
		r.move(t, r.dir+"/link/../server.db")
		backup := r.backedUp(t)
		// A kept copy, and what an earlier layout left at the cleaned path.
		left := filepath.Join(r.dir, "server.db.restore")
		if err := os.Mkdir(left, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		for _, path := range []string{r.live + ".pre-restore", filepath.Join(left, "pending.json")} {
			if err := os.WriteFile(path, []byte("kept"), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
		}

		for _, path := range []string{r.live, "link/../server.db"} {
			r.move(t, path)
			r.refused(t, backup, "goes through a linked directory")
		}
	})

	t.Run("a linked directory, and a path that starts with .., still restore", func(t *testing.T) {
		r := newRestoreRig(t, binary)
		data := filepath.Join(r.dir, "data")
		if err := os.Mkdir(data, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.Symlink(data, filepath.Join(r.dir, "alias")); err != nil {
			t.Fatalf("link: %v", err)
		}
		r.move(t, filepath.Join(r.dir, "alias", "server.db"))
		backup := r.backedUp(t)

		for i, path := range []string{r.live, "../" + filepath.Base(r.dir) + "/data/server.db"} {
			r.move(t, path)
			_, stop := r.server(t)
			r.addDevice(t, "after-backup", 2+i)
			stop(syscall.SIGTERM)

			r.restore(t, backup)

			if list := r.devices(t); !strings.Contains(list, "before-backup") || strings.Contains(list, "after-backup") {
				t.Errorf("%s: want the backup's devices only:\n%s", path, list)
			}
		}
	})

	t.Run("a database directory that is not there yet", func(t *testing.T) {
		r := newRestoreRig(t, binary)
		backup := r.backedUp(t)
		r.move(t, filepath.Join(r.dir, "new", "volume", "server.db"))

		r.restore(t, backup)

		if list := r.devices(t); !strings.Contains(list, "before-backup") {
			t.Errorf("want the backup's devices:\n%s", list)
		}
	})

	t.Run("no database file yet", func(t *testing.T) {
		r := newRestoreRig(t, binary)
		backup := filepath.Join(testutil.TempDir(t), "backup.sqlite")
		sqliteExec(t, backup, "CREATE TABLE devices (id INTEGER PRIMARY KEY)")

		if out := r.restore(t, backup); !strings.Contains(out, "No database file was there") {
			t.Errorf("output:\n%s", out)
		}
	})
}
