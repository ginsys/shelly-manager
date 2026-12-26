package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
