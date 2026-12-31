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
			map[string]any{"name": m.pick("ap_password", "other"), "default_value": m.password()},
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
		if len(place) > 0 {
			place[0] = m.otherKind(place[0])
		}
	}
}

// owned notes for every password below value the owners of the object that holds it.
func owned(value any, owners string, into map[string]string) {
	switch v := value.(type) {
	case map[string]any:
		var own []string
		for name, child := range v {
			for _, owner := range ownerNames {
				if strings.EqualFold(name, owner) {
					raw, _ := json.Marshal(child)
					own = append(own, owner+"="+string(raw))
				}
			}
		}
		slices.Sort(own)
		for _, child := range v {
			owned(child, strings.Join(own, " "), into)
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

// A file that was not changed gives the saved record back, also beside an edit that touches no
// password.
func TestResolveDevicesFile_RoundTripProperty(t *testing.T) {
	m := &recordMaker{random: rand.New(rand.NewPCG(1216, 1))}
	for n := range 700 {
		saved := deviceText(t, m.object(0))
		file := fileOf(t, saved)
		for _, added := range []bool{false, true} {
			if added {
				file["settings"].(map[string]any)["added"] = true
			}
			raw, err := json.Marshal(file)
			require.NoError(t, err)

			got, different, lost, need := resolveDevice(t, string(raw), saved)

			require.Empty(t, need, "record %d: %s", n, saved)
			require.Empty(t, lost, "record %d: %s", n, saved)
			if !added {
				require.Empty(t, different, "record %d: %s", n, saved)
				require.JSONEq(t, saved, got, "record %d", n)
			}
		}
	}
}

// After an edit of an owner, of a kind or of a list, no saved password stands beside another owner.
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

		got, _, _, _ := resolveDevice(t, string(raw), saved)

		var before, after map[string]any
		require.NoError(t, json.Unmarshal([]byte(saved), &before))
		require.NoError(t, json.Unmarshal([]byte(got), &after))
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
