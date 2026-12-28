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

// With a stored login the device first answers 401 with its challenge and runs nothing; one
// authorised request follows, and none after it.
func TestClient_PerformUpdateWithALoginRunsOnce(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{
		"an answer":     func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"id":1,"result":null}`)) },
		"a lost answer": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
	} {
		t.Run(name, func(t *testing.T) {
			var authorised atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") == "" {
					w.Header().Set("WWW-Authenticate", `Digest qop="auth", realm="plug", nonce="1", algorithm=SHA-256`)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				authorised.Add(1)
				answer(w, r)
			}))
			defer server.Close()
			client := NewClient(server.URL[len("http://"):], WithAuth("admin", "secret"), WithRetry(3, time.Millisecond))

			_ = client.PerformUpdate(context.Background())

			if got := authorised.Load(); got != 1 {
				t.Fatalf("the device ran %d requests, want 1", got)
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
