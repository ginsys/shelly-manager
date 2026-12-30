package configuration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fitTemplate(t *testing.T, repo *mockRepository, name, scope, model, config string) *ServiceConfigTemplate {
	t.Helper()
	template := &ServiceConfigTemplate{Name: name, Scope: scope, DeviceType: model, Config: json.RawMessage(config)}
	require.NoError(t, repo.CreateTemplate(template))
	return template
}

func fitService(device ServiceDevice) (*ConfigurationService, *mockRepository) {
	repo := newMockRepository()
	device.ID = 1
	repo.devices[1] = &device
	return NewConfigurationService(repo, nil, nil), repo
}

func fitPaths(paths []FitPath) []string {
	out := []string{}
	for _, p := range paths {
		out = append(out, p.Path)
	}
	return out
}

func plug() FitDevice { return FitDevice{ID: 1, Model: "SHPLG-S", Generation: 1} }

const (
	// A Gen1 device cannot change its access point SSID.
	fitAPName  = `{"wifi":{"ap":{"ssid":"made-up-net"}}}`
	fitDevName = `{"system":{"device":{"name":"porch"}}}`
)

func TestFitTemplate_OtherModelIsBlocked(t *testing.T) {
	svc, repo := fitService(ServiceDevice{})
	template := fitTemplate(t, repo, "relays", ScopeDeviceType, "SHSW-25", fitDevName)

	fit, err := svc.FitTemplate(template, plug())

	require.NoError(t, err)
	assert.True(t, fit.OtherModel)
	assert.False(t, fit.Assigned)
}

func TestFitTemplate_GlobalTemplateNamesWhatTheModelLacks(t *testing.T) {
	svc, repo := fitService(ServiceDevice{})
	template := fitTemplate(t, repo, "rollers", ScopeGlobal, "", `{"roller":{"max_open_time":20}}`)

	roller, err := svc.FitTemplate(template, FitDevice{ID: 1, Model: "SHSW-25", Generation: 1})
	require.NoError(t, err)
	plain, err := svc.FitTemplate(template, plug())
	require.NoError(t, err)

	assert.Empty(t, roller.Blocked)
	assert.Empty(t, roller.NotOnModel)
	assert.Empty(t, plain.Blocked)
	require.Len(t, plain.NotOnModel, 1)
	assert.NotContains(t, plain.NotOnModel[0], "max_open_time", "a setting of ours has a form name")
}

func TestFitTemplate_AssignedDeviceIsReported(t *testing.T) {
	svc, repo := fitService(ServiceDevice{TemplateIDs: "[1]"})
	template := fitTemplate(t, repo, "name", ScopeGlobal, "", fitDevName)

	fit, err := svc.FitTemplate(template, plug())

	require.NoError(t, err)
	assert.True(t, fit.Assigned)
	assert.Empty(t, fit.Blocked)
}

// Apply sends the stored desired configuration, which can differ from the templates and overrides,
// for example after an import. It is the state of today; only the other side is built from them.
func TestFitTemplate_StoredConfigurationIsTodaysState(t *testing.T) {
	cases := []struct {
		name    string
		device  ServiceDevice
		blocked []string
	}{
		{"only the stored text has it and the add removes it", ServiceDevice{DesiredConfig: fitAPName}, []string{}},
		{"only the layers have it and the add stores it", ServiceDevice{Overrides: fitAPName}, []string{"wifi.ap.ssid"}},
		{"a device that uses it has what is stored", ServiceDevice{TemplateIDs: "[1]", DesiredConfig: fitAPName},
			[]string{"wifi.ap.ssid"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, repo := fitService(c.device)
			template := fitTemplate(t, repo, "name", ScopeGlobal, "", fitDevName)

			fit, err := svc.FitTemplate(template, plug())

			require.NoError(t, err)
			assert.Equal(t, c.blocked, fitPaths(fit.Blocked))
			assert.Empty(t, fit.AlreadyRefused)
		})
	}
}

// A device can hold a template of another model, so apply refuses what that template brings.
func TestFitTemplate_AssignedTemplateOfAnotherModelIsChecked(t *testing.T) {
	svc, repo := fitService(ServiceDevice{TemplateIDs: "[1]"})
	template := fitTemplate(t, repo, "rollers", ScopeDeviceType, "SHSW-25", `{"roller":{"max_open_time":20}}`)
	require.NoError(t, svc.RecomputeDesiredConfig(1))

	fit, err := svc.FitTemplate(template, plug())

	require.NoError(t, err)
	assert.True(t, fit.OtherModel)
	assert.NotEmpty(t, fit.NotOnModel)
}

func TestFitTemplate_AlreadyRefusedIsNotBlamedOnTheTemplate(t *testing.T) {
	cases := map[string]string{
		"another setting": fitDevName,
		"the same path":   `{"wifi":{"ap":{"ssid":"second-net"}}}`,
	}
	for name, config := range cases {
		t.Run(name, func(t *testing.T) {
			svc, repo := fitService(ServiceDevice{Overrides: fitAPName})
			template := fitTemplate(t, repo, "extra", ScopeGlobal, "", config)
			require.NoError(t, svc.RecomputeDesiredConfig(1))

			fit, err := svc.FitTemplate(template, plug())

			require.NoError(t, err)
			assert.Equal(t, []string{"wifi.ap.ssid"}, fitPaths(fit.AlreadyRefused))
			assert.Empty(t, fit.Blocked)
		})
	}
}

func TestFitTemplate_AssignedTemplateIsJudgedAtItsStoredPosition(t *testing.T) {
	svc, repo := fitService(ServiceDevice{TemplateIDs: "[1,2]"})
	first := fitTemplate(t, repo, "bad-time", ScopeGlobal, "", `{"system":{"sntp":{"server":"not a host"}}}`)
	fitTemplate(t, repo, "good-time", ScopeGlobal, "", `{"system":{"sntp":{"server":"time.example.test"}}}`)
	require.NoError(t, svc.RecomputeDesiredConfig(1))

	fit, err := svc.FitTemplate(first, plug())

	require.NoError(t, err)
	assert.Empty(t, fit.Blocked, "the later template overrides the bad value")
	assert.Empty(t, fit.AlreadyRefused)

	// Alone in front of nothing, the same value is refused: the position is what saves it.
	repo.devices[1].TemplateIDs = "[1]"
	require.NoError(t, svc.RecomputeDesiredConfig(1))
	fit, err = svc.FitTemplate(first, plug())
	require.NoError(t, err)
	assert.Equal(t, []string{"system.sntp.server"}, fitPaths(fit.Blocked))
}

// ginsys/shelly-manager#1105: apply names a whole section; the answer names each setting this template
// holds under it, and never a value.
func TestFitTemplate_NamesEachHeldSettingOfARefusedSection(t *testing.T) {
	svc, repo := fitService(ServiceDevice{})
	template := fitTemplate(t, repo, "tz", ScopeGlobal, "", `{"system":{"device":{"tz":"Made-up/Zone"}}}`)

	fit, err := svc.FitTemplate(template, plug())
	require.NoError(t, err)
	raw, err := json.Marshal(fit.Blocked)
	require.NoError(t, err)

	assert.JSONEq(t, `[{"path":"system","name":"System Settings","in_template":true,
		"settings":["System Settings › Device Settings › Timezone"]}]`, string(raw))
}

// A setting refused only because of what another template holds is not marked as one of this template.
func TestFitTemplate_MarksASettingTheTemplateDoesNotHold(t *testing.T) {
	svc, repo := fitService(ServiceDevice{})
	svc.SetLoginHooks(&fakeLoginHooks{}) // the server always has them, so apply can write a login
	first := fitTemplate(t, repo, "name only", ScopeGlobal, "", `{"auth":{"user":"made-up-user"}}`)
	second := fitTemplate(t, repo, "off", ScopeGlobal, "", `{"auth":{"enable":false}}`)
	repo.devices[1].TemplateIDs = fmt.Sprintf("[%d]", first.ID)

	fit, err := svc.FitTemplate(second, plug())
	require.NoError(t, err)
	raw, err := json.Marshal(fit.Blocked)
	require.NoError(t, err)

	require.Equal(t, []string{"auth.user"}, fitPaths(fit.Blocked))
	assert.Contains(t, string(raw), `"in_template":false`)
	assert.NotContains(t, string(raw), "made-up-user")
}

// A setting in a list is named with its number; the entry's id is not a setting.
func TestFitTemplate_NamesTheSettingsOfAListEntry(t *testing.T) {
	svc, repo := fitService(ServiceDevice{})
	template := fitTemplate(t, repo, "channels", ScopeGlobal, "",
		`{"relay":{"relays":[{"id":0,"name":"made-up-channel","default_state":"restore_last"}]}}`)

	fit, err := svc.FitTemplate(template, FitDevice{ID: 1, Model: "SHSW-1", Generation: 1})
	require.NoError(t, err)
	require.NotEmpty(t, fit.Blocked)
	raw, err := json.Marshal(fit.Blocked)
	require.NoError(t, err)

	assert.Contains(t, string(raw), "› Item 0")
	assert.NotContains(t, string(raw), "made-up-channel")
	assert.NotContains(t, string(raw), "› ID")
}

// A list entry is named as the form labels it; where a list pairs no channels, by its place.
func TestFitTemplate_NamesAListEntryAsTheFormDoes(t *testing.T) {
	for name, tc := range map[string]struct{ this, want string }{
		"by its channel": {`{"input":{"inputs":[{"id":1,"mode":"made-up"}]}}`, "› Item 1 › Mode"},
		"by its place where ids repeat": {
			`{"input":{"inputs":[{"id":1,"name":"a"},{"id":1,"mode":"made-up"}]}}`, "› Mode #2",
		},
	} {
		t.Run(name, func(t *testing.T) {
			svc, repo := fitService(ServiceDevice{})

			fit, err := svc.FitTemplate(fitTemplate(t, repo, "this", ScopeGlobal, "", tc.this),
				FitDevice{ID: 1, Model: "SHIX3-1", Generation: 1})

			require.NoError(t, err)
			for _, got := range fit.Blocked {
				if got.Path == "input.inputs[1].mode" {
					assert.True(t, strings.HasSuffix(got.Name, tc.want), got.Name)
					return
				}
			}
			t.Errorf("the mode is not refused: %+v", fit.Blocked)
		})
	}
}

// An entry that holds its id only is no cause where another layer holds a setting of the refused list.
func TestFitTemplate_AnIDAloneIsNoCauseBesideAnotherLayer(t *testing.T) {
	for name, tc := range map[string]struct {
		other string
		held  bool
	}{
		"another template holds a setting there": {`{"relay":{"relays":[{"id":0,"name":"made-up"}]}}`, false},
		"no other layer holds anything there":    {``, true},
	} {
		t.Run(name, func(t *testing.T) {
			svc, repo := fitService(ServiceDevice{})
			if tc.other != "" {
				first := fitTemplate(t, repo, "other", ScopeGlobal, "", tc.other)
				repo.devices[1].TemplateIDs = fmt.Sprintf("[%d]", first.ID)
			}
			this := `{"system":{"device":{"mode":"roller"}},"relay":{"relays":[{"id":0}]}}`

			fit, err := svc.FitTemplate(fitTemplate(t, repo, "this", ScopeGlobal, "", this),
				FitDevice{ID: 1, Model: "SHSW-25", Generation: 1})

			require.NoError(t, err)
			for _, got := range fit.Blocked {
				if strings.HasPrefix(got.Path, "relay.relays") {
					assert.Equal(t, tc.held, got.InTemplate, got.Path)
					assert.Equal(t, !tc.held, got.Elsewhere, got.Path)
					return
				}
			}
			t.Errorf("the relay list is not refused: %+v", fit.Blocked)
		})
	}
}

// Apply numbers a list entry by its place in the merged list, a template by its place in its own.
func TestFitTemplate_PairsListEntriesByChannel(t *testing.T) {
	i3 := FitDevice{ID: 1, Model: "SHIX3-1", Generation: 1}
	roller := FitDevice{ID: 1, Model: "SHSW-25", Generation: 1}
	for name, tc := range map[string]struct {
		other, this, path string
		held              bool
		device            FitDevice
	}{
		"an entry behind another template's": {
			`{"input":{"inputs":[{"id":0,"mode":"momentary"}]}}`, `{"input":{"inputs":[{"id":1,"mode":"made-up"}]}}`,
			"input.inputs[1].mode", true, i3,
		},
		"ids the template repeats": {
			``, `{"input":{"inputs":[{"id":1,"name":"a"},{"id":1,"mode":"made-up"}]}}`,
			"input.inputs[1].mode", true, i3,
		},
		"an entry another template holds": {
			`{"input":{"inputs":[{"id":0,"mode":"made-up"}]}}`, `{"input":{"inputs":[{"id":1,"mode":"momentary"}]}}`,
			"input.inputs[0].mode", false, i3,
		},
		"a channel the model does not have": {
			``, `{"relay":{"relays":[{"id":4}]}}`, "relay.relays[4].id", true, plug(),
		},
		"a refusal with its reason": {
			``, `{"system":{"device":{"mode":"roller"}},"relay":{"relays":[{"id":0,"name":"made-up"}]}}`,
			"relay.relays (the mode is roller)", true, roller,
		},
	} {
		t.Run(name, func(t *testing.T) {
			svc, repo := fitService(ServiceDevice{})
			if tc.other != "" {
				first := fitTemplate(t, repo, "other", ScopeGlobal, "", tc.other)
				repo.devices[1].TemplateIDs = fmt.Sprintf("[%d]", first.ID)
			}

			fit, err := svc.FitTemplate(fitTemplate(t, repo, "this", ScopeGlobal, "", tc.this), tc.device)
			require.NoError(t, err)

			for _, got := range fit.Blocked {
				if got.Path == tc.path {
					assert.Equal(t, tc.held, got.InTemplate, got.Name)
					assert.NotContains(t, got.Name, "[")
					return
				}
			}
			t.Errorf("%s is not refused: %+v", tc.path, fit.Blocked)
		})
	}
}

// A refused setting is said to come from elsewhere only where another layer holds it.
func TestFitTemplate_SaysAnotherTemplateHoldsARefusedSetting(t *testing.T) {
	svc, repo := fitService(ServiceDevice{})
	first := fitTemplate(t, repo, "other", ScopeGlobal, "", `{"wifi":{"ap":{"ssid":"made-up"}}}`)
	repo.devices[1].TemplateIDs = fmt.Sprintf("[%d]", first.ID)
	repo.devices[1].DesiredConfig = `{}`

	fit, err := svc.FitTemplate(fitTemplate(t, repo, "this", ScopeGlobal, "", `{"system":{"device":{"name":"porch"}}}`), plug())
	require.NoError(t, err)

	require.Equal(t, []string{"wifi.ap.ssid"}, fitPaths(fit.Blocked))
	assert.True(t, fit.Blocked[0].Elsewhere)
}

// The same for the device's own settings, and not for this template.
func TestFitTemplate_SaysWhichRefusalAnotherLayerHolds(t *testing.T) {
	for name, tc := range map[string]struct {
		overrides, this, path string
		elsewhere             bool
	}{
		"held by the device's own settings": {
			`{"wifi":{"ap":{"ssid":"made-up"}}}`, `{"system":{"device":{"name":"porch"}}}`, "wifi.ap.ssid", true,
		},
		"held by this template": {``, `{"wifi":{"ap":{"ssid":"made-up"}}}`, "wifi.ap.ssid", false},
	} {
		t.Run(name, func(t *testing.T) {
			svc, repo := fitService(ServiceDevice{Overrides: tc.overrides})

			fit, err := svc.FitTemplate(fitTemplate(t, repo, "this", ScopeGlobal, "", tc.this), plug())
			require.NoError(t, err)

			for _, got := range fit.Blocked {
				if got.Path == tc.path {
					assert.Equal(t, tc.elsewhere, got.Elsewhere, got.Name)
					return
				}
			}
			t.Errorf("%s is not refused: %+v", tc.path, fit.Blocked)
		})
	}
}

// An empty list is a setting of its own and no entry's id: the template that holds it brings the refusal.
func TestFitTemplate_AnEmptyListTheTemplateHoldsIsItsOwn(t *testing.T) {
	for name, tc := range map[string]struct {
		other, this, path, model string
	}{
		"in place of another template's list": {
			`{"actions":[{"name":"btn_on_url","index":0,"enabled":false}]}`, `{"actions":[]}`, "actions", "SHIX3-1",
		},
		"beside an entry's id": {
			`{"relay":{"relays":[{"id":0,"name":"made-up"}]}}`,
			`{"system":{"device":{"mode":"roller"}},"relay":{"relays":[{"id":0,"schedule_rules":[]}]}}`,
			"relay.relays", "SHSW-25",
		},
	} {
		t.Run(name, func(t *testing.T) {
			svc, repo := fitService(ServiceDevice{})
			first := fitTemplate(t, repo, "other", ScopeGlobal, "", tc.other)
			repo.devices[1].TemplateIDs = fmt.Sprintf("[%d]", first.ID)

			fit, err := svc.FitTemplate(fitTemplate(t, repo, "this", ScopeGlobal, "", tc.this),
				FitDevice{ID: 1, Model: tc.model, Generation: 1})

			require.NoError(t, err)
			for _, got := range fit.Blocked {
				if path, _, _ := strings.Cut(got.Path, " ("); path == tc.path {
					assert.True(t, got.InTemplate, got.Path)
					assert.False(t, got.Elsewhere, got.Path)
					return
				}
			}
			t.Errorf("%s is not refused: %+v", tc.path, fit.Blocked)
		})
	}
}

// What apply refuses without the template is not this template's doing, so none of its settings is named.
func TestFitTemplate_NamesNoSettingOfASectionRefusedWithoutTheTemplate(t *testing.T) {
	svc, repo := fitService(ServiceDevice{DesiredConfig: `{"system":{"debug":{"level":2}}}`})
	template := fitTemplate(t, repo, "tz", ScopeGlobal, "", `{"system":{"device":{"tz":"Made-up/Zone"}}}`)

	fit, err := svc.FitTemplate(template, plug())
	require.NoError(t, err)

	require.Equal(t, []string{"system"}, fitPaths(fit.AlreadyRefused))
	assert.Empty(t, fit.AlreadyRefused[0].Settings)
}

// A Gen2 device takes an MQTT password only with a user, which an override can hold.
func TestFitTemplate_ChecksTheMergedResult(t *testing.T) {
	device := FitDevice{ID: 1, Model: "SNSW-001X16EU", Generation: 2}
	svc, repo := fitService(ServiceDevice{})
	template := fitTemplate(t, repo, "secret", ScopeGlobal, "", `{"mqtt":{"pass":"made-up-pass"}}`)

	alone, err := svc.FitTemplate(template, device)
	require.NoError(t, err)
	repo.devices[1].Overrides = `{"mqtt":{"user":"porch"}}`
	merged, err := svc.FitTemplate(template, device)
	require.NoError(t, err)

	assert.Equal(t, []string{"mqtt.pass"}, fitPaths(alone.Blocked))
	assert.Empty(t, merged.Blocked)
}

// What the read reports for a template is what apply refuses once the template is on the device.
func TestFitTemplate_AgreesWithApply(t *testing.T) {
	templates := []string{
		fitDevName,
		fitAPName,
		`{"roller":{"max_open_time":20}}`,
		`{"dimming":{"min_brightness":10},"mqtt":{"keep_alive":60}}`,
		`{"system":{"sntp":{"server":"not a host"}}}`,
		`{"cloud":{"enable":false,"server":"cloud.example.test"}}`,
	}
	for _, model := range []string{"SHPLG-S", "SHSW-25", "SHDM-2", "SHIX3-1"} {
		for _, config := range templates {
			t.Run(model+" "+config, func(t *testing.T) {
				svc, repo := fitService(ServiceDevice{})
				template := fitTemplate(t, repo, "t", ScopeGlobal, "", config)
				fit, err := svc.FitTemplate(template, FitDevice{ID: 1, Model: model, Generation: 1})
				require.NoError(t, err)
				require.NoError(t, svc.AddTemplateToDevice(1, template.ID, -1))

				_, applyErr := svc.ApplyDesiredConfig(context.Background(), 1, newFakeGen1Device(), model)

				reported := append(fitPaths(fit.Blocked), fitPaths(fit.AlreadyRefused)...)
				if len(reported) == 0 {
					assert.False(t, errors.Is(applyErr, ErrUnsupportedSettings), "apply refused: %v", applyErr)
					return
				}
				require.ErrorIs(t, applyErr, ErrUnsupportedSettings)
				sort.Strings(reported)
				refusal, _, _ := strings.Cut(applyErr.Error(), "; not on this model: ")
				assert.Equal(t, ErrUnsupportedSettings.Error()+": "+strings.Join(reported, ", "), refusal)
			})
		}
	}
}

func TestFitTemplate_UnknownGeneration(t *testing.T) {
	svc, repo := fitService(ServiceDevice{})
	template := fitTemplate(t, repo, "name", ScopeGlobal, "", fitDevName)

	for _, generation := range []int{0, 4} {
		fit, err := svc.FitTemplate(template, FitDevice{ID: 1, Model: "SHPLG-S", Generation: generation})

		require.NoError(t, err)
		assert.True(t, fit.UnknownGeneration, "generation %d", generation)
	}
}

func TestFitTemplate_BadRecordIsNamedWithoutItsValue(t *testing.T) {
	const secret = "made-up-pass"
	cases := []struct {
		name   string
		device ServiceDevice
		fit    FitDevice
		other  string // a second template in the chain, "" for none
		want   string
	}{
		{"settings", ServiceDevice{}, FitDevice{ID: 1, Generation: 1, SettingsUnreadable: true}, "", "its settings cannot be read"},
		{"template ids", ServiceDevice{TemplateIDs: `{` + secret}, plug(), "", "its list of templates cannot be read"},
		{"missing template", ServiceDevice{TemplateIDs: `[99]`}, plug(), "", "one of its templates (number 99) cannot be read"},
		{"template config", ServiceDevice{TemplateIDs: `[2]`}, plug(), `{` + secret, `its template "broken" cannot be read`},
		{"overrides", ServiceDevice{Overrides: `{"mqtt":` + secret}, plug(), "", "its overrides cannot be read"},
		{"stored configuration", ServiceDevice{DesiredConfig: `{"` + secret + `":1}`}, plug(), "",
			"its stored configuration cannot be read"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, repo := fitService(c.device)
			template := fitTemplate(t, repo, "name", ScopeGlobal, "", fitDevName)
			if c.other != "" {
				fitTemplate(t, repo, "broken", ScopeGlobal, "", c.other)
			}

			fit, err := svc.FitTemplate(template, c.fit)

			require.NoError(t, err)
			assert.Equal(t, c.want, fit.CheckFailed)
			answer, err := json.Marshal(fit)
			require.NoError(t, err)
			assert.NotContains(t, string(answer), secret)
		})
	}
}

// The check runs on a configuration that holds passwords; the answer holds paths and names only.
func TestFitTemplate_AnswerHoldsNoSecret(t *testing.T) {
	svc, repo := fitService(ServiceDevice{Overrides: `{"wifi":{"ap":{"ssid":"made-up-net","pass":"made-up-ap-pass"}}}`})
	template := fitTemplate(t, repo, "login", ScopeGlobal, "",
		`{"auth":{"user":"porch","pass":"made-up-login-pass"},"mqtt":{"pass":"made-up-mqtt-pass"}}`)

	fit, err := svc.FitTemplate(template, plug())
	require.NoError(t, err)

	answer, err := json.Marshal(fit)
	require.NoError(t, err)
	for _, value := range []string{"made-up-ap-pass", "made-up-login-pass", "made-up-mqtt-pass", "made-up-net"} {
		assert.NotContains(t, string(answer), value)
	}
	assert.NotEmpty(t, fit.Blocked)
}
