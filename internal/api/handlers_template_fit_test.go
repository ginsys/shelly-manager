package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

func getTemplateFit(handler *Handler, query string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	handler.GetTemplateFit(w, httptest.NewRequest(http.MethodGet, "/api/v1/config/template-fit"+query, nil))
	return w
}

func TestGetTemplateFit_UnknownTemplate(t *testing.T) {
	handler, cleanup := setupTemplateScopeHandler(t)
	defer cleanup()

	assert.Equal(t, http.StatusNotFound, getTemplateFit(handler, "?template_id=999").Code)
	assert.Equal(t, http.StatusBadRequest, getTemplateFit(handler, "").Code)
}

// Apply can store a new login, so the read may not report a login setting as one apply refuses.
func TestGetTemplateFit_ChecksLoginAsApplyDoes(t *testing.T) {
	handler, cleanup := setupTemplateScopeHandler(t)
	defer cleanup()

	body := `{"name":"no login","scope":"global","config":{"auth":{"enable":false}}}`
	created := httptest.NewRecorder()
	handler.CreateNewConfigTemplate(created,
		httptest.NewRequest(http.MethodPost, "/api/v1/config/templates/new", strings.NewReader(body)))
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	require.NoError(t, handler.DB.AddDevice(
		&database.Device{Name: "Porch plug", Type: "SHPLG-S", IP: "192.0.2.10", MAC: "AABBCC000001"}))

	w := getTemplateFit(handler, "?template_id=1")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var got struct {
		Data struct {
			Devices []TemplateFitDevice `json:"devices"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Len(t, got.Data.Devices, 1)
	assert.Empty(t, got.Data.Devices[0].Blocked)
}

// The row carries the generation and the model apply would use: stored settings with no text are a
// Gen1 device to apply, and settings that do not parse are one row's fault only.
func TestGetTemplateFit_ReadsEachDeviceAsApplyDoes(t *testing.T) {
	handler, cleanup := setupTemplateScopeHandler(t)
	defer cleanup()

	body := `{"name":"names","scope":"global","config":{"system":{"device":{"name":"porch"}}}}`
	created := httptest.NewRecorder()
	handler.CreateNewConfigTemplate(created,
		httptest.NewRequest(http.MethodPost, "/api/v1/config/templates/new", strings.NewReader(body)))
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())

	devices := []database.Device{
		{Name: "Porch plug", Type: "SHPLG-S", IP: "192.0.2.10", MAC: "AABBCC000001"},
		{Name: "Shed relay", Type: "SHSW-1", IP: "192.0.2.11", MAC: "AABBCC000002", Settings: "{broken"},
		{Name: "Hall switch", Type: "SHSW-1", IP: "192.0.2.12", MAC: "AABBCC000003", Settings: `{"model":"SHSW-1"}`},
	}
	for i := range devices {
		require.NoError(t, handler.DB.AddDevice(&devices[i]))
	}

	w := getTemplateFit(handler, "?template_id="+strconv.Itoa(1))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var got struct {
		Data struct {
			Devices []TemplateFitDevice `json:"devices"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	rows := map[string]TemplateFitDevice{}
	for _, row := range got.Data.Devices {
		rows[row.Name] = row
	}
	require.Len(t, rows, 3)
	assert.False(t, rows["Porch plug"].UnknownGeneration, "no settings text is Gen1 to apply")
	assert.Empty(t, rows["Porch plug"].CheckFailed)
	assert.Equal(t, "its settings cannot be read", rows["Shed relay"].CheckFailed)
	assert.True(t, rows["Hall switch"].UnknownGeneration, "settings with no generation build no client")
}

// fitRows gives the rows of an answer by id, without the fields that name the row.
func fitRows(t *testing.T, w *httptest.ResponseRecorder, list string) map[float64]map[string]any {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got struct {
		Data map[string][]map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	rows := map[float64]map[string]any{}
	for _, row := range got.Data[list] {
		id, _ := row["id"].(float64)
		for _, key := range []string{"id", "name", "model", "device_type"} {
			delete(row, key)
		}
		rows[id] = row
	}
	return rows
}

func TestGetTemplateFit_ByDeviceGivesTheRowsOfEachTemplate(t *testing.T) {
	handler, cleanup := setupTemplateScopeHandler(t)
	defer cleanup()

	for _, body := range []string{
		// A template of all models can hold a model name; its row does not say it is made for that one.
		`{"name":"names","scope":"global","device_type":"SHSW-1","config":{"system":{"device":{"name":"configured-value"}}}}`,
		`{"name":"rollers","scope":"global","config":{"roller":{"max_open_time":20}}}`,
		`{"name":"relays","scope":"device_type","device_type":"SHSW-25","config":{"system":{"device":{"name":"configured-value"}}}}`,
	} {
		created := httptest.NewRecorder()
		handler.CreateNewConfigTemplate(created,
			httptest.NewRequest(http.MethodPost, "/api/v1/config/templates/new", strings.NewReader(body)))
		require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	}
	require.NoError(t, handler.DB.AddDevice(&database.Device{
		Name: "Porch plug", Type: "SHPLG-S", IP: "192.0.2.10", MAC: "AABBCC000001",
		Settings: `{"model":"SHPLG-S","gen":1}`,
	}))
	require.NoError(t, handler.Service.ConfigSvc.ConfigurationSvc.AddTemplateToDevice(1, 1, -1))

	w := getTemplateFit(handler, "?device_id=1")
	byDevice := fitRows(t, w, "templates")

	require.Len(t, byDevice, 3)
	assert.Equal(t, true, byDevice[1]["assigned"])
	assert.Empty(t, byDevice[2]["blocked"])
	assert.NotEmpty(t, byDevice[2]["not_on_model"], "a plug has no roller")
	assert.Equal(t, true, byDevice[3]["other_model"])
	for id, row := range byDevice {
		one := fitRows(t, getTemplateFit(handler, "?template_id="+strconv.Itoa(int(id))), "devices")
		assert.Equal(t, one[1], row, "template %v", id)
	}
	assert.Contains(t, w.Body.String(), `"name":"relays","device_type":"SHSW-25"`)
	assert.NotContains(t, w.Body.String(), "SHSW-1")
	assert.NotContains(t, w.Body.String(), "configured-value")
}

func TestGetTemplateFit_ByDeviceRefusals(t *testing.T) {
	handler, cleanup := setupTemplateScopeHandler(t)
	defer cleanup()

	assert.Equal(t, http.StatusNotFound, getTemplateFit(handler, "?device_id=999").Code)
	assert.Equal(t, http.StatusBadRequest, getTemplateFit(handler, "?device_id=porch").Code)
	both := getTemplateFit(handler, "?device_id=1&template_id=1")
	assert.Equal(t, http.StatusBadRequest, both.Code, both.Body.String())
}

// ginsys/shelly-manager#1105: the template form sends null for a saved password that no device can
// take, once a person removed it. A save that does not touch it keeps it.
func TestUpdateTemplate_RemovingADeadPasswordLeavesNothingRefused(t *testing.T) {
	handler, cleanup := setupTemplateScopeHandler(t)
	defer cleanup()
	id := newKeepTemplate(t, handler,
		`{"network":{"wifi":{"sta":{"pass":"made-up-pass"}}},"system":{"device":{"name":"porch"}}}`)
	require.NoError(t, handler.DB.AddDevice(
		&database.Device{Name: "Porch plug", Type: "SHPLG-S", IP: "192.0.2.10", MAC: "AABBCC000001"}))
	blocked := func() any {
		rows := fitRows(t, getTemplateFit(handler, "?template_id="+strconv.Itoa(int(id))), "devices")
		require.Len(t, rows, 1)
		for _, row := range rows {
			return row["blocked"]
		}
		return nil
	}

	w := putKeepTemplate(t, handler, id, `{"config":{"system":{"device":{"name":"porch"}}}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, storedTemplateConfig(t, handler, id), "made-up-pass")
	assert.NotEmpty(t, blocked())

	w = putKeepTemplate(t, handler, id,
		`{"config":{"system":{"device":{"name":"porch"}},"network":{"wifi":{"sta":{"pass":null}}}}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, storedTemplateConfig(t, handler, id), "made-up-pass")
	assert.Empty(t, blocked())
}

// The same when the removed setting was all the template held: nothing is left that apply refuses.
func TestUpdateTemplate_RemovingTheOnlySettingLeavesNothingRefused(t *testing.T) {
	for name, tc := range map[string]struct{ stored, sent string }{
		"a saved password": {
			`{"network":{"wifi":{"sta":{"pass":"made-up-pass"}}}}`,
			`{"config":{"network":{"wifi":{"sta":{"pass":null}}}}}`,
		},
		"a time zone": {`{"system":{"device":{"tz":"Made-up/Zone"}}}`, `{"config":{}}`},
	} {
		t.Run(name, func(t *testing.T) {
			handler, cleanup := setupTemplateScopeHandler(t)
			defer cleanup()
			id := newKeepTemplate(t, handler, tc.stored)
			require.NoError(t, handler.DB.AddDevice(
				&database.Device{Name: "Porch plug", Type: "SHPLG-S", IP: "192.0.2.10", MAC: "AABBCC000001"}))

			w := putKeepTemplate(t, handler, id, tc.sent)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())

			rows := fitRows(t, getTemplateFit(handler, "?template_id="+strconv.Itoa(int(id))), "devices")
			require.Len(t, rows, 1)
			for _, row := range rows {
				assert.Empty(t, row["blocked"], storedTemplateConfig(t, handler, id))
				assert.Empty(t, row["already_refused"])
			}
		})
	}
}

// A removal takes the sections it emptied with it, and no section the body sends empty.
func TestUpdateTemplate_ARemovalLeavesNoEmptiedSection(t *testing.T) {
	for name, tc := range map[string]struct{ sent, stored string }{
		"the last value": {`{"config":{"network":{"wifi":{"sta":{"pass":null}}}}}`, `{}`},
		"beside a section sent empty": {
			`{"config":{"mqtt":{},"network":{"wifi":{"sta":{"pass":null}}}}}`, `{"mqtt":{}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			handler, cleanup := setupTemplateScopeHandler(t)
			defer cleanup()
			id := newKeepTemplate(t, handler, `{"network":{"wifi":{"sta":{"pass":"made-up-pass"}}}}`)

			w := putKeepTemplate(t, handler, id, tc.sent)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.JSONEq(t, tc.stored, storedTemplateConfig(t, handler, id))
		})
	}
}

// An answer keeps an empty password only where apply writes the field on no model, so that the form
// can offer to remove it. A live one stays out: a body sent back must not clear a password.
func TestTemplateResponse_KeepsOnlyAnEmptyPasswordThatApplyWritesNowhere(t *testing.T) {
	sections := configuration.GetTemplateConfigurationSchema()
	var kept []string
	for _, path := range allSecretPaths() {
		if strings.HasPrefix(path, "actions.") {
			continue
		}
		keys := strings.Split(path, ".")
		body := `""`
		for i := len(keys) - 1; i >= 0; i-- {
			body = `{"` + keys[i] + `":` + body + `}`
		}

		response := templateToResponse(&configuration.ServiceConfigTemplate{Config: json.RawMessage(body)})
		raw, err := json.Marshal(response.Config)
		require.NoError(t, err)

		stays := strings.Contains(string(raw), `""`)
		if stays {
			kept = append(kept, path)
		}
		node := sections
		for _, key := range keys {
			properties, _ := node["properties"].(map[string]interface{})
			node, _ = properties[key].(map[string]interface{})
		}
		if node != nil {
			assert.Equal(t, node[configuration.SchemaKeyApplicable] == false, stays, path)
		}
	}
	// The template schema has no access point group under "wifi", so these are named.
	sort.Strings(kept)
	assert.Equal(t, []string{"network.wifi.ap.pass", "network.wifi.sta.pass", "wifi.ap.key"}, kept)
}

// A template read before a password was saved must not clear that password when it is sent back.
func TestUpdateTemplate_AnEarlierReadClearsNoPassword(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()
	id := newKeepTemplate(t, handler, `{"mqtt":{"user":"iot","pass":""}}`)

	get := httptest.NewRecorder()
	handler.GetNewConfigTemplate(get, mux.SetURLVars(
		httptest.NewRequest(http.MethodGet, "/", nil), map[string]string{"id": strconv.Itoa(int(id))}))
	var read struct {
		Data struct {
			Template struct {
				Config json.RawMessage `json:"config"`
			} `json:"template"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(get.Body.Bytes(), &read), get.Body.String())
	require.NotEmpty(t, read.Data.Template.Config, get.Body.String())

	w := putKeepTemplate(t, handler, id, `{"config":{"mqtt":{"user":"iot","pass":"made-up-new"}}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = putKeepTemplate(t, handler, id, `{"config":`+string(read.Data.Template.Config)+`}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	assert.Contains(t, storedTemplateConfig(t, handler, id), "made-up-new")
}

// The device row keeps no time of an apply, so the status does not claim one.
func TestGetDeviceConfigStatus_HasNoLastApplied(t *testing.T) {
	handler, cleanup := setupTemplateScopeHandler(t)
	defer cleanup()
	require.NoError(t, handler.DB.AddDevice(
		&database.Device{Name: "Porch plug", Type: "SHPLG-S", IP: "192.0.2.10", MAC: "AABBCC000001"}))

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices/1/config/status", nil)
	handler.GetDeviceNewConfigStatus(w, mux.SetURLVars(req, map[string]string{"id": "1"}))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"pending_changes"`)
	assert.NotContains(t, w.Body.String(), "last_applied")
}
