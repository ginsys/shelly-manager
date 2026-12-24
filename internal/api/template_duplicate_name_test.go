package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
)

// A template name is unique. A second template with a name in use is the client's choice to fix,
// so it answers 409 CONFLICT, as adding a device with a known address does, not a 500
// (ginsys/shelly-manager#1005).

func storeGlobalTemplate(t *testing.T, handler *Handler, name string) *configuration.ConfigTemplate {
	t.Helper()
	template := &configuration.ConfigTemplate{Name: name, Scope: "global", Config: json.RawMessage(`{}`)}
	require.NoError(t, handler.Service.ConfigSvc.CreateTemplate(template))
	return template
}

func TestCreateConfigTemplateWithANameInUseIsAConflict(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()
	storeGlobalTemplate(t, handler, "office")

	req := httptest.NewRequest(http.MethodPost, "/api/v1/config/templates",
		strings.NewReader(`{"name":"office","scope":"global","config":{}}`))
	w := httptest.NewRecorder()
	handler.CreateConfigTemplate(w, req)

	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "CONFLICT")
	assert.Contains(t, w.Body.String(), "Template with this name already exists")
}

func TestRenameConfigTemplateToANameInUseIsAConflict(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()
	storeGlobalTemplate(t, handler, "office")
	other := storeGlobalTemplate(t, handler, "garage")

	id := fmt.Sprintf("%d", other.ID)
	req := httptest.NewRequest(http.MethodPut, "/api/v1/config/templates/"+id,
		strings.NewReader(`{"name":"office","scope":"global","config":{}}`))
	req = mux.SetURLVars(req, map[string]string{"id": id})
	w := httptest.NewRecorder()
	handler.UpdateConfigTemplate(w, req)

	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "CONFLICT")
	assert.Contains(t, w.Body.String(), "Template with this name already exists")

	var stored configuration.ConfigTemplate
	require.NoError(t, handler.DB.GetDB().First(&stored, other.ID).Error)
	assert.Equal(t, "garage", stored.Name, "a refused rename must not change the stored row")
}
