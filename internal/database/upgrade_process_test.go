package database

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// The upgrade tests start servers as real processes: the test binary runs itself again and takes one
// database through NewManagerWithLogger, as a server start does.

const upgradeChildEnv = "SHELLY_TEST_UPGRADE_CHILD"

type upgradeChild struct {
	Config provider.DatabaseConfig
	// Ready is written when the process is about to open the database. It then waits for Go, so that
	// several processes open it at the same moment.
	Ready, Go string
	// KillAt ends the process at that point of the upgrade, KillWrite before that writing statement
	// of a step, counted from 1. Both end it as a crash does: no deferred call runs.
	KillAt    string
	KillWrite int
	// Needs adds a step that needs this step of a server, where it is not 0.
	Needs int
	// Key is the byte of a made-up encryption key that is set, where it is not 0.
	Key byte
}

func killSelf() {
	if process, err := os.FindProcess(os.Getpid()); err == nil {
		_ = process.Kill()
	}
	time.Sleep(time.Minute)
}

// killAsAsked installs the hook that ends this process where the parent test asked for it.
func killAsAsked(t *testing.T, child upgradeChild) *int {
	writes, inStep, counting := 0, false, false
	count := func(*gorm.DB) {
		if inStep {
			if writes++; writes == child.KillWrite {
				killSelf()
			}
		}
	}
	upgradeHook = func(point string, db *gorm.DB) {
		if point == child.KillAt {
			killSelf()
		}
		inStep = point == "before step" || (inStep && point != "after record" && point != "committed")
		if child.KillWrite > 0 && inStep && !counting {
			counting = true
			callbacks := db.Callback()
			require.NoError(t, callbacks.Raw().Before("gorm:raw").Register("test:count", count))
			require.NoError(t, callbacks.Create().Before("gorm:create").Register("test:count", count))
			require.NoError(t, callbacks.Update().Before("gorm:update").Register("test:count", count))
			require.NoError(t, callbacks.Delete().Before("gorm:delete").Register("test:count", count))
		}
	}
	return &writes
}

func TestUpgradeChild(t *testing.T) {
	raw := os.Getenv(upgradeChildEnv)
	if raw == "" {
		t.Skip("helper process of the upgrade tests")
	}
	var child upgradeChild
	require.NoError(t, json.Unmarshal([]byte(raw), &child))
	// "debug" prints every statement, which the tests read from the output.
	logger, err := logging.New(logging.Config{Level: "debug", Format: "text"})
	require.NoError(t, err)

	if child.Ready != "" {
		require.NoError(t, os.WriteFile(child.Ready, nil, 0o600))
		waitForFile(t, child.Go)
	}
	var writes *int
	if child.KillAt != "" || child.KillWrite > 0 {
		writes = killAsAsked(t, child)
	}
	if child.Needs > 0 {
		AddStep(t, child.Needs, createProbeTable)
	}
	if child.Key != 0 {
		child.Config.Key = keyOf(t, child.Key)
	}
	manager, err := NewManagerWithLogger(child.Config, logger)
	require.NoError(t, err)
	require.NoError(t, manager.Close())
	if child.KillWrite > 0 {
		fmt.Printf("writing statements of the steps: %d\n", *writes)
	}
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, err := os.Stat(path)
		return err == nil
	}, time.Minute, 5*time.Millisecond, "no %s", path)
}

// upgradeCommand is one server start in its own process. The output holds its log.
func upgradeCommand(t *testing.T, child upgradeChild) (*exec.Cmd, *bytes.Buffer) {
	t.Helper()
	raw, err := json.Marshal(child)
	require.NoError(t, err)
	cmd := exec.Command(os.Args[0], "-test.run=^TestUpgradeChild$", "-test.v")
	// Test mode replaces the SQLite file with a database in memory, which no second process can see.
	cmd.Env = append(os.Environ(), upgradeChildEnv+"="+string(raw), "SHELLY_SECURITY_VALIDATION_TEST_MODE=",
		// No second of sleep by the race detector at exit: a race only that second would show is missed.
		// What is set in GORACE comes after it, and wins.
		"GORACE=atexit_sleep_ms=0 "+os.Getenv("GORACE"))
	out := &bytes.Buffer{}
	cmd.Stdout, cmd.Stderr = out, out
	// A test that fails, also on what a start left behind, shows what each of its starts printed.
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("a server start of this test printed:\n%s", lastLines(out.String()))
		}
	})
	return cmd, out
}

func startOnce(t *testing.T, cfg provider.DatabaseConfig) string {
	t.Helper()
	cmd, out := upgradeCommand(t, upgradeChild{Config: cfg})
	require.NoError(t, cmd.Run(), "server start failed:\n%s", lastLines(out.String()))
	return out.String()
}

// sideBySide is how many killed starts run at once: each SQLite start has its own file, a server
// database is one for all.
func sideBySide(target upgradeTarget) int {
	if target.name != "sqlite" {
		return 1
	}
	return min(runtime.GOMAXPROCS(0), 4)
}

var writesLine = regexp.MustCompile(`writing statements of the steps: (\d+)`)

// startCounting is startOnce that also says how many writing statements the steps ran.
func startCounting(t *testing.T, cfg provider.DatabaseConfig) (log string, writes int) {
	t.Helper()
	cmd, out := upgradeCommand(t, upgradeChild{Config: cfg, KillWrite: math.MaxInt})
	require.NoError(t, cmd.Run(), "server start failed:\n%s", lastLines(out.String()))
	found := writesLine.FindStringSubmatch(out.String())
	require.NotNil(t, found, "the start did not count its statements")
	writes, err := strconv.Atoi(found[1])
	require.NoError(t, err)
	return out.String(), writes
}

// killBeforeEachWrite runs a subtest for every stride-th writing statement from 1 to writes, where
// the start must be killed, and one for the first number past them, where it must finish.
func killBeforeEachWrite(t *testing.T, name string, writes, stride, width int, start func(t *testing.T, write int) (killed bool)) {
	t.Helper()
	slots := make(chan struct{}, width)
	var running sync.WaitGroup
	for write := 1; ; write += stride {
		slots <- struct{}{}
		if t.Failed() {
			break
		}
		running.Go(func() {
			defer func() { <-slots }()
			t.Run(fmt.Sprintf(name, write), func(t *testing.T) {
				// A server database that no longer answers skips the case, which would end green
				// without the cases having run.
				defer func() {
					if t.Skipped() {
						t.Error("the database of the counting start is gone, and the case did not run")
					}
				}()
				assert.Equal(t, write <= writes, start(t, write), "%d writing statements were counted", writes)
			})
		})
		if write > writes {
			break
		}
	}
	running.Wait()
}

func startTogether(t *testing.T, cfg provider.DatabaseConfig, count int) {
	t.Helper()
	dir := t.TempDir()
	release := filepath.Join(dir, "go")
	cmds := make([]*exec.Cmd, count)
	outs := make([]*bytes.Buffer, count)
	ready := make([]string, count)
	for i := range cmds {
		ready[i] = filepath.Join(dir, fmt.Sprintf("ready-%d", i))
		cmds[i], outs[i] = upgradeCommand(t, upgradeChild{Config: cfg, Ready: ready[i], Go: release})
		require.NoError(t, cmds[i].Start())
		// Runs before the cleanup that prints the output: a start that a failed test left running is
		// ended and joined first.
		t.Cleanup(func() {
			_ = cmds[i].Process.Kill()
			_ = cmds[i].Wait()
		})
	}
	for _, path := range ready {
		waitForFile(t, path)
	}
	require.NoError(t, os.WriteFile(release, nil, 0o600))
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Errorf("server %d of %d did not start: %v\n%s", i+1, count, err, lastLines(outs[i].String()))
		}
	}
}

func lastLines(out string) string {
	if len(out) > 3000 {
		return out[len(out)-3000:]
	}
	return out
}

var schemaStatement = regexp.MustCompile(`(?i)\b(SHOW\s+)?(CREATE|ALTER|DROP)\s+(UNIQUE\s+)?(TABLE|INDEX|VIEW)\b[^\n]{0,120}`)
