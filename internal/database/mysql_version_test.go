package database

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// The texts are what SELECT VERSION() answers: MySQL's own image, a distribution package, and MariaDB's
// image and packages.
func TestCheckMySQLVersion(t *testing.T) {
	for version, supported := range map[string]bool{
		"8.0.16":                                false,
		"8.0.16-0ubuntu0.18.04.1":               false,
		"8.0.17":                                true,
		"8.0.17-log":                            true,
		"8.0.40-0ubuntu0.22.04.1":               true,
		"8.4.3":                                 true,
		"9.1.0":                                 true,
		"5.7.44-log":                            false,
		"10.11.6-MariaDB-0+deb12u1":             false,
		"11.4.2-MariaDB-ubu2404":                false,
		"5.5.5-10.6.4-MariaDB-1:10.6.4+maria~1": false,
		"":                                      false,
		"eight":                                 false,
	} {
		t.Run(version, func(t *testing.T) {
			assert.NoError(t, checkMySQLVersion(false, version), "an installation that is not managed starts")
			err := checkMySQLVersion(true, version)
			if supported {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), "security.managed_deployment")
			assert.Contains(t, err.Error(), "8.0.17")
		})
	}
}

// The check runs before the upgrade: a server that is refused gets no table. The name puts it in CI's job
// with a MySQL server, which runs TestUpgradeProviders_ tests.
func TestUpgradeProviders_ARefusedMySQLGetsNoSchema(t *testing.T) {
	cfg := setupMySQLFixture(t).config
	cfg.LogLevel = "silent"
	read := mysqlServerVersion
	t.Cleanup(func() { mysqlServerVersion = read })
	mysqlServerVersion = func(*gorm.DB) (string, error) { return "8.0.16", nil }

	cfg.RequireSupportedMySQL = true
	m, err := NewManagerWithLogger(cfg, logging.GetDefault())
	if m != nil {
		_ = m.Close()
	}
	require.ErrorContains(t, err, "8.0.16")
	tables, err := openTarget(t, cfg).Migrator().GetTables()
	require.NoError(t, err)
	assert.Empty(t, tables, "the refused server has a table")

	mysqlServerVersion = read
	m, err = NewManagerWithLogger(cfg, logging.GetDefault())
	require.NoError(t, err, "CI's MySQL is a supported one")
	require.NoError(t, m.Close())
}
