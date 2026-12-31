package sync

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What the export writes is read back as it was, in both formats, also where a text looks like
// another kind of value.
func TestReadDevicesFile_ReadsWhatIsWritten(t *testing.T) {
	file := &DevicesFile{
		Format: DevicesFileFormat, Version: DevicesFileVersion,
		Devices: []FileDevice{{
			MAC: "001122334455", Name: "no", Description: "first line\nsecond line", Type: "007", Model: "1e3",
			Generation: 2, Login: &FileLogin{Enabled: true, User: "null", Password: "true"},
			Templates: []string{"2026-12-31"},
			Settings:  map[string]any{"mqtt": map[string]any{"id": "0x1F", "user": "", "keep_alive": json.Number("60")}},
		}},
		Templates: []FileTemplate{{
			Name: "2026-12-31", Scope: "global", IsDefault: true, Variables: []any{json.Number("1.5"), "yes"},
		}},
	}
	for _, format := range []string{"json", "yaml"} {
		content, err := file.Encode(format)
		require.NoError(t, err)

		got, err := readDevicesFile(content)

		require.NoError(t, err, format)
		assert.True(t, sameJSON(file, got), "%s: %s", format, content)
	}
}

// A mistake is named by its place, and the message holds no value of the file.
func TestReadDevicesFile_Mistakes(t *testing.T) {
	const jsonHead = "{\"format\": \"shelly-manager-devices\",\n\"version\": 1"
	const yamlHead = "format: shelly-manager-devices\nversion: 1\n"
	cases := map[string]struct{ content, place string }{
		"no JSON":                {jsonHead + " Xk9}", "line 2"},
		"text after the JSON":    {jsonHead + "}\n{}", "line 3"},
		"nested too deeply":      {jsonHead + `,"devices":` + strings.Repeat("[", 100000), "not readable as JSON"},
		"no YAML":                {yamlHead + "  Xk9: [\n", "line "},
		"two YAML documents":     {yamlHead + "---\nXk9: 1\n", "more than one document"},
		"empty":                  {"", "not readable as YAML"},
		"another format":         {"format: Xk9\nversion: 1\n", "format"},
		"a later version":        {"format: shelly-manager-devices\nversion: 2\n", "version"},
		"a name twice":           {jsonHead + ",\n\"version\": 1}", "line 3"},
		"a YAML name twice":      {yamlHead + "version: 1\n", "line 3"},
		"a YAML anchor":          {yamlHead + "devices: &a []\n", "line 3"},
		"a YAML alias":           {yamlHead + "devices: []\ntemplates: *Xk9\n", "not readable as YAML"},
		"a merge key":            {yamlHead + "devices:\n  - <<: {mac: Xk9}\n", "line 4"},
		"another list":           {yamlHead + "Xk9s: []\n", "Xk9s"},
		"unknown field":          {yamlHead + "devices:\n  - mac: AABBCC000002\n    nmae: Xk9\n", "device AABBCC000002: unknown field nmae"},
		"a field in other case":  {yamlHead + "devices:\n  - mac: AABBCC000002\n    Name: Xk9\n", "field Name"},
		"another kind":           {yamlHead + "devices:\n  - mac: AABBCC000002\n    generation: Xk9\n", "device AABBCC000002, field generation"},
		"the mask of the pages":  {yamlHead + "templates:\n  - name: Plugs\n    settings: {wifi: {pass: '********'}}\n", "template Plugs"},
		"an entry without names": {yamlHead + "devices:\n  - Xk9\n", "device 1"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := readDevicesFile([]byte(c.content))

			require.ErrorIs(t, err, ErrDevicesFileMistake)
			assert.Contains(t, err.Error(), c.place)
			if c.place != "Xk9s" {
				assert.NotContains(t, strings.Replace(err.Error(), "Xk9s", "", 1), "Xk9")
			}
		})
	}
}
