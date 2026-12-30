package main

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countingWaiter struct{ looks, stops atomic.Int32 }

func (w *countingWaiter) LookForWaits() { w.looks.Add(1) }
func (w *countingWaiter) StopWaits()    { w.stops.Add(1) }

// The server looks at the waiting devices again and again, and its stop gives them up
// (ginsys/shelly-manager#1221).
func TestStartWaits(t *testing.T) {
	waits := &countingWaiter{}

	stop := startWaits(waits)
	require.Eventually(t, func() bool { return waits.looks.Load() > 0 }, 5*time.Second, 20*time.Millisecond)
	assert.Zero(t, waits.stops.Load())
	stop()

	assert.Equal(t, int32(1), waits.stops.Load())
}
