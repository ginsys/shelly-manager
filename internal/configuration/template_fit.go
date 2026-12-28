package configuration

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// FitDevice is what FitTemplate needs to know of a device besides what the repository holds for it.
// The model and the generation are the ones apply would use.
type FitDevice struct {
	ID         uint
	Model      string
	Generation int
	// SettingsUnreadable says the stored settings do not parse, so apply could build no client.
	SettingsUnreadable bool
}

// FitPath is one setting apply would refuse: its path, and the name the forms give it.
type FitPath struct {
	Path string `json:"path"`
	Name string `json:"name"`
	// InTemplate says the template holds a value at or under the path; without one, another template or
	// an override brings the setting. Settings names each one the template holds under a section.
	InTemplate bool     `json:"in_template"`
	Settings   []string `json:"settings,omitempty"`
}

// TemplateFit says how one template goes with one device.
type TemplateFit struct {
	Assigned bool `json:"assigned"`
	// OtherModel is set for a device_type template of another model, UnknownGeneration for a device
	// whose generation apply cannot work with.
	OtherModel        bool `json:"other_model"`
	UnknownGeneration bool `json:"unknown_generation"`
	// Blocked are the settings apply refuses only with this template on the device. AlreadyRefused are
	// those it refuses without the template too. With the template on, apply refuses both.
	Blocked        []FitPath `json:"blocked"`
	AlreadyRefused []FitPath `json:"already_refused"`
	// CheckFailed names the stored record that kept the check from running. It holds no stored value.
	CheckFailed string `json:"check_failed,omitempty"`
}

// FitTemplate compares what apply would refuse for the device with the template and without it. The
// state the device has today is its stored desired configuration; the other one is built from its
// templates and overrides, as an add (the template last) or a remove would store it. It reads the
// repository only and contacts no device.
func (s *ConfigurationService) FitTemplate(template *ServiceConfigTemplate, device FitDevice) (TemplateFit, error) {
	fit := TemplateFit{Blocked: []FitPath{}, AlreadyRefused: []FitPath{}}

	record, err := s.repo.GetDevice(device.ID)
	if err != nil {
		return fit, fmt.Errorf("failed to get device: %w", err)
	}
	ids, err := s.parseTemplateIDs(record.TemplateIDs)
	if err != nil {
		fit.CheckFailed = "its list of templates cannot be read"
		return fit, nil
	}
	fit.Assigned = slices.Contains(ids, template.ID)
	if !fit.Assigned {
		ids = append(ids, template.ID)
	}
	if device.SettingsUnreadable {
		fit.CheckFailed = "its settings cannot be read"
		return fit, nil
	}

	// The chain is read here and not with GetDeviceTemplates, which leaves an unreadable template out.
	var with, without []ConfigLayer
	var own []string
	for _, id := range ids {
		tmpl := template
		if id != template.ID {
			tmpl, err = s.repo.GetTemplate(id)
			if provider.IsLockTimeout(err) {
				return fit, fmt.Errorf("failed to get template: %w", err)
			}
			if err != nil {
				fit.CheckFailed = fmt.Sprintf("one of its templates (number %d) cannot be read", id)
				return fit, nil
			}
		}
		var config DeviceConfiguration
		if json.Unmarshal(tmpl.Config, &config) != nil {
			fit.CheckFailed = fmt.Sprintf("its template %q cannot be read", tmpl.Name)
			return fit, nil
		}
		layer := ConfigLayer{Name: tmpl.Name, Config: &config}
		with = append(with, layer)
		if id != template.ID {
			without = append(without, layer)
		} else {
			own = heldSettings(&config)
		}
	}
	if record.Overrides != "" && json.Unmarshal([]byte(record.Overrides), &DeviceConfiguration{}) != nil {
		fit.CheckFailed = "its overrides cannot be read"
		return fit, nil
	}
	if layer, ok := overrideLayer(record.Overrides); ok {
		with = append(with, layer)
		without = append(without, layer)
	}

	if device.Generation < 1 || device.Generation > 3 {
		fit.UnknownGeneration = true
		return fit, nil
	}
	fit.OtherModel = template.Scope == ScopeDeviceType && template.DeviceType != device.Model

	// Today's state is the stored desired configuration, which is what apply sends. It can differ from
	// the templates and overrides.
	stored, err := parseComparableDesiredConfig(record.DesiredConfig)
	if err != nil {
		fit.CheckFailed = "its stored configuration cannot be read"
		return fit, nil
	}

	_, check := s.checkFor(device.Generation, s.loginHooks != nil)
	// What apply would refuse once an add or a remove has stored these layers: the recompute's and
	// apply's own steps.
	refusedAfterStoring := func(layers []ConfigLayer) ([]string, error) {
		raw, mergeErr := s.desiredFromLayers(layers)
		if mergeErr != nil {
			return nil, mergeErr
		}
		desired, parseErr := parseComparableDesiredConfig(string(raw))
		if parseErr != nil {
			return nil, parseErr
		}
		return check(desired, device.Model)
	}

	// The error is not passed on or logged: its text can quote a stored value.
	failed := func() (TemplateFit, error) {
		s.logger.WithFields(map[string]any{"device_id": device.ID, "component": "config_service"}).
			Warn("Could not check a template against a device")
		fit.CheckFailed = "the settings check could not run"
		return fit, nil
	}
	today, err := check(stored, device.Model)
	if err != nil {
		return failed()
	}
	// before is what apply refuses without the template, after with it.
	before, after := today, today
	switch {
	case fit.Assigned:
		before, err = refusedAfterStoring(without)
	case !fit.OtherModel:
		// A template of another model is not offered, so it is not put to the check.
		after, err = refusedAfterStoring(with)
	}
	if err != nil {
		return failed()
	}

	names := GetDeviceConfigurationSchema("")
	for _, path := range after {
		named := fitPath(names, path, own)
		if slices.Contains(before, path) {
			fit.AlreadyRefused = append(fit.AlreadyRefused, named)
		} else {
			fit.Blocked = append(fit.Blocked, named)
		}
	}
	return fit, nil
}

// fitPath names a refused path, and what of it is among the settings held. It gives names only, never
// a value.
func fitPath(schema map[string]interface{}, path string, held []string) FitPath {
	named := FitPath{Path: path, Name: settingName(schema, path)}
	at := strings.NewReplacer("[", ".", "]", "").Replace(path)
	for _, setting := range held {
		switch {
		case setting == at:
			named.InTemplate = true
		case strings.HasPrefix(setting, at+"."):
			named.InTemplate = true
			named.Settings = append(named.Settings, settingName(schema, setting))
		}
	}
	return named
}

// heldSettings are the paths of the values a configuration holds, sorted, with a list entry by its
// position. An entry's id says which entry it is and is no setting.
func heldSettings(config *DeviceConfiguration) []string {
	var tree map[string]any
	raw, err := json.Marshal(config)
	if err != nil || json.Unmarshal(raw, &tree) != nil {
		return nil
	}
	var held []string
	var walk func(path string, value any)
	walk = func(path string, value any) {
		switch node := value.(type) {
		case nil:
		case map[string]any:
			for key, child := range node {
				walk(strings.TrimPrefix(path+"."+key, "."), child)
			}
		case []any:
			if len(node) == 0 {
				held = append(held, path)
				return
			}
			for i, child := range node {
				entry, ok := child.(map[string]any)
				if !ok {
					held = append(held, path)
					return
				}
				delete(entry, "id")
				walk(fmt.Sprintf("%s.%d", path, i), entry)
			}
		default:
			held = append(held, path)
		}
	}
	walk("", tree)
	slices.Sort(held)
	return held
}

// settingName is the name the forms give a path, such as "MQTT Settings › Port", with the number of
// the channel or entry in a list. A path the schema does not have, such as a key of the Gen1 API,
// stays as it is.
func settingName(schema map[string]interface{}, path string) string {
	node, number := schema, ""
	var titles []string
	for _, part := range strings.Split(path, ".") {
		segment, index, indexed := strings.Cut(part, "[")
		if indexed {
			index = strings.TrimSuffix(index, "]")
		} else if _, err := strconv.Atoi(segment); err == nil {
			index, indexed = segment, true
			segment = ""
		}
		if n, err := strconv.Atoi(index); indexed && err == nil {
			number = fmt.Sprintf(" #%d", n+1)
		}
		if segment == "" {
			continue
		}
		if items, ok := node["items"].(map[string]interface{}); ok {
			node = items
		}
		child, _ := schemaProperties(node)[segment].(map[string]interface{})
		title, ok := child["title"].(string)
		if !ok {
			return path
		}
		titles = append(titles, title)
		node = child
	}
	return strings.Join(titles, " › ") + number
}
