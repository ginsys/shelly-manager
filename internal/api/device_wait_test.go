package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// A read or a send that waits for a device on a battery (ginsys/shelly-manager#1221).

// sleeper is a stand-in Gen1 device that says nothing while it sleeps.
type sleeper struct {
	addr, mac, storedMAC string
	asleep               atomic.Bool
	writes               atomic.Int32
	name                 atomic.Value
	// onWrite runs before a write is answered, onRead before the settings are.
	mu              sync.Mutex
	onWrite, onRead func()
	// refuses makes it take no login.
	refuses atomic.Bool
	// garbled makes it answer as something that is no Shelly.
	garbled atomic.Bool
	// rpcError makes it refuse in its own words, as a Gen2 device's RPC does.
	rpcError atomic.Bool
	// reads counts the reads of the settings; from the one numbered failRead they are refused.
	reads, failRead atomic.Int32
	// onAsk runs once, before the device next says who it is.
	onAsk atomic.Pointer[func()]
}

var sleepers atomic.Int32

func newSleeper(t *testing.T) *sleeper {
	t.Helper()
	n := sleepers.Add(1)
	s := &sleeper{mac: fmt.Sprintf("A4CF122100%02X", n), storedMAC: fmt.Sprintf("A4:CF:12:21:00:%02X", n)}
	s.name.Store("")
	s.asleep.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.asleep.Load() {
			// Nothing comes back, as from a device that is off the network.
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		if s.garbled.Load() {
			_, _ = w.Write([]byte(`<html></html>`))
			return
		}
		if s.rpcError.Load() {
			_, _ = w.Write([]byte(`{"id":1,"error":{"code":-1,"message":"the-devices-own-words"}}`))
			return
		}
		if r.URL.Path == "/shelly" {
			if hook := s.onAsk.Swap(nil); hook != nil {
				(*hook)()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "SHPLG-S", "mac": s.mac, "auth": s.refuses.Load(), "fw": "1.14.0"})
			return
		}
		if s.refuses.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/settings" && r.Method == http.MethodPost:
			_ = r.ParseForm()
			if v := r.Form.Get("name"); v != "" {
				s.name.Store(v)
			}
			s.writes.Add(1)
			s.mu.Lock()
			hook := s.onWrite
			s.mu.Unlock()
			if hook != nil {
				hook()
			}
			_, _ = w.Write([]byte(`{}`))
		case r.URL.Path == "/settings":
			s.mu.Lock()
			hook := s.onRead
			s.mu.Unlock()
			if hook != nil {
				hook()
			}
			// From that one on: the client repeats a read that got a server error.
			if n, from := s.reads.Add(1), s.failRead.Load(); from > 0 && n >= from {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"name": s.name.Load()})
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(server.Close)
	s.addr = strings.TrimPrefix(server.URL, "http://")
	return s
}

func (s *sleeper) hook(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onWrite = f
}

// holdWrites makes the next writes wait until the returned function is called.
func (s *sleeper) holdWrites(t *testing.T) (release func()) {
	t.Helper()
	held := make(chan struct{})
	release = sync.OnceFunc(func() { close(held) })
	t.Cleanup(release)
	s.hook(func() { <-held })
	return release
}

// add stores the stand-in as a device whose saved settings are not sent.
func (s *sleeper) add(t *testing.T, db *database.Manager) uint {
	t.Helper()
	id := deviceAt(t, db, s.addr, s.storedMAC).ID
	require.NoError(t, db.GetDB().Exec("UPDATE devices SET desired_config = ? WHERE id = ?", applyNamePatch, id).Error)
	return id
}

// look is one look of the server, to the end of what it started.
func look(h *Handler) {
	h.LookForWaits()
	h.WaitBackground()
}

type waitResponse struct {
	Data struct {
		Wait *DeviceWaitView `json:"wait"`
	} `json:"data"`
}

func waitCall(t *testing.T, route http.HandlerFunc, method string, id uint, body string) *DeviceWaitView {
	t.Helper()
	w := serve(route, method, "/api/v1/devices/1/wait", fmt.Sprint(id), body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var answer waitResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer), w.Body.String())
	return answer.Data.Wait
}

func press(t *testing.T, h *Handler, id uint, send bool) *DeviceWaitView {
	t.Helper()
	return waitCall(t, h.StartDeviceWait, http.MethodPost, id, fmt.Sprintf(`{"send":%t}`, send))
}

func waitOf(t *testing.T, h *Handler, id uint) *DeviceWaitView {
	t.Helper()
	return waitCall(t, h.GetDeviceWait, http.MethodGet, id, "")
}

// clockAhead makes the server's idea of the database's clock run ahead by what ahead holds.
func clockAhead(h *Handler, ahead *atomic.Int64) {
	h.waits.clock = func(db *gorm.DB) (time.Time, error) {
		now, err := database.DatabaseTime(db)
		return now.Add(time.Duration(ahead.Load())), err
	}
}

func openWaitDB(t *testing.T, config provider.DatabaseConfig) *database.Manager {
	t.Helper()
	db, err := database.NewManagerWithLogger(config, logging.GetDefault())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func sqliteWaitConfig(path string) provider.DatabaseConfig {
	return provider.DatabaseConfig{Provider: "sqlite", DSN: path, LogLevel: "silent",
		Options: map[string]string{"journal_mode": "WAL", "busy_timeout": "5000", "foreign_keys": "true"}}
}

func TestDeviceWait_OnSQLite(t *testing.T) {
	checkDeviceWaits(t, sqliteWaitConfig(filepath.Join(t.TempDir(), "wait.db")))
}

func TestDeviceWaitProviders_PostgreSQLAndMySQL(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) { checkDeviceWaits(t, serverExportConfig(t, name)) })
	}
	t.Run("mysql with clientFoundRows", func(t *testing.T) {
		config := serverExportConfig(t, "mysql")
		config.DSN += "&clientFoundRows=true"
		checkDeviceWaits(t, config)
	})
}

// checkDeviceWaits runs what the database has a part in. Each server here has its own connection.
// Taking the send off waits for the wait's row while a save and a Send press are stored: it must not
// judge the device as it was when it began to wait.
func checkPressWhileGivingUp(t *testing.T, db *database.Manager, h *Handler) {
	id := newSleeper(t).add(t, db)
	press(t, h, id, true)
	require.NoError(t, db.GetDB().Exec("UPDATE devices SET config_applied = ? WHERE id = ?", true, id).Error)
	wait, err := database.GetDeviceWait(db.GetDB(), id)
	require.NoError(t, err)
	now, err := h.waitNow()
	require.NoError(t, err)
	require.True(t, h.holdWait(wait, now))

	// Another writer holds the row, as a press on a second server does.
	other := db.GetDB().Begin()
	require.NoError(t, other.Error)
	t.Cleanup(func() { other.Rollback() })
	require.NoError(t, other.Exec("UPDATE device_waits SET send = ? WHERE device_id = ?", true, id).Error)
	gaveUp := make(chan bool, 1)
	held := *wait
	go func() { gaveUp <- h.giveUpSend(&held, h.waitOwner()) }()
	require.Never(t, func() bool { return len(gaveUp) > 0 }, time.Second, 20*time.Millisecond, "it did not wait for the row")

	// The save the press went with: in the same transaction here, as SQLite has one writer.
	require.NoError(t, other.Exec("UPDATE devices SET config_applied = ? WHERE id = ?", false, id).Error)
	require.NoError(t, other.Commit().Error)
	assert.False(t, <-gaveUp, "the send was given up with something unsent")
	row, err := database.GetDeviceWait(db.GetDB(), id)
	require.NoError(t, err)
	assert.True(t, row.Send, "the press was erased")
}

func checkDeviceWaits(t *testing.T, config provider.DatabaseConfig) {
	server := func(t *testing.T) (*Handler, *database.Manager) {
		db := openWaitDB(t, config)
		return exportHandler(t, db), db
	}

	t.Run("a press that comes while the send is taken off stays", func(t *testing.T) {
		h, db := server(t)
		checkPressWhileGivingUp(t, db, h)
	})

	t.Run("a read waits for the device", func(t *testing.T) {
		h, db := server(t)
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, false)
		look(h)
		look(h)
		wait := waitOf(t, h, id)
		require.NotNil(t, wait)
		assert.Zero(t, wait.EndedAt)
		assert.False(t, wait.Send)
		assert.Equal(t, deviceWaitLength.Milliseconds(), wait.Until-wait.Since)

		s.asleep.Store(false)
		look(h)
		wait = waitOf(t, h, id)
		require.NotNil(t, wait)
		assert.Equal(t, database.WaitDone, wait.Reason)
		assert.NotZero(t, wait.WokeAt)
		assert.Empty(t, wait.Answer)
		assert.Zero(t, s.writes.Load())
		status, err := h.Service.GetImportStatus(id)
		require.NoError(t, err)
		assert.NotEqual(t, "pending", status.Status, "the settings were not read")
	})

	t.Run("a send waits for the device and runs once", func(t *testing.T) {
		h, db := server(t)
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, true)
		look(h)
		assert.Zero(t, s.writes.Load())

		s.asleep.Store(false)
		look(h)
		look(h)
		assert.Equal(t, int32(1), s.writes.Load())
		assert.Equal(t, "bulk-name", s.name.Load())
		assert.True(t, configApplied(t, db, id))
		wait := waitOf(t, h, id)
		require.NotNil(t, wait)
		assert.Equal(t, database.WaitDone, wait.Reason)
		assert.Contains(t, string(wait.Answer), `"status":200`)
		assert.Contains(t, string(wait.Answer), `"success":true`)
	})

	t.Run("a send that stops halfway goes on at the next wake", func(t *testing.T) {
		h, db := server(t)
		s := newSleeper(t)
		id := s.add(t, db)
		s.hook(func() { s.asleep.Store(true) })
		press(t, h, id, true)
		s.asleep.Store(false)
		look(h)
		require.Equal(t, int32(1), s.writes.Load())
		wait := waitOf(t, h, id)
		require.NotNil(t, wait)
		assert.Zero(t, wait.EndedAt, "the wait ended though the device went to sleep")
		assert.True(t, wait.Send)
		assert.NotZero(t, wait.CutAt)
		assert.False(t, configApplied(t, db, id))

		s.hook(nil)
		s.asleep.Store(false)
		look(h)
		wait = waitOf(t, h, id)
		require.NotNil(t, wait)
		assert.Equal(t, database.WaitDone, wait.Reason)
		assert.Equal(t, int32(2), s.writes.Load())
		assert.True(t, configApplied(t, db, id))
	})

	// Held where the send is written, and where the device is read back after it.
	for _, at := range []string{"written", "read back"} {
		t.Run("a save and a send pressed while a send is "+at+" are sent at the next wake", func(t *testing.T) {
			h, db := server(t)
			s := newSleeper(t)
			id := s.add(t, db)
			press(t, h, id, true)
			held := make(chan struct{})
			release := sync.OnceFunc(func() { close(held) })
			t.Cleanup(release)
			var holding atomic.Bool
			hold := func() {
				if holding.CompareAndSwap(false, true) {
					<-held
				}
			}
			s.mu.Lock()
			if at == "written" {
				s.onWrite = hold
			} else {
				// The reads once the send is confirmed are those that read the device back.
				s.onRead = func() {
					if device, err := db.GetDevice(id); err == nil && device.ConfigApplied {
						hold()
					}
				}
			}
			s.mu.Unlock()
			s.asleep.Store(false)
			h.LookForWaits()
			require.Eventually(t, holding.Load, 5*time.Second, 5*time.Millisecond)

			require.NoError(t, db.GetDB().Exec("UPDATE devices SET desired_config = ?, config_applied = ? WHERE id = ?",
				`{"system":{"device":{"name":"second-name"}}}`, false, id).Error)
			press(t, h, id, true)
			release()
			h.WaitBackground()
			wait := waitOf(t, h, id)
			require.Zero(t, wait.EndedAt, "the send pressed went with the one that ran")
			assert.True(t, wait.Send)
			assert.False(t, wait.Running)

			look(h)
			look(h)
			assert.Equal(t, int32(2), s.writes.Load())
			assert.Equal(t, "second-name", s.name.Load())
			assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
		})
	}

	// The read is pressed after each statement of the send press in turn. Where that press holds the
	// row, the read waits for it; where it does not, the read is stored between two statements.
	t.Run("a send pressed with a read at the same moment is kept", func(t *testing.T) {
		type sending struct{}
		for _, before := range []string{"no wait", "an ended wait"} {
			for after := 1; after <= 4; after++ {
				t.Run(fmt.Sprintf("%s, after statement %d", before, after), func(t *testing.T) {
					h, db := server(t)
					id := newSleeper(t).add(t, db)
					now, err := h.waitNow()
					require.NoError(t, err)
					pressWith := func(on *gorm.DB, run string, send bool) error {
						return database.PressDeviceWait(on, id, run, send, now, deviceWaitLength)
					}
					if before == "an ended wait" {
						require.NoError(t, pressWith(db.GetDB(), "old", false))
						require.NoError(t, database.StopDeviceWait(db.GetDB(), id, now))
					}
					var statements atomic.Int32
					read := make(chan error, 1)
					var pressed bool
					meanwhile := func(tx *gorm.DB) {
						if tx.Statement.Context.Value(sending{}) == nil || statements.Add(1) != int32(after) {
							return
						}
						pressed = true
						done := make(chan struct{})
						go func() {
							defer close(done)
							read <- pressWith(db.GetDB(), "read", false)
						}()
						select {
						case <-done:
						case <-time.After(500 * time.Millisecond):
						}
					}
					calls := db.GetDB().Callback()
					require.NoError(t, calls.Create().After("gorm:create").Register("with_read", meanwhile))
					require.NoError(t, calls.Query().After("gorm:query").Register("with_read", meanwhile))
					require.NoError(t, calls.Update().After("gorm:update").Register("with_read", meanwhile))
					t.Cleanup(func() {
						require.NoError(t, calls.Create().Remove("with_read"))
						require.NoError(t, calls.Query().Remove("with_read"))
						require.NoError(t, calls.Update().Remove("with_read"))
					})

					require.NoError(t, pressWith(db.GetDB().WithContext(context.WithValue(context.Background(), sending{}, true)), "send", true))
					if pressed {
						require.NoError(t, <-read)
					}
					require.True(t, pressed || after > 3, "control: the read was not pressed")

					wait, err := database.GetDeviceWait(db.GetDB(), id)
					require.NoError(t, err)
					assert.Zero(t, wait.EndedAt)
					assert.True(t, wait.Send, "the send was dropped")
				})
			}
		}
	})

	// A send goes to the device it was pressed for, not to whatever the record names at the wake.
	t.Run("a record changed to another device since the press gets no send", func(t *testing.T) {
		h, db := server(t)
		pressedFor, other := newSleeper(t), newSleeper(t)
		id := pressedFor.add(t, db)
		press(t, h, id, true)
		require.NoError(t, db.GetDB().Exec("UPDATE devices SET ip = ?, mac = ? WHERE id = ?",
			other.addr, other.storedMAC, id).Error)
		other.asleep.Store(false)
		look(h)
		assert.Zero(t, other.writes.Load(), "the settings went to another device")
		wait := waitOf(t, h, id)
		require.NotNil(t, wait)
		assert.Equal(t, database.WaitNotAsked, wait.Reason)
		assert.Equal(t, "The device of this record changed since Send was pressed. Press Send again.", wait.Message)

		// Pressed again, the send is meant for the device the record names now.
		press(t, h, id, true)
		look(h)
		assert.Equal(t, int32(1), other.writes.Load())
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	t.Run("a second press of a send takes the device the record names now", func(t *testing.T) {
		h, db := server(t)
		first, second := newSleeper(t), newSleeper(t)
		id := first.add(t, db)
		press(t, h, id, false)
		press(t, h, id, true)
		require.NoError(t, db.GetDB().Exec("UPDATE devices SET ip = ?, mac = ? WHERE id = ?",
			second.addr, second.storedMAC, id).Error)
		press(t, h, id, true)
		second.asleep.Store(false)
		look(h)
		assert.Equal(t, int32(1), second.writes.Load())
	})

	// Without a MAC nothing says which device the press meant: whatever a search finds at that
	// address later gets nothing.
	t.Run("a send pressed for a record without a MAC sends nothing, also when a MAC came since", func(t *testing.T) {
		h, db := server(t)
		s := newSleeper(t)
		id := s.add(t, db)
		require.NoError(t, db.GetDB().Exec("UPDATE devices SET mac = NULL WHERE id = ?", id).Error)
		press(t, h, id, true)
		require.NoError(t, db.GetDB().Exec("UPDATE devices SET mac = ? WHERE id = ?", s.storedMAC, id).Error)
		s.asleep.Store(false)
		look(h)
		assert.Zero(t, s.writes.Load())
		wait := waitOf(t, h, id)
		require.NotNil(t, wait)
		assert.Equal(t, database.WaitNotAsked, wait.Reason)
		assert.Equal(t, "The device of this record changed since Send was pressed. Press Send again.", wait.Message)

		press(t, h, id, true)
		look(h)
		assert.Equal(t, int32(1), s.writes.Load())
	})

	// The route has seen the device; it is deleted before the press is stored. A record made later under
	// the same number must find no wait.
	for _, mac := range []string{"with a MAC", "without a MAC"} {
		t.Run("a device "+mac+" deleted beside a press leaves no wait", func(t *testing.T) {
			h, db := server(t)
			s := newSleeper(t)
			id := s.add(t, db)
			if mac == "without a MAC" {
				require.NoError(t, db.GetDB().Exec("UPDATE devices SET mac = NULL WHERE id = ?", id).Error)
			}
			var armed atomic.Bool
			armed.Store(true)
			require.NoError(t, db.GetDB().Callback().Query().After("gorm:query").Register("delete_beside", func(tx *gorm.DB) {
				if armed.CompareAndSwap(true, false) {
					assert.NoError(t, db.DeleteDevice(id))
				}
			}))
			t.Cleanup(func() { require.NoError(t, db.GetDB().Callback().Query().Remove("delete_beside")) })

			w := serve(h.StartDeviceWait, http.MethodPost, "/api/v1/devices/1/wait", fmt.Sprint(id), `{"send":true}`)
			require.False(t, armed.Load(), "control: the device was not deleted")
			assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
			wait, err := database.GetDeviceWait(db.GetDB(), id)
			require.NoError(t, err)
			assert.Nil(t, wait, "a wait outlived its device")
		})
	}

	t.Run("a send pressed on a waiting read, and again after a stop", func(t *testing.T) {
		h, db := server(t)
		id := newSleeper(t).add(t, db)
		press(t, h, id, false)
		assert.True(t, press(t, h, id, true).Send)
		waitCall(t, h.StopDeviceWait, http.MethodDelete, id, "")
		assert.Zero(t, press(t, h, id, true).EndedAt)
	})

	t.Run("stop waiting", func(t *testing.T) {
		h, db := server(t)
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, true)
		look(h)
		wait := waitCall(t, h.StopDeviceWait, http.MethodDelete, id, "")
		require.NotNil(t, wait)
		assert.Equal(t, database.WaitStopped, wait.Reason)

		s.asleep.Store(false)
		look(h)
		assert.Zero(t, s.writes.Load())
	})

	t.Run("the wait stops after three hours", func(t *testing.T) {
		h, db := server(t)
		var ahead atomic.Int64
		clockAhead(h, &ahead)
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, true)
		ahead.Store(int64(deviceWaitLength - time.Minute))
		look(h)
		require.Zero(t, waitOf(t, h, id).EndedAt)

		ahead.Store(int64(deviceWaitLength + time.Second))
		s.asleep.Store(false)
		look(h)
		wait := waitOf(t, h, id)
		require.NotNil(t, wait)
		assert.Equal(t, database.WaitTimedOut, wait.Reason)
		assert.Zero(t, s.writes.Load())
	})

	t.Run("a stopped server gives the wait to the next one", func(t *testing.T) {
		first, db := server(t)
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, first, id, true)
		look(first)
		first.StopWaits()

		next, _ := server(t)
		s.asleep.Store(false)
		look(next)
		assert.Equal(t, int32(1), s.writes.Load())
		assert.Equal(t, database.WaitDone, waitOf(t, next, id).Reason)

		look(first)
		assert.Equal(t, int32(1), s.writes.Load())
	})

	t.Run("a killed server's wait is taken after half a minute", func(t *testing.T) {
		first, db := server(t)
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, first, id, true)
		look(first)

		next, _ := server(t)
		var ahead atomic.Int64
		clockAhead(next, &ahead)
		s.asleep.Store(false)
		look(next)
		require.Zero(t, s.writes.Load(), "a claim with a fresh sign of life was taken")

		ahead.Store(int64(database.DeviceWaitHold + 2*time.Second))
		look(next)
		assert.Equal(t, int32(1), s.writes.Load())
		assert.Equal(t, database.WaitDone, waitOf(t, next, id).Reason)
	})

	t.Run("two servers send once", func(t *testing.T) {
		first, db := server(t)
		second, _ := server(t)
		for range 5 {
			s := newSleeper(t)
			id := s.add(t, db)
			press(t, first, id, true)
			s.asleep.Store(false)
			first.LookForWaits()
			second.LookForWaits()
			first.WaitBackground()
			second.WaitBackground()
			look(first)
			look(second)
			assert.Equal(t, int32(1), s.writes.Load())
			assert.Equal(t, database.WaitDone, waitOf(t, second, id).Reason)
		}
	})

	t.Run("a stop of the server during a send does not give the wait away", func(t *testing.T) {
		first, db := server(t)
		second, _ := server(t)
		s := newSleeper(t)
		id := s.add(t, db)
		release := s.holdWrites(t)
		press(t, first, id, true)
		s.asleep.Store(false)
		first.LookForWaits()
		require.Eventually(t, func() bool { return s.writes.Load() == 1 }, 5*time.Second, 5*time.Millisecond)

		first.StopWaits()
		look(second)
		assert.Equal(t, int32(1), s.writes.Load())
		assert.True(t, waitOf(t, second, id).Running)

		release()
		first.WaitBackground()
		assert.Equal(t, database.WaitDone, waitOf(t, second, id).Reason)
		assert.Equal(t, int32(1), s.writes.Load())
	})

	t.Run("a putting back takes no wait", func(t *testing.T) {
		h, db := server(t)
		fileDB := openWaitDB(t, sqliteWaitConfig(filepath.Join(t.TempDir(), "file.db")))
		s := newSleeper(t)
		id := s.add(t, fileDB)
		press(t, exportHandler(t, fileDB), id, true)
		held, err := database.GetDeviceWait(fileDB.GetDB(), id)
		require.NoError(t, err)
		require.NotNil(t, held, "control: the file holds no wait")

		require.NoError(t, database.PutBack(context.Background(), db.GetDB(), fileDB.GetDB()))
		taken, err := database.OpenDeviceWaits(db.GetDB())
		require.NoError(t, err)
		assert.Empty(t, taken)
		s.asleep.Store(false)
		look(h)
		assert.Zero(t, s.writes.Load())
	})
}

// A SQLite backup holds the whole database, an open wait included. Restored, at a start or by the
// command, it sends nothing by itself.
func TestDeviceWait_ARestoredBackupSendsNothing(t *testing.T) {
	ways := map[string]func(t *testing.T, live, backup string){
		"at the next start": func(t *testing.T, live, backup string) {
			require.NoError(t, restore.Stage(context.Background(), live, backup, "backup-1", false))
		},
		"by the command": func(t *testing.T, live, backup string) {
			_, err := restore.Now(context.Background(), live, backup, "backup-1", logging.GetDefault())
			require.NoError(t, err)
		},
	}
	for name, way := range ways {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			live, backup := filepath.Join(dir, "live.db"), filepath.Join(dir, "backup.sqlite")
			db := openWaitDB(t, sqliteWaitConfig(live))
			h := exportHandler(t, db)
			s := newSleeper(t)
			id := s.add(t, db)
			press(t, h, id, true)
			require.NoError(t, db.GetDB().Exec("VACUUM INTO ?", backup).Error)
			held := openWaitDB(t, sqliteWaitConfig(filepath.Join(dir, "control.db")))
			require.NoError(t, held.GetDB().Exec("ATTACH DATABASE ? AS b", backup).Error)
			var waits int
			require.NoError(t, held.GetDB().Raw("SELECT count(*) FROM b.device_waits").Scan(&waits).Error)
			require.Equal(t, 1, waits, "control: the backup holds no wait")
			require.NoError(t, held.Close())
			require.NoError(t, db.Close())

			way(t, live, backup)

			restored := openWaitDB(t, sqliteWaitConfig(live))
			after := exportHandler(t, restored)
			s.asleep.Store(false)
			look(after)
			assert.Zero(t, s.writes.Load())
			assert.Nil(t, waitOf(t, after, id))
		})
	}
}

// One device's long send keeps no other one waiting.
func TestDeviceWait_AnotherDeviceWakesDuringASend(t *testing.T) {
	db := openWaitDB(t, sqliteWaitConfig(filepath.Join(t.TempDir(), "wait.db")))
	h := exportHandler(t, db)
	slow, quick := newSleeper(t), newSleeper(t)
	slowID, quickID := slow.add(t, db), quick.add(t, db)
	release := slow.holdWrites(t)
	press(t, h, slowID, true)
	press(t, h, quickID, true)
	slow.asleep.Store(false)
	h.LookForWaits()
	require.Eventually(t, func() bool { return slow.writes.Load() == 1 }, 5*time.Second, 5*time.Millisecond)

	quick.asleep.Store(false)
	require.Eventually(t, func() bool {
		h.LookForWaits()
		return waitOf(t, h, quickID).Reason == database.WaitDone
	}, 5*time.Second, 20*time.Millisecond)
	assert.True(t, waitOf(t, h, slowID).Running)

	release()
	h.WaitBackground()
	assert.Equal(t, database.WaitDone, waitOf(t, h, slowID).Reason)
}

// A send that takes longer than a try's claim holds stays with its server.
func TestDeviceWait_ALongSendKeepsItsClaim(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wait.db")
	db := openWaitDB(t, sqliteWaitConfig(path))
	first, second := exportHandler(t, db), exportHandler(t, openWaitDB(t, sqliteWaitConfig(path)))
	var ahead atomic.Int64
	clockAhead(first, &ahead)
	clockAhead(second, &ahead)
	s := newSleeper(t)
	id := s.add(t, db)
	release := s.holdWrites(t)
	press(t, first, id, true)
	s.asleep.Store(false)
	first.LookForWaits()
	require.Eventually(t, func() bool { return s.writes.Load() == 1 }, 5*time.Second, 5*time.Millisecond)

	row, err := database.GetDeviceWait(db.GetDB(), id)
	require.NoError(t, err)
	require.Equal(t, database.DeviceWaitJobHold.Milliseconds(), row.HeldUntil-row.WokeAt,
		"the start of the job did not hold the wait for it")
	ahead.Store(int64(database.DeviceWaitJobHold - time.Minute))
	look(second)
	assert.Equal(t, int32(1), s.writes.Load())
	release()
	first.WaitBackground()
}

// A server that died in a send leaves a row that the next one says and takes.
func TestDeviceWait_ASendThatNeverFinished(t *testing.T) {
	db := openWaitDB(t, sqliteWaitConfig(filepath.Join(t.TempDir(), "wait.db")))
	h := exportHandler(t, db)
	s := newSleeper(t)
	id := s.add(t, db)
	press(t, h, id, true)
	require.NoError(t, db.GetDB().Exec("UPDATE device_waits SET owner = 'gone', held_until = 1, job_at = 5000").Error)
	wait := waitOf(t, h, id)
	assert.False(t, wait.Running)
	assert.Equal(t, int64(5000), wait.CutAt)

	look(h)
	wait = waitOf(t, h, id)
	assert.Zero(t, wait.EndedAt)
	assert.False(t, wait.Running)
	assert.Equal(t, int64(5000), wait.CutAt, "the next server took the wait and said nothing of the unfinished send")

	s.asleep.Store(false)
	look(h)
	assert.Equal(t, int32(1), s.writes.Load())
}

// locksToGiveUp reports the statement that locks a wait's row to take its send off.
func locksToGiveUp(tx *gorm.DB) bool {
	_, locks := tx.Statement.Clauses["FOR"]
	// A press locks the row too, and reads all of it.
	_, ids := tx.Statement.Dest.(*[]uint)
	return locks && ids && tx.Statement.Table == "device_waits"
}

func TestDeviceWait_PressAgainAndOrdinaryWork(t *testing.T) {
	db := openWaitDB(t, sqliteWaitConfig(filepath.Join(t.TempDir(), "wait.db")))
	h := exportHandler(t, db)

	t.Run("a second press adds the send and keeps the times", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		var ahead atomic.Int64
		clockAhead(h, &ahead)
		t.Cleanup(func() { h.waits.clock = nil })
		first := press(t, h, id, false)
		ahead.Store(int64(time.Hour))
		second := press(t, h, id, true)
		assert.True(t, second.Send)
		assert.Equal(t, first.Since, second.Since)
		assert.Equal(t, first.Until, second.Until)
		assert.True(t, press(t, h, id, false).Send, "a read press took the send away")
		waitCall(t, h.StopDeviceWait, http.MethodDelete, id, "")

		again := press(t, h, id, false)
		assert.False(t, again.Send, "a new wait kept the send of the stopped one")
		assert.Zero(t, again.EndedAt)
		waitCall(t, h.StopDeviceWait, http.MethodDelete, id, "")
	})

	t.Run("a send confirmed since the press leaves only the read", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		var ahead atomic.Int64
		// The press lies a minute back, so that the send's own time is after it.
		ahead.Store(-int64(time.Minute))
		clockAhead(h, &ahead)
		t.Cleanup(func() { h.waits.clock = nil })
		press(t, h, id, true)
		ahead.Store(0)
		s.asleep.Store(false)
		w := serve(h.ApplyDeviceNewConfig, http.MethodPost, sendPath(id), fmt.Sprint(id), "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, int32(1), s.writes.Load())

		look(h)
		assert.Equal(t, int32(1), s.writes.Load())
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	// The job waits for the device's apply lock, and meanwhile what it was about to do is done or
	// taken from it: it decides under the lock.
	whileTheJobWaits := func(t *testing.T, do func(id uint)) (*sleeper, uint) {
		s := newSleeper(t)
		id := s.add(t, db)
		release, _, err := h.Service.ConfigSvc.ConfigurationSvc.LockDevice(context.Background(), id, time.Second)
		require.NoError(t, err)
		// The job's first try to give its send up is over: what do changes, it meets under the lock.
		tried := make(chan struct{}, 1)
		require.NoError(t, db.GetDB().Callback().Query().After("gorm:query").Register("tried", func(tx *gorm.DB) {
			if locksToGiveUp(tx) {
				select {
				case tried <- struct{}{}:
				default:
				}
			}
		}))
		t.Cleanup(func() { require.NoError(t, db.GetDB().Callback().Query().Remove("tried")) })
		press(t, h, id, true)
		s.asleep.Store(false)
		h.LookForWaits()
		select {
		case <-tried:
		case <-time.After(5 * time.Second):
			require.Fail(t, "no job ran")
		}
		do(id)
		release()
		h.WaitBackground()
		return s, id
	}

	t.Run("a send confirmed while the job waited for the device is not sent again", func(t *testing.T) {
		s, id := whileTheJobWaits(t, func(id uint) {
			require.NoError(t, db.GetDB().Exec("UPDATE devices SET config_applied = ?, settings_sent_at = ? WHERE id = ?",
				true, time.Now().Add(time.Minute), id).Error)
		})
		assert.Zero(t, s.writes.Load())
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
		assert.Nil(t, waitOf(t, h, id).Answer)
	})

	t.Run("a job whose wait another server took sends nothing", func(t *testing.T) {
		s, id := whileTheJobWaits(t, func(id uint) {
			require.NoError(t, db.GetDB().Exec("UPDATE device_waits SET owner = 'other' WHERE device_id = ?", id).Error)
		})
		assert.Zero(t, s.writes.Load())
		require.NoError(t, db.GetDB().Exec("UPDATE device_waits SET ended_at = 1 WHERE device_id = ?", id).Error)
	})

	// What an ordinary send leaves: nothing saved is unsent.
	sent := func(t *testing.T, id uint, at time.Time) {
		require.NoError(t, db.GetDB().Exec("UPDATE devices SET config_applied = ?, settings_sent_at = ? WHERE id = ?",
			true, at, id).Error)
	}

	t.Run("a send confirmed in the second of the press is not sent again", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		sent(t, id, time.UnixMilli(press(t, h, id, true).Since))
		s.asleep.Store(false)
		look(h)
		assert.Zero(t, s.writes.Load())
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	t.Run("a send that is met already is read without waiting for the device's lock", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		release, _, err := h.Service.ConfigSvc.ConfigurationSvc.LockDevice(context.Background(), id, time.Second)
		require.NoError(t, err)
		t.Cleanup(release)
		press(t, h, id, true)
		sent(t, id, time.Now().Add(time.Minute))
		s.asleep.Store(false)
		h.LookForWaits()
		assert.Eventually(t, func() bool { return waitOf(t, h, id).Reason == database.WaitDone },
			5*time.Second, 5*time.Millisecond, "the read waited for the lock while the device was awake")
		release()
		h.WaitBackground()
	})

	// Right before a job next looks whether it can give its send up: a save, and the press that goes
	// with it. The returned function sets that for one device.
	pressAgain := func(t *testing.T) (arm func(id uint)) {
		var armed atomic.Uint64
		require.NoError(t, db.GetDB().Callback().Query().Before("gorm:query").Register("press_again", func(tx *gorm.DB) {
			if !locksToGiveUp(tx) {
				return
			}
			if id := armed.Swap(0); id > 0 {
				other := tx.Session(&gorm.Session{NewDB: true})
				assert.NoError(t, other.Exec("UPDATE devices SET config_applied = ? WHERE id = ?", false, id).Error)
				assert.NoError(t, other.Exec("UPDATE device_waits SET send = ? WHERE device_id = ?", true, id).Error)
			}
		}))
		t.Cleanup(func() { require.NoError(t, db.GetDB().Callback().Query().Remove("press_again")) })
		return func(id uint) { armed.Store(uint64(id)) }
	}

	t.Run("a save and a send pressed while the wait was being met are still sent", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, true)
		sent(t, id, time.Now())
		pressAgain(t)(id)
		s.asleep.Store(false)
		look(h)
		assert.Equal(t, int32(1), s.writes.Load(), "the press was erased")
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	t.Run("a save and a send pressed while the job waited for the device are still sent", func(t *testing.T) {
		s, id := whileTheJobWaits(t, func(id uint) {
			sent(t, id, time.Now())
			require.NoError(t, db.GetDB().Exec("UPDATE devices SET config_applied = ? WHERE id = ?", false, id).Error)
			press(t, h, id, true)
		})
		wait := waitOf(t, h, id)
		require.Zero(t, wait.EndedAt, "the wait ended with something unsent and a send pressed")
		assert.True(t, wait.Send, "the press was erased")
		assert.Zero(t, s.writes.Load())

		look(h)
		assert.Equal(t, int32(1), s.writes.Load())
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	t.Run("a send whose read afterwards fails says so", func(t *testing.T) {
		// How many reads one send and its read make, on a device that answers them all.
		whole := newSleeper(t)
		press(t, h, whole.add(t, db), true)
		whole.asleep.Store(false)
		look(h)

		s := newSleeper(t)
		id := s.add(t, db)
		s.failRead.Store(whole.reads.Load())
		press(t, h, id, true)
		s.asleep.Store(false)
		look(h)
		wait := waitOf(t, h, id)
		require.Equal(t, database.WaitDone, wait.Reason)
		assert.Contains(t, string(wait.Answer), `"success":true`)
		assert.Equal(t, "Its settings were not read afterwards.", wait.Message)
	})

	t.Run("a send confirmed after a try that was cut leaves no answer of that try", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		var ahead atomic.Int64
		ahead.Store(-int64(time.Minute))
		clockAhead(h, &ahead)
		t.Cleanup(func() { h.waits.clock = nil })
		press(t, h, id, true)
		ahead.Store(0)
		s.hook(func() { s.asleep.Store(true) })
		s.asleep.Store(false)
		look(h)
		require.NotNil(t, waitOf(t, h, id).Answer, "nothing kept of the cut try")

		s.hook(nil)
		s.asleep.Store(false)
		w := serve(h.ApplyDeviceNewConfig, http.MethodPost, sendPath(id), fmt.Sprint(id), "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		look(h)

		wait := waitOf(t, h, id)
		assert.Equal(t, database.WaitDone, wait.Reason)
		assert.False(t, wait.Send, "the wait claims the send that was done without it")
		assert.Nil(t, wait.Answer)
	})

	t.Run("a send pressed between the claim and the start of a read is sent at this wake", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, false)
		var armed atomic.Bool
		armed.Store(true)
		require.NoError(t, db.GetDB().Callback().Update().Before("gorm:update").Register("press_before_job", func(tx *gorm.DB) {
			// The write that starts a job; a press then finds none running and only sets the send.
			values, _ := tx.Statement.Dest.(map[string]any)
			if _, starts := values["woke_at"]; !starts || !armed.CompareAndSwap(true, false) {
				return
			}
			other := tx.Session(&gorm.Session{NewDB: true})
			assert.NoError(t, other.Exec("UPDATE device_waits SET send = ? WHERE device_id = ?", true, id).Error)
		}))
		t.Cleanup(func() { require.NoError(t, db.GetDB().Callback().Update().Remove("press_before_job")) })
		s.asleep.Store(false)
		look(h)
		require.False(t, armed.Load(), "control: no job started")
		assert.Equal(t, int32(1), s.writes.Load(), "the job ran with the flag of before the press")
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	t.Run("a job whose wait was replaced as it started asks the device nothing", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, false)
		var started, armed atomic.Bool
		armed.Store(true)
		require.NoError(t, db.GetDB().Callback().Update().Before("gorm:update").Register("see_job_start", func(tx *gorm.DB) {
			values, _ := tx.Statement.Dest.(map[string]any)
			if _, starts := values["woke_at"]; starts {
				started.Store(true)
			}
		}))
		t.Cleanup(func() { require.NoError(t, db.GetDB().Callback().Update().Remove("see_job_start")) })
		require.NoError(t, db.GetDB().Callback().Update().After("gorm:commit_or_rollback_transaction").
			Register("replace_after_start", func(tx *gorm.DB) {
				if started.Load() && armed.CompareAndSwap(true, false) {
					press(t, h, id, true)
				}
			}))
		t.Cleanup(func() {
			require.NoError(t, db.GetDB().Callback().Update().Remove("replace_after_start"))
		})
		s.asleep.Store(false)
		look(h)
		require.False(t, armed.Load(), "control: no job started")
		assert.Zero(t, s.reads.Load(), "the replaced job asked the device")
		assert.Zero(t, s.writes.Load())
		assert.Zero(t, waitOf(t, h, id).EndedAt)

		look(h)
		assert.Equal(t, int32(1), s.writes.Load())
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	t.Run("a failed look at the row keeps a send pressed just before", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, false)
		var armed, fail atomic.Bool
		armed.Store(true)
		require.NoError(t, db.GetDB().Callback().Update().Before("gorm:update").Register("press_then_fail", func(tx *gorm.DB) {
			values, _ := tx.Statement.Dest.(map[string]any)
			if _, starts := values["woke_at"]; !starts || !armed.CompareAndSwap(true, false) {
				return
			}
			other := tx.Session(&gorm.Session{NewDB: true})
			assert.NoError(t, other.Exec("UPDATE device_waits SET send = ? WHERE device_id = ?", true, id).Error)
			fail.Store(true)
		}))
		require.NoError(t, db.GetDB().Callback().Query().Before("gorm:query").Register("fail_the_look", func(tx *gorm.DB) {
			if fail.CompareAndSwap(true, false) {
				_ = tx.AddError(errors.New("the database did not answer"))
			}
		}))
		t.Cleanup(func() {
			require.NoError(t, db.GetDB().Callback().Update().Remove("press_then_fail"))
			require.NoError(t, db.GetDB().Callback().Query().Remove("fail_the_look"))
		})
		s.asleep.Store(false)
		look(h)
		require.False(t, armed.Load() || fail.Load(), "control: the look was not made to fail")
		wait := waitOf(t, h, id)
		require.Zero(t, wait.EndedAt)
		assert.True(t, wait.Send, "the send pressed was written over")

		look(h)
		assert.Equal(t, int32(1), s.writes.Load())
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	t.Run("a server that dies behind a send does not send a later save", func(t *testing.T) {
		// How many reads one send and its read make: the last is the read that is kept.
		whole := newSleeper(t)
		press(t, h, whole.add(t, db), true)
		whole.asleep.Store(false)
		look(h)
		last := whole.reads.Load()

		s := newSleeper(t)
		id := s.add(t, db)
		held := make(chan struct{})
		release := sync.OnceFunc(func() { close(held) })
		t.Cleanup(release)
		var holding atomic.Bool
		s.mu.Lock()
		s.onRead = func() {
			if s.reads.Load() == last-1 && holding.CompareAndSwap(false, true) {
				<-held
			}
		}
		s.mu.Unlock()
		press(t, h, id, true)
		s.asleep.Store(false)
		h.LookForWaits()
		require.Eventually(t, holding.Load, 5*time.Second, 5*time.Millisecond)

		// Saved without Send, and the first server is dead: its claim runs out.
		require.NoError(t, db.GetDB().Exec("UPDATE devices SET desired_config = ?, config_applied = ? WHERE id = ?",
			`{"system":{"device":{"name":"saved-later"}}}`, false, id).Error)
		next := exportHandler(t, db)
		var ahead atomic.Int64
		ahead.Store(int64(database.DeviceWaitJobHold + time.Second))
		clockAhead(next, &ahead)
		look(next)
		assert.Equal(t, int32(1), s.writes.Load(), "settings saved without Send were sent")
		assert.Equal(t, "bulk-name", s.name.Load())
		assert.Equal(t, database.WaitDone, waitOf(t, next, id).Reason)
		release()
		h.WaitBackground()
	})

	// afterTheSend runs f once, when a send has stored the time of its end.
	afterTheSend := func(t *testing.T, f func()) (ran *atomic.Int32) {
		ran = &atomic.Int32{}
		require.NoError(t, db.GetDB().Callback().Update().After("gorm:update").Register("after_the_send",
			func(tx *gorm.DB) {
				values, _ := tx.Statement.Dest.(map[string]any)
				if _, at := values["settings_sent_at"]; at && ran.Add(1) == 2 {
					f()
				}
			}))
		t.Cleanup(func() { require.NoError(t, db.GetDB().Callback().Update().Remove("after_the_send")) })
		return ran
	}
	save := func(t *testing.T, id uint, name string) {
		require.NoError(t, db.GetDB().Exec("UPDATE devices SET desired_config = ?, config_applied = ? WHERE id = ?",
			`{"system":{"device":{"name":"`+name+`"}}}`, false, id).Error)
	}

	// A press stands for one send: once the device took and confirmed it, what is saved later waits
	// for its own press.
	t.Run("a save during a send that the device confirms is not sent at the next wake", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		s.hook(func() { save(t, id, "saved-meanwhile") })
		ran := afterTheSend(t, func() { s.asleep.Store(true) })
		press(t, h, id, true)
		s.asleep.Store(false)
		look(h)
		require.Equal(t, int32(2), ran.Load(), "control: the device did not fall asleep behind the send")
		require.Equal(t, int32(1), s.writes.Load())
		wait := waitOf(t, h, id)
		require.Zero(t, wait.EndedAt)
		assert.False(t, wait.Send, "the send that the device confirmed is waited for again")

		s.hook(nil)
		s.asleep.Store(false)
		look(h)
		assert.Equal(t, int32(1), s.writes.Load(), "settings saved without Send were sent")
		assert.Equal(t, "bulk-name", s.name.Load())
		assert.False(t, configApplied(t, db, id), "control: the save is not shown as unsent")
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	t.Run("an ordinary send takes the send of the wait, also before a later save", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, true)
		s.asleep.Store(false)
		w := serve(h.ApplyDeviceNewConfig, http.MethodPost, sendPath(id), fmt.Sprint(id), "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		save(t, id, "saved-meanwhile")
		look(h)
		assert.Equal(t, int32(1), s.writes.Load(), "settings saved without Send were sent")
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	// An ordinary Send, held in its write. finish lets it end and checks that it sent.
	ordinarySend := func(t *testing.T, s *sleeper, id uint) (finish func()) {
		release := s.holdWrites(t)
		answered := make(chan int, 1)
		go func() {
			w := serve(h.ApplyDeviceNewConfig, http.MethodPost, sendPath(id), fmt.Sprint(id), "")
			answered <- w.Code
		}()
		require.Eventually(t, func() bool { return s.writes.Load() == 1 }, 5*time.Second, 5*time.Millisecond)
		return func() {
			release()
			require.Equal(t, http.StatusOK, <-answered)
			s.hook(nil)
		}
	}

	t.Run("a job that waited behind an ordinary send does not send a save made during it", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		tried := make(chan struct{}, 1)
		require.NoError(t, db.GetDB().Callback().Query().After("gorm:query").Register("tried", func(tx *gorm.DB) {
			if locksToGiveUp(tx) {
				select {
				case tried <- struct{}{}:
				default:
				}
			}
		}))
		t.Cleanup(func() { require.NoError(t, db.GetDB().Callback().Query().Remove("tried")) })
		press(t, h, id, true)
		s.asleep.Store(false)
		finish := ordinarySend(t, s, id)
		h.LookForWaits()
		select {
		case <-tried:
		case <-time.After(5 * time.Second):
			require.Fail(t, "no job ran")
		}
		save(t, id, "saved-meanwhile")
		finish()
		h.WaitBackground()
		look(h)
		assert.Equal(t, int32(1), s.writes.Load(), "settings saved without Send were sent")
		assert.False(t, configApplied(t, db, id), "control: the save is not shown as unsent")
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	t.Run("a send pressed while an ordinary send runs is not taken off by it", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, true)
		s.asleep.Store(false)
		finish := ordinarySend(t, s, id)
		save(t, id, "saved-meanwhile")
		press(t, h, id, true)
		finish()
		require.True(t, waitOf(t, h, id).Send, "the press went with the send of before it")

		look(h)
		assert.Equal(t, int32(2), s.writes.Load())
		assert.Equal(t, "saved-meanwhile", s.name.Load())
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	// Without the wait's row the send could not be taken off it, and it would be sent again later.
	t.Run("an ordinary send that cannot look for a waiting send sends nothing", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, true)
		s.asleep.Store(false)
		var armed atomic.Bool
		armed.Store(true)
		require.NoError(t, db.GetDB().Callback().Query().Before("gorm:query").Register("no_wait_row", func(tx *gorm.DB) {
			if _, row := tx.Statement.Dest.(*database.DeviceWait); row && armed.CompareAndSwap(true, false) {
				_ = tx.AddError(errors.New("the database did not answer"))
			}
		}))
		t.Cleanup(func() { require.NoError(t, db.GetDB().Callback().Query().Remove("no_wait_row")) })
		w := serve(h.ApplyDeviceNewConfig, http.MethodPost, sendPath(id), fmt.Sprint(id), "")
		require.False(t, armed.Load(), "control: the wait was not looked for")
		assert.NotEqual(t, http.StatusOK, w.Code, w.Body.String())
		assert.Zero(t, s.writes.Load())
		waitCall(t, h.StopDeviceWait, http.MethodDelete, id, "")
	})

	t.Run("a send done before the three hours end is still said", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		var ahead atomic.Int64
		clockAhead(h, &ahead)
		t.Cleanup(func() { h.waits.clock = nil })
		ran := afterTheSend(t, func() { s.asleep.Store(true) })
		press(t, h, id, true)
		s.asleep.Store(false)
		look(h)
		require.Equal(t, int32(2), ran.Load(), "control: the device did not fall asleep behind the send")
		require.Zero(t, waitOf(t, h, id).EndedAt)

		ahead.Store(int64(deviceWaitLength + time.Second))
		look(h)
		wait := waitOf(t, h, id)
		require.Equal(t, database.WaitTimedOut, wait.Reason)
		assert.Contains(t, string(wait.Answer), `"success":true`)
	})

	// The page offers no Stop during a job; a page that has not heard of the job yet does.
	t.Run("a stop before the job has begun to write sends nothing", func(t *testing.T) {
		s, id := whileTheJobWaits(t, func(id uint) {
			waitCall(t, h.StopDeviceWait, http.MethodDelete, id, "")
		})
		assert.Zero(t, s.writes.Load())
		wait := waitOf(t, h, id)
		assert.Equal(t, database.WaitStopped, wait.Reason)
		assert.False(t, wait.Running)
	})

	t.Run("a stop while the job reads the settings writes nothing", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, true)
		s.asleep.Store(false)
		var once sync.Once
		s.mu.Lock()
		s.onRead = func() {
			once.Do(func() {
				serve(h.StopDeviceWait, http.MethodDelete, sendPath(id), fmt.Sprint(id), "")
			})
		}
		s.mu.Unlock()
		look(h)
		assert.Zero(t, s.writes.Load())
		assert.Equal(t, database.WaitStopped, waitOf(t, h, id).Reason)
	})

	t.Run("a save and a send pressed while the job reads the settings are sent by the next look", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, true)
		s.asleep.Store(false)
		var once sync.Once
		s.mu.Lock()
		s.onRead = func() {
			once.Do(func() {
				save(t, id, "saved-meanwhile")
				press(t, h, id, true)
			})
		}
		s.mu.Unlock()
		look(h)
		require.Zero(t, s.writes.Load(), "the older job wrote after the newer press")
		look(h)
		assert.Equal(t, int32(1), s.writes.Load())
		assert.Equal(t, "saved-meanwhile", s.name.Load())
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	// The save and the press fall beside the start of the older send, which takes them or leaves them.
	t.Run("a save and a send pressed as an ordinary send starts reach the device", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, true)
		s.asleep.Store(false)
		var armed atomic.Bool
		armed.Store(true)
		require.NoError(t, db.GetDB().Callback().Query().Before("gorm:query").Register("press_beside", func(tx *gorm.DB) {
			if _, row := tx.Statement.Dest.(*database.DeviceWait); row && armed.CompareAndSwap(true, false) {
				save(t, id, "saved-later")
				press(t, h, id, true)
			}
		}))
		t.Cleanup(func() { require.NoError(t, db.GetDB().Callback().Query().Remove("press_beside")) })
		w := serve(h.ApplyDeviceNewConfig, http.MethodPost, sendPath(id), fmt.Sprint(id), "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.False(t, armed.Load(), "control: the wait was not looked for")
		look(h)
		assert.Equal(t, "saved-later", s.name.Load())
	})

	// The send is checked against the record that the identity read is held to, not against a later
	// read of it, which can name another device again.
	t.Run("a record changed to and fro around the check sends nothing to the other device", func(t *testing.T) {
		var other *sleeper
		var armed atomic.Bool
		var reads atomic.Int32
		var id uint
		var first database.Device
		moveTo := func(tx *gorm.DB, addr, mac string) {
			assert.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE devices SET ip = ?, mac = ? WHERE id = ?",
				addr, mac, id).Error)
		}
		require.NoError(t, db.GetDB().Callback().Query().After("gorm:query").Register("to_and_fro", func(tx *gorm.DB) {
			if tx.Statement.Table != "devices" || !armed.Load() {
				return
			}
			// The first read finds the holder of the device's lock, the second is what the send takes.
			switch reads.Add(1) {
			case 2:
				moveTo(tx, first.IP, first.MAC)
			case 3:
				moveTo(tx, other.addr, other.storedMAC)
			}
		}))
		t.Cleanup(func() { require.NoError(t, db.GetDB().Callback().Query().Remove("to_and_fro")) })
		other = newSleeper(t)
		other.asleep.Store(false)
		whileTheJobWaits(t, func(waiting uint) {
			id = waiting
			device, err := db.GetDevice(id)
			require.NoError(t, err)
			first = *device
			moveTo(db.GetDB(), other.addr, other.storedMAC)
			armed.Store(true)
		})
		require.GreaterOrEqual(t, reads.Load(), int32(2), "control: the record was not read")
		assert.Zero(t, other.writes.Load(), "the settings went to another device")
	})

	t.Run("a send pressed while the old address is tried is not ended by that try", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, false)
		require.NoError(t, db.GetDB().Exec("UPDATE devices SET mac = ? WHERE id = ?", "00:11:22:33:44:AA", id).Error)
		// While the try is out, the record is put right and Send is pressed.
		hook := func() {
			assert.NoError(t, db.GetDB().Exec("UPDATE devices SET mac = ? WHERE id = ?", s.storedMAC, id).Error)
			w := serve(h.StartDeviceWait, http.MethodPost, "/api/v1/devices/1/wait", fmt.Sprint(id), `{"send":true}`)
			assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
		}
		s.onAsk.Store(&hook)
		s.asleep.Store(false)
		look(h)
		require.Nil(t, s.onAsk.Load(), "control: the device was not asked")
		require.Zero(t, waitOf(t, h, id).EndedAt, "the try of before the press ended it")

		look(h)
		assert.Equal(t, int32(1), s.writes.Load())
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	t.Run("a send pressed while the read runs is still done", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, false)
		held := make(chan struct{})
		release := sync.OnceFunc(func() { close(held) })
		t.Cleanup(release)
		var reading atomic.Bool
		s.mu.Lock()
		s.onRead = func() { reading.Store(true); <-held }
		s.mu.Unlock()
		s.asleep.Store(false)
		h.LookForWaits()
		require.Eventually(t, reading.Load, 5*time.Second, 5*time.Millisecond)

		press(t, h, id, true)
		release()
		h.WaitBackground()
		wait := waitOf(t, h, id)
		require.Zero(t, wait.EndedAt, "the read ended the wait that now holds a send")
		assert.True(t, wait.Send)
		assert.False(t, wait.Running)

		look(h)
		assert.Equal(t, int32(1), s.writes.Load())
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	t.Run("an ordinary send that holds the device leaves the wait", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		// Held as an ordinary send or a firmware update holds it: the job waits its 15 s and gives up.
		release, _, err := h.Service.ConfigSvc.ConfigurationSvc.LockDevice(context.Background(), id, time.Second)
		require.NoError(t, err)
		press(t, h, id, true)
		s.asleep.Store(false)
		look(h)
		wait := waitOf(t, h, id)
		require.Zero(t, wait.EndedAt)
		assert.Zero(t, s.writes.Load())

		release()
		look(h)
		assert.Equal(t, int32(1), s.writes.Load())
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	t.Run("a check meanwhile reads as ever and leaves the wait", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, false)
		look(h)
		run, err := h.Service.StartDeviceCheck(id)
		require.NoError(t, err)
		require.Len(t, run().Problems, 1, "a sleeping device was read")

		s.asleep.Store(false)
		run, err = h.Service.StartDeviceCheck(id)
		require.NoError(t, err)
		assert.Empty(t, run().Problems)
		require.Zero(t, waitOf(t, h, id).EndedAt)
		look(h)
		assert.Equal(t, database.WaitDone, waitOf(t, h, id).Reason)
	})

	t.Run("a deleted device takes its wait along", func(t *testing.T) {
		s := newSleeper(t)
		id := s.add(t, db)
		press(t, h, id, true)
		require.NoError(t, db.DeleteDevice(id))
		wait, err := database.GetDeviceWait(db.GetDB(), id)
		require.NoError(t, err)
		assert.Nil(t, wait)
	})
}

// What ends a wait at once: something answered, and waiting longer changes nothing.
func TestDeviceWait_WhatEndsTheWaitAtOnce(t *testing.T) {
	// Everything the server logs meanwhile is kept, to look for the login in it.
	logFile := filepath.Join(t.TempDir(), "server.log")
	logger, err := logging.New(logging.Config{Level: "debug", Format: "text", Output: logFile})
	require.NoError(t, err)
	before := logging.GetDefault()
	logging.SetDefault(logger)
	t.Cleanup(func() { logging.SetDefault(before) })
	db := openWaitDB(t, sqliteWaitConfig(filepath.Join(t.TempDir(), "wait.db")))
	h := exportHandler(t, db)
	const secret = "s3cret-wait"
	tests := []struct {
		name     string
		send     bool
		prepare  func(s *sleeper, id uint)
		reason   string
		contains string
	}{
		{"another device at the address", true, func(s *sleeper, _ uint) { s.mac = "0011223344AA" }, database.WaitNotAsked, "0011223344AA"},
		{"an unknown generation", true, func(_ *sleeper, id uint) {
			require.NoError(t, db.GetDB().Exec(`UPDATE devices SET settings = '{"gen":9}' WHERE id = ?`, id).Error)
		}, database.WaitNotAsked, "The generation of this device is not known"},
		{"no address", true, func(_ *sleeper, id uint) {
			require.NoError(t, db.GetDB().Exec("UPDATE devices SET ip = NULL WHERE id = ?", id).Error)
		}, database.WaitNotAsked, "The address of this device is not known"},
		{"something that says nothing of itself", true, func(s *sleeper, _ uint) { s.garbled.Store(true) },
			database.WaitNotAsked, "What answered at this address could not be checked"},
		{"a refusal in the words of what answered", true, func(s *sleeper, id uint) {
			require.NoError(t, db.GetDB().Exec(`UPDATE devices SET settings = '{"gen":2}' WHERE id = ?`, id).Error)
			s.rpcError.Store(true)
		}, database.WaitNotAsked, "What answered at this address could not be checked"},
		{"a refused login at a send", true, func(s *sleeper, _ uint) { s.refuses.Store(true) }, database.WaitFailed, `"status":502`},
		{"a refused login at a read", false, func(s *sleeper, _ uint) { s.refuses.Store(true) }, database.WaitFailed, "login"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newSleeper(t)
			id := s.add(t, db)
			require.NoError(t, db.GetDB().Exec("UPDATE devices SET settings = ? WHERE id = ?",
				`{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"`+secret+`"}`, id).Error)
			press(t, h, id, test.send)
			test.prepare(s, id)
			s.asleep.Store(false)
			look(h)

			wait := waitOf(t, h, id)
			require.NotNil(t, wait)
			assert.Equal(t, test.reason, wait.Reason)
			assert.NotZero(t, wait.EndedAt)
			assert.Contains(t, wait.Message+string(wait.Answer), test.contains)
			assert.Zero(t, s.writes.Load())
			row, rowErr := database.GetDeviceWait(db.GetDB(), id)
			require.NoError(t, rowErr)
			assert.NotContains(t, fmt.Sprintf("%+v %+v", *row, *wait)+string(wait.Answer), secret)
		})
	}
	logged, err := os.ReadFile(logFile)
	require.NoError(t, err)
	require.Contains(t, string(logged), "component=", "the log of the server was not kept")
	assert.NotContains(t, string(logged), secret)
	assert.NotContains(t, string(logged), "the-devices-own-words")
}

// How a wait ended is said for a day.
func TestDeviceWait_TheEndIsSaidForADay(t *testing.T) {
	now := time.UnixMilli(100 * time.Hour.Milliseconds())
	ended := &database.DeviceWait{Reason: database.WaitDone, EndedAt: now.Add(-deviceWaitShown + time.Second).UnixMilli()}
	assert.NotNil(t, deviceWaitView(ended, now))
	ended.EndedAt = now.Add(-deviceWaitShown - time.Second).UnixMilli()
	assert.Nil(t, deviceWaitView(ended, now))
	assert.Nil(t, deviceWaitView(nil, now))
}
