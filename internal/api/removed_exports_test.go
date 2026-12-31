package api

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The old exports, the plugin list and the import of the plugins are gone. Each of their routes answers
// as any path that no route has: the router's own 404, never a handler's answer.
func TestRemovedExportAndImportRoutesAreNotFound(t *testing.T) {
	router, _, _, _, cleanup := setupSyncTestRouter(t)
	defer cleanup()

	const id = "01234567-89ab-cdef-0123-456789abcdef"
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/export/plugins"},
		{http.MethodGet, "/api/v1/export/plugins/backup"},
		{http.MethodGet, "/api/v1/export/plugins/backup/schema"},
		{http.MethodGet, "/api/v1/export/backup-statistics"},
		{http.MethodPost, "/api/v1/export/json"},
		{http.MethodGet, "/api/v1/export/json/" + id + "/download"},
		{http.MethodPost, "/api/v1/export/yaml"},
		{http.MethodGet, "/api/v1/export/yaml/" + id + "/download"},
		{http.MethodGet, "/api/v1/export/history"},
		{http.MethodGet, "/api/v1/export/history/" + id},
		{http.MethodGet, "/api/v1/export/statistics"},
		{http.MethodPost, "/api/v1/export"},
		{http.MethodPost, "/api/v1/export/preview"},
		{http.MethodGet, "/api/v1/export/" + id},
		{http.MethodGet, "/api/v1/export/" + id + "/download"},
		{http.MethodPost, "/api/v1/import"},
		{http.MethodPost, "/api/v1/import/preview"},
		{http.MethodGet, "/api/v1/import/" + id},
		{http.MethodGet, "/api/v1/import/history"},
		{http.MethodGet, "/api/v1/import/history/" + id},
		{http.MethodGet, "/api/v1/import/statistics"},
	} {
		// The body asks for a backup, which the generic export route would make.
		rr := callAPI(t, router, c.method, c.path, map[string]any{"plugin_name": "backup", "format": "sqlite"})
		assert.True(t, rr.Code == http.StatusNotFound && rr.Body.String() == "404 page not found\n",
			"%s %s was answered by a handler: %d", c.method, c.path, rr.Code)
	}
}
