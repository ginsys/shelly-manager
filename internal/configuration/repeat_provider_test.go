package configuration

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database/provider/locktest"
)

// A transaction that lost against another connection's lock is repeated, and starts from nothing.

func TestDriftCheckProviders_ARepeatedFirstChangeStoresOneRow(t *testing.T) {
	for _, srv := range lockServers(t) {
		t.Run(srv.name, func(t *testing.T) {
			s, _, db := openSchedulerReplicas(t, srv)
			commits := locktest.FailCommits(t, db, 1)
			check, err := s.svc.SetDriftCheck(boolPtr(true), nil)
			require.NoError(t, err)
			assert.Equal(t, 2, commits.Tried())
			if db.Name() != "sqlite" { // SQLite gives a rolled back id out again
				assert.EqualValues(t, 2, check.ID, "the repeat used the id of the try that was rolled back")
			}

			var rows []DriftDetectionSchedule
			require.NoError(t, db.Find(&rows).Error)
			require.Len(t, rows, 1)
			assert.Equal(t, check.ID, rows[0].ID)
			assert.True(t, rows[0].Enabled)
		})
	}
}

// Another replica takes the tick between the two tries: this one has no run.
func TestDriftScheduleWriteProviders_ARepeatedClaimThatIsLostHasNoRun(t *testing.T) {
	for _, srv := range lockServers(t) {
		t.Run(srv.name, func(t *testing.T) {
			sa, sb, db := openSchedulerReplicas(t, srv)
			sc := DriftDetectionSchedule{Name: "nightly", CronSpec: "*/5 * * * *", NextRun: ptr(at(0))}
			require.NoError(t, db.Create(&sc).Error)
			require.NoError(t, db.First(&sc, sc.ID).Error)

			commits := locktest.FailCommits(t, db, 1)
			commits.Between = func() {
				won, err := sb.claimAndRecord(sc, at(300e9), at(10e9))
				assert.NoError(t, err)
				assert.NotNil(t, won)
			}
			run, err := sa.claimAndRecord(sc, at(300e9), at(10e9))
			require.NoError(t, err)
			assert.Nil(t, run, "a run that was rolled back")
		})
	}
}
