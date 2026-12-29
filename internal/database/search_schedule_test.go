package database

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// ginsys/shelly-manager#1126: the search by itself is on for a new installation and off for an
// updated one, which is a database that holds a device or that a search ran on.
func checkSearchScheduleStep(t *testing.T, targets []upgradeTarget) {
	cases := []struct {
		name   string
		filled func(t *testing.T, db *gorm.DB)
		on     bool
	}{
		{name: "new", on: true},
		{name: "with a device", filled: func(t *testing.T, db *gorm.DB) {
			// MySQL refuses the zero time, so the row is given one.
			require.NoError(t, db.Create(&Device{MAC: "68C63A000001", IP: "192.0.2.1", Name: "made-up",
				LastSeen: time.Now()}).Error)
		}},
		{name: "a search ran", filled: func(t *testing.T, db *gorm.DB) {
			claimed, err := ClaimDeviceSearch(db, &DeviceSearch{RunID: "one"}, time.Now())
			require.NoError(t, err)
			require.True(t, claimed)
		}},
	}
	for _, target := range targets {
		for _, c := range cases {
			t.Run(target.name+"/"+c.name, func(t *testing.T) {
				cfg := target.open(t)
				var before []upgradeStep
				for _, step := range upgradeSteps() {
					if step.number < 11 {
						before = append(before, step)
					}
				}
				require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), before, time.Minute))
				db := openTarget(t, cfg)
				// Step 1 builds the current models, so the table is taken away again.
				require.NoError(t, db.Migrator().DropTable("search_schedules"))
				if c.filled != nil {
					c.filled(t, db)
				}

				require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
				require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
				assertEveryStepRecordedOnce(t, cfg)
				schedule, err := SearchScheduleState(openTarget(t, cfg))
				require.NoError(t, err)
				assert.Equal(t, c.on, schedule.Enabled)
				due, err := ClaimDueSearch(openTarget(t, cfg), time.UnixMilli(1_800_000_000_000), time.Minute)
				require.NoError(t, err)
				assert.Equal(t, c.on, due, "a search is due at once where the switch is on")
			})
		}
	}
}

// Each provider's own SQL: one server gets a due turn, and what a search writes leaves the switch
// as it is.
func checkSearchScheduleRow(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
			first, second := openTarget(t, cfg), openTarget(t, cfg)
			now := time.UnixMilli(1_800_000_000_000)
			every := 15 * time.Minute
			claim := func(db *gorm.DB, at time.Time) bool {
				due, err := ClaimDueSearch(db, at, every)
				require.NoError(t, err)
				return due
			}
			state := func() *SearchSchedule {
				schedule, err := SearchScheduleState(second)
				require.NoError(t, err)
				return schedule
			}

			assert.True(t, claim(first, now))
			assert.False(t, claim(second, now), "a second server got the same turn")
			assert.False(t, claim(second, now.Add(every-time.Second)))
			assert.True(t, claim(second, now.Add(every)))

			require.NoError(t, SetSearchByItself(first, false))
			assert.False(t, claim(second, now.Add(3*every)), "a search is due with the switch off")

			// A search that was running when the switch went off ends now.
			require.NoError(t, SaveSearchFinished(second, now.Add(3*every)))
			moved := []MovedDevice{{Name: "made-up b", From: "192.0.2.2", To: "192.0.2.3"}}
			require.NoError(t, SaveSearchChange(second, now.Add(2*every), []string{"made-up a"}, moved))
			assert.Equal(t, &SearchSchedule{
				ID: 1, NextDue: state().NextDue, LastSearchAt: now.Add(3 * every).UnixMilli(),
				ChangedAt: now.Add(2 * every).UnixMilli(), NewNames: []string{"made-up a"}, Moved: moved,
			}, state(), "the end of a search must not switch it on again")

			require.NoError(t, SetSearchByItself(second, true))
			assert.True(t, claim(first, now.Add(time.Second)), "switching on makes a search due at once")
			// Switching on what is on already does not.
			require.NoError(t, SetSearchByItself(second, true))
			assert.False(t, claim(first, now.Add(2*time.Second)))
			assert.Equal(t, []string{"made-up a"}, state().NewNames, "the switch keeps the last change")

			// Two servers that ask at the same moment: one gets the turn, every time.
			for round := range 20 {
				at := now.Add(time.Duration(10+round) * every)
				start := make(chan struct{})
				type answer struct {
					due bool
					err error
				}
				answers := make(chan answer)
				// A second apart: MySQL counts no changed row for the same value written twice.
				for i, db := range []*gorm.DB{first, second} {
					go func() {
						<-start
						due, err := ClaimDueSearch(db, at.Add(time.Duration(i)*time.Second), every)
						answers <- answer{due, err}
					}()
				}
				close(start)
				a, b := <-answers, <-answers
				require.NoError(t, a.err)
				require.NoError(t, b.err)
				require.NotEqual(t, a.due, b.due, "round %d: one of the two gets the turn", round)
			}
		})
	}
}

func TestUpgrade_SearchSchedule(t *testing.T) {
	// `make test` sets the test mode, which locks a SQLite file to one server.
	t.Setenv("SHELLY_SECURITY_VALIDATION_TEST_MODE", "")
	checkSearchScheduleStep(t, sqliteUpgradeTargets())
	checkSearchScheduleRow(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_SearchSchedule(t *testing.T) {
	checkSearchScheduleStep(t, serverUpgradeTargets())
	checkSearchScheduleRow(t, serverUpgradeTargets())
}
