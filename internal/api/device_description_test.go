package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/shelly/gen1"
)

// ginsys/shelly-manager#1127: a person types a description, which stays in Shelly Manager. The limit
// of 500 counts characters. The host name comes from readings alone.
func checkDeviceDescription(t *testing.T, handler *Handler) {
	t.Helper()
	withProbe(t, 2, nil)
	var asked atomic.Int32
	device := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	t.Cleanup(device.Close)

	asJSON := func(text string) string {
		out, err := json.Marshal(text)
		require.NoError(t, err)
		return string(out)
	}
	add := func(mac, ip, extra string) *httptest.ResponseRecorder {
		return serve(handler.AddDevice, "POST", "/api/v1/devices", "",
			fmt.Sprintf(`{"ip":%q,"mac":%q,"type":"SHSW-1","name":"New"%s}`, ip, mac, extra))
	}
	long := strings.Repeat("é", 500)

	require.Equal(t, http.StatusBadRequest,
		add("AA:BB:CC:DD:EE:02", "192.0.2.12", `,"description":`+asJSON(long+"é")).Code)
	require.Equal(t, http.StatusBadRequest,
		add("AA:BB:CC:DD:EE:02", "192.0.2.12", `,"description":`+asJSON("a\x00b")).Code)
	w := add("AA:BB:CC:DD:EE:01", "192.0.2.11", `,"hostname":"typed","description":`+asJSON(long))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), `"hostname":"typed"`)

	devices, err := handler.DB.GetDevices()
	require.NoError(t, err)
	require.Len(t, devices, 1)
	id := strconv.FormatUint(uint64(devices[0].ID), 10)
	require.NoError(t, handler.DB.GetDB().Exec("UPDATE devices SET ip = ?, hostname = ? WHERE id = ?",
		strings.TrimPrefix(device.URL, "http://"), "kettle-plug", devices[0].ID).Error)

	shown := func() map[string]any {
		stored, err := handler.DB.GetDevice(devices[0].ID)
		require.NoError(t, err)
		text, err := json.Marshal(stored)
		require.NoError(t, err)
		var fields map[string]any
		require.NoError(t, json.Unmarshal(text, &fields))
		return fields
	}
	put := func(body string) *httptest.ResponseRecorder {
		return serve(handler.UpdateDevice, "PUT", "/api/v1/devices/"+id, id, body)
	}
	assert.Equal(t, long, shown()["description"])
	assert.Equal(t, "kettle-plug", shown()["hostname"], "the host name of the body was stored")

	w = put(`{"description":"under the stairs"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"hostname":"kettle-plug"`)
	assert.Equal(t, "under the stairs", shown()["description"])
	assert.Equal(t, "New", shown()["name"])

	w = put(`{"name":"Kettle","hostname":"typed"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"hostname":"kettle-plug"`)
	assert.Contains(t, w.Body.String(), `"description":"under the stairs"`)
	assert.Equal(t, "kettle-plug", shown()["hostname"])
	assert.Equal(t, "under the stairs", shown()["description"], "a save without it dropped the description")

	for body, words := range map[string]string{
		`{"name":"Other","description":` + asJSON(long+"é") + `}`: "The description can be at most 500 characters.",
		`{"description":` + asJSON("a\x00b") + `}`:                "The description must not contain a NUL character.",
	} {
		w = put(body)
		assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), words)
	}
	assert.Equal(t, "under the stairs", shown()["description"])
	assert.Equal(t, "Kettle", shown()["name"])

	w = put(`{"description":""}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "", shown()["description"])
	assert.Zero(t, asked.Load(), "the device was asked or sent something")
}

// A device that a client adds without a name gets its first host name as its name.
func checkAddedWithoutName(t *testing.T, handler *Handler) {
	t.Helper()
	withProbe(t, 1, nil)
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"device":{"type":"SHSW-1","mac":"AABBCCDDEE03","hostname":"kettle-plug"}}`))
	}))
	t.Cleanup(device.Close)
	address := strings.TrimPrefix(device.URL, "http://")

	w := serve(handler.AddDevice, "POST", "/api/v1/devices", "",
		fmt.Sprintf(`{"ip":%q,"mac":"AA:BB:CC:DD:EE:03","type":"SHSW-1"}`, address))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	devices, err := handler.DB.GetDevices()
	require.NoError(t, err)
	id := devices[len(devices)-1].ID

	_, err = handler.ConfigService.ImportFromDevice(id, gen1.NewClient(address))
	require.NoError(t, err)

	stored, err := handler.DB.GetDevice(id)
	require.NoError(t, err)
	assert.Equal(t, "kettle-plug", stored.Name)
}

func TestDeviceAdd_DescriptionSQLite(t *testing.T) {
	handler, cleanup := typedHandler(t)
	defer cleanup()
	checkDeviceDescription(t, handler)
	checkAddedWithoutName(t, handler)
}

func TestDeviceAddProviders_Description(t *testing.T) {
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
			checkDeviceDescription(t, handler)
			checkAddedWithoutName(t, handler)
		})
	}
}
