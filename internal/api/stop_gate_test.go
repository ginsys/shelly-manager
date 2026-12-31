package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
)

// countStatements counts the statements that reach the database, and of those the deletes.
func countStatements(t *testing.T, db *gorm.DB) (all, deletes *atomic.Int32) {
	t.Helper()
	all, deletes = &atomic.Int32{}, &atomic.Int32{}
	count := func(*gorm.DB) { all.Add(1) }
	callback := db.Callback()
	require.NoError(t, callback.Query().Register("test:count", count))
	require.NoError(t, callback.Create().Register("test:count", count))
	require.NoError(t, callback.Update().Register("test:count", count))
	require.NoError(t, callback.Row().Register("test:count", count))
	require.NoError(t, callback.Raw().Register("test:count", count))
	require.NoError(t, callback.Delete().Register("test:count", func(tx *gorm.DB) {
		deletes.Add(1)
		count(tx)
	}))
	return all, deletes
}

// A stop of the server closes the gate (ginsys/shelly-manager#1244). No background work starts after
// that, from any place that starts some.
func TestStop_NoBackgroundWorkStartsOnceTheGateIsClosed(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	row := s.joins(database.SessionDone, 0)
	sleeping := newSleeper(t)
	sleeping.asleep.Store(false)
	id := sleeping.add(t, s.db)
	press(t, s.h, id, false)

	open, err := s.h.Gate().Close(context.Background())
	require.NoError(t, err)
	defer open()
	all, deletes := countStatements(t, s.db.GetDB())

	request := func(route http.HandlerFunc, method, body string) func() {
		return func() {
			answer := httptest.NewRecorder()
			route(answer, httptest.NewRequest(method, "/", strings.NewReader(body)))
			assert.Equal(t, http.StatusServiceUnavailable, answer.Code, answer.Body.String())
		}
	}
	for name, start := range map[string]func(){
		"the look for waits":    s.h.LookForWaits,
		"one try of a wait":     func() { s.h.tryWait(id) },
		"a search by itself":    s.h.StartDueSearch,
		"a search of a person":  request(s.h.DiscoverHandler, http.MethodPost, `{}`),
		"a check of a person":   request(s.h.CheckDevicesHandler, http.MethodPost, ""),
		"the look for a joiner": s.h.LookForJoined,
		"the registry purge":    func() { s.h.purgeRegistryIfDue(context.Background()) },
	} {
		before := all.Load()
		start()
		s.h.WaitBackground()
		assert.Equal(t, before, all.Load(), "%s reached the database", name)
	}
	answer := httptest.NewRecorder()
	s.h.GetDiscoveredDevices(answer, httptest.NewRequest(http.MethodGet, "/", nil))
	s.h.WaitBackground()
	assert.Zero(t, deletes.Load(), "the cleanup of discovered devices ran")
	assert.Zero(t, s.searches.Load())
	assert.Zero(t, sleeping.reads.Load())
	assert.Equal(t, database.SessionDone, s.row(row).State)
}

// A look that already runs when the gate closes claims no device and starts no search: the stop waits
// for the look, and nothing new hangs on to it.
func TestStop_ALookThatRunsStartsNothingOnceTheGateCloses(t *testing.T) {
	for _, listed := range []bool{true, false} {
		name := map[bool]string{true: "a device to configure", false: "a device to search for"}[listed]
		t.Run(name, func(t *testing.T) {
			s := newJoinServer(t, joinTemplate)
			d := newJoinDevice(t)
			if listed {
				s.answers(d)
			}
			row := s.joins(database.SessionDone, 0)
			if listed {
				s.look() // searches, and so lists the device
				require.Equal(t, database.SessionDone, s.row(row).State, "control: nothing is sent yet")
			}
			searched := s.searches.Load()

			var closed <-chan error
			var once sync.Once
			require.NoError(t, s.db.GetDB().Callback().Query().Register("test:stop", func(*gorm.DB) {
				once.Do(func() { closed = s.shut(5 * time.Second) })
			}))
			s.h.LookForJoined()
			require.NotNil(t, closed, "control: the gate closed during the look")
			require.NoError(t, <-closed)
			s.h.WaitBackground()

			assert.Equal(t, searched, s.searches.Load())
			assert.Equal(t, database.SessionDone, s.row(row).State)
			assert.Empty(t, d.written())
		})
	}
}
