package database

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ginsys/shelly-manager#1030: a database from before the search's step gets its table, one search
// runs at a time across the connections of two servers, and a search without a sign of life reads
// as stopped and gives way.
func checkDeviceSearch(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			before := upgradeSteps()[:6] // the steps before the search's own
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), before, time.Minute))
			// Step 1 builds the current models, so the table is taken away again.
			first := openTarget(t, cfg)
			require.NoError(t, first.Migrator().DropTable(&DeviceSearch{}))
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
			assertEveryStepRecordedOnce(t, cfg)
			second := openTarget(t, cfg)

			now := time.UnixMilli(1_800_000_000_000)
			never, err := LastDeviceSearch(second)
			require.NoError(t, err)
			assert.Equal(t, SearchNever, never.Status(now))

			one := &DeviceSearch{RunID: "one", Phase: SearchScanning, Networks: []string{"192.0.2.0/24"}}
			claimed, err := ClaimDeviceSearch(first, one, now)
			require.NoError(t, err)
			require.True(t, claimed)

			claimed, err = ClaimDeviceSearch(second, &DeviceSearch{RunID: "two"}, now.Add(time.Second))
			require.NoError(t, err)
			require.False(t, claimed, "a second search must not start beside a running one")

			one.Phase, one.Found, one.NewDevices, one.ReadDone, one.TimedOut = SearchReading, 3, 2, 1, true
			// Longer than a MySQL TEXT column holds.
			long := strings.Repeat("x", 70000)
			one.Problems = []SearchProblem{{DeviceID: 7, Name: long, IP: "192.0.2.7", Reason: ProblemNoAnswer}}
			clock, err := DatabaseTime(second)
			require.NoError(t, err)
			assert.WithinDuration(t, time.Now(), clock, time.Minute)
			saved, err := SaveDeviceSearch(first, one, now.Add(2*time.Second))
			require.NoError(t, err)
			require.True(t, saved)
			// The database clock counts whole seconds: two saves at one time both change the row, so
			// both report that the row is still the search's own, on MySQL too.
			saved, err = SaveDeviceSearch(first, one, now.Add(2*time.Second))
			require.NoError(t, err)
			require.True(t, saved)

			read, err := LastDeviceSearch(second)
			require.NoError(t, err)
			assert.Equal(t, SearchRunning, read.Status(now.Add(3*time.Second)))
			assert.Equal(t, one, read)

			late := now.Add(2*time.Second + SearchStaleAfter + time.Second)
			assert.Equal(t, SearchStopped, read.Status(late))
			claimed, err = ClaimDeviceSearch(second, &DeviceSearch{RunID: "two", Phase: SearchScanning}, late)
			require.NoError(t, err)
			require.True(t, claimed, "a search without a sign of life must give way")

			saved, err = SaveDeviceSearch(first, one, late)
			require.NoError(t, err)
			require.False(t, saved, "the search that was taken over must write nothing")
			read, err = LastDeviceSearch(first)
			require.NoError(t, err)
			assert.Equal(t, "two", read.RunID)
			assert.Zero(t, read.Found, "a new search starts from nothing")
			assert.Empty(t, read.Problems)

			// The kept check is a row of its own, and a second keep replaces it.
			kept, err := LastCheck(second)
			require.NoError(t, err)
			require.Empty(t, kept.RunID, "no check was kept yet")

			// ginsys/shelly-manager#1169: a check of some devices before any check of all keeps what it
			// found, and no end of a check of all.
			some := SearchProblem{DeviceID: 8, Reason: ProblemNoAnswer, At: late.UnixMilli()}
			read.Found, read.Problems = 1, []SearchProblem{some}
			stored, err := SaveLastCheck(second, read, late, 8)
			require.NoError(t, err)
			require.True(t, stored)
			kept, err = LastCheck(second)
			require.NoError(t, err)
			some.Later = true
			require.Equal(t, []SearchProblem{some}, kept.Problems)
			require.Zero(t, kept.EndedAt)
			require.Zero(t, kept.Found)

			read.Found, read.Problems = 9, nil
			stored, err = SaveLastCheck(second, read, late)
			require.NoError(t, err)
			require.True(t, stored)
			kept, err = LastCheck(second)
			require.NoError(t, err)
			require.Empty(t, kept.Problems, "a check of all replaces what a check of some found")
			problem := SearchProblem{DeviceID: 7, Reason: ProblemNoAnswer, At: late.UnixMilli()}
			read.Found, read.Problems = 0, []SearchProblem{problem}
			stored, err = SaveLastCheck(second, read, late)
			require.NoError(t, err)
			require.True(t, stored)

			read.EndedAt = late.UnixMilli()
			saved, err = SaveDeviceSearch(second, read, late)
			require.NoError(t, err)
			require.True(t, saved)
			read, err = LastDeviceSearch(first)
			require.NoError(t, err)
			assert.Equal(t, SearchDone, read.Status(late.Add(time.Hour)), "an ended search stays done")

			// The run that was taken over wakes after the newer one ended: it keeps nothing.
			stored, err = SaveLastCheck(first, one, late.Add(time.Second))
			require.NoError(t, err)
			require.False(t, stored, "a run that lost the row must not replace the newer result")
			kept, err = LastCheck(second)
			require.NoError(t, err)
			require.Equal(t, "two", kept.RunID)
			require.Zero(t, kept.Found)
			require.Equal(t, late.UnixMilli(), kept.EndedAt, "the kept check has its end")
			require.Equal(t, []SearchProblem{problem}, kept.Problems)
			run, err := LastDeviceSearch(second)
			require.NoError(t, err)
			require.Equal(t, "two", run.RunID)

			three := &DeviceSearch{RunID: "three", Phase: SearchChecking, Found: 2}
			claimed, err = ClaimDeviceSearch(first, three, late.Add(time.Second))
			require.NoError(t, err)
			require.True(t, claimed, "an ended search gives way at once")

			// A check of devices 9 and 10 keeps the check of all, and its failures stand beside those.
			nine := SearchProblem{DeviceID: 9, Reason: ProblemNoAnswer, At: late.UnixMilli() + 1}
			ten := SearchProblem{DeviceID: 10, Reason: ProblemReadFailed, At: late.UnixMilli() + 1}
			three.Problems = []SearchProblem{nine, ten}
			stored, err = SaveLastCheck(first, three, late.Add(2*time.Second), 9, 10)
			require.NoError(t, err)
			require.True(t, stored)
			// Device 9 again, which now answers: only its own earlier entry goes. Device 7, which the
			// check of all listed, keeps that entry also when it is checked again, marked as ended.
			three.Problems = nil
			stored, err = SaveLastCheck(first, three, late.Add(3*time.Second), 7, 9)
			require.NoError(t, err)
			require.True(t, stored)
			kept, err = LastCheck(second)
			require.NoError(t, err)
			require.Equal(t, "two", kept.RunID)
			require.Zero(t, kept.Found)
			require.Equal(t, late.UnixMilli(), kept.EndedAt)
			ten.Later, problem.Ended = true, true
			require.Equal(t, []SearchProblem{problem, ten}, kept.Problems)
		})
	}
}

func TestUpgrade_DeviceSearch(t *testing.T) {
	// `make test` sets the test mode, which locks a SQLite file to one server.
	t.Setenv("SHELLY_SECURITY_VALIDATION_TEST_MODE", "")
	checkDeviceSearch(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_DeviceSearch(t *testing.T) {
	checkDeviceSearch(t, serverUpgradeTargets())
}
