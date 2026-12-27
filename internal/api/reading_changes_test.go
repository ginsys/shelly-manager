package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/shelly"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// plugReader is a Gen1 plug that answers the two calls of a read.
type plugReader struct {
	shelly.Client
	raw string
}

func (c plugReader) GetInfo(context.Context) (*shelly.DeviceInfo, error) {
	return &shelly.DeviceInfo{ID: "shellyplug-s-test", Generation: 1, Model: "SHPLG-S", MAC: "AABBCCDDEEFF"}, nil
}

func (c plugReader) GetConfig(context.Context) (*shelly.DeviceConfig, error) {
	return &shelly.DeviceConfig{Raw: json.RawMessage(c.raw)}, nil
}

const (
	plugReading = `{"name":"Porch","unixtime":1000,"led_power_disable":false,
		"wifi_sta":{"enabled":true,"ssid":"homenet","key":"first-wifi-key"},"relays":[{"name":"Lamp","ison":false}]}`
	plugChanged = `{"name":"Porch","unixtime":2000,"led_power_disable":true,
		"wifi_sta":{"enabled":true,"ssid":"homenet","key":"second-wifi-key"},"relays":[{"name":"Heater","ison":true}]}`
)

// typedPlug is a handler with one plug, and a way to read it.
func typedPlug(t *testing.T) (h *Handler, id string, read func(raw string)) {
	t.Helper()
	h, cleanup := typedHandler(t)
	t.Cleanup(cleanup)
	device := testutil.TestDevice()
	device.Type = "SHPLG-S"
	device.Settings = `{"model":"SHPLG-S","gen":1,"auth_enabled":false}`
	require.NoError(t, h.DB.AddDevice(device))
	return h, idString(device), func(raw string) {
		t.Helper()
		_, err := h.Service.ConfigSvc.ImportFromDevice(device.ID, plugReader{raw: raw})
		require.NoError(t, err)
	}
}

func sinceBefore(t *testing.T, h *Handler, id string) (json.RawMessage, string) {
	t.Helper()
	w := serve(h.GetTypedDeviceConfig, "GET", "/api/v1/devices/1/config/typed", id, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var data map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(dataOf(t, w.Body.Bytes()), &data))
	return data["since_before"], w.Body.String()
}

// The lights of a plug are read as apply and verify read them: "disable" on the device is "off" in the
// form. A model with no such light has no section for it.
func TestConvertToTypedConfig_LEDs(t *testing.T) {
	led := func(t *testing.T, model, document string) *configuration.LEDConfig {
		t.Helper()
		h := &Handler{}
		typed, _, err := h.convertToTypedConfig(json.RawMessage(document),
			&database.Device{Type: model, Settings: `{"model":"` + model + `","gen":1}`})
		require.NoError(t, err)
		return typed.LED
	}

	t.Run("a plug", func(t *testing.T) {
		got := led(t, "SHPLG-S", `{"led_power_disable":true,"led_status_disable":true}`)
		assert.Equal(t, &configuration.LEDConfig{
			PowerIndication:   configuration.BoolPtr(false),
			NetworkIndication: configuration.BoolPtr(false),
		}, got)
	})
	t.Run("a relay", func(t *testing.T) {
		assert.Nil(t, led(t, "SHSW-25", `{"led_power_disable":true,"led_status_disable":true}`))
	})
}

func TestTypedReadSinceBefore(t *testing.T) {
	t.Run("the first reading has nothing before it", func(t *testing.T) {
		h, id, read := typedPlug(t)
		read(plugReading)

		since, _ := sinceBefore(t, h, id)
		assert.Equal(t, "null", string(since))
	})

	t.Run("the first reading after an edit has nothing before it", func(t *testing.T) {
		h, id, read := typedPlug(t)
		read(plugReading)
		put := serve(h.UpdateTypedDeviceConfig, "PUT", "/api/v1/devices/1/config/typed", id,
			`{"configuration":{"mqtt":{"enable":false}}}`)
		require.Equal(t, http.StatusOK, put.Code, put.Body.String())
		since, _ := sinceBefore(t, h, id)
		assert.Equal(t, "null", string(since), "a stored edit is no reading")

		read(plugChanged)

		since, _ = sinceBefore(t, h, id)
		assert.Equal(t, "null", string(since))
	})

	t.Run("an unchanged reading", func(t *testing.T) {
		h, id, read := typedPlug(t)
		read(plugReading)
		read(plugReading)

		since, _ := sinceBefore(t, h, id)
		assert.JSONEq(t, `{"changed":false}`, string(since))
	})

	t.Run("a changed reading is named as the form names it", func(t *testing.T) {
		h, id, read := typedPlug(t)
		read(plugReading)
		stored, err := h.Service.GetDeviceConfig(1)
		require.NoError(t, err)
		var before struct {
			Metadata struct {
				ImportedAt string `json:"imported_at"`
			} `json:"_metadata"`
		}
		require.NoError(t, json.Unmarshal(stored.Config, &before))
		read(plugChanged)

		since, body := sinceBefore(t, h, id)
		var got struct {
			Changed  bool   `json:"changed"`
			BeforeAt string `json:"before_at"`
			Settings []struct {
				Path     string `json:"path"`
				Expected any    `json:"expected"`
				Actual   any    `json:"actual"`
			} `json:"settings"`
		}
		require.NoError(t, json.Unmarshal(since, &got), string(since))
		assert.True(t, got.Changed)
		assert.Equal(t, before.Metadata.ImportedAt, got.BeforeAt)
		values := map[string][2]any{}
		for _, s := range got.Settings {
			values[s.Path] = [2]any{s.Expected, s.Actual}
		}
		assert.Equal(t, map[string][2]any{
			"led.power_indication": {true, false},
			"wifi.password":        {"********", "********"},
			"relay.relays.0.name":  {"Lamp", "Heater"},
		}, values)
		assert.NotContains(t, body, "wifi-key")
	})

	t.Run("a change whose history row was not written is not called unchanged", func(t *testing.T) {
		h, id, read := typedPlug(t)
		read(plugReading)
		read(plugChanged)
		newest := newestRow(t, h)
		require.NoError(t, h.DB.GetDB().Delete(&newest).Error)

		since, body := sinceBefore(t, h, id)
		assert.Empty(t, since, body)
	})

	t.Run("a row written after the stored reading is not about it", func(t *testing.T) {
		h, id, read := typedPlug(t)
		read(plugReading)
		row := newestRow(t, h)
		row.ID = 0
		row.NewConfig = json.RawMessage(plugChanged)
		row.CreatedAt = row.CreatedAt.Add(time.Hour)
		require.NoError(t, h.DB.GetDB().Create(&row).Error)

		since, body := sinceBefore(t, h, id)
		assert.Empty(t, since, body)
	})

	t.Run("a row written late is not about an equal reading after it", func(t *testing.T) {
		h, id, read := typedPlug(t)
		read(plugReading)
		read(plugChanged)
		read(plugChanged)
		stored, err := h.Service.GetDeviceConfig(1)
		require.NoError(t, err)
		row := newestRow(t, h)
		require.NoError(t, h.DB.GetDB().Model(&row).Update("created_at", stored.LastSynced.Add(time.Second)).Error)

		since, _ := sinceBefore(t, h, id)
		assert.JSONEq(t, `{"changed":false}`, string(since))
	})

	t.Run("a row of the reading before with the same time is not this reading's", func(t *testing.T) {
		h, id, read := typedPlug(t)
		read(plugReading)
		read(plugChanged)
		read(strings.Replace(plugChanged, "2000", "3000", 1))
		stored, err := h.Service.GetDeviceConfig(1)
		require.NoError(t, err)
		row := newestRow(t, h)
		require.NoError(t, h.DB.GetDB().Model(&row).Update("created_at", *stored.LastSynced).Error)

		since, _ := sinceBefore(t, h, id)
		assert.JSONEq(t, `{"changed":false}`, string(since))
	})
}

// The history route names what each read found as the typed read does, for the rows of reads only.
func TestGetConfigHistory_ChangedSettings(t *testing.T) {
	h, id, read := typedPlug(t)
	read(plugReading)
	read(plugChanged)
	put := serve(h.UpdateTypedDeviceConfig, "PUT", "/api/v1/devices/1/config/typed", id,
		`{"configuration":{"mqtt":{"enable":false}}}`)
	require.Equal(t, http.StatusOK, put.Code, put.Body.String())
	// An edit that records changes, as a restore of a stored configuration does.
	stored, err := h.Service.ConfigSvc.GetConfigHistory(1, 3)
	require.NoError(t, err)
	edit := stored[1]
	edit.ID, edit.Action, edit.CreatedAt = 0, "manual", stored[0].CreatedAt.Add(time.Second)
	require.NoError(t, h.DB.GetDB().Create(&edit).Error)

	w := historyRequest(t, h, id)
	rows := historyRows(t, w) // newest first: the restore, the edit, the second read, the first
	require.Len(t, rows, 4)
	assert.NotContains(t, rows[0], "read", "an edit is no read")
	assert.NotContains(t, rows[1], "read", "an edit is no read")
	assert.JSONEq(t, `{"first":true,"compared":false}`, string(rows[3]["read"]), "the first read has nothing before it")

	var settings []struct {
		Path     string `json:"path"`
		Expected any    `json:"expected"`
		Actual   any    `json:"actual"`
	}
	var found struct {
		Compared bool            `json:"compared"`
		Settings json.RawMessage `json:"settings"`
		Own      []string        `json:"own"`
	}
	require.NoError(t, json.Unmarshal(rows[2]["read"], &found), w.Body.String())
	assert.True(t, found.Compared)
	assert.Equal(t, []string{"led_power_disable", "relays.0.name", "wifi_sta.key"}, found.Own)
	require.NoError(t, json.Unmarshal(found.Settings, &settings), w.Body.String())
	values := map[string][2]any{}
	for _, s := range settings {
		values[s.Path] = [2]any{s.Expected, s.Actual}
	}
	assert.Equal(t, map[string][2]any{
		"led.power_indication": {true, false},
		"wifi.password":        {"********", "********"},
		"relay.relays.0.name":  {"Lamp", "Heater"},
	}, values)
	assert.NotContains(t, w.Body.String(), "wifi-key")
}

// What the history route says of the newest read, over rows as this and earlier versions stored them.
func TestGetConfigHistory_ReadFound(t *testing.T) {
	// store writes a row as it is, one second after the newest one.
	store := func(t *testing.T, h *Handler, action, before, after, changes string) {
		t.Helper()
		row := newestRow(t, h)
		row.ID, row.Action, row.CreatedAt = 0, action, row.CreatedAt.Add(time.Second)
		row.OldConfig, row.NewConfig = json.RawMessage(before), json.RawMessage(after)
		row.Changes = json.RawMessage(changes)
		require.NoError(t, h.DB.GetDB().Create(&row).Error)
	}
	newest := func(t *testing.T, h *Handler, id string) string {
		t.Helper()
		return string(historyRows(t, historyRequest(t, h, id))[0]["read"])
	}
	const some = `[{"path":"unixtime"}]`
	later := strings.Replace(plugReading, "1000", "2000", 1)

	t.Run("a row of a new clock only found no setting changed", func(t *testing.T) {
		h, id, read := typedPlug(t)
		read(plugReading)
		store(t, h, "import", plugReading, later, some)

		assert.JSONEq(t, `{"compared":true}`, newest(t, h, id))
	})

	t.Run("a value that an edit stored is no reading before", func(t *testing.T) {
		h, id, read := typedPlug(t)
		read(plugReading)
		store(t, h, "updated", plugReading, later, "null")
		store(t, h, "import", later, plugChanged, some)

		assert.JSONEq(t, `{"compared":false}`, newest(t, h, id))
	})

	t.Run("a change is named in a list that holds one id twice", func(t *testing.T) {
		h, id, read := typedPlug(t)
		read(strings.Replace(plugReading, `"ison"`, `"jobs":[{"id":1,"at":"a"},{"id":1,"at":"b"}],"ison"`, 1))
		read(strings.Replace(plugReading, `"ison"`, `"jobs":[{"id":1,"at":"c"},{"id":1,"at":"b"}],"ison"`, 1))

		assert.Contains(t, newest(t, h, id), `"own":["relays.0.jobs.0.at"]`)
	})

	t.Run("a list is keyed one way where only the later reading holds an id twice", func(t *testing.T) {
		h, id, read := typedPlug(t)
		read(strings.Replace(plugReading, `"ison"`, `"jobs":[{"id":7,"at":"a"}],"ison"`, 1))
		read(strings.Replace(plugReading, `"ison"`, `"jobs":[{"id":7,"at":"a"},{"id":7,"at":"b"}],"ison"`, 1))

		got := newest(t, h, id)
		assert.Contains(t, got, `relays.0.jobs.1`)
		assert.NotContains(t, got, `relays.0.jobs.0`)
		assert.NotContains(t, got, `relays.0.jobs.7`)
	})

	t.Run("every change is listed under the device's own names, inside a list too", func(t *testing.T) {
		h, id, read := typedPlug(t)
		read(strings.Replace(plugReading, `"ison"`, `"btn_reverse":0,"ison"`, 1))
		read(strings.Replace(plugChanged, `"ison"`, `"btn_reverse":1,"ison"`, 1))

		got := newest(t, h, id)
		assert.Contains(t, got, `"own":["led_power_disable","relays.0.btn_reverse","relays.0.name","wifi_sta.key"]`)
		assert.Contains(t, got, `"led.power_indication"`)
	})

	t.Run("a setting with no name in the form is named where it is the only one", func(t *testing.T) {
		h, id, read := typedPlug(t)
		read(strings.Replace(plugReading, `{`, `{"vendor_mode":1,`, 1))
		read(strings.Replace(plugReading, `{`, `{"vendor_mode":2,`, 1))

		assert.JSONEq(t, `{"compared":true,"own":["vendor_mode"]}`, newest(t, h, id))
	})

	t.Run("a switch is named by its number, not its place", func(t *testing.T) {
		h, id, read := typedPlug(t)
		read(`{"sys":{},"switch:1":{"id":1,"name":"Pump"}}`)
		read(`{"sys":{},"switch:1":{"id":1,"name":"Boiler"}}`)

		got := newest(t, h, id)
		assert.Contains(t, got, `"relay.relays.1.name"`)
		assert.Contains(t, got, `"own":["switch:1.name"]`)
	})

	t.Run("the oldest row of a short answer is not taken for the first read", func(t *testing.T) {
		h, id, read := typedPlug(t)
		read(plugReading)
		row := newestRow(t, h)
		row.ID, row.CreatedAt = 0, row.CreatedAt.Add(time.Second)
		require.NoError(t, h.DB.GetDB().Create(&row).Error)

		req := mux.SetURLVars(httptest.NewRequest("GET", "/api/v1/devices/1/config/history?limit=1", nil),
			map[string]string{"id": id})
		w := httptest.NewRecorder()
		h.GetConfigHistory(w, req)
		rows := historyRows(t, w)
		require.Len(t, rows, 1)
		assert.JSONEq(t, `{"compared":false}`, string(rows[0]["read"]))
	})
}

func newestRow(t *testing.T, h *Handler) configuration.ConfigHistory {
	t.Helper()
	rows, err := h.Service.ConfigSvc.GetConfigHistory(1, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	return rows[0]
}
