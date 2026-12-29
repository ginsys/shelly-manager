package configuration

import (
	"reflect"
	"strings"
	"testing"
)

// notOnByPath collects the x-not-on list of every node of a schema, by dotted path ("[]" for the
// items of a list).
func notOnByPath(path string, node map[string]interface{}, out map[string][]NotOnType) {
	if types, ok := node[SchemaKeyNotOn].([]NotOnType); ok {
		out[path] = types
	}
	join := func(name string) string {
		if path == "" {
			return name
		}
		return path + "." + name
	}
	if props, ok := node["properties"].(map[string]interface{}); ok {
		for name, child := range props {
			notOnByPath(join(name), child.(map[string]interface{}), out)
		}
	}
	if items, ok := node["items"].(map[string]interface{}); ok {
		notOnByPath(path+"[]", items, out)
	}
}

func notesFor(devices ...FitDevice) (map[string][]NotOnType, TypeCheck) {
	schema := GetTemplateConfigurationSchema()
	AnnotateNotOn(schema, devices)
	notes := map[string][]NotOnType{}
	notOnByPath("", schema, notes)
	check, _ := schema[SchemaKeyTypeCheck].(TypeCheck)
	return notes, check
}

var (
	plugS = FitDevice{Model: "SHPLG-S", Generation: 1}
	i3    = FitDevice{Model: "SHIX3-1", Generation: 1}
	plus1 = FitDevice{Model: gen2TestModel, Generation: 2}
)

func TestNotOn_AFieldOneTypeLacksNamesItWithItsDevices(t *testing.T) {
	// The Plug S has a power limit, the i3 has no power metering.
	notes, check := notesFor(plugS, i3, i3)
	want := []NotOnType{{DeviceType: "SHIX3-1", Name: "Shelly i3", Devices: 2}}
	if got := notes["power_metering"]; !reflect.DeepEqual(got, want) {
		t.Errorf("power_metering: got %v, want %v", got, want)
	}
	// None of the three has a stored reading.
	if check != (TypeCheck{Devices: 3, Unread: 3}) {
		t.Errorf("type check: got %+v", check)
	}
	// Both types take the broker address.
	if got := notes["mqtt.server"]; got != nil {
		t.Errorf("mqtt.server: every type takes it, got %v", got)
	}
	// Neither takes a cloud server, which only a Gen2 device does: both, sorted by name.
	want = []NotOnType{
		{DeviceType: "SHPLG-S", Name: "Shelly Plug S", Devices: 1},
		{DeviceType: "SHIX3-1", Name: "Shelly i3", Devices: 2},
	}
	if got := notes["cloud.server"]; !reflect.DeepEqual(got, want) {
		t.Errorf("cloud.server: got %v, want %v", got, want)
	}
}

func TestNotOn_ASectionATypeLacksHasOneNoteAtTheSection(t *testing.T) {
	notes, _ := notesFor(plugS)
	if len(notes["roller"]) != 1 {
		t.Fatalf("roller: a plug has no roller, got %v", notes["roller"])
	}
	for path := range notes {
		if strings.HasPrefix(path, "roller.") {
			t.Errorf("%s: the note of the section already says it", path)
		}
	}
}

func TestNotOn_NoFieldGen2ApplyWritesIsNotedForAGen2Type(t *testing.T) {
	notes, _ := notesFor(plus1)
	if len(notes) == 0 {
		t.Fatal("a Gen2 device lacks Gen1 settings, so the template form has notes")
	}
	for path := range notes {
		for written := range gen2ApplicablePaths {
			if written == path || strings.HasPrefix(written, path+".") || strings.HasPrefix(written, path+"[]") {
				t.Errorf("%s has a note, and Gen2 apply writes %s", path, written)
			}
		}
	}
}

func TestNotOn_ASecondGenerationDeviceIsJudgedByItsOwnSchema(t *testing.T) {
	notes, _ := notesFor(plus1)
	want := []NotOnType{{DeviceType: gen2TestModel, Name: gen2TestModel, Devices: 1}}
	if got := notes["coiot"]; !reflect.DeepEqual(got, want) {
		t.Errorf("coiot: got %v, want %v", got, want)
	}
	for _, path := range []string{"cloud", "cloud.server"} {
		if got := notes[path]; got != nil {
			t.Errorf("%s: a Gen2 device takes it, got %v", path, got)
		}
	}
}

func TestNotOn_WithoutDevicesThereIsNoNote(t *testing.T) {
	notes, check := notesFor()
	if len(notes) != 0 || check != (TypeCheck{}) {
		t.Errorf("got notes %v, type check %+v", notes, check)
	}
}

func TestNotOn_ADeviceOfUnknownTypeIsCountedAndNamedNowhere(t *testing.T) {
	notes, check := notesFor(
		FitDevice{Model: "SHPLG-S", Generation: 0},
		FitDevice{Model: "SHPLG-S", Generation: 4},
		FitDevice{Model: "SHPLG-S", Generation: 1, SettingsUnreadable: true},
		FitDevice{Model: "", Generation: 2},
		FitDevice{Model: "Smart Plug", Generation: 1},
	)
	if len(notes) != 0 {
		t.Errorf("an unknown device must add no note, got %v", notes)
	}
	if check != (TypeCheck{Devices: 5, Unknown: 5}) {
		t.Errorf("type check: got %+v", check)
	}
}

func TestNotOn_NoNoteOnAFieldNoModelWrites(t *testing.T) {
	leaves := map[string]map[string]interface{}{}
	schemaLeaves("", GetTemplateConfigurationSchema(), leaves)
	notes, _ := notesFor(plugS, i3, plus1)
	unwritable := 0
	for path, leaf := range leaves {
		if leaf[SchemaKeyApplicable] == true {
			continue
		}
		unwritable++
		if notes[path] != nil {
			t.Errorf("%s: apply writes it on no model and the form says so already, got %v", path, notes[path])
		}
	}
	if unwritable == 0 {
		t.Fatal("no unwritable field: the check proves nothing")
	}
}

// A template form leaves out a field with no mark, and says of one that holds a value that no device can
// take it (ginsys/shelly-manager#1105): every Gen1 model and Gen2 must refuse each such field.
func TestEveryModelRefusesAnUnmarkedTemplateField(t *testing.T) {
	template := map[string]map[string]interface{}{}
	schemaLeaves("", GetTemplateConfigurationSchema(), template)
	types := []FitDevice{plus1}
	for _, model := range NewGen1Converter(nil).SupportedDeviceTypes() {
		types = append(types, FitDevice{Model: model, Generation: 1})
	}

	unmarked := 0
	for path, leaf := range template {
		if leaf[SchemaKeyApplicable] == true || strings.HasSuffix(path, "[].id") {
			continue
		}
		unmarked++
		for _, device := range types {
			for _, value := range gen2Samples(leaf) {
				if len(refusedAlone(t, device, path, value, leaf)) == 0 {
					t.Errorf("%s: %s takes %v, but the form says no device can", path, device.Model, value)
				}
			}
		}
	}
	if unmarked == 0 {
		t.Fatal("no unmarked field: the check proves nothing")
	}
	t.Logf("%d unmarked fields, each refused by %d types", unmarked, len(types))
}

// notOnExceptions are the places where the marks and apply's refusal check disagree, each with its
// reason. A new disagreement fails TestNotOnMatchesApply until somebody decides it and names it here.
var notOnExceptions = map[string]struct {
	noted bool
	why   string
}{
	gen2TestModel + " wifi.enable": {false, "unmarked for Gen2, because apply takes true and refuses false"},
	"SHDM-1 dimming.leading_edge":  {true, "the schema lacks it; apply refuses it from the live read, not by this check"},
}

// TestNotOnMatchesApply sets each field a template can write alone and asks apply's own refusal check
// of each type. A type is named at the field, or above it, exactly when apply refuses every value
// probed, and a field apply takes a value of is marked applicable for that type, except as
// notOnExceptions says.
func TestNotOnMatchesApply(t *testing.T) {
	disagreed := map[string]bool{}
	template := map[string]map[string]interface{}{}
	schemaLeaves("", GetTemplateConfigurationSchema(), template)

	types := []FitDevice{plus1}
	for _, model := range NewGen1Converter(nil).SupportedDeviceTypes() {
		types = append(types, FitDevice{Model: model, Generation: 1})
	}
	for _, device := range types {
		notes, _ := notesFor(device)
		noted := func(path string) bool {
			parts := strings.Split(strings.ReplaceAll(path, "[]", ".[]"), ".")
			for n := 1; n <= len(parts); n++ {
				if notes[strings.ReplaceAll(strings.Join(parts[:n], "."), ".[]", "[]")] != nil {
					return true
				}
			}
			return false
		}
		own := map[string]map[string]interface{}{}
		schemaLeaves("", GetDeviceConfigurationSchemaFor(device.Model, device.Generation), own)
		refusals := 0
		for path, leaf := range template {
			if leaf[SchemaKeyApplicable] != true || strings.HasSuffix(path, "[].id") {
				continue
			}
			// Both the template's values and the type's own: a type can take fewer words, or a
			// smaller number, than the union the template offers.
			refused := true
			for _, probed := range []map[string]interface{}{leaf, own[path]} {
				if probed == nil {
					continue
				}
				for _, value := range gen2Samples(probed) {
					if len(refusedAlone(t, device, path, value, probed)) == 0 {
						refused = false
					}
				}
			}
			if refused {
				refusals++
			}
			unmarked := !refused && own[path][SchemaKeyApplicable] != true
			if noted(path) == refused && !unmarked {
				continue
			}
			key := device.Model + " " + path
			disagreed[key] = true
			if exception, ok := notOnExceptions[key]; !ok || exception.noted != noted(path) {
				t.Errorf("%s: noted=%v, apply refuses every value=%v, device schema marks it=%v",
					key, noted(path), refused, own[path][SchemaKeyApplicable])
			}
		}
		if refusals == 0 {
			t.Errorf("%s: no refused field, the comparison proves nothing", device.Model)
		}
	}
	for key := range notOnExceptions {
		if !disagreed[key] {
			t.Errorf("%s: named as an exception, but marks and apply agree now", key)
		}
	}
}

// refusedAlone is what apply refuses of a configuration that holds only value at path.
func refusedAlone(t *testing.T, device FitDevice, path string, value interface{}, leaf map[string]interface{}) []string {
	t.Helper()
	var (
		unsupported []string
		err         error
	)
	if device.Generation >= 2 {
		unsupported, err = unsupportedGen2Settings(NewGen2Converter(nil), gen2ProbeConfig(t, path, value), true)
	} else {
		switch path { // bounded by apply only, when warm-up is on: the schema leaf has no minimum
		case "dimming.warmup_brightness":
			value = gen1DimmerMinWarmupBrightness
		case "dimming.warmup_time":
			value = gen1DimmerMinWarmupTime
		}
		cfg := gen2ProbeConfig(t, path, value)
		if field, ok := strings.CutPrefix(path, "actions[]."); ok {
			cfg = actionsLeafConfig(t, device.Model, field, leaf)
			// The helper picks its own values; the one probed goes in.
			switch field {
			case "name":
				(*cfg.Actions)[0].Name = value.(string)
			case "index":
				(*cfg.Actions)[0].Index = value.(int)
			case "enabled":
				(*cfg.Actions)[0].Enabled = BoolPtr(value.(bool))
			case "secret_urls":
				(*cfg.Actions)[0].SecretURLs = &[]string{} // a list's sample is the empty one
			}
		}
		unsupported, err = unsupportedApplySettings(NewGen1Converter(nil), cfg, device.Model, true)
	}
	if err != nil {
		t.Fatalf("%s %s=%v: %v", device.Model, path, value, err)
	}
	return unsupported
}
