package api

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
)

// ginsys/shelly-manager#1220: no session starts with a lost value to give a device, and a typed one
// takes its place.
func TestSessionStart_ALostValue(t *testing.T) {
	for name, c := range map[string]struct {
		config, want string
		typed        database.SessionChoice
	}{
		"Wi-Fi password": {`{"wifi":{"ssid":"HomeNet","password":"enc:lost"}}`,
			"Wi-Fi password: This password was lost with the old key. Type it again.",
			database.SessionChoice{WiFiPassword: "made-up-password"}},
		"login password": {`{"wifi":{"ssid":"HomeNet","password":"made-up-password"},"auth":{"enable":true,"user":"admin","pass":"enc:lost"}}`,
			"login password: This password was lost with the old key. Type it again.",
			database.SessionChoice{LoginUser: "admin", LoginPassword: "made-up-password"}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newSessionHarness(t, nil)
			id := b.adminTemplate("all", "global", c.config)

			code, out := b.admin(http.MethodPost, sessionRoute, `{"templateId":`+id+`}`)

			assert.Equal(t, http.StatusBadRequest, code, out)
			assert.Contains(t, out, c.want)
			assert.NotContains(t, out, "enc:")

			// What a person types for one device takes its place.
			templateID, err := strconv.ParseUint(id, 10, 32)
			require.NoError(t, err)
			template, err := b.h.sessionTemplate(uint(templateID), c.typed)
			require.NoError(t, err)
			assert.Empty(t, template.Refusal)
		})
	}
}
