package gen2

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// An update is asked for once, whatever becomes of the answer (ginsys/shelly-manager#1109).
func TestClient_PerformUpdateSendsOnce(t *testing.T) {
	for name, answer := range map[string]struct {
		serve http.HandlerFunc
		fails bool
	}{
		"an answer": {serve: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"id":1,"result":null}`)) }},
		"an error status": {
			serve: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
			fails: true,
		},
		"a lost answer": {serve: func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			var asked atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked.Add(1)
				answer.serve(w, r)
			}))
			defer server.Close()
			client := NewClient(server.URL[len("http://"):], WithRetry(3, time.Millisecond))

			err := client.PerformUpdate(context.Background())

			if (err != nil) != answer.fails {
				t.Fatalf("error = %v, want an error: %v", err, answer.fails)
			}
			if got := asked.Load(); got != 1 {
				t.Fatalf("the device was asked %d times, want 1", got)
			}
		})
	}
}

// A device of the second generation names its version "ver". It sends no "fw".
func TestClient_CheckUpdateReadsTheVersionTheDeviceSends(t *testing.T) {
	const info = `{"id":"plug","mac":"A4CF12F45678","gen":2,"fw_id":"20231031-165617/1.0.3-geb51a17","ver":"1.0.3"}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case r.URL.Path == "/shelly":
			_, _ = fmt.Fprint(w, info)
		case strings.Contains(string(body), "Shelly.CheckForUpdate"):
			_, _ = fmt.Fprint(w, `{"id":1,"result":{"stable":{"version":"1.0.3","build_id":"20231031-165617/1.0.3-geb51a17"}}}`)
		default:
			_, _ = fmt.Fprintf(w, `{"id":1,"result":%s}`, info)
		}
	}))
	defer server.Close()

	update, err := NewClient(server.URL[len("http://"):]).CheckUpdate(context.Background())

	if err != nil {
		t.Fatal(err)
	}
	if update.OldVersion != "1.0.3" || update.HasUpdate {
		t.Fatalf("got version %q, has update %v; want 1.0.3 and no update", update.OldVersion, update.HasUpdate)
	}
}
