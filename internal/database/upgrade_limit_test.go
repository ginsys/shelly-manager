package database_test

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// A statement the server never answers ends the start: in a step, in the record of the steps, in the
// record of what a step needs and its commit, and in the list of older connections. The next start
// succeeds.
func TestUpgradeProviders_AStepThatHangsEnds(t *testing.T) {
	noChange := func(*gorm.DB) error { return nil }
	hangs := map[string]func(t *testing.T, cut func()){
		"a step": func(t *testing.T, cut func()) {
			database.AddStep(t, 0, func(db *gorm.DB) error {
				cut()
				return db.Exec("SELECT 1").Error
			})
		},
		"the record of what a step needs": func(t *testing.T, cut func()) {
			database.AtUpgradePoint(t, "before oldest step", cut)
			database.AddStep(t, database.HighestStep()+1, noChange)
		},
		"the creation of the step record": func(t *testing.T, cut func()) {
			database.AtUpgradePoint(t, "locked", cut)
			database.AddStep(t, 0, noChange)
		},
		"the read of the step record": func(t *testing.T, cut func()) {
			database.AtUpgradePoint(t, "committed", cut)
			database.AddStep(t, 0, noChange)
		},
		"the commit of what a step needs": func(t *testing.T, cut func()) {
			database.AtUpgradePoint(t, "inside oldest step", cut)
			database.AddStep(t, database.HighestStep()+1, noChange)
		},
		"the list of older connections": func(t *testing.T, cut func()) {
			database.AtUpgradePoint(t, "after oldest step", cut)
			database.AddStep(t, database.HighestStep()+1, noChange)
		},
	}
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	start := func(cfg provider.DatabaseConfig) error {
		cfg.LogLevel = "silent"
		manager, err := database.NewManagerWithLogger(cfg, logger)
		if err != nil {
			return err
		}
		return manager.Close()
	}

	for _, target := range database.ServerTargets() {
		for name, hang := range hangs {
			t.Run(target.Name+"/"+name, func(t *testing.T) {
				database.ShortServerTimes(t)
				direct := target.Open(t)
				require.NoError(t, start(direct))
				database.ShortUpgradeLimits(t) // only now: step 1 takes longer than the short limit
				link, cfg := through(t, direct)
				var once sync.Once
				hang(t, func() { once.Do(link.cut) })

				ended := make(chan error, 1)
				go func() { ended <- start(cfg) }()
				t.Cleanup(link.restore)
				select {
				case err := <-ended:
					require.Error(t, err)
				case <-time.After(30 * time.Second):
					t.Fatal("the start did not end")
				}
				link.restore()
				require.NoError(t, start(direct))
			})
		}
	}
}
