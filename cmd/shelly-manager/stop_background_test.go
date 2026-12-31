package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/database"
)

// A send that runs in the background, here to a device that just woke, ends before the server closes
// the database: a login that the device took is in the device's record afterwards
// (ginsys/shelly-manager#1244).
func TestStop_ASendInTheBackgroundEndsBeforeTheDatabaseCloses(t *testing.T) {
	const mac, password = "A4:CF:12:12:44:01", "made-up-new"
	taken, release := make(chan struct{}), make(chan struct{})
	answer := sync.OnceFunc(func() { close(release) })
	var mu sync.Mutex
	locked := false
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if r.Method == http.MethodPost && r.URL.Path == "/settings/login" && !locked {
			locked = true
			mu.Unlock()
			close(taken)
			<-release
			_, _ = w.Write([]byte(`{}`))
			return
		}
		enabled := locked
		mu.Unlock()
		if r.URL.Path == "/shelly" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"type": "SHPLG-S", "mac": strings.ReplaceAll(mac, ":", ""), "auth": enabled, "fw": "1.14.0"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"login": map[string]any{"enabled": enabled, "username": "admin"}})
	}))
	t.Cleanup(device.Close)
	t.Cleanup(answer) // first, or the close of the device waits for the held answer

	addr := freeAddr(t)
	cmd, output := serverCommand(t, buildTestBinary(t), addr, "")
	path := filepath.Join(cmd.Dir, "server.db")
	db, err := database.NewManagerFromPath(path)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	record := &database.Device{IP: strings.TrimPrefix(device.URL, "http://"), MAC: mac, Name: "made-up plug",
		Type: "SHPLG-S", Settings: `{"gen":1}`}
	if err = db.AddDevice(record); err != nil {
		t.Fatalf("add device: %v", err)
	}
	err = db.GetDB().Exec("UPDATE devices SET desired_config = ? WHERE id = ?",
		`{"auth":{"enable":true,"user":"admin","pass":"`+password+`"}}`, record.ID).Error
	if err != nil {
		t.Fatalf("save the settings: %v", err)
	}
	now, err := database.DatabaseTime(db.GetDB())
	if err == nil {
		err = database.PressDeviceWait(db.GetDB(), record.ID, "made-up-run", true, now, time.Hour)
	}
	if err != nil {
		t.Fatalf("press Send when it wakes: %v", err)
	}
	if err = db.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}

	p := &serverProcess{process: startProcess(t, cmd, output), addr: addr}
	p.waitListens(t, addr, 30*time.Second)
	select {
	case <-taken:
	case <-time.After(15 * time.Second):
		t.Fatalf("the login was not sent\n%s", output.String())
	}
	p.signal(t)
	waitForClosed(t, addr, 5*time.Second)
	select {
	case <-p.done:
		t.Fatalf("the server ended while a send ran\n%s", output.String())
	case <-time.After(time.Second):
	}
	answer()
	select {
	case <-p.done:
		if p.err != nil {
			t.Fatalf("the server did not end cleanly: %v\n%s", p.err, output.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("the server did not end after its send\n%s", output.String())
	}

	db, err = database.NewManagerFromPath(path)
	if err != nil {
		t.Fatalf("open database again: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	stored, err := db.GetDevice(record.ID)
	if err != nil {
		t.Fatalf("read device: %v", err)
	}
	if !strings.Contains(stored.Settings, password) {
		t.Errorf("the record does not hold the login the device took\n%s", output.String())
	}
	wait, err := database.GetDeviceWait(db.GetDB(), record.ID)
	if err != nil || wait == nil {
		t.Fatalf("read the wait: %v", err)
	}
	if wait.EndedAt == 0 || wait.Reason != database.WaitDone {
		t.Errorf("the wait ended %q at %d, want done\n%s", wait.Reason, wait.EndedAt, output.String())
	}
}
