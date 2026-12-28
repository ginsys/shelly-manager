package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
)

type everyRow struct {
	Name        string                     `json:"name"`
	EveryDevice *configuration.EveryDevice `json:"every_device"`
}

// The list of templates and the answer for one say whether every device takes all the settings.
func TestTemplates_SayWhetherEveryDeviceTakesThem(t *testing.T) {
	handler, cleanup := setupTemplateScopeHandler(t)
	defer cleanup()

	// A login is one of them, and only the service apply uses can check it as a send does.
	for _, body := range []string{
		`{"name":"base","scope":"global","config":{"auth":{"enable":true,"user":"admin","pass":"made-up-secret"}}}`,
		`{"name":"calls","scope":"group","config":{"mqtt":{"keep_alive":60}}}`,
		`{"name":"relays","scope":"device_type","device_type":"SHSW-25","config":{"cloud":{"enable":true}}}`,
	} {
		w := httptest.NewRecorder()
		handler.CreateNewConfigTemplate(w,
			httptest.NewRequest(http.MethodPost, "/api/v1/config/templates/new", strings.NewReader(body)))
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	}

	w := httptest.NewRecorder()
	handler.GetNewConfigTemplates(w, httptest.NewRequest(http.MethodGet, "/api/v1/config/templates/new", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "made-up-secret")
	var list struct {
		Data struct {
			Templates []everyRow `json:"templates"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	rows := map[string]*configuration.EveryDevice{}
	for _, row := range list.Data.Templates {
		rows[row.Name] = row.EveryDevice
	}
	require.Len(t, rows, 3)
	require.NotNil(t, rows["base"])
	assert.True(t, rows["base"].Fits, "%+v", rows["base"].Refused)
	require.NotNil(t, rows["calls"])
	assert.False(t, rows["calls"].Fits)
	assert.Nil(t, rows["relays"])

	for id, name := range map[int]string{1: "base", 2: "calls", 3: "relays"} {
		one := httptest.NewRecorder()
		r := mux.SetURLVars(
			httptest.NewRequest(http.MethodGet, "/api/v1/config/templates/new/"+strconv.Itoa(id), nil),
			map[string]string{"id": strconv.Itoa(id)})
		handler.GetNewConfigTemplate(one, r)
		require.Equal(t, http.StatusOK, one.Code, one.Body.String())
		var got struct {
			Data struct {
				Template everyRow `json:"template"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(one.Body.Bytes(), &got))
		assert.Equal(t, rows[name], got.Data.Template.EveryDevice, name)
	}
}
