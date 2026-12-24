package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKilledWhileWaiting(t *testing.T) {
	const waits = "level=INFO msg=\"Database upgrade is " + waiting + "\"\n"
	for _, code := range []int{137, 143, 2} {
		assert.NoError(t, killedWhileWaiting(code, waits), "exit %d", code)
	}
	for _, code := range []int{0, 1, 139} {
		assert.Error(t, killedWhileWaiting(code, waits), "exit %d", code)
	}
	for name, log := range map[string]string{
		"no waiting line": "level=INFO msg=started\n",
		"panic":           waits + "panic: runtime error\n",
		"gave up":         waits + "gave up after waiting 15m0s\n",
		"failed start":    waits + "Failed to initialize database\n",
		"finished":        waits + "msg=\"Database upgrade step finished\" name=\"websocket keys\"\n",
	} {
		assert.Error(t, killedWhileWaiting(2, log), name)
	}
}

func TestLoadLog(t *testing.T) {
	sent, failures, ranOut := loadLog("totals requests=1 failed=0 repeated=0\n" +
		"failed: 10:00:00 GET /api/v1/devices: 429: the server's rate limit refused the request\n" +
		"totals requests=2 failed=1 repeated=3\ntotals requ")
	assert.Equal(t, totals{requests: 2, failed: 1, repeated: 3}, sent)
	assert.Len(t, failures, 1)
	assert.False(t, ranOut)

	sent, failures, ranOut = loadLog("totals requests=900 failed=0 repeated=0\nstopped\n")
	assert.Equal(t, totals{requests: 900}, sent)
	assert.Empty(t, failures)
	assert.True(t, ranOut)
}

func TestTerminated(t *testing.T) {
	const running = `{"status":{"containerStatuses":[{"state":{"running":{}}}]}}` + "\n"
	const ended = `{"status":{"containerStatuses":[{"state":{"terminated":{"exitCode":137}}}]}}` + "\n"

	code, err := terminated(running + ended)
	require.NoError(t, err)
	assert.Equal(t, 137, code)

	for name, watched := range map[string]string{"nothing": "", "still running": running, "cut off": running + ended[:40]} {
		_, err := terminated(watched)
		assert.Error(t, err, name)
	}
}
