package gen1

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/shelly"
)

// An answer that names no installed version says nothing of the firmware, neither that no newer one
// is known. A field that is not read is no fault.
func TestClient_CheckUpdateWantsTheInstalledVersion(t *testing.T) {
	for body, want := range map[string]error{
		`{}`:                                   shelly.ErrInvalidResponse,
		`{"status":"idle","has_update":false}`: shelly.ErrInvalidResponse,
		`{"has_update":false,"old_version":"v1","beta_version":"v2"}`: nil,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		_, err := NewClient(server.URL[len("http://"):]).CheckUpdate(context.Background())
		server.Close()
		if !errors.Is(err, want) {
			t.Errorf("answer %s: error = %v, want %v", body, err, want)
		}
	}
}

// An update is asked for once, whatever becomes of the answer (ginsys/shelly-manager#1109).
func TestClient_PerformUpdateSendsOnce(t *testing.T) {
	for name, answer := range map[string]struct {
		serve http.HandlerFunc
		fails bool
	}{
		"an answer": {serve: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }},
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

			for i, ask := range []func() error{
				func() error { return client.PerformUpdate(context.Background()) },
				func() error { return client.PerformUpdateFrom(context.Background(), "http://example.com/a.zip") },
			} {
				err := ask()

				if (err != nil) != answer.fails {
					t.Fatalf("error = %v, want an error: %v", err, answer.fails)
				}
				if got := asked.Load(); got != int32(i+1) {
					t.Fatalf("the device was asked %d times, want %d", got, i+1)
				}
			}
		})
	}
}
