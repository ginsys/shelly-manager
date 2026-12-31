package sync

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The properties of filling, on made-up records from a fixed seed. An owner is a field that says
// whose password stands beside it.
var ownerNames = []string{"server", "user", "ssid", "username", "auth_user"}

type recordMaker struct {
	random *rand.Rand
	count  int
	// withMarker lets a saved text or name hold the marker itself. Such a text cannot come back
	// from a file, so the round trip leaves it out.
	withMarker bool
}

func (m *recordMaker) pick(from ...string) string { return from[m.random.IntN(len(from))] }

func (m *recordMaker) spelled(name string) string {
	return m.pick(name, name, name, strings.ToUpper(name), strings.ReplaceAll(name, "s", "ſ"),
		strings.ReplaceAll(name, "k", "\u212a"))
}

func (m *recordMaker) password() string {
	m.count++
	return fmt.Sprintf("pw-%d;", m.count)
}

func (m *recordMaker) secret() any {
	switch m.random.IntN(8) {
	case 0:
		return ""
	case 1:
		return []any{m.password(), map[string]any{}}
	case 2:
		name := "a"
		if m.withMarker && m.random.IntN(2) == 0 {
			name = RedactedValue
		}
		return map[string]any{name: m.password()}
	}
	return m.password()
}

func (m *recordMaker) owner() any {
	if m.withMarker && m.random.IntN(6) == 0 {
		return RedactedValue
	}
	if m.random.IntN(5) == 0 {
		return "u:" + m.password() + "@192.0.2.5"
	}
	return m.pick("192.0.2.5", "192.0.2.6", "home", "")
}

func (m *recordMaker) object(depth int) map[string]any {
	object := map[string]any{}
	for range m.random.IntN(3) {
		object[m.spelled(m.pick(ownerNames...))] = m.owner()
	}
	for range m.random.IntN(3) {
		object[m.spelled(m.pick("pass", "password", "key", "token", "auth_pass"))] = m.secret()
	}
	if m.random.IntN(2) == 0 {
		object[m.pick("id", "n", "enable")] = m.random.IntN(3)
	}
	if m.random.IntN(6) == 0 {
		object["url"] = "http://u:" + m.password() + "@192.0.2.7/x"
	}
	// Parts without an owner of their own.
	if m.random.IntN(5) == 0 {
		object["extra"] = map[string]any{"password": m.password()}
	}
	if m.random.IntN(5) == 0 {
		object["logins"] = []any{map[string]any{"id": 1, "pass": m.password()}}
	}
	if depth > 1 {
		return object
	}
	if m.random.IntN(2) == 0 {
		object[m.pick("mqtt", "sta")] = m.object(depth + 1)
	}
	if m.random.IntN(3) == 0 {
		list := []any{}
		for range 1 + m.random.IntN(3) {
			list = append(list, m.object(depth+1))
		}
		object["nets"] = list
	}
	if m.random.IntN(5) == 0 {
		object["vars"] = []any{
			map[string]any{"name": m.pick("ap_password", "feed"), "default_value": m.password()},
			map[string]any{"name": m.pick("mqtt_password", "other"), "default_value": m.password()},
		}
	}
	return object
}

// places are all maps and lists inside value, value included.
func places(value any) (found []any) {
	switch v := value.(type) {
	case map[string]any:
		found = append(found, v)
		for _, name := range slices.Sorted(maps.Keys(v)) {
			found = append(found, places(v[name])...)
		}
	case []any:
		found = append(found, v)
		for _, child := range v {
			found = append(found, places(child)...)
		}
	}
	return found
}

func (m *recordMaker) otherKind(value any) any {
	switch v := value.(type) {
	case string:
		if m.random.IntN(2) == 0 {
			return []any{v}
		}
		return map[string]any{"a": v}
	case []any:
		object := map[string]any{}
		for n, child := range v {
			object[fmt.Sprint(n)] = child
		}
		return object
	case map[string]any:
		return []any{v}
	}
	return "1"
}

// edit changes one thing below value: an owner, the kind of a value, or the length of a list.
func (m *recordMaker) edit(value map[string]any) {
	found := places(value)
	switch place := found[m.random.IntN(len(found))].(type) {
	case map[string]any:
		names := slices.Sorted(maps.Keys(place))
		if len(names) > 0 && m.random.IntN(3) == 0 {
			name := names[m.random.IntN(len(names))]
			if list, ok := place[name].([]any); ok && len(list) > 0 && m.random.IntN(2) == 0 {
				if m.random.IntN(2) == 0 {
					place[name] = list[1:]
				} else {
					place[name] = append(list, list[0])
				}
				return
			}
			place[name] = m.otherKind(place[name])
			return
		}
		for _, name := range names {
			if slices.ContainsFunc(ownerNames, func(owner string) bool { return strings.EqualFold(owner, name) }) {
				switch m.random.IntN(3) {
				case 0:
					delete(place, name)
				case 1:
					delete(place, name)
					place[m.spelled(strings.ToLower(name))] = "192.0.2.99"
				default:
					place[name] = "192.0.2.99"
				}
				return
			}
		}
		place[m.spelled(m.pick(ownerNames...))] = "192.0.2.99"
	case []any:
		if len(place) > 1 && m.random.IntN(2) == 0 {
			// Two entries change places, and read unlike the saved ones.
			place[0], place[1] = place[1], place[0]
			for _, entry := range place[:2] {
				if object, ok := entry.(map[string]any); ok {
					object["note"] = 1
				}
			}
			return
		}
		if len(place) > 0 {
			place[0] = m.otherKind(place[0])
		}
	}
}

// markers are the places of value that hold the marker.
func markers(at string, value any) (found []string) {
	switch v := value.(type) {
	case map[string]any:
		for name, child := range v {
			found = append(found, markers(join(at, name), child)...)
		}
	case []any:
		for n, child := range v {
			found = append(found, markers(fmt.Sprintf("%s[%d]", at, n), child)...)
		}
	case string:
		if strings.Contains(v, RedactedValue) {
			found = append(found, at)
		}
	}
	return found
}

// filled notes every place of value that holds something: not null and not an empty text.
func filled(at string, value any, into map[string]bool) {
	into[at] = value != nil && value != ""
	switch v := value.(type) {
	case map[string]any:
		for name, child := range v {
			filled(join(at, name), child, into)
		}
	case []any:
		for n, child := range v {
			filled(fmt.Sprintf("%s[%d]", at, n), child, into)
		}
	}
}

// named reports whether an entry of need names place or a list or part around it.
func named(place string, need []string) bool {
	return slices.ContainsFunc(need, func(entry string) bool {
		at, _, _ := strings.Cut(entry, ": ")
		rest, under := strings.CutPrefix(place, at)
		return under && (rest == "" || rest[0] == '.' || rest[0] == '[')
	})
}

// plainLost are the places of the file that hold no marker and that the result does not hold as the
// file has them. A list of texts with a marker may be left out whole: a shorter one would clear
// addresses on the device.
func plainLost(at string, in, out any) (found []string) {
	if !holdsText(in, RedactedValue) {
		if !sameJSON(in, out) {
			found = append(found, at)
		}
		return found
	}
	switch v := in.(type) {
	case map[string]any:
		object, _ := out.(map[string]any)
		for name, child := range v {
			found = append(found, plainLost(join(at, name), child, object[name])...)
		}
	case []any:
		list, kept := out.([]any)
		if !kept && slices.ContainsFunc(v, func(entry any) bool {
			_, isObject := entry.(map[string]any)
			return !isObject && holdsText(entry, RedactedValue)
		}) {
			return nil
		}
		for n, child := range v {
			var item any
			if n < len(list) {
				item = list[n]
			}
			found = append(found, plainLost(fmt.Sprintf("%s[%d]", at, n), child, item)...)
		}
	}
	return found
}

// owned notes for every password below value the owners of the nearest object around it that has
// one; a field that holds null names none. A variable's name counts beside them, so a variable under
// a changed owner is not filled either.
func owned(value any, owners string, into map[string]string) {
	switch v := value.(type) {
	case map[string]any:
		var own []string
		label := ""
		for name, child := range v {
			if _, variable := v["default_value"]; variable && name == "name" {
				raw, _ := json.Marshal(child)
				label = " name=" + string(raw)
			}
			for _, owner := range ownerNames {
				if child != nil && strings.EqualFold(name, owner) {
					raw, _ := json.Marshal(child)
					own = append(own, owner+"="+string(raw))
				}
			}
		}
		slices.Sort(own)
		if len(own) > 0 {
			owners = strings.Join(own, " ")
		}
		owners += label
		for _, child := range v {
			owned(child, owners, into)
		}
	case []any:
		for _, child := range v {
			owned(child, owners, into)
		}
	case string:
		for _, part := range strings.SplitAfter(v, ";") {
			if at := strings.Index(part, "pw-"); at >= 0 && strings.HasSuffix(part, ";") {
				into[part[at:]] = owners
			}
		}
	}
}

func deviceText(t *testing.T, settings map[string]any) string {
	device := map[string]any{"mac": "AABBCC000001"}
	if len(settings) > 0 { // a record leaves empty settings out
		device["settings"] = settings
	}
	raw, err := json.Marshal(device)
	require.NoError(t, err)
	return string(raw)
}

// fileOf is the file without passwords that the export makes of a saved device.
func fileOf(t *testing.T, saved string) map[string]any {
	var device FileDevice
	require.NoError(t, unmarshalNumbers([]byte(saved), &device))
	(&DevicesFile{Devices: []FileDevice{device}}).removePasswords()
	object, err := jsonMap(&device)
	require.NoError(t, err)
	if object["settings"] == nil {
		object["settings"] = map[string]any{}
	}
	return object
}

// A file that the export wrote, as JSON or as YAML, and that was not changed gives the saved record
// back, each number in the saved record's spelling, also beside an edit that touches no password.
func TestResolveDevicesFile_RoundTripProperty(t *testing.T) {
	m := &recordMaker{random: rand.New(rand.NewPCG(1216, 1))}
	for n := range 700 {
		settings := m.object(0)
		settings["readings"] = []any{json.Number("1.0"), json.Number("1e3"), json.Number("-0"),
			json.Number("12345678901234567890"), json.Number("2.5E-7"), json.Number("1e400")}
		// Texts that look like numbers past the float range stay texts.
		settings["texts"] = []any{"1e400", "1.0e+400", "-1.0e+400"}
		saved := deviceText(t, settings)
		stored, err := storedMap(mustJSON(t, settings))
		require.NoError(t, err)
		view := FileDevice{MAC: "AABBCC000001", Settings: stored}
		masked, err := maskedCopy(&view, func(d *FileDevice) { (&DevicesFile{Devices: []FileDevice{*d}}).removePasswords() })
		require.NoError(t, err)

		for _, format := range []string{"json", "yaml"} {
			content, err := (&DevicesFile{Format: DevicesFileFormat, Version: DevicesFileVersion,
				Devices: []FileDevice{*masked}}).Encode(format)
			require.NoError(t, err)
			file, err := readDevicesFile(content)
			require.NoError(t, err, "record %d: %s", n, content)
			incoming := file.Devices[0]
			for _, added := range []bool{false, true} {
				if added {
					incoming.Settings["added"] = true
				}

				got, different, lost, need, err := resolveRecord(&incoming, &view, masked)

				require.NoError(t, err)
				require.Empty(t, need, "record %d, %s: %s", n, format, saved)
				require.Empty(t, lost, "record %d, %s: %s", n, format, saved)
				if !added {
					require.Empty(t, different, "record %d, %s: %s", n, format, saved)
					require.Equal(t, mustJSON(t, view), mustJSON(t, got), "record %d, %s", n, format)
				}
			}
		}
	}
}

func mustJSON(t *testing.T, value any) string {
	raw, err := json.Marshal(value)
	require.NoError(t, err)
	return string(raw)
}

// After an edit of an owner, of a kind or of a list, no saved password stands beside another owner,
// and every marker that stays empty is named.
func TestResolveDevicesFile_EditProperty(t *testing.T) {
	m := &recordMaker{random: rand.New(rand.NewPCG(1216, 2)), withMarker: true}
	for n := range 2000 {
		saved := deviceText(t, m.object(0))
		file := fileOf(t, saved)
		hidden, err := json.Marshal(file)
		require.NoError(t, err)
		m.edit(file["settings"].(map[string]any))
		raw, err := json.Marshal(file)
		require.NoError(t, err)

		got, _, _, need := resolveDevice(t, string(raw), saved)

		var before, after, edited map[string]any
		require.NoError(t, json.Unmarshal([]byte(saved), &before))
		require.NoError(t, json.Unmarshal([]byte(got), &after))
		require.NoError(t, json.Unmarshal(raw, &edited))
		kept := map[string]bool{}
		filled("", after, kept)
		for _, place := range markers("", edited) {
			require.True(t, kept[place] || named(place, need), "record %d: %s is not named in %v\nfile %s", n, place, need, raw)
		}
		require.Empty(t, plainLost("", edited, after), "record %d: plain values of the file are gone\nfile %s\ngot  %s", n, raw, got)
		was, is := map[string]string{}, map[string]string{}
		owned(before, "", was)
		owned(after, "", is)
		for password, owners := range is {
			if strings.Contains(string(hidden), password) {
				continue // the file itself shows it
			}
			require.Equal(t, was[password], owners, "record %d, %s\nsaved %s\nfile  %s\ngot   %s", n, password, saved, raw, got)
		}
		require.False(t, t.Failed(), "record %d: saved %s\nfile %s", n, saved, raw)
	}
}
