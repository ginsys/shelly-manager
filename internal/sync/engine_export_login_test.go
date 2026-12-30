package sync_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
)

// An export shows a login once, also where the record still holds the older "auth" pair beside the
// flat keys (ginsys/shelly-manager#1210). A record with only the older pair keeps it, so that an
// exclusion of "auth" still keeps that login out of a GitOps export. A full export is asked for, so
// that each copy of a password can be counted.
func TestExports_ShowALoginOnce(t *testing.T) {
	const (
		both  = "ex9ort-both-s3cret"
		older = "ex9ort-older-s3cret"
	)
	for _, p := range exportPlugins {
		t.Run(p.plugin, func(t *testing.T) {
			engine, dir, db := exportEngineDB(t)
			for mac, settings := range map[string]string{
				"aabbccddee01": `{"auth_enabled":true,"auth_user":"admin","auth_pass":"` + both + `",` +
					`"auth":{"username":"admin","password":"` + both + `"}}`,
				"aabbccddee02": `{"auth":{"username":"admin","password":"` + older + `"}}`,
			} {
				require.NoError(t, db.AddDevice(&database.Device{
					MAC: mac, IP: "192.0.2." + mac[10:], Type: "SHSW-1", Name: mac, Settings: settings,
				}))
			}

			result, err := engine.Export(context.Background(),
				exportRequest(p.plugin, p.format, dir, map[string]interface{}{"exclude_sensitive": false}))
			require.NoError(t, err)

			text := readAll(t, result.OutputPath)
			assert.Equal(t, 1, strings.Count(text, both), "a login held in both forms")
			assert.Equal(t, 1, strings.Count(text, older), "a login held in the older form")

			if p.plugin != "gitops" {
				return
			}
			result, err = engine.Export(context.Background(), exportRequest(p.plugin, p.format, dir,
				map[string]interface{}{"exclude_sensitive": false, "exclude_fields": []interface{}{"auth"}}))
			require.NoError(t, err)
			assert.NotContains(t, readAll(t, result.OutputPath), older, "an excluded older login")
		})
	}
}
