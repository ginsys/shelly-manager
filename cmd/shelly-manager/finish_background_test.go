package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/gate"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// A stop waits for the work that holds the database, but not past its limit, and says so only where
// work was cut off (ginsys/shelly-manager#1244).
func TestFinishBackground(t *testing.T) {
	said := func(t *testing.T, work *gate.Gate, limit time.Duration) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "log")
		into, err := logging.New(logging.Config{Level: "warn", Format: "text", Output: path})
		if err != nil {
			t.Fatalf("logger: %v", err)
		}
		finished := make(chan struct{})
		go func() {
			finishBackground(work, time.Now().Add(limit), into)
			close(finished)
		}()
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Fatal("the stop did not end at its limit")
		}
		logged, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read the log: %v", err)
		}
		return string(logged)
	}

	t.Run("work that never ends", func(t *testing.T) {
		work := &gate.Gate{}
		leave, _ := work.Enter()
		defer leave()
		if logged := said(t, work, 100*time.Millisecond); !strings.Contains(logged, "what still runs is cut off") {
			t.Errorf("logged %q", logged)
		}
	})
	t.Run("work that ends in time", func(t *testing.T) {
		work := &gate.Gate{}
		leave, _ := work.Enter()
		time.AfterFunc(100*time.Millisecond, leave)
		if logged := said(t, work, 4*time.Second); logged != "" {
			t.Errorf("logged %q", logged)
		}
		if _, ok := work.Enter(); ok {
			t.Error("work starts after the stop waited")
		}
	})
	t.Run("nothing runs at the limit", func(t *testing.T) {
		for range 100 { // the ended context and the idle gate are both ready
			if logged := said(t, &gate.Gate{}, -time.Second); logged != "" {
				t.Fatalf("logged %q", logged)
			}
		}
	})
	// A put back closes the gate and opens it when it ends, which may be after its request was answered.
	putBack := func(t *testing.T, work *gate.Gate) (ended func()) {
		t.Helper()
		open, err := work.Close(t.Context())
		if err != nil {
			t.Fatalf("close: %v", err)
		}
		return open
	}
	t.Run("a put back that ends in time", func(t *testing.T) {
		work := &gate.Gate{}
		time.AfterFunc(300*time.Millisecond, putBack(t, work))
		if logged := said(t, work, 4*time.Second); logged != "" {
			t.Errorf("logged %q", logged)
		}
		time.Sleep(400 * time.Millisecond) // past the end of the put back, also where the stop did not wait
		if _, ok := work.Enter(); ok {
			t.Error("work starts after the stop waited")
		}
	})
	t.Run("a put back still runs at the limit", func(t *testing.T) {
		work := &gate.Gate{}
		defer putBack(t, work)()
		start := time.Now()
		if logged := said(t, work, time.Second); !strings.Contains(logged, "A backup is still being put back") {
			t.Errorf("logged %q", logged)
		}
		if waited := time.Since(start); waited < time.Second {
			t.Errorf("the stop gave up after %v, before its limit", waited)
		}
	})
}
