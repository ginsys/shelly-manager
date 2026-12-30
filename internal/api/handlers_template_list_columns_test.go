package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
)

type columnRow struct {
	Name        string                     `json:"name"`
	DeviceCount *int                       `json:"device_count"`
	NoSettings  bool                       `json:"no_settings"`
	ModelName   string                     `json:"model_name"`
	EveryDevice *configuration.EveryDevice `json:"every_device"`
}

// One template of each kind, in the order they are made: their IDs are 1 to 5.
var columnTemplates = []string{
	`{"name":"fits","scope":"global","config":{"cloud":{"enable":true}}}`,
	`{"name":"refused","scope":"global","config":{"mqtt":{"keep_alive":60}}}`,
	`{"name":"plugs","scope":"device_type","device_type":"SHPLG-S","config":{"cloud":{"enable":true}}}`,
	`{"name":"empty","scope":"global","config":{}}`,
	`{"name":"empty plugs","scope":"device_type","device_type":"SHPLG-S","config":{}}`,
}

// setupColumnHandler makes the templates, and one device for each list of templates.
func setupColumnHandler(t *testing.T, lists ...string) *Handler {
	t.Helper()
	handler, cleanup := setupTemplateScopeHandler(t)
	t.Cleanup(cleanup)
	for _, body := range columnTemplates {
		w := httptest.NewRecorder()
		handler.CreateNewConfigTemplate(w,
			httptest.NewRequest(http.MethodPost, "/api/v1/config/templates/new", strings.NewReader(body)))
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	}
	for i, list := range lists {
		require.NoError(t, handler.DB.AddDevice(&database.Device{
			Name:        fmt.Sprintf("made-up %d", i),
			MAC:         fmt.Sprintf("02:00:00:00:00:%02X", i),
			IP:          fmt.Sprintf("192.0.2.%d", i+1),
			TemplateIDs: list,
		}))
	}
	return handler
}

func listAnswer(t *testing.T, handler *Handler) []byte {
	t.Helper()
	w := httptest.NewRecorder()
	handler.GetNewConfigTemplates(w, httptest.NewRequest(http.MethodGet, "/api/v1/config/templates/new", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	return w.Body.Bytes()
}

func listColumns(t *testing.T, handler *Handler) map[string]columnRow {
	t.Helper()
	var list struct {
		Data struct {
			Templates []columnRow `json:"templates"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(listAnswer(t, handler), &list))
	rows := map[string]columnRow{}
	for _, row := range list.Data.Templates {
		rows[row.Name] = row
	}
	require.Len(t, rows, len(columnTemplates))
	return rows
}

// Each row of the list says how many devices use the template, and what the column Fits needs.
func TestTemplateList_SaysHowManyDevicesUseEachAndWhatItFits(t *testing.T) {
	for _, devices := range []int{0, 1, 3} {
		t.Run(fmt.Sprintf("%d devices", devices), func(t *testing.T) {
			lists := make([]string, devices)
			for i := range lists {
				lists[i] = "[1,2,3,4,5]"
			}
			rows := listColumns(t, setupColumnHandler(t, lists...))

			for name, row := range rows {
				require.NotNil(t, row.DeviceCount, name)
				assert.Equal(t, devices, *row.DeviceCount, name)
			}
			for _, name := range []string{"fits", "refused"} {
				assert.False(t, rows[name].NoSettings, name)
				assert.Empty(t, rows[name].ModelName, name)
				require.NotNil(t, rows[name].EveryDevice, name)
			}
			assert.True(t, rows["fits"].EveryDevice.Fits)
			assert.False(t, rows["refused"].EveryDevice.Fits)
			assert.False(t, rows["plugs"].NoSettings)
			assert.Equal(t, "Shelly Plug S", rows["plugs"].ModelName)
			assert.True(t, rows["empty"].NoSettings)
			assert.True(t, rows["empty plugs"].NoSettings)
			assert.Equal(t, "Shelly Plug S", rows["empty plugs"].ModelName)
		})
	}
}

func TestTemplateList_CountsADeviceOnce(t *testing.T) {
	rows := listColumns(t, setupColumnHandler(t, "[1,2,1]", "[2,1]", "", "[]"))

	require.NotNil(t, rows["fits"].DeviceCount)
	assert.Equal(t, 2, *rows["fits"].DeviceCount)
	require.NotNil(t, rows["refused"].DeviceCount)
	assert.Equal(t, 2, *rows["refused"].DeviceCount)
}

// A count without a device whose list cannot be read could be too low, so no row has one.
func TestTemplateList_HasNoCountWhereAListCannotBeRead(t *testing.T) {
	// The parser's error quotes a number it refuses.
	handler := setupColumnHandler(t, "[1]", "[-424242]")
	logFile := filepath.Join(t.TempDir(), "log")
	logger, err := logging.New(logging.Config{Level: "warn", Format: "text", Output: logFile})
	require.NoError(t, err)
	handler.logger = logger

	answer := listAnswer(t, handler)

	assert.Contains(t, string(answer), `"name":"empty plugs"`)
	assert.NotContains(t, string(answer), "device_count")
	assert.NotContains(t, string(answer), "424242")
	logged, err := os.ReadFile(logFile)
	require.NoError(t, err)
	assert.Contains(t, string(logged), "device 2:")
	assert.NotContains(t, string(logged), "424242")
}

// A send writes no empty password, so a template that holds nothing else has no setting yet. It does
// write an empty network name.
func TestTemplateList_AnEmptyPasswordIsNoSetting(t *testing.T) {
	handler := setupColumnHandler(t)
	for _, body := range []string{
		`{"name":"blank","scope":"global","config":{"wifi":{"password":""}}}`,
		`{"name":"blank plugs","scope":"device_type","device_type":"SHPLG-S","config":{"wifi":{"password":""}}}`,
		`{"name":"no name","scope":"global","config":{"wifi":{"ssid":""}}}`,
	} {
		w := httptest.NewRecorder()
		handler.CreateNewConfigTemplate(w,
			httptest.NewRequest(http.MethodPost, "/api/v1/config/templates/new", strings.NewReader(body)))
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	}
	var list struct {
		Data struct {
			Templates []columnRow `json:"templates"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(listAnswer(t, handler), &list))

	noSettings := map[string]bool{}
	for _, row := range list.Data.Templates {
		noSettings[row.Name] = row.NoSettings
	}
	assert.True(t, noSettings["blank"])
	assert.True(t, noSettings["blank plugs"])
	require.Contains(t, noSettings, "no name")
	assert.False(t, noSettings["no name"])
}

func TestTemplateList_ReadsTheDevicesOnce(t *testing.T) {
	handler := setupColumnHandler(t, "[1,2]", "[3]")
	reads := 0
	require.NoError(t, handler.DB.GetDB().Callback().Query().After("gorm:query").Register("test:count",
		func(d *gorm.DB) {
			if d.Statement.Table == "devices" {
				reads++
			}
		}))

	listColumns(t, handler)

	assert.Equal(t, 1, reads)
}
