package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// A template with an empty or nonsense scope would make the next startup refuse to migrate that
// row (#275). The create route rejects it, as a 400 and not as a server fault.

func setupTemplateScopeHandler(t *testing.T) (*Handler, func()) {
	t.Helper()

	db, cleanup := testutil.TestDatabase(t)
	logger := logging.GetDefault()

	handler := &Handler{
		DB:            db,
		Service:       testShellyService(t, db),
		logger:        logger,
		ConfigService: configuration.NewService(db.GetDB(), logger),
	}

	return handler, cleanup
}

func countTemplates(t *testing.T, handler *Handler) int64 {
	t.Helper()
	var count int64
	require.NoError(t, handler.DB.GetDB().Table("config_templates").Count(&count).Error)
	return count
}

func TestCreateNewConfigTemplate_RejectsInvalidScope(t *testing.T) {
	tests := []struct {
		name    string
		payload map[string]any
	}{
		{
			name:    "empty scope",
			payload: map[string]any{"name": "no-scope", "scope": "", "config": json.RawMessage(`{}`)},
		},
		{
			name:    "unknown scope",
			payload: map[string]any{"name": "garbage-scope", "scope": "garbage", "config": json.RawMessage(`{}`)},
		},
		{
			name:    "device_type scope without a device type",
			payload: map[string]any{"name": "unscoped", "scope": "device_type", "config": json.RawMessage(`{}`)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler, cleanup := setupTemplateScopeHandler(t)
			defer cleanup()

			before := countTemplates(t, handler)

			body, err := json.Marshal(tt.payload)
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodPost, "/api/v1/config/templates/new", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()

			handler.CreateNewConfigTemplate(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code, "invalid scope is a client error, not a server fault")
			assert.Equal(t, before, countTemplates(t, handler), "rejected template must never reach the database")
		})
	}
}

func TestCreateNewConfigTemplate_AcceptsValidScopes(t *testing.T) {
	valid := []map[string]any{
		{"name": "global-template", "scope": "global", "config": json.RawMessage(`{}`)},
		{"name": "group-template", "scope": "group", "config": json.RawMessage(`{}`)},
		{"name": "device-template", "scope": "device_type", "device_type": "SHSW-1", "config": json.RawMessage(`{}`)},
	}

	handler, cleanup := setupTemplateScopeHandler(t)
	defer cleanup()

	for i, payload := range valid {
		body, err := json.Marshal(payload)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/config/templates/new", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.CreateNewConfigTemplate(w, req)

		require.Equal(t, http.StatusCreated, w.Code, "payload %v was rejected", payload)
		assert.Equal(t, int64(i+1), countTemplates(t, handler))
	}
}

func putTemplate(handle http.HandlerFunc, id uint, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/config/templates/new/%d", id),
		bytes.NewReader([]byte(body)))
	req = mux.SetURLVars(req, map[string]string{"id": fmt.Sprintf("%d", id)})
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handle(w, req)
	return w
}

func TestUpdateNewConfigTemplate_UnknownID(t *testing.T) {
	handler, cleanup := setupTemplateScopeHandler(t)
	defer cleanup()

	w := putTemplate(handler.UpdateNewConfigTemplate, 4711, `{"name":"nobody","config":{}}`)

	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Zero(t, countTemplates(t, handler))
}

// The template is deleted after the handler read it and before the save.
func TestUpdateNewConfigTemplate_DeletedMeanwhile(t *testing.T) {
	handler, cleanup := setupTemplateScopeHandler(t)
	defer cleanup()

	existing := &configuration.ServiceConfigTemplate{Name: "gone", Scope: "global", Config: json.RawMessage(`{}`)}
	require.NoError(t, handler.ConfigService.ConfigurationSvc.CreateTemplate(existing))
	require.NoError(t, handler.DB.GetDB().Callback().Update().Before("gorm:update").Register("test:delete",
		func(d *gorm.DB) {
			assert.NoError(t, d.Session(&gorm.Session{NewDB: true}).
				Exec("DELETE FROM config_templates WHERE id = ?", existing.ID).Error)
		}))

	w := putTemplate(handler.UpdateNewConfigTemplate, existing.ID, `{"description":"changed"}`)

	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Zero(t, countTemplates(t, handler))
}
