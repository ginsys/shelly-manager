package main

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
)

// joinsFake records the calls in their order; calls is read after the stop only.
type joinsFake struct {
	calls  []string
	looked atomic.Int32
}

func (f *joinsFake) SettleSessions() { f.calls = append(f.calls, "settle") }
func (f *joinsFake) ApplyLogLevel()  { f.calls = append(f.calls, "level") }
func (f *joinsFake) LookForJoined() {
	f.calls = append(f.calls, "look")
	f.looked.Add(1)
}

// ginsys/shelly-manager#1201: each look first takes over a log level that another server was given.
func TestStartJoinsTakesTheLogLevelOverWithEachLook(t *testing.T) {
	interval := joinLook
	joinLook = time.Millisecond
	t.Cleanup(func() { joinLook = interval })
	f := &joinsFake{}
	stop := startJoins(f)
	require.Eventually(t, func() bool { return f.looked.Load() > 3 }, 10*time.Second, time.Millisecond)
	stop()
	require.Equal(t, "settle", f.calls[0])
	assert.Equal(t, slices.Repeat([]string{"level", "look"}, len(f.calls)/2), f.calls[1:])
}

// The sessions are settled once before the server goes on to listen (ginsys/shelly-manager#1122).
func TestStartJoinsSettlesFirst(t *testing.T) {
	f := &joinsFake{}
	stop := startJoins(f)
	stop()
	assert.Equal(t, []string{"settle"}, f.calls)
}

// ginsys/shelly-manager#1126: a server with discovery.automatic false has no timer, and a stop ends
// the timer of one that has it.
func TestStartSearchTimer(t *testing.T) {
	var looks atomic.Int32
	look := func() { looks.Add(1) }
	cfg := &config.Config{}

	assert.Nil(t, startSearchTimer(cfg, time.Millisecond, look))

	cfg.Discovery.Automatic = true
	stop := startSearchTimer(cfg, time.Millisecond, look)
	require.NotNil(t, stop)
	require.Eventually(t, func() bool { return looks.Load() > 1 }, 10*time.Second, time.Millisecond)
	stop()
	stopped := looks.Load()
	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, stopped, looks.Load(), "the timer runs on after its stop")
}

func TestSearchTimerStopDoesNotWaitForALookThatHangs(t *testing.T) {
	was := searchStopWait
	searchStopWait = 10 * time.Millisecond
	t.Cleanup(func() { searchStopWait = was })
	looking, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	var once sync.Once
	cfg := &config.Config{}
	cfg.Discovery.Automatic = true
	stop := startSearchTimer(cfg, time.Millisecond, func() {
		once.Do(func() { close(looking) })
		<-release
	})
	<-looking

	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the stop waits for a look that hangs")
	}
}
