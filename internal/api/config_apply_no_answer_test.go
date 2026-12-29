package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/shelly"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// deafToWrites is a Gen1 device that answers every read and never a write.
func deafToWrites(t *testing.T) (addr string) {
	t.Helper()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		_, _ = w.Write([]byte(`{"type":"SHPLG-S","mac":"` + storedMAC + `","auth":false,"fw":"1.14.0","name":""}`))
	}))
	t.Cleanup(func() { close(release); server.Close() })
	return strings.TrimPrefix(server.URL, "http://")
}

func TestNoAnswerBeforeWrite(t *testing.T) {
	// How the HTTP client reports a call to a device.
	call := func(err error) error { return &url.Error{Op: "Get", URL: "http://192.0.2.1/shelly", Err: err} }

	assert.True(t, noAnswerBeforeWrite(fmt.Errorf("read: %w", call(context.DeadlineExceeded))))
	assert.True(t, noAnswerBeforeWrite(call(syscall.ECONNREFUSED)))
	assert.True(t, noAnswerBeforeWrite(call(syscall.EHOSTUNREACH)))
	assert.False(t, noAnswerBeforeWrite(&configuration.WritesBegunError{Err: call(context.DeadlineExceeded)}))
	assert.False(t, noAnswerBeforeWrite(errors.Join(shelly.ErrAuthFailed, call(context.DeadlineExceeded))))
	assert.False(t, noAnswerBeforeWrite(errors.New("boom")))
	// The device was never asked: the request ended in the wait for another send's lock, or the
	// database did not answer.
	assert.False(t, noAnswerBeforeWrite(context.DeadlineExceeded))
	assert.False(t, noAnswerBeforeWrite(&net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}))
}

// goneForSettings is a Gen1 device that says who it is and is gone when its settings are asked for:
// that read is cut off, and each retry finds the connection refused.
func goneForSettings(t *testing.T, writes *atomic.Int32) (addr string) {
	t.Helper()
	server := httptest.NewUnstartedServer(nil)
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			writes.Add(1)
		} else if r.URL.Path == "/settings" {
			_ = server.Listener.Close()
			panic(http.ErrAbortHandler)
		}
		_, _ = w.Write([]byte(`{"type":"SHPLG-S","mac":"A4CF12345600","auth":false,"fw":"1.14.0","name":""}`))
	})
	server.Config.SetKeepAlivesEnabled(false)
	server.Start()
	t.Cleanup(server.Close)
	return server.Listener.Addr().String()
}

// A send to a device that does not answer before the first write says that nothing was sent, never
// "Internal server error" (ginsys/shelly-manager#1112). The error's details field tells it from the
// time limit, which shares the status.
func TestConfigApply_ADeviceThatDoesNotAnswerBeforeAWriteSaysNothingWasSent(t *testing.T) {
	prevBudget, prevDeadline := configApplyBudget, configApplyDeadline
	t.Cleanup(func() { configApplyBudget, configApplyDeadline = prevBudget, prevDeadline })
	// The clients retry a refused connection for some seconds; the time limit must not end that first.
	configApplyDeadline = 30 * time.Second
	const atOnce, late = 20 * time.Second, 300 * time.Millisecond
	const gen1, gen2 = `{"model":"SHPLG-S","gen":1}`, `{"model":"SNSW-001X16EU","gen":2}`

	closed := httptest.NewServer(http.NotFoundHandler())
	refused := closed.Listener.Addr().String()
	closed.Close()
	var writes atomic.Int32

	for name, device := range map[string]struct {
		addr, settings string
		budget         time.Duration
	}{
		"Gen1 does not answer":                    {lateDevice(t, "/shelly", &writes), gen1, late},
		"Gen1 answers, then not for its settings": {goneForSettings(t, &writes), gen1, atOnce},
		"Gen2 refuses the connection":             {refused, gen2, atOnce},
	} {
		t.Run(name, func(t *testing.T) {
			configApplyBudget = device.budget
			db, cleanup := testutil.TestDatabase(t)
			defer cleanup()
			handler := exportHandler(t, db)
			id := deviceAt(t, db, device.addr, "A4:CF:12:34:56:00").ID
			require.NoError(t, db.GetDB().Exec("UPDATE devices SET settings = ?, desired_config = ? WHERE id = ?",
				device.settings, applyNamePatch, id).Error)

			rr := sendThroughRouter(t, handler, id)

			var body struct {
				Error struct{ Code, Message, Details string }
			}
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body), rr.Body.String())
			assert.Equal(t, http.StatusGatewayTimeout, rr.Code, rr.Body.String())
			assert.Equal(t, "DEVICE_UNREACHABLE", body.Error.Code)
			assert.Equal(t, "The device did not answer. Nothing was sent to it.", body.Error.Message)
			assert.Equal(t, "no_answer", body.Error.Details)
			assert.Zero(t, writes.Load())
			stored, err := db.GetDevice(id)
			require.NoError(t, err)
			assert.Nil(t, stored.SettingsSentAt, "nothing was sent, so no send is recorded")
		})
	}
}
