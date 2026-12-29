package main

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
)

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
