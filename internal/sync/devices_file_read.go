package sync

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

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

// macShape matches a MAC address, written with or without separators.
var macShape = regexp.MustCompile(`^[0-9A-Fa-f]{2}(?:[:-]?[0-9A-Fa-f]{2}){5}$`)

// devicePlace names a device of the file in a message. A MAC and an address are named only where
// they are one, so a password written there stays out of the message.
func devicePlace(mac, address string, position int) string {
	switch {
	case macShape.MatchString(mac):
		return "device " + mac
	case configuration.ValidDeviceAddress(address):
		return "device at " + address
	}
	return "device " + strconv.Itoa(position+1)
}

// deepestNesting is the deepest value a file may hold; saved settings stay far below it.
const deepestNesting = 32

// readDevicesFile reads the JSON or YAML text of a devices file.
func readDevicesFile(content []byte) (*DevicesFile, error) {
	if !utf8.Valid(content) {
		return nil, mistake("the file is not UTF-8 text")
	}
	var document any
	var err error
	if trimmed := bytes.TrimSpace(content); len(trimmed) > 0 && trimmed[0] == '{' {
		if document, err = readJSONDocument(content); err != nil {
			err = fmt.Errorf("%w (read as JSON because it starts with {)", err)
		}
	} else {
		document, err = readYAMLDocument(content)
	}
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
			template.Variables = noneIfEmpty(template.Variables)
			file.Templates = append(file.Templates, template)
		}
	}
	return file, nil
}

// readEntry decodes one device or template. An unknown field and a value of another kind are
// mistakes, and so is the mask that pages show for a password.
func readEntry(entry any, into any, place string) error {
	object, ok := entry.(map[string]any)
	if !ok {
		return mistake("%s: not an entry with fields", place)
	}
	secrets := maps.Clone(object)
	delete(secrets, "name")
	delete(secrets, "description")
	if holdsText(secrets, redact.Placeholder) {
		return mistake("%s: %s stands where a password belongs", place, redact.Placeholder)
	}
	if login, has := object["login"].(map[string]any); has {
		raw, err := json.Marshal(login)
		if err != nil {
			return err
		}
		if errs := configuration.CheckRequestKeys(raw, reflect.TypeOf(FileLogin{})); len(errs) > 0 {
			return mistake("%s, field %s: it stands twice or in another case", place, errs[0].Path)
		}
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

// holdsText reports whether a text of value holds part. Field names count for the marker alone: the
// export can write a name that holds the page mask.
func holdsText(value any, part string) bool {
	switch v := value.(type) {
	case string:
		return strings.Contains(v, part)
	case map[string]any:
		for name, child := range v {
			if part == RedactedValue && strings.Contains(name, part) || holdsText(child, part) {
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
	return jsonValue(decoder, content, 0)
}

// brokenText reports whether text holds the stand-in of a character that could not be read. The
// decoder puts it in for an escape that is half a character, so it is refused however it got there.
func brokenText(text string) bool { return strings.ContainsRune(text, utf8.RuneError) }

func lineAt(content []byte, offset int64) int {
	return 1 + bytes.Count(content[:min(int(offset), len(content))], []byte("\n"))
}

// jsonValue reads the next value of decoder. A name that stands twice in an object is refused.
func jsonValue(decoder *json.Decoder, content []byte, depth int) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, mistake("not readable as JSON")
	}
	if depth > deepestNesting {
		return nil, mistake("line %d: nested too deeply", lineAt(content, decoder.InputOffset()))
	}
	if text, isText := token.(string); isText && brokenText(text) {
		return nil, mistake("line %d: not UTF-8 text", lineAt(content, decoder.InputOffset()))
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
			if strings.Contains(name, RedactedValue) || brokenText(name) {
				return nil, mistake("line %d: not a name of a field", lineAt(content, decoder.InputOffset()))
			}
			if object[name], err = jsonValue(decoder, content, depth+1); err != nil {
				return nil, err
			}
		}
		_, err = decoder.Token()
		return object, err
	case json.Delim('['):
		list := []any{}
		for decoder.More() {
			child, failed := jsonValue(decoder, content, depth+1)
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

// yamlDirective matches a line that starts with "%", after any of the line breaks YAML knows.
var yamlDirective = regexp.MustCompile("(?:^\ufeff?|[\r\n\u0085\u2028\u2029])%")

// readYAMLDocument reads one YAML document of mappings, lists and plain values. A directive, an
// anchor and an alias are refused, so a small file cannot grow into a large one.
func readYAMLDocument(content []byte) (any, error) {
	// The parser expands a directive before any node can be looked at.
	if at := yamlDirective.FindIndex(content); at != nil {
		return nil, mistake("line %d: a YAML directive is not read", lineAt(content, int64(at[1])))
	}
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
	return yamlValue(document.Content[0], 0)
}

// plainNode reports whether node has no anchor and no written tag.
func plainNode(node *yaml.Node) bool {
	return node.Anchor == "" && node.Style&yaml.TaggedStyle == 0
}

// yamlValue is the value of a node. What it does not list is refused.
func yamlValue(node *yaml.Node, depth int) (any, error) {
	refused := mistake("line %d: an anchor, an alias, a tag or too deep a value is not read", node.Line)
	if !plainNode(node) || depth > deepestNesting {
		return nil, refused
	}
	switch node.Kind {
	case yaml.MappingNode:
		object := map[string]any{}
		for n := 0; n+1 < len(node.Content); n += 2 {
			key := node.Content[n]
			text := key.ShortTag() == "!!str" || key.ShortTag() == "!!timestamp"
			if key.Kind != yaml.ScalarNode || !plainNode(key) || !text || strings.Contains(key.Value, RedactedValue) ||
				brokenText(key.Value) {
				return nil, mistake("line %d: not a name of a field", key.Line)
			}
			if _, twice := object[key.Value]; twice {
				return nil, mistake("line %d: a name stands twice", key.Line)
			}
			value, err := yamlValue(node.Content[n+1], depth+1)
			if err != nil {
				return nil, err
			}
			object[key.Value] = value
		}
		return object, nil
	case yaml.SequenceNode:
		list := []any{}
		for _, child := range node.Content {
			value, err := yamlValue(child, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		return list, nil
	case yaml.ScalarNode:
		return yamlScalar(node)
	}
	return nil, refused
}

// beyondFloat reports whether text is a JSON number past the range of a float, which the YAML parser
// takes for a text. The writer quotes a text spelled so, and a plain one is the number.
func beyondFloat(text string) bool {
	_, err := strconv.ParseFloat(text, 64)
	return errors.Is(err, strconv.ErrRange) && json.Valid([]byte(text))
}

// yamlScalar is the value of a single YAML node. A number is spelled as JSON spells it.
func yamlScalar(node *yaml.Node) (any, error) {
	unreadable := mistake("line %d: not a value this file can hold", node.Line)
	switch node.ShortTag() {
	case "!!str", "!!timestamp":
		if brokenText(node.Value) {
			return nil, mistake("line %d: not UTF-8 text", node.Line)
		}
		if node.Style == 0 && beyondFloat(node.Value) {
			return json.Number(node.Value), nil
		}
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
		if !json.Valid([]byte(node.Value)) {
			return nil, mistake("line %d: write this number in digits, such as 16, -1.5 or 1e3", node.Line)
		}
		return json.Number(node.Value), nil
	}
	return nil, unreadable
}
