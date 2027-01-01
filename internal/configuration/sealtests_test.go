//go:build sealtests

package configuration

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/seal"
)

// useTestKey gives a database of a test a fixed key (`make test-sealed`).
func useTestKey(t testing.TB, db *gorm.DB) {
	t.Helper()
	key, err := seal.NewKey(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	require.NoError(t, seal.Use(db, key, append(Models(), &DbDevice{}, &DbConfigTemplate{}, &ConfigTemplate{},
		&DesiredConfigHistory{}, &DriftDetectionSchedule{}, &DriftDetectionRun{})...))
}
