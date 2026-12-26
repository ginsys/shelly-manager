package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

// gen1ModelReadings holds a made-up /settings document for each supported first-generation model,
// with the keys such a model reports. The shared keys are added to each.
var gen1ModelReadings = []struct{ name, model, keys string }{
	{"1", "SHSW-1", `"relays":[{"name":"Lamp","default_state":"off","auto_on":0,"auto_off":0,"btn_type":"toggle","btn_reverse":0,"schedule":false,"schedule_rules":[]}]`},
	{"1PM", "SHSW-PM", `"max_power":1800,"relays":[{"name":"Lamp","default_state":"last","auto_on":0,"auto_off":30,"btn_type":"edge","btn_reverse":1,"schedule":false,"schedule_rules":[]}]`},
	{"2.5 relay", "SHSW-25", `"mode":"relay","relays":[{"name":"Lamp","default_state":"on","btn_type":"toggle","max_power":1000},{"name":"Fan","default_state":"off","auto_off":30,"max_power":1000}],"rollers":[{"maxtime_open":20,"maxtime_close":20}]`},
	{"2.5 roller", "SHSW-25", `"mode":"roller","max_power":900,"relays":[{"name":"up"},{"name":"down"}],"rollers":[{"maxtime_open":20,"maxtime_close":21,"swap":false,"swap_inputs":false,"input_mode":"openclose"}]`},
	{"Plug S", "SHPLG-S", `"max_power":2500,"led_status_disable":false,"led_power_disable":true,"relays":[{"name":"Lamp","default_state":"last"}]`},
	{"Plug", "SHPLG-1", `"led_status_disable":true,"relays":[{"name":"Lamp","default_state":"last"}]`},
	{"i3", "SHIX3-1", `"inputs":[{"name":"a","btn_type":"momentary","btn_reverse":0},{"name":"b","btn_type":"toggle","btn_reverse":1},{"name":"c","btn_type":"momentary","btn_reverse":0}]`},
	{"Dimmer", "SHDM-1", `"led_status_disable":true,"transition":400,"min_brightness":3,"fade_rate":2,"pulse_mode":1,"warm_up":{"enabled":false,"brightness":50,"time":100},"night_mode":{"enabled":false,"start_time":"22:00","end_time":"07:00","brightness":20},"lights":[{"name":"Hall","default_state":"off"}]`},
	{"Dimmer 2", "SHDM-2", `"transition":400,"zcross_debounce":100,"min_brightness":3,"lights":[{"default_state":"on"}]`},
	{"RGBW2", "SHRGBW2", `"mode":"color","lights":[{"default_state":"on","effect":0}]`},
	{"Bulb", "SHBLB-1", `"mode":"white","lights":[{"default_state":"on"}]`},
	{"Duo", "SHBDUO-1", `"transition":500,"night_mode":{"enabled":true,"start_time":"22:00","end_time":"07:00","brightness":10},"lights":[{"default_state":"on"}]`},
	{"Vintage", "SHVIN-1", `"transition":500,"lights":[{"default_state":"on"}]`},
}

const gen1SharedKeys = `"discoverable":false,"eco_mode_enabled":true,"timezone":"Europe/Brussels","lat":50.5,"lng":4.5,
	"wifi_sta":{"enabled":true,"ssid":"testnet","ipv4_method":"dhcp"},"wifi_ap":{"enabled":false,"ssid":"shelly"},
	"mqtt":{"enable":false,"server":"192.0.2.53:1883","clean_session":true,"keep_alive":60,"update_period":30},
	"coiot":{"enabled":true,"update_period":15,"peer":""},"sntp":{"server":"time.example.net"},
	"cloud":{"enabled":false},"login":{"enabled":false,"username":"admin"}`

func asDocument(t *testing.T, v any) map[string]any {
	t.Helper()
	out, err := json.Marshal(v)
	require.NoError(t, err)
	var document map[string]any
	require.NoError(t, json.Unmarshal(out, &document))
	return document
}

// For every supported model the typed read gives what apply's reader gives: only the light channels,
// which the form has no place for, and the section of the other device mode are not shown.
func TestTypedReadGivesWhatApplyReads(t *testing.T) {
	for _, c := range gen1ModelReadings {
		t.Run(c.name, func(t *testing.T) {
			document := "{" + gen1SharedKeys + "," + c.keys + "}"
			stored, err := configuration.NewGen1Converter(nil).FromAPIConfig(json.RawMessage(document), c.model)
			require.NoError(t, err)
			want := asDocument(t, stored)
			delete(want, "light")
			switch c.name {
			case "2.5 relay":
				delete(want, "roller")
			case "2.5 roller":
				delete(want, "relay")
			}

			typed, _ := readTyped(t, c.model, document)
			got := asDocument(t, typed)
			delete(got, "raw")

			assert.Equal(t, want, got)
		})
	}
}

// The eco mode is a setting of the form, so a reading that changed it names it, and two equal
// readings name nothing.
func TestTypedReadSinceBeforeNamesTheEcoMode(t *testing.T) {
	const off = `{"name":"Porch","unixtime":1000,"eco_mode_enabled":false,"relays":[{"name":"Lamp"}]}`
	const on = `{"name":"Porch","unixtime":2000,"eco_mode_enabled":true,"relays":[{"name":"Lamp"}]}`
	h, id, read := typedPlug(t)
	read(off)
	read(off)
	since, _ := sinceBefore(t, h, id)
	assert.JSONEq(t, `{"changed":false}`, string(since))

	read(on)

	since, _ = sinceBefore(t, h, id)
	var got struct {
		Settings []struct {
			Path     string `json:"path"`
			Expected any    `json:"expected"`
			Actual   any    `json:"actual"`
		} `json:"settings"`
	}
	require.NoError(t, json.Unmarshal(since, &got), string(since))
	require.Len(t, got.Settings, 1, string(since))
	assert.Equal(t, "system.device.eco_mode", got.Settings[0].Path)
	assert.Equal(t, false, got.Settings[0].Expected)
	assert.Equal(t, true, got.Settings[0].Actual)
}

// The typed configuration of a Gen1 device holds relay values per relay. A template that asks for one
// value for all relays is one apply refuses, as before.
func TestTemplateWithAnAllRelayValueIsStillRefused(t *testing.T) {
	h, cleanup := setupTemplateScopeHandler(t)
	defer cleanup()
	created := httptest.NewRecorder()
	h.CreateNewConfigTemplate(created, httptest.NewRequest(http.MethodPost, "/api/v1/config/templates/new",
		strings.NewReader(`{"name":"all","scope":"global","config":{"relay":{"default_state":"off"}}}`)))
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	require.NoError(t, h.DB.AddDevice(&database.Device{Name: "Porch", Type: "SHSW-1", IP: "192.0.2.10",
		MAC: "AABBCC000001", Settings: `{"model":"SHSW-1","gen":1}`}))

	w := getTemplateFit(h, "?template_id=1")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"blocked":[{"path":"relay",`)
}

// A template made from a reading, without the passwords and what is one device's own, asks for
// nothing that apply refuses on that model, but for one known limit: the user name of a login that is
// off. The dialog starts the login section unticked.
func TestTemplateFromATypedReadFitsItsModel(t *testing.T) {
	for _, c := range gen1ModelReadings {
		t.Run(c.name, func(t *testing.T) {
			h, cleanup := setupTemplateScopeHandler(t)
			defer cleanup()
			typed, _ := readTyped(t, c.model, "{"+gen1SharedKeys+","+c.keys+"}")

			config := asDocument(t, typed)
			stripForCompare(config)
			body, err := json.Marshal(map[string]any{"name": "from import", "scope": "global", "config": config})
			require.NoError(t, err)
			created := httptest.NewRecorder()
			h.CreateNewConfigTemplate(created,
				httptest.NewRequest(http.MethodPost, "/api/v1/config/templates/new", strings.NewReader(string(body))))
			require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
			require.NoError(t, h.DB.AddDevice(&database.Device{Name: "Porch", Type: c.model, IP: "192.0.2.10",
				MAC: "AABBCC000001", Settings: `{"model":"` + c.model + `","gen":1}`}))

			w := getTemplateFit(h, "?template_id=1")
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var got struct {
				Data struct {
					Devices []TemplateFitDevice `json:"devices"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
			require.Len(t, got.Data.Devices, 1)
			assert.Empty(t, got.Data.Devices[0].CheckFailed)
			var refused []string
			for _, blocked := range got.Data.Devices[0].Blocked {
				refused = append(refused, blocked.Path)
			}
			assert.Equal(t, []string{"auth.user"}, refused)
		})
	}
}
