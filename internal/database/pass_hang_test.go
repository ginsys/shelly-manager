package database_test

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// A database that stops answering in the pass ends the start, at a statement and at the commit. The
// next start finds the change made whole or not at all, and finishes it.
func TestPassProviders_ADatabaseThatStopsAnsweringEndsTheStart(t *testing.T) {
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
		for name, point := range map[string]string{"at a statement": "written", "at the commit": "committing"} {
			t.Run(target.Name+"/"+name, func(t *testing.T) {
				database.ShortServerTimes(t)
				direct, key, read := database.Filled(t, target.Name)
				direct.Key = key
				before := read()
				database.ShortUpgradeLimits(t)
				link, cfg := through(t, direct)
				var once sync.Once
				database.AtUpgradePoint(t, point, func() { once.Do(link.cut) })

				ended := make(chan error, 1)
				go func() { ended <- start(cfg) }()
				t.Cleanup(link.restore)
				select {
				case err := <-ended:
					require.ErrorContains(t, err, "no answer from the database within 2s")
				case <-time.After(30 * time.Second):
					t.Fatal("the start did not end")
				}
				if point == "written" {
					assert.Equal(t, before, read(), "nothing changed")
				}
				link.restore()
				require.NoError(t, start(direct))
				for column, text := range read() {
					assert.NotEqual(t, before[column], text, column)
				}
			})
		}
	}
}
