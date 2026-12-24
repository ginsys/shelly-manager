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

// A template name that is in use is a conflict, not a server fault (ginsys/shelly-manager#1005).
// The web page saves through the /config/templates/new routes, so both families are checked.
func checkTemplateNameConflict(t *testing.T, handler *Handler) {
	t.Helper()
	families := []struct {
		name           string
		create, update http.HandlerFunc
		createdID      func(t *testing.T, data json.RawMessage) uint
	}{
		{
			name: "templates", create: handler.CreateConfigTemplate, update: handler.UpdateConfigTemplate,
			createdID: func(t *testing.T, data json.RawMessage) uint {
				var created struct {
					ID uint `json:"id"`
				}
				require.NoError(t, json.Unmarshal(data, &created))
				return created.ID
			},
		},
		{
			name: "templates/new", create: handler.CreateNewConfigTemplate, update: handler.UpdateNewConfigTemplate,
			createdID: func(t *testing.T, data json.RawMessage) uint {
				var created struct {
					Template struct {
						ID uint `json:"id"`
					} `json:"template"`
				}
				require.NoError(t, json.Unmarshal(data, &created))
				return created.Template.ID
			},
		},
	}

	for i, family := range families {
		t.Run(family.name, func(t *testing.T) {
			taken, other := "taken-"+strconv.Itoa(i), "other-"+strconv.Itoa(i)
			body := func(name string) string {
				return `{"name":"` + name + `","scope":"global","config":{}}`
			}
			create := func(name string) *httptest.ResponseRecorder {
				return serve(family.create, "POST", "/api/v1/config/"+family.name, "", body(name))
			}
			rename := func(id uint, name string) *httptest.ResponseRecorder {
				text := strconv.FormatUint(uint64(id), 10)
				return serve(family.update, "PUT", "/api/v1/config/"+family.name+"/"+text, text, body(name))
			}
			id := func(w *httptest.ResponseRecorder) uint {
				require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
				var envelope struct {
					Data json.RawMessage `json:"data"`
				}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
				created := family.createdID(t, envelope.Data)
				require.NotZero(t, created)
				return created
			}

			id(create(taken))
			otherID := id(create(other))

			assertNameConflict(t, create(taken))
			assertNameConflict(t, rename(otherID, taken))

			// A template that keeps its own name is saved.
			w := rename(otherID, other)
			assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
		})
	}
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
	create := func(body string) configuration.ConfigTemplate {
		w := serve(handler.CreateConfigTemplate, "POST", "/api/v1/config/templates", "", body)
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		var envelope struct {
			Data configuration.ConfigTemplate `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
		return envelope.Data
	}

	first := create(`{"name":"first","scope":"global","config":{}}`)
	second := create(`{"id":` + strconv.FormatUint(uint64(first.ID), 10) + `,"name":"second","scope":"global","config":{}}`)

	assert.NotEqual(t, first.ID, second.ID)
	stored, err := handler.Service.ConfigSvc.GetTemplates()
	require.NoError(t, err)
	names := map[uint]string{}
	for _, template := range stored {
		names[template.ID] = template.Name
	}
	assert.Equal(t, "first", names[first.ID])
	assert.Equal(t, "second", names[second.ID])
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
				assertNameConflict(t, serve(handler.CreateConfigTemplate, "POST", "/api/v1/config/templates", "",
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
	for i, create := range []http.HandlerFunc{handler.CreateConfigTemplate, handler.CreateNewConfigTemplate} {
		n := strconv.Itoa(i)
		last := store(configuration.ConfigTemplate{Name: "before-" + n})
		store(configuration.ConfigTemplate{ID: last + 1, Name: "holds-the-next-id-" + n})

		w := serve(create, "POST", "/api/v1/config/templates", "", `{"name":"free-`+n+`","scope":"global","config":{}}`)

		assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	}
}
