package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The run unpacks an archive of an old commit, and no env file may come with it.
func TestEnvFiles(t *testing.T) {
	assert.Equal(t, []string{".env", "deploy/docker-compose/.env.example", "a/.env/b"},
		envFiles("go.mod\n.env\ndeploy/docker-compose/.env.example\na/.env/b\nui/src/env.d.ts\nenvironment.go\n"))
	assert.Empty(t, envFiles("go.mod\ntest/cluster/environment.go\n"))
}

func TestKilledWhileWaiting(t *testing.T) {
	const waits = "level=INFO msg=\"Database upgrade is " + waiting + "\"\n"
	for _, code := range []int{137, 143, 2} {
		assert.NoError(t, killedWhileWaiting(ending{code, "Error"}, waits), "exit %d", code)
	}
	for _, code := range []int{0, 1, 139} {
		assert.Error(t, killedWhileWaiting(ending{code, "Error"}, waits), "exit %d", code)
	}
	assert.Error(t, killedWhileWaiting(ending{137, "OOMKilled"}, waits), "out of memory is not the test's kill")
	for name, log := range map[string]string{
		"no waiting line": "level=INFO msg=started\n",
		"panic":           waits + "panic: runtime error\n",
		"gave up":         waits + "gave up after waiting 15m0s\n",
		"failed start":    waits + "Failed to initialize database\n",
		"finished":        waits + "msg=\"Database upgrade step finished\" name=\"websocket keys\"\n",
	} {
		assert.Error(t, killedWhileWaiting(ending{2, "Error"}, log), name)
	}
}

func TestRestoredFromTheLastBackup(t *testing.T) {
	s := &installation{dumped: beforeBackup + "2"}
	there, gone := s.restored()
	list := func(names ...string) []byte {
		return []byte(`["` + strings.Join(names, `","`) + `"]`)
	}
	assert.NoError(t, holds(list(installed, beforeBackup+"1", beforeBackup+"2"), there, gone))
	// A second backup that wrote nothing leaves the first one to restore.
	assert.Error(t, holds(list(installed, beforeBackup+"1"), there, gone))
	assert.Error(t, holds(list(installed, beforeBackup+"2", upgraded), there, gone))
}

func TestLeftBehind(t *testing.T) {
	services := []string{"service/" + cluster + "-r", "service/" + cluster + "-ro", "service/" + cluster + "-rw"}
	other := "service/" + cluster + "-metrics"
	assert.Equal(t, []string{other}, leftBehind(append(slices.Clone(services), other), true))
	// The package created no database: nothing of that name may stay.
	assert.Equal(t, services, leftBehind(slices.Clone(services), false))
}

func TestReachesRun(t *testing.T) {
	for _, m := range []mount{
		{"bind", "/", "/host"},
		{"bind", "/run", "/run"},
		{"bind", "/run/dbus/system_bus_socket", "/socket"},
		{"bind", "/var/run/dbus", "/dbus"},
		{"bind", "/home/x/node-run", "/run"},
		{"volume", "/var/lib/docker/volumes/a/_data", "/run"},
		{"volume", "/var/lib/docker/volumes/a/_data", "/run/dbus"},
	} {
		assert.True(t, reachesRun(m), "%+v", m)
	}
	for _, m := range []mount{
		{"tmpfs", "", "/run"},
		{"volume", "/var/lib/docker/volumes/a/_data", "/var"},
		{"bind", "/running", "/opt"},
	} {
		assert.False(t, reachesRun(m), "%+v", m)
	}
}

func TestBuildImageIsPinned(t *testing.T) {
	assert.Equal(t, "moby/buildkit", repository(buildkitImage))
	assert.Contains(t, buildkitImage, "@sha256:")
	assert.Equal(t, "registry", repository("registry:2.8.3"))
	assert.Equal(t, "10.59.0.200:5000/shelly-manager", repository("10.59.0.200:5000/shelly-manager:v0.0.1"))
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
	const ended = `{"status":{"containerStatuses":[{"state":{"terminated":{"exitCode":137,"reason":"Error"}}}]}}` + "\n"

	end, err := terminated(running + ended)
	require.NoError(t, err)
	assert.Equal(t, ending{137, "Error"}, end)

	for name, watched := range map[string]string{"nothing": "", "still running": running, "cut off": running + ended[:40]} {
		_, err := terminated(watched)
		assert.Error(t, err, name)
	}
}
