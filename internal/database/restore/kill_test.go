package restore

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	killStepEnv = "RESTORE_KILL_STEP"
	killDirEnv  = "RESTORE_KILL_DIR"
	killMarker  = "kill-test-dir"
	// killNonceEnv makes the killed run change the bytes of what it restores.
	killNonceEnv = "RESTORE_KILL_NONCE"
)

// TestKillHelper is the run that is killed. It is a no-op unless killedRun starts it, and it works only
// in a directory that killedRun marked as its own under the temporary directory.
func TestKillHelper(t *testing.T) {
	step := os.Getenv(killStepEnv)
	if step == "" {
		t.Skip("started by the kill tests only")
	}
	dir := filepath.Clean(os.Getenv(killDirEnv))
	root := os.Getenv("GOTMPDIR") // t.TempDir makes its directories there when it is set
	if root == "" {
		root = os.TempDir()
	}
	if !filepath.IsAbs(dir) || !strings.HasPrefix(dir, filepath.Clean(root)+string(filepath.Separator)) ||
		!exists(filepath.Join(dir, killMarker)) {
		t.Fatalf("refusing to run on %q: it is not this test's temporary directory", dir)
	}
	reached = func(at string) {
		if at == step {
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {} // the signal ends the process
		}
	}
	live := filepath.Join(dir, "data", "shelly.db")
	var keep []Keep
	if os.Getenv(killNonceEnv) != "" {
		keep = append(keep, otherBytes)
	}
	_, err := Now(context.Background(), live, filepath.Join(dir, "backups", "b.sqlite"), "b", "", testLogger(t), keep...)
	t.Fatalf("the run was not killed at %q: %v", step, err)
}

// otherBytes is a Keep that gives other bytes at every run, as encrypting does.
func otherBytes(ctx context.Context, path string) error {
	db, err := sql.Open(sqlite.DriverName, path)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "CREATE TABLE nonce AS SELECT randomblob(16) AS n")
	return errors.Join(err, db.Close())
}

// A repeat may never cost the kept original, also where what is restored differs at every run.
func TestKilledRunThatChangesTheBytesKeepsTheOriginal(t *testing.T) {
	t.Setenv(killNonceEnv, "1")
	for _, step := range []string{"kept", "sides", "swapped", "result"} {
		t.Run(step, func(t *testing.T) {
			r := killRig(t)
			killedRun(t, r, step)
			run := func() bool {
				already, err := Now(context.Background(), r.live, filepath.Join(r.dir, "b.sqlite"), "b", "", testLogger(t), otherBytes)
				require.NoError(t, err)
				return already
			}

			run()
			assert.True(t, run(), "a third run finds the backup in place")

			assert.Equal(t, []string{"new-1"}, readNames(t, r.live))
			assert.Equal(t, original, keptNames(t, r.live))
		})
	}
}

// A repeat stages nothing. Killed with other bytes staged, the next start would put them over the kept
// original. A record that cannot be read stops the run, because the run could be such a repeat.
func TestARepeatStagesNothing(t *testing.T) {
	r := newRig(t)
	backup := r.backup(t, "b.sqlite", "new-1")
	kept := 0
	run := func() (bool, error) {
		return Now(context.Background(), r.live, backup, "b", "", testLogger(t), func(ctx context.Context, path string) error {
			kept++
			return otherBytes(ctx, path)
		})
	}
	already, err := run()
	require.NoError(t, err)
	require.False(t, already)

	already, err = run()
	require.NoError(t, err)
	assert.True(t, already)
	assert.Equal(t, 1, kept, "the repeat prepared a file to stage")

	require.NoError(t, os.WriteFile(filepath.Join(Dir(r.live), appliedName), []byte("{"), 0o600))
	_, err = run()
	require.ErrorContains(t, err, "nothing was replaced")
	assert.Equal(t, 1, kept)
	assert.Equal(t, []string{"old-1", "old-2"}, readNames(t, r.live+".pre-restore"))
}

// blockRecord makes the next write of the repeat record fail: a directory lies where it is written.
func blockRecord(t *testing.T, r *rig) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(Dir(r.live), appliedName+".tmp", "in-the-way"), 0o700))
}

// A run that says nothing was replaced may not leave a restore that the next start applies.
func TestNoRecordLeavesNothingStaged(t *testing.T) {
	t.Run("the run's own restore is forgotten", func(t *testing.T) {
		r := newRig(t)
		backup := r.backup(t, "b.sqlite", "new-1")
		blockRecord(t, r)

		_, err := Now(context.Background(), r.live, backup, "b", "", testLogger(t))
		require.ErrorContains(t, err, "nothing was replaced")

		pending, err := Pending(r.live)
		require.NoError(t, err)
		assert.Nil(t, pending)
		assert.False(t, ApplyPending(r.live, testLogger(t)))
		assert.Equal(t, []string{"old-1", "old-2"}, readNames(t, r.live))
	})
	t.Run("one that alone says the kept copy is the original stays", func(t *testing.T) {
		r := killRig(t)
		killedRun(t, r, "kept")
		blockRecord(t, r)

		_, err := Now(context.Background(), r.live, filepath.Join(r.dir, "b.sqlite"), "b", "", testLogger(t), otherBytes)
		require.ErrorContains(t, err, "nothing was replaced")

		pending, err := Pending(r.live)
		require.NoError(t, err)
		require.NotNil(t, pending)
		assert.True(t, pending.Kept)
	})
}

// killedRun restores the rig's backup "b.sqlite" in a process of its own that is killed at step.
func killedRun(t *testing.T, r *rig, step string) {
	t.Helper()
	dir := filepath.Dir(r.dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, killMarker), nil, 0o600))
	cmd := exec.Command(os.Args[0], "-test.run=^TestKillHelper$") // #nosec G204 -- this test binary
	cmd.Env = append(os.Environ(), killStepEnv+"="+step, killDirEnv+"="+dir)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	require.True(t, errors.As(err, &exit), "want a killed process, got %v:\n%s", err, out)
	status, ok := exit.Sys().(syscall.WaitStatus)
	require.True(t, ok && status.Signaled() && status.Signal() == syscall.SIGKILL, "want SIGKILL, got %v:\n%s", err, out)
}

// walOnly replaces the rig's live database with one whose main file holds base and whose added rows are
// in the -wal only, as a killed server leaves it. It returns a copy of the main file, as a backup.
func walOnly(t *testing.T, r *rig, base, added string) string {
	t.Helper()
	src := filepath.Join(r.dir, "src.db")
	db, err := sql.Open(sqlite.DriverName, src)
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	db.SetMaxOpenConns(1)
	for _, statement := range []string{
		"PRAGMA journal_mode=WAL",
		"CREATE TABLE devices (id INTEGER PRIMARY KEY, name TEXT)",
		"INSERT INTO devices (name) VALUES ('" + base + "')",
		"PRAGMA wal_checkpoint(TRUNCATE)",
		"PRAGMA wal_autocheckpoint=0",
		"INSERT INTO devices (name) VALUES ('" + added + "')",
	} {
		_, err = db.Exec(statement)
		require.NoError(t, err)
	}
	require.NoError(t, os.Remove(r.live))
	require.NoError(t, copyFile(src, r.live))
	require.NoError(t, copyFile(src+"-wal", r.live+"-wal"))
	main := filepath.Join(r.dir, "main.sqlite")
	require.NoError(t, copyFile(src, main))
	return main
}

// keptNames reads the kept copy with its -wal, from a copy so that reading changes neither.
func keptNames(t *testing.T, live string) []string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kept.db")
	require.NoError(t, copyFile(live+".pre-restore", path))
	if exists(live + ".pre-restore-wal") {
		require.NoError(t, copyFile(live+".pre-restore-wal", path+"-wal"))
	}
	return readNames(t, path)
}

// again is the command run a second time, in this process.
func again(t *testing.T, r *rig, backup string) (already bool) {
	t.Helper()
	already, err := Now(context.Background(), r.live, filepath.Join(r.dir, backup), backup, "", testLogger(t))
	require.NoError(t, err)
	return already
}

var original = []string{"base", "added"}

func killRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	walOnly(t, r, "base", "added")
	r.backup(t, "b.sqlite", "new-1")
	r.backup(t, "c.sqlite", "other-1")
	return r
}

func TestKilledRunAtEveryStepKeepsTheOriginal(t *testing.T) {
	for _, step := range []string{"staging", "copy", "kept", "sides", "swapped", "result"} {
		t.Run(step, func(t *testing.T) {
			r := killRig(t)
			killedRun(t, r, step)

			again(t, r, "b.sqlite")

			assert.Equal(t, []string{"new-1"}, readNames(t, r.live))
			assert.Equal(t, original, keptNames(t, r.live))
			assert.True(t, again(t, r, "b.sqlite"), "a third run finds the backup in place")
			assert.Equal(t, original, keptNames(t, r.live))
			p, err := Pending(r.live)
			require.NoError(t, err)
			assert.Nil(t, p)
		})
	}
}

func TestSameRestoreTwiceKeepsTheFirstCopy(t *testing.T) {
	r := killRig(t)
	assert.False(t, again(t, r, "b.sqlite"))
	assert.True(t, again(t, r, "b.sqlite"))
	assert.Equal(t, original, keptNames(t, r.live))
}

// The backup equals the main file, and every change is in the -wal that the killed run removed.
func TestKilledRunWithTheChangesInTheWalOnly(t *testing.T) {
	r := newRig(t)
	main := walOnly(t, r, "base", "added")
	require.NoError(t, copyFile(main, filepath.Join(r.dir, "b.sqlite")))
	killedRun(t, r, "sides")

	again(t, r, "b.sqlite")

	assert.Equal(t, []string{"base"}, readNames(t, r.live))
	assert.True(t, exists(r.live+".pre-restore-wal"))
	assert.Equal(t, original, keptNames(t, r.live))
}

func TestKilledAfterTheSwapThenTheSameAndAnotherBackup(t *testing.T) {
	r := killRig(t)
	killedRun(t, r, "swapped")

	assert.True(t, again(t, r, "b.sqlite"))
	assert.Equal(t, original, keptNames(t, r.live))

	// The same command ended, so this is a new restore: one kept copy.
	assert.False(t, again(t, r, "c.sqlite"))
	assert.Equal(t, []string{"new-1"}, keptNames(t, r.live))
}

func TestKilledAfterTheSwapThenAnotherBackup(t *testing.T) {
	t.Run("applies", func(t *testing.T) {
		r := killRig(t)
		killedRun(t, r, "swapped")

		assert.False(t, again(t, r, "c.sqlite"))

		assert.Equal(t, []string{"other-1"}, readNames(t, r.live))
		assert.Equal(t, original, keptNames(t, r.live))
	})

	t.Run("fails", func(t *testing.T) {
		r := killRig(t)
		killedRun(t, r, "swapped")
		require.NoError(t, Stage(context.Background(), r.live, filepath.Join(r.dir, "c.sqlite"), "c", false))
		require.NoError(t, os.WriteFile(filepath.Join(Dir(r.live), stagedName), []byte("changed"), 0o600))

		assert.False(t, ApplyPending(r.live, testLogger(t)))

		assert.False(t, exists(r.live+"-wal"), "the original's -wal must not land beside the restored file")
		assert.Equal(t, []string{"new-1"}, readNames(t, r.live))
		assert.Equal(t, original, keptNames(t, r.live))
	})
}

func TestKilledAfterTheSwapThenAServerStart(t *testing.T) {
	r := killRig(t)
	killedRun(t, r, "swapped")

	assert.True(t, ApplyPending(r.live, testLogger(t)))

	res, err := LastResult(r.live)
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, StatusApplied, res.Status)
	p, err := Pending(r.live)
	require.NoError(t, err)
	assert.Nil(t, p)
	assert.Equal(t, original, keptNames(t, r.live))
}

// The staged restore of the web page, killed after the -wal went: the next server start applies it.
func TestKilledBeforeTheSwapThenAServerStart(t *testing.T) {
	r := killRig(t)
	killedRun(t, r, "sides")

	require.True(t, ApplyPending(r.live, testLogger(t)))

	assert.Equal(t, []string{"new-1"}, readNames(t, r.live))
	assert.Equal(t, original, keptNames(t, r.live))
}

func TestLock(t *testing.T) {
	live := newRig(t).live

	one, err := Lock(live, false)
	require.NoError(t, err)
	two, err := Lock(live, false)
	require.NoError(t, err)
	_, err = Lock(live, true)
	assert.ErrorIs(t, err, ErrLocked, "a restore is shut out while a server holds the lock")
	one()
	two()

	restoring, err := Lock(live, true)
	require.NoError(t, err)
	_, err = Lock(live, false)
	assert.ErrorIs(t, err, ErrLocked, "a server is shut out while a restore runs")
	restoring()

	// A lock file another user made: read-only for this one. The test cannot switch users.
	require.NoError(t, os.Chmod(LockPath(live), 0o444))
	for _, exclusive := range []bool{false, true} {
		release, err := Lock(live, exclusive)
		require.NoError(t, err, "exclusive=%t", exclusive)
		release()
	}
}
