package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// createdTemplateID returns the id a create answer gives.
func createdTemplateID(t *testing.T, w *httptest.ResponseRecorder) uint {
	t.Helper()
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			Template struct {
				ID uint `json:"id"`
			} `json:"template"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	require.NotZero(t, envelope.Data.Template.ID)
	return envelope.Data.Template.ID
}

// A template name that is in use is a conflict, not a server fault (ginsys/shelly-manager#1005).
func checkTemplateNameConflict(t *testing.T, handler *Handler) {
	t.Helper()
	body := func(name string) string {
		return `{"name":"` + name + `","scope":"global","config":{}}`
	}
	create := func(name string) *httptest.ResponseRecorder {
		return serve(handler.CreateNewConfigTemplate, "POST", "/api/v1/config/templates/new", "", body(name))
	}
	rename := func(id uint, name string) *httptest.ResponseRecorder {
		text := strconv.FormatUint(uint64(id), 10)
		return serve(handler.UpdateNewConfigTemplate, "PUT", "/api/v1/config/templates/new/"+text, text, body(name))
	}

	createdTemplateID(t, create("taken-0"))
	otherID := createdTemplateID(t, create("other-0"))

	assertNameConflict(t, create("taken-0"))
	assertNameConflict(t, rename(otherID, "taken-0"))

	// A template that keeps its own name is saved.
	w := rename(otherID, "other-0")
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = rename(otherID, "renamed-0")
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	stored, err := handler.ConfigService.ConfigurationSvc.GetTemplate(otherID)
	require.NoError(t, err)
	assert.Equal(t, "renamed-0", stored.Name)
}

func assertNameConflict(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.Equal(t, "CONFLICT", envelope.Error.Code)
	assert.Equal(t, "Template with this name already exists", envelope.Error.Message)
}

// The server gives the id. A body that names the id of a stored template makes a new template and
// leaves the stored one, and is not reported as a name in use.
func TestTemplateName_CreateIgnoresASentID(t *testing.T) {
	handler, cleanup := typedHandler(t)
	defer cleanup()
	create := func(body string) uint {
		return createdTemplateID(t,
			serve(handler.CreateNewConfigTemplate, "POST", "/api/v1/config/templates/new", "", body))
	}

	first := create(`{"name":"first","scope":"global","config":{}}`)
	second := create(`{"id":` + strconv.FormatUint(uint64(first), 10) + `,"name":"second","scope":"global","config":{}}`)

	assert.NotEqual(t, first, second)
	stored, err := handler.ConfigService.ConfigurationSvc.ListTemplates("")
	require.NoError(t, err)
	names := map[uint]string{}
	for _, template := range stored {
		names[template.ID] = template.Name
	}
	assert.Equal(t, "first", names[first])
	assert.Equal(t, "second", names[second])
}

func TestTemplateName_ConflictSQLite(t *testing.T) {
	handler, cleanup := typedHandler(t)
	defer cleanup()
	checkTemplateNameConflict(t, handler)
}

func TestTemplateNameProviders_Conflict(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			logger := logging.GetDefault()
			db, err := database.NewManagerWithLogger(serverExportConfig(t, name), logger)
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })

			handler := &Handler{
				DB:            db,
				Service:       testShellyService(t, db),
				logger:        logger,
				ConfigService: configuration.NewService(db.GetDB(), logger),
			}
			checkTemplateNameConflict(t, handler)

			switch name {
			case "mysql":
				// MySQL compares names without regard to case, as its unique index does.
				assertNameConflict(t, serve(handler.CreateNewConfigTemplate, "POST", "/api/v1/config/templates/new", "",
					`{"name":"TAKEN-0","scope":"global","config":{}}`))
			case "postgresql":
				checkTemplateIDCollision(t, handler)
			}
		})
	}
}

// A row stored under an id of the caller's choice leaves the PostgreSQL sequence behind, so a later
// create collides on the id. The name is free, and the answer must not say otherwise.
func checkTemplateIDCollision(t *testing.T, handler *Handler) {
	t.Helper()
	store := func(template configuration.ConfigTemplate) uint {
		template.Scope, template.Config = "global", json.RawMessage(`{}`)
		require.NoError(t, handler.DB.GetDB().Create(&template).Error)
		return template.ID
	}
	last := store(configuration.ConfigTemplate{Name: "before"})
	store(configuration.ConfigTemplate{ID: last + 1, Name: "holds-the-next-id"})

	w := serve(handler.CreateNewConfigTemplate, "POST", "/api/v1/config/templates/new", "",
		`{"name":"free","scope":"global","config":{}}`)

	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
}
