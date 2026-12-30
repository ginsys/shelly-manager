package configuration

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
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
	// Name is how a note names the device. Reading is its stored settings as read, or nil.
	Name    string
	Reading json.RawMessage
}

// FitPath is one setting apply would refuse: its path, and the name the forms give it.
type FitPath struct {
	Path string `json:"path"`
	Name string `json:"name"`
	// InTemplate says the template holds a value at or under the path. Settings names each one the
	// template holds under a section. Elsewhere says the template holds none and another template or
	// the device's own settings do.
	InTemplate bool     `json:"in_template"`
	Settings   []string `json:"settings,omitempty"`
	Elsewhere  bool     `json:"elsewhere,omitempty"`
	// setting says that what is held there is more than entry ids.
	setting bool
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
	// OlderFirmware names the template's settings that the device's firmware does not have. A send
	// leaves them out and sends the rest.
	OlderFirmware []string `json:"older_firmware,omitempty"`
	// NotOnModel names the template's settings that the device's model does not have. A send leaves
	// them out and sends the rest.
	NotOnModel []string `json:"not_on_model,omitempty"`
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
	var own, others []string
	var mine *DeviceConfiguration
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
			others = append(others, heldSettings(&config)...)
		} else {
			own, mine = heldSettings(&config), &config
		}
	}
	if record.Overrides != "" && json.Unmarshal([]byte(record.Overrides), &DeviceConfiguration{}) != nil {
		fit.CheckFailed = "its overrides cannot be read"
		return fit, nil
	}
	if layer, ok := overrideLayer(record.Overrides); ok {
		with = append(with, layer)
		without = append(without, layer)
		others = append(others, heldSettings(layer.Config)...)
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
	// What apply refuses of a configuration, with a list entry by its channel: its place moves between
	// layers. paired are the lists named that way.
	paired := map[string][]int{}
	refused := func(config *DeviceConfiguration) ([]string, error) {
		if device.Generation == 1 {
			config, _ = withoutModelLacks(config, device.Model)
		}
		paths, checkErr := check(config, device.Model)
		channels := listChannels(config)
		maps.Copy(paired, channels)
		for i := range paths {
			paths[i] = byChannel(paths[i], channels)
		}
		return paths, checkErr
	}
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
		return refused(desired)
	}

	// The error is not passed on or logged: its text can quote a stored value.
	failed := func() (TemplateFit, error) {
		s.logger.WithFields(map[string]any{"device_id": device.ID, "component": "config_service"}).
			Warn("Could not check a template against a device")
		fit.CheckFailed = "the settings check could not run"
		return fit, nil
	}
	today, err := refused(stored)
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
		named := fitPath(names, path, own, paired)
		brought := fitPath(names, path, others, paired)
		// An entry's id alone is no cause where another layer holds a setting there.
		if !named.setting && brought.setting {
			named.InTemplate = false
		}
		named.Elsewhere = !named.InTemplate && brought.InTemplate
		if slices.Contains(before, path) {
			// Which of a section's settings are refused without the template is not known.
			named.Settings = nil
			fit.AlreadyRefused = append(fit.AlreadyRefused, named)
		} else {
			fit.Blocked = append(fit.Blocked, named)
		}
	}
	// A send to a first generation device leaves out what its firmware does not have. What apply
	// refuses with the template, and what the model does not have, is no such setting, and a template
	// of another model that is not assigned gets no such note.
	if device.Generation == 1 && (fit.Assigned || !fit.OtherModel) {
		had, lacked := withoutModelLacks(mine, device.Model)
		_, left := withoutUnreported(had, device.Reading,
			unreportedExcept(slices.Concat(after, modelLacks(device.Model))))
		fit.OlderFirmware, fit.NotOnModel = left.Settings, lacked
	}
	return fit, nil
}

// fitPath names a refused path, and what of it is among the settings held. It gives names only, never
// a value.
func fitPath(schema map[string]interface{}, path string, held []string, paired map[string][]int) FitPath {
	// A reason, such as "(the mode is roller)", is no part of the setting.
	plain, _, _ := strings.Cut(path, " (")
	named := FitPath{Path: path, Name: settingName(schema, plain, paired) + strings.TrimPrefix(path, plain)}
	at := strings.NewReplacer("[", ".", "]", "").Replace(plain)
	for _, setting := range held {
		switch {
		case setting == at:
			named.InTemplate, named.setting = true, true
		case strings.HasPrefix(setting, at+"."):
			named.InTemplate = true
			// An entry's id says which entry it is and is no setting to name.
			if !strings.HasSuffix(setting, ".id") {
				named.setting = true
				named.Settings = append(named.Settings, settingName(schema, setting, paired))
			}
		}
	}
	return named
}

// listChannels are the channel ids of the lists the merge pairs by channel. A list that repeats an id
// has none, and its entries keep their places.
func listChannels(config *DeviceConfiguration) map[string][]int {
	channels := map[string][]int{}
	add := func(path string, list any) {
		if ids, ok := channelIDs(reflect.ValueOf(list)); ok {
			channels[path] = ids
		}
	}
	if config.Relay != nil {
		add("relay.relays", config.Relay.Relays)
	}
	if config.Input != nil {
		add("input.inputs", config.Input.Inputs)
	}
	if config.Light != nil {
		add("light.lights", config.Light.Lights)
	}
	return channels
}

// byChannel puts the channel of a list entry in a path, "list[2]" or "list.2", where its place was.
func byChannel(path string, channels map[string][]int) string {
	list, rest, bracketed := strings.Cut(path, "[")
	if !bracketed {
		return originalChannelPath(path, channels)
	}
	place, tail, _ := strings.Cut(rest, "]")
	n, err := strconv.Atoi(place)
	if ids := channels[list]; err == nil && n >= 0 && n < len(ids) {
		return fmt.Sprintf("%s[%d]%s", list, ids[n], tail)
	}
	return path
}

// heldSettings are the paths of the values a configuration holds, sorted, with a list entry by its
// channel.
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
				walk(fmt.Sprintf("%s.%d", path, i), entry)
			}
		default:
			held = append(held, path)
		}
	}
	walk("", tree)
	channels := listChannels(config)
	for i := range held {
		held[i] = byChannel(held[i], channels)
	}
	slices.Sort(held)
	return held
}

// settingName is the name the forms give a path, such as "MQTT Settings › Port". An entry of a list
// paired by channel is "Item" and its channel, as the forms label it; an entry of another list is
// numbered by its place. A path the schema does not have, such as a key of the Gen1 API, stays as it is.
func settingName(schema map[string]interface{}, path string, paired map[string][]int) string {
	node, number := schema, ""
	var keys, titles []string
	for _, part := range strings.Split(path, ".") {
		segment, index, indexed := strings.Cut(part, "[")
		if indexed {
			index = strings.TrimSuffix(index, "]")
		} else if _, err := strconv.Atoi(segment); err == nil {
			index, indexed = segment, true
			segment = ""
		}
		if segment != "" {
			if items, ok := node["items"].(map[string]interface{}); ok {
				node = items
			}
			child, _ := schemaProperties(node)[segment].(map[string]interface{})
			if child == nil {
				return path
			}
			title, ok := child["title"].(string)
			if !ok {
				// The form's own label for a field without a title.
				title = strings.ToUpper(segment[:1]) + strings.ReplaceAll(segment[1:], "_", " ")
			}
			keys, titles = append(keys, segment), append(titles, title)
			node = child
		}
		if n, err := strconv.Atoi(index); indexed && err == nil {
			if _, byID := paired[strings.Join(keys, ".")]; byID {
				titles = append(titles, fmt.Sprintf("Item %d", n))
			} else {
				number = fmt.Sprintf(" #%d", n+1)
			}
		}
	}
	return strings.Join(titles, " › ") + number
}
