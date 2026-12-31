package database

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// What the tests of package database_test need: they use the API and the services, which import
// this package.

// ServerTarget is one PostgreSQL or MySQL database of the tests.
type ServerTarget struct {
	Name string
	Open func(t *testing.T) provider.DatabaseConfig
}

// ServerTargets lists them. Open skips the test where the database is not configured.
func ServerTargets() []ServerTarget {
	var targets []ServerTarget
	for _, target := range serverUpgradeTargets() {
		targets = append(targets, ServerTarget{Name: target.name, Open: target.open})
	}
	return targets
}

// Filled is a database of the named target as filled makes it, a key to encrypt it with, and how
// its sealed columns are stored now.
func Filled(t *testing.T, name string) (cfg provider.DatabaseConfig, key *seal.Key, read func() map[string]string) {
	t.Helper()
	for _, target := range serverUpgradeTargets() {
		if target.name == name {
			filledCfg, columns := filled(t, target)
			return filledCfg, passKey(t, 'a'), func() map[string]string { return stored(t, filledCfg, columns) }
		}
	}
	t.Fatalf("no target %s", name)
	return
}

// ShortServerTimes makes the server rows renew and expire quickly for one test.
func ShortServerTimes(t *testing.T) {
	t.Helper()
	every, after := serverRenewEvery, serverGoneAfter
	serverRenewEvery, serverGoneAfter = 200*time.Millisecond, 2*time.Second
	t.Cleanup(func() { serverRenewEvery, serverGoneAfter = every, after })
}

// ShortUpgradeLimits makes a statement of the upgrade that is not answered end quickly for one test.
func ShortUpgradeLimits(t *testing.T) {
	t.Helper()
	step, query := stepLimit, upgradeQueryLimit
	stepLimit, upgradeQueryLimit = 2*time.Second, 2*time.Second
	t.Cleanup(func() { stepLimit, upgradeQueryLimit = step, query })
}

// AtUpgradePoint runs do when an upgrade reaches the named point, for one test.
func AtUpgradePoint(t *testing.T, point string, do func()) {
	t.Helper()
	upgradeHook = func(at string, _ *gorm.DB) {
		if at == point {
			do()
		}
	}
	t.Cleanup(func() { upgradeHook = nil })
}

// LastRenewal is when a server row was renewed last, in the database's seconds.
func LastRenewal(t *testing.T, m *Manager) int64 {
	t.Helper()
	var renewed int64
	require.NoError(t, m.GetDB().Raw("SELECT MAX(renewed_at) FROM running_servers").Scan(&renewed).Error)
	return renewed
}

// HighestStep is the highest step this program knows, with the steps a test added.
func HighestStep() int { return highestStep() }

// AddStep appends a step to the list of this program for one test. needs is the lowest step a
// server must know to keep working after it; 0 for a step that only adds.
func AddStep(t *testing.T, needs int, run func(db *gorm.DB) error) {
	t.Helper()
	known := upgradeSteps
	t.Cleanup(func() { upgradeSteps = known })
	step := upgradeStep{number: nextStep(), name: "test step", needs: needs,
		run: func(db *gorm.DB, _ *logging.Logger) error { return run(db) }}
	upgradeSteps = func() []upgradeStep { return append(known(), step) }
}
