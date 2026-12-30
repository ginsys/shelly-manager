package configuration

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func boolPtr(b bool) *bool { return &b }

func (fx *schedFixture) count(model any, query string, args ...any) int64 {
	fx.t.Helper()
	var n int64
	require.NoError(fx.t, fx.db.Model(model).Where(query, args...).Count(&n).Error)
	return n
}

// nextBetween asserts that next is the spec's next instant as seen at some time between lo and hi.
func nextBetween(t *testing.T, spec string, next *time.Time, lo, hi time.Time) {
	t.Helper()
	require.NotNil(t, next)
	first, err := NextRun(spec, lo)
	require.NoError(t, err)
	last, err := NextRun(spec, hi)
	require.NoError(t, err)
	assert.False(t, next.Before(first) || next.After(last), "next_run %s is not in [%s, %s]", next, first, last)
}

// old stores a schedule of before there was one check, enabled and due.
func (fx *schedFixture) old(ids ...uint) uint {
	fx.t.Helper()
	id := fx.add("*/5 * * * *", ptr(at(0)), "", ids...)
	require.NoError(fx.t, fx.db.Model(&DriftDetectionSchedule{}).Where("id = ?", id).Update("the_check", false).Error)
	return id
}

// Only the check runs, and it checks every device: not the other stored schedules, and not the
// devices that a list or a filter on its own row names.
func TestSchedulerTick_OnlyTheCheckRunsAndItReadsEveryDevice(t *testing.T) {
	fx := newSchedFixture(t)
	older := fx.old(1)
	check := fx.add("*/5 * * * *", ptr(at(0)), `{"type":"SHPLG-S"}`, 2)
	younger := fx.old(3)

	fx.s.tick(context.Background(), at(10*time.Second))

	runs := fx.runs(check)
	require.Len(t, runs, 1)
	assert.Equal(t, DriftRunCompleted, runs[0].Status, runs[0].Error)
	assert.Equal(t, []uint{1, 2, 3}, resultIDs(t, runs[0]))
	assert.Empty(t, fx.runs(older))
	assert.Empty(t, fx.runs(younger))
}

func TestSchedulerTick_WithoutACheckReadsNoDevice(t *testing.T) {
	fx := newSchedFixture(t)
	id := fx.old(1)

	fx.s.tick(context.Background(), at(10*time.Second))

	assert.Empty(t, fx.runs(id))
	assert.Empty(t, fx.asked)
}

func TestCreateDriftCheck_IsSwitchedOff(t *testing.T) {
	fx := newSchedFixture(t)

	require.NoError(t, CreateDriftCheck(fx.db))

	row, err := fx.svc.DriftCheck()
	require.NoError(t, err)
	require.NotZero(t, row.ID)
	assert.False(t, row.Enabled)
	assert.Nil(t, row.NextRun)
	assert.Equal(t, "0 3 * * *", row.CronSpec)
}

// A database with no row answers with a check that is off, and the first change makes the row.
func TestSetDriftCheck_MakesTheRowItDoesNotFind(t *testing.T) {
	fx := newSchedFixture(t)
	row, err := fx.svc.DriftCheck()
	require.NoError(t, err)
	assert.Zero(t, row.ID)
	assert.False(t, row.Enabled)
	lo := time.Now()

	on, err := fx.svc.SetDriftCheck(boolPtr(true), nil)

	require.NoError(t, err)
	assert.True(t, on.Enabled)
	nextBetween(t, "0 3 * * *", on.NextRun, lo, time.Now())
	assert.EqualValues(t, 1, fx.count(&DriftDetectionSchedule{}, "the_check = ?", true))
}

func TestSetDriftCheck_ASwitchAndATimeMoveTheNextRun(t *testing.T) {
	fx := newSchedFixture(t)
	lo := time.Now()

	on, err := fx.svc.SetDriftCheck(boolPtr(true), strPtr("0 * * * *"))
	require.NoError(t, err)
	nextBetween(t, "0 * * * *", on.NextRun, lo, time.Now())

	moved, err := fx.svc.SetDriftCheck(nil, strPtr("30 4 * * *"))
	require.NoError(t, err)
	assert.True(t, moved.Enabled, "a time alone leaves the switch")
	nextBetween(t, "30 4 * * *", moved.NextRun, lo, time.Now())
	assert.Equal(t, on.Revision+1, moved.Revision)

	off, err := fx.svc.SetDriftCheck(boolPtr(false), nil)
	require.NoError(t, err)
	assert.False(t, off.Enabled)
	assert.Nil(t, off.NextRun)
	assert.Equal(t, "30 4 * * *", off.CronSpec, "a switch alone leaves the time")
}

// What is there already moves nothing: a card that saves twice does not push the run away.
func TestSetDriftCheck_TheSameValuesKeepTheNextRun(t *testing.T) {
	fx := newSchedFixture(t)
	id := fx.add("*/5 * * * *", ptr(at(0)), "")

	same, err := fx.svc.SetDriftCheck(boolPtr(true), strPtr("*/5 * * * *"))

	require.NoError(t, err)
	require.NotNil(t, same.NextRun)
	assert.True(t, same.NextRun.Equal(at(0)), "next run %s", same.NextRun)
	assert.Equal(t, fx.schedule(id).Revision, same.Revision)
}

// A stored time that the Admin page does not offer stays until a time is sent.
func TestSetDriftCheck_ASwitchKeepsAnotherStoredTime(t *testing.T) {
	fx := newSchedFixture(t)
	fx.add("15 2 1 * *", nil, "")

	off, err := fx.svc.SetDriftCheck(boolPtr(false), nil)
	require.NoError(t, err)
	assert.Equal(t, "15 2 1 * *", off.CronSpec)
	on, err := fx.svc.SetDriftCheck(boolPtr(true), nil)
	require.NoError(t, err)
	assert.Equal(t, "15 2 1 * *", on.CronSpec)
}

func TestSetDriftCheck_RefusesATimeItCannotRunAndWritesNothing(t *testing.T) {
	for _, spec := range []string{"", "@hourly", "0 */5 * * * *", "0 0 30 2 *", "TZ=UTC 0 3 * * *"} {
		t.Run(spec, func(t *testing.T) {
			fx := newSchedFixture(t)

			// With the switch and without it: a time alone would be stored on a check that is off.
			for _, on := range []*bool{boolPtr(true), nil} {
				_, err := fx.svc.SetDriftCheck(on, strPtr(spec))

				assert.ErrorIs(t, err, ErrInvalidDriftCheck)
			}
			assert.Zero(t, fx.count(&DriftDetectionSchedule{}, "1 = 1"))
		})
	}
}

func TestSetDriftCheck_AStoredTimeThatDoesNotParseCannotBeSwitchedOn(t *testing.T) {
	fx := newSchedFixture(t)
	id := fx.add("0 */5 * * * *", nil, "") // six fields, stored by an older release
	require.NoError(t, fx.db.Model(&DriftDetectionSchedule{}).Where("id = ?", id).Update("enabled", false).Error)

	_, err := fx.svc.SetDriftCheck(boolPtr(true), nil)

	assert.ErrorIs(t, err, ErrInvalidDriftCheck)
	assert.False(t, fx.schedule(id).Enabled)
}

// The time of day is the server's: it holds over a change to summer time and back.
func TestSetDriftCheck_TheNextRunKeepsTheHourOverSummerTime(t *testing.T) {
	brussels, err := time.LoadLocation("Europe/Brussels")
	require.NoError(t, err)
	local := time.Local
	t.Cleanup(func() { time.Local = local })
	time.Local = brussels
	utc := func(month time.Month, day, hour int) time.Time {
		return time.Date(2027, month, day, hour, 0, 0, 0, time.UTC)
	}
	fx := newSchedFixture(t)

	// Summer time starts on 28 March 2027: 03:00 is 01:00 UTC from that day, not 02:00.
	on, err := fx.svc.setDriftCheck(boolPtr(true), strPtr("0 3 * * *"), utc(3, 27, 12))
	require.NoError(t, err)
	require.NotNil(t, on.NextRun)
	assert.True(t, on.NextRun.Equal(utc(3, 28, 1)), "next run %s", on.NextRun)
	moved, err := fx.svc.setDriftCheck(nil, strPtr("0 4 * * *"), utc(3, 27, 12))
	require.NoError(t, err)
	assert.True(t, moved.NextRun.Equal(utc(3, 28, 2)), "next run %s", moved.NextRun)
	fx.s.tick(context.Background(), utc(3, 28, 2))
	assert.True(t, fx.schedule(moved.ID).NextRun.Equal(utc(3, 29, 2)), "next run %s", fx.schedule(moved.ID).NextRun)

	// It ends on 31 October 2027: 04:00 is 03:00 UTC again.
	_, err = fx.svc.setDriftCheck(boolPtr(false), nil, utc(10, 30, 12))
	require.NoError(t, err)
	back, err := fx.svc.setDriftCheck(boolPtr(true), nil, utc(10, 30, 12))
	require.NoError(t, err)
	assert.True(t, back.NextRun.Equal(utc(10, 31, 3)), "next run %s", back.NextRun)
}

// The runs that are shown are the check's own.
func TestDriftCheckRuns_AreThoseOfTheCheckOnly(t *testing.T) {
	fx := newSchedFixture(t)
	older := fx.old(1)
	require.NoError(t, fx.db.Create(&DriftDetectionRun{ScheduleID: older, Status: DriftRunCompleted, StartedAt: at(0)}).Error)
	empty, err := fx.svc.ListDriftCheckRuns(20)
	require.NoError(t, err)
	assert.Empty(t, empty, "no check yet")
	check := fx.add("*/5 * * * *", nil, "")
	mine := DriftDetectionRun{ScheduleID: check, Status: DriftRunCompleted, StartedAt: at(0)}
	require.NoError(t, fx.db.Create(&mine).Error)

	runs, err := fx.svc.ListDriftCheckRuns(20)

	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, mine.ID, runs[0].ID)
	_, err = fx.svc.GetDriftCheckRun(1)
	assert.Error(t, err, "the run of another schedule is not one of the check")
}

// A claim that read the row before a change must not undo it: it would put the old time's next
// instant over the new one, and run a tick of a time that no longer is.
func TestSchedulerClaim_AReplacedTimeIsNotClaimedFromAnEarlierRead(t *testing.T) {
	fx := newSchedFixture(t)
	id := fx.add("*/5 * * * *", ptr(at(0)), "")
	read := fx.schedule(id)

	changed, err := fx.svc.SetDriftCheck(nil, strPtr("0 3 * * *"))
	require.NoError(t, err)
	won, err := fx.s.claim(fx.db, read, at(5*time.Minute))

	require.NoError(t, err)
	assert.False(t, won)
	assert.Zero(t, fx.schedule(id).RunCount)
	assert.True(t, fx.schedule(id).NextRun.Equal(*changed.NextRun), "the change's next_run stands")
}

// A tick read before the check was switched off and on must not be claimed: the switch armed it from
// now, and the claim would run it at once.
func TestSchedulerClaim_AnOffAndOnIsNotClaimedFromAnEarlierRead(t *testing.T) {
	fx := newSchedFixture(t)
	id := fx.add("*/5 * * * *", ptr(at(0)), "")
	read := fx.schedule(id)
	for _, on := range []bool{false, true} {
		_, err := fx.svc.SetDriftCheck(boolPtr(on), nil)
		require.NoError(t, err)
	}

	won, err := fx.s.claim(fx.db, read, at(5*time.Minute))

	require.NoError(t, err)
	assert.False(t, won)
	assert.Zero(t, fx.schedule(id).RunCount)
	assert.True(t, fx.schedule(id).NextRun.After(time.Now()), "the switch's next_run stands")
}

// The same race, on the path that switches a check off: a time that did not parse is read, a person
// sets a time, and the stale read must not switch the check off.
func TestSchedulerFailSchedule_AReplacedTimeIsNotSwitchedOffFromAnEarlierRead(t *testing.T) {
	fx := newSchedFixture(t)
	id := fx.add("0 */5 * * * *", nil, "") // six fields: stored by an older release
	read := fx.schedule(id)

	_, err := fx.svc.SetDriftCheck(nil, strPtr("*/5 * * * *"))
	require.NoError(t, err)
	fx.s.failSchedule(read, at(0), assert.AnError)

	assert.True(t, fx.schedule(id).Enabled, "the repaired check stays on")
	assert.Empty(t, fx.runs(id), "and no failed run is written for a time that is gone")
}

// A poll that read an enabled, unarmed row must not arm it after a person switched it off.
func TestSchedulerArm_AStaleReadDoesNotArmACheckThatIsOff(t *testing.T) {
	fx := newSchedFixture(t)
	id := fx.add("*/5 * * * *", nil, "") // enabled, never armed
	read := fx.schedule(id)
	_, err := fx.svc.SetDriftCheck(boolPtr(false), nil)
	require.NoError(t, err)

	fx.s.handle(context.Background(), read, at(0))

	assert.False(t, fx.schedule(id).Enabled)
	assert.Nil(t, fx.schedule(id).NextRun, "a check that is off has no next_run")
}

func TestSchedulerArm_AStaleReadDoesNotArmAReplacedTime(t *testing.T) {
	fx := newSchedFixture(t)
	id := fx.add("*/5 * * * *", nil, "")
	read := fx.schedule(id)
	changed, err := fx.svc.SetDriftCheck(nil, strPtr("0 3 * * *"))
	require.NoError(t, err)

	fx.s.handle(context.Background(), read, at(0))

	assert.True(t, fx.schedule(id).NextRun.Equal(*changed.NextRun), "the change's next_run stands")
}

// A writer of the release before the revision column changes cron_spec and bumps nothing: the claim,
// the arm and the failure write still refuse a read from before that edit.
func TestScheduler_AnEditByAWriterThatDoesNotBumpTheRevisionIsNotOverwrittenByAStaleRead(t *testing.T) {
	fx := newSchedFixture(t)
	due := fx.add("*/5 * * * *", ptr(at(0)), "")
	unarmed := fx.add("*/5 * * * *", nil, "")
	broken := fx.add("0 */5 * * * *", nil, "") // six fields
	reads := map[string]DriftDetectionSchedule{"due": fx.schedule(due), "unarmed": fx.schedule(unarmed), "broken": fx.schedule(broken)}
	for _, id := range []uint{due, unarmed, broken} {
		require.NoError(t, fx.db.Model(&DriftDetectionSchedule{}).Where("id = ?", id).Update("cron_spec", "0 3 * * *").Error)
	}

	won, err := fx.s.claim(fx.db, reads["due"], at(5*time.Minute))
	require.NoError(t, err)
	assert.False(t, won)
	assert.Zero(t, fx.schedule(due).RunCount)

	fx.s.handle(context.Background(), reads["unarmed"], at(0))
	assert.Nil(t, fx.schedule(unarmed).NextRun, "the stale arm wrote nothing")

	fx.s.failSchedule(reads["broken"], at(0), assert.AnError)
	assert.True(t, fx.schedule(broken).Enabled, "the repaired check stays on")
	assert.Empty(t, fx.runs(broken))
}

// The release before the revision column disabled the schedule and recorded its failure, without a
// bump: a read from before that must not record a second failed run.
func TestSchedulerFailSchedule_ASchedulerThatDoesNotBumpTheRevisionRecordsTheFailureOnce(t *testing.T) {
	fx := newSchedFixture(t)
	id := fx.add("0 */5 * * * *", nil, "") // six fields
	read := fx.schedule(id)
	require.NoError(t, fx.db.Model(&DriftDetectionSchedule{}).Where("id = ?", id).Update("enabled", false).Error)
	require.NoError(t, fx.db.Create(&DriftDetectionRun{ScheduleID: id, Status: DriftRunFailed, StartedAt: at(0)}).Error)

	fx.s.failSchedule(read, at(time.Minute), assert.AnError)

	assert.Len(t, fx.runs(id), 1, "the failure is recorded once")
}

// A check that cannot run is switched off with no next_run.
func TestSchedulerFailSchedule_ClearsTheNextRunItDisables(t *testing.T) {
	fx := newSchedFixture(t)
	id := fx.add("0 */5 * * * *", ptr(at(0)), "") // six fields, due

	fx.s.tick(context.Background(), at(time.Minute))

	assert.False(t, fx.schedule(id).Enabled)
	assert.Nil(t, fx.schedule(id).NextRun)
}

// The row of a run whose schedule was deleted while it ran, which a server of an older release can
// do, must not come back when the run ends.
func TestSchedulerRun_ADeletedSchedulesRunIsNotRecreated(t *testing.T) {
	fx := newSchedFixture(t)
	id := fx.add("*/5 * * * *", ptr(at(0)), "")
	sc := fx.schedule(id)
	run, err := fx.s.claimAndRecord(sc, at(5*time.Minute), at(time.Minute))
	require.NoError(t, err)
	require.NotNil(t, run)
	require.NoError(t, fx.db.Where("schedule_id = ?", id).Delete(&DriftDetectionRun{}).Error)
	require.NoError(t, fx.db.Delete(&DriftDetectionSchedule{}, id).Error)

	fx.s.runClaimed(context.Background(), sc, run, at(time.Minute))

	assert.Zero(t, fx.count(&DriftDetectionRun{}, "schedule_id = ?", id))
}
