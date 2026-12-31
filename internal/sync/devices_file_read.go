package sync

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/redact"
)

// ErrDevicesFileMistake means that a devices file cannot be imported. The message names the place
// and holds no value of the file.
var ErrDevicesFileMistake = errors.New("the file cannot be imported")

func mistake(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrDevicesFileMistake}, args...)...)
}

// devicePlace names a device of the file in a message.
func devicePlace(mac, address string, position int) string {
	switch {
	case mac != "":
		return "device " + mac
	case address != "":
		return "device at " + address
	}
	return "device " + strconv.Itoa(position+1)
}

// readDevicesFile reads the JSON or YAML text of a devices file.
func readDevicesFile(content []byte) (*DevicesFile, error) {
	read := readYAMLDocument
	if trimmed := bytes.TrimSpace(content); len(trimmed) > 0 && trimmed[0] == '{' {
		read = readJSONDocument
	}
	document, err := read(content)
	if err != nil {
		return nil, err
	}
	top, ok := document.(map[string]any)
	if !ok || top["format"] != DevicesFileFormat {
		return nil, mistake("format: this is not a devices file")
	}
	if top["version"] != json.Number(strconv.Itoa(DevicesFileVersion)) {
		return nil, mistake("version: this server reads version %d", DevicesFileVersion)
	}
	file := &DevicesFile{Format: DevicesFileFormat, Version: DevicesFileVersion}
	for name, value := range top {
		if name == "format" || name == "version" {
			continue
		}
		list, isList := value.([]any)
		if name != "devices" && name != "templates" || !isList && value != nil {
			return nil, mistake("%s: not a list this file has", name)
		}
		for n, entry := range list {
			object, _ := entry.(map[string]any)
			text := func(field string) string { s, _ := object[field].(string); return s }
			if name == "devices" {
				var device FileDevice
				if err := readEntry(entry, &device, devicePlace(text("mac"), text("address"), n)); err != nil {
					return nil, err
				}
				if device.Login != nil && *device.Login == (FileLogin{}) {
					device.Login = nil
				}
				file.Devices = append(file.Devices, device)
				continue
			}
			var template FileTemplate
			if err := readEntry(entry, &template, "template "+text("name")); err != nil {
				return nil, err
			}
			file.Templates = append(file.Templates, template)
		}
	}
	return file, nil
}

// readEntry decodes one device or template. An unknown field and a value of another kind are
// mistakes, and so is the mask that pages show for a password.
func readEntry(entry any, into any, place string) error {
	if _, ok := entry.(map[string]any); !ok {
		return mistake("%s: not an entry with fields", place)
	}
	if holdsText(entry, redact.Placeholder) {
		return mistake("%s: %s stands where a password belongs", place, redact.Placeholder)
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if errs := configuration.CheckRequestKeys(raw, reflect.TypeOf(into).Elem()); len(errs) > 0 {
		return mistake("%s, field %s: it stands twice or in another case", place, errs[0].Path)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	var wrongKind *json.UnmarshalTypeError
	switch err := decoder.Decode(into); {
	case errors.As(err, &wrongKind):
		return mistake("%s, field %s: not the kind of value the field takes", place, wrongKind.Field)
	case err != nil:
		name, _ := strings.CutPrefix(err.Error(), "json: unknown field ")
		return mistake("%s: unknown field %s", place, strings.Trim(name, `"`))
	}
	return nil
}

// holdsText reports whether a text of value holds part.
func holdsText(value any, part string) bool {
	switch v := value.(type) {
	case string:
		return strings.Contains(v, part)
	case map[string]any:
		for _, child := range v {
			if holdsText(child, part) {
				return true
			}
		}
	case []any:
		for _, child := range v {
			if holdsText(child, part) {
				return true
			}
		}
	}
	return false
}

func readJSONDocument(content []byte) (any, error) {
	// This also refuses a document nested too deeply to walk.
	var syntax *json.SyntaxError
	if err := json.Unmarshal(content, new(json.RawMessage)); errors.As(err, &syntax) {
		return nil, mistake("line %d: not readable as JSON", lineAt(content, syntax.Offset))
	} else if err != nil {
		return nil, mistake("not readable as JSON")
	}
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	return jsonValue(decoder, content)
}

func lineAt(content []byte, offset int64) int {
	return 1 + bytes.Count(content[:min(int(offset), len(content))], []byte("\n"))
}

// jsonValue reads the next value of decoder. A name that stands twice in an object is refused.
func jsonValue(decoder *json.Decoder, content []byte) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, mistake("not readable as JSON")
	}
	switch token {
	case json.Delim('{'):
		object := map[string]any{}
		for decoder.More() {
			key, failed := decoder.Token()
			if failed != nil {
				return nil, mistake("not readable as JSON")
			}
			name, _ := key.(string)
			if _, twice := object[name]; twice {
				return nil, mistake("line %d: a name stands twice", lineAt(content, decoder.InputOffset()))
			}
			if object[name], err = jsonValue(decoder, content); err != nil {
				return nil, err
			}
		}
		_, err = decoder.Token()
		return object, err
	case json.Delim('['):
		list := []any{}
		for decoder.More() {
			child, failed := jsonValue(decoder, content)
			if failed != nil {
				return nil, failed
			}
			list = append(list, child)
		}
		_, err = decoder.Token()
		return list, err
	}
	return token, nil
}

var yamlLine = regexp.MustCompile(`line (\d+)`)

// readYAMLDocument reads one YAML document. Anchors and aliases are not read, so a small file
// cannot grow into a large one.
func readYAMLDocument(content []byte) (any, error) {
	unreadable := func(err error) error {
		// The library's message can quote the file, so only its line is passed on.
		if found := yamlLine.FindString(err.Error()); found != "" {
			return mistake("%s: not readable as YAML", found)
		}
		return mistake("not readable as YAML")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	var document, more yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return nil, unreadable(err)
	}
	if err := decoder.Decode(&more); !errors.Is(err, io.EOF) {
		return nil, mistake("the file holds more than one document")
	}
	return yamlValue(document.Content[0])
}

func yamlValue(node *yaml.Node) (any, error) {
	if node.Kind == yaml.AliasNode || node.Anchor != "" {
		return nil, mistake("line %d: a YAML anchor or alias is not read", node.Line)
	}
	switch node.Kind {
	case yaml.MappingNode:
		object := map[string]any{}
		for n := 0; n+1 < len(node.Content); n += 2 {
			key := node.Content[n]
			if key.Kind != yaml.ScalarNode || key.Anchor != "" || key.ShortTag() == "!!merge" {
				return nil, mistake("line %d: not a name of a field", key.Line)
			}
			if _, twice := object[key.Value]; twice {
				return nil, mistake("line %d: a name stands twice", key.Line)
			}
			value, err := yamlValue(node.Content[n+1])
			if err != nil {
				return nil, err
			}
			object[key.Value] = value
		}
		return object, nil
	case yaml.SequenceNode:
		list := []any{}
		for _, child := range node.Content {
			value, err := yamlValue(child)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		return list, nil
	}
	return yamlScalar(node)
}

// yamlScalar is the value of a single YAML node. A number keeps its spelling where JSON has it.
func yamlScalar(node *yaml.Node) (any, error) {
	unreadable := mistake("line %d: not a value this file can hold", node.Line)
	switch node.ShortTag() {
	case "!!str", "!!timestamp":
		return node.Value, nil
	case "!!null":
		return nil, nil
	case "!!bool":
		var value bool
		if node.Decode(&value) != nil {
			return nil, unreadable
		}
		return value, nil
	case "!!int", "!!float":
		if json.Valid([]byte(node.Value)) {
			return json.Number(node.Value), nil
		}
		var value any
		if node.Decode(&value) != nil {
			return nil, unreadable
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, unreadable
		}
		return json.Number(raw), nil
	}
	return nil, unreadable
}
