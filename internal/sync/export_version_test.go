package sync

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/version"
)

// A backup says which application version made it, from the one variable a build stamps.
func TestExport_CarriesTheStampedVersion(t *testing.T) {
	engine, _ := findResultEngine(t)
	plugin := &MockPlugin{name: "test", formats: []string{"json"}}
	require.NoError(t, engine.RegisterPlugin(plugin))

	old := version.Version
	t.Cleanup(func() { version.Version = old })
	for _, stamped := range []string{old, "v9.9.9-test"} {
		version.Version = stamped
		_, err := engine.Export(context.Background(), ExportRequest{PluginName: "test", Format: "json"})
		require.NoError(t, err)
		assert.Equal(t, stamped, plugin.got.SystemVersion)
	}
}
