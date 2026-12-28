package gen1

import (
	"context"
	"net/http"
	"net/http/httptest"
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
