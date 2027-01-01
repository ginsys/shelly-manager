package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
)

// removePasswords makes the backup file at path one without passwords.
func removePasswords(t *testing.T, path string) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatalf("open the backup: %v", err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatalf("open the backup: %v", err)
	}
	defer func() { _ = pool.Close() }()
	if err := database.RemovePasswords(context.Background(), db); err != nil {
		t.Fatalf("remove the passwords: %v", err)
	}
}

func settingsOf(t *testing.T, path, device string) string {
	t.Helper()
	db, err := sql.Open(sqlite.DriverName, path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = db.Close() }()
	var settings string
	if err := db.QueryRow("SELECT settings FROM devices WHERE name = ?", device).Scan(&settings); err != nil {
		t.Fatalf("read the settings of %s: %v", device, err)
	}
	return settings
}

// A present database that cannot be read holds passwords that would go without a word: the command
// refuses. With that file moved away it restores, and names every place.
func TestRestoreCommand_RefusesADamagedDatabaseWithoutPasswords(t *testing.T) {
	r := newRestoreRig(t, buildTestBinary(t))
	_, stop := r.server(t)
	r.addDevice(t, "kitchen", 1)
	stop(syscall.SIGTERM)
	sqliteExec(t, r.live, `UPDATE devices SET settings = '{"auth_pass":"made-up-then-1219"}'`)
	backup := filepath.Join(r.dir, "backup.sqlite")
	sqliteExec(t, r.live, "VACUUM INTO '"+backup+"'")
	removePasswords(t, backup)
	damaged := []byte("SQLite format 3\x00 and then no database")
	if err := os.WriteFile(r.live, damaged, 0o600); err != nil {
		t.Fatalf("damage the database: %v", err)
	}

	out, err := r.run(t, nil, "restore", backup)

	want := "Move " + r.live + " away to restore without them"
	if err == nil || !strings.Contains(out, want) {
		t.Errorf("want a refusal with %q, got error %v:\n%s", want, err, out)
	}
	if left, err := os.ReadFile(r.live); err != nil || !bytes.Equal(left, damaged) {
		t.Errorf("the refused restore changed the database: %v", err)
	}
	if err := os.Rename(r.live, r.live+".damaged"); err != nil {
		t.Fatalf("move the database away: %v", err)
	}
	out = r.restore(t, backup)
	if named := "These need a password:\n  Device kitchen (AABBCC000001): login password\n"; !strings.Contains(out, named) {
		t.Errorf("want %q in the output:\n%s", named, out)
	}
}

// The command keeps the password that is saved, and names the device that has none here.
func TestRestoreCommand_KeepsSavedPasswords(t *testing.T) {
	r := newRestoreRig(t, buildTestBinary(t))
	_, stop := r.server(t)
	r.addDevice(t, "kitchen", 1)
	r.addDevice(t, "attic", 2)
	stop(syscall.SIGTERM)
	sqliteExec(t, r.live, `UPDATE devices SET settings = '{"auth_pass":"made-up-then-1219"}'`)
	backup := filepath.Join(r.dir, "backup.sqlite")
	sqliteExec(t, r.live, "VACUUM INTO '"+backup+"'")
	removePasswords(t, backup)
	sqliteExec(t, r.live, `UPDATE devices SET settings = '{"auth_pass":"made-up-now-1219"}' WHERE name = 'kitchen'`,
		"DELETE FROM devices WHERE name = 'attic'")

	named := "These need a password:\n  Device attic (AABBCC000002): login password\n"
	out := r.restore(t, backup)
	if !strings.Contains(out, named) || strings.Contains(out, "Device kitchen") {
		t.Errorf("want the attic alone to be named:\n%s", out)
	}
	for device, want := range map[string]string{
		"kitchen": `{"auth_pass":"made-up-now-1219"}`,
		"attic":   `{"auth_pass":"enc:lost"}`,
	} {
		if got := settingsOf(t, r.live, device); got != want {
			t.Errorf("%s: settings %s, want %s", device, got, want)
		}
	}
	// A repeat prepares nothing, so it has nothing to name.
	out = r.restore(t, backup)
	if !strings.Contains(out, "already holds this backup") || strings.Contains(out, "These need a password") {
		t.Errorf("a repeated command: want only that the backup is in place:\n%s", out)
	}
}
