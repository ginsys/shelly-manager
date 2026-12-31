package sync

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/ginsys/shelly-manager/internal/redact"
)

// jsonMap is a record of the file as its JSON object.
func jsonMap(record any) (map[string]any, error) {
	raw, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	value, ok := redact.DecodeJSON(raw)
	object, isObject := value.(map[string]any)
	if !ok || !isObject {
		return nil, errors.New("not an object")
	}
	return object, nil
}

// sameJSON compares two values as JSON, a number by its value and not by its spelling.
func sameJSON(a, b any) bool {
	left, leftOK := canonicalJSON(a)
	right, rightOK := canonicalJSON(b)
	return leftOK && rightOK && left == right
}

// canonicalJSON is the one text of a decoded JSON value.
func canonicalJSON(value any) (string, bool) {
	raw, err := json.Marshal(oneSpelling(value))
	return string(raw), err == nil
}

// oneSpelling is a copy of value with every number written the same way.
func oneSpelling(value any) any {
	switch v := value.(type) {
	case json.Number:
		return oneNumber(v)
	case map[string]any:
		object := make(map[string]any, len(v))
		for name, child := range v {
			object[name] = oneSpelling(child)
		}
		return object
	case []any:
		list := make([]any, len(v))
		for n, child := range v {
			list[n] = oneSpelling(child)
		}
		return list
	}
	return value
}

// oneNumber writes a number as its digits and a power of ten, so that two spellings of one value
// are one text. No digit is rounded away, and a large exponent costs nothing.
func oneNumber(number json.Number) json.Number {
	text, negative := strings.CutPrefix(string(number), "-")
	text, power, hasPower := strings.Cut(strings.ToLower(text), "e")
	exponent := 0
	if hasPower {
		var err error
		if exponent, err = strconv.Atoi(power); err != nil {
			return number
		}
	}
	whole, fraction, _ := strings.Cut(text, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return "0"
	}
	trimmed := strings.TrimRight(digits, "0")
	exponent += len(digits) - len(trimmed) - len(fraction)
	if negative {
		trimmed = "-" + trimmed
	}
	return json.Number(trimmed + "e" + strconv.Itoa(exponent))
}

// maskedCopy is record as a file without passwords holds it.
func maskedCopy[T any](record *T, mask func(*T)) (*T, error) {
	raw, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	copied := new(T)
	if err := unmarshalNumbers(raw, copied); err != nil {
		return nil, err
	}
	mask(copied)
	return copied, nil
}

func unmarshalNumbers(raw []byte, into any) error {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	return decoder.Decode(into)
}

// resolveRecord gives every place of incoming that holds RedactedValue what is saved there. A place
// is filled only where its text is exactly what the export writes for the saved value, and server,
// user and ssid beside it read as saved. view is the saved record and masked the same without
// passwords; both are nil for a new one. It returns the fields that differ from view, the saved
// passwords the result no longer holds, and the places the file left out that stay empty.
func resolveRecord[T any](incoming, view, masked *T) (resolved *T, different, lost, need []string, err error) {
	object, err := jsonMap(incoming)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	var stored, hidden map[string]any
	if view != nil {
		if stored, err = jsonMap(view); err == nil {
			hidden, err = jsonMap(masked)
		}
		if err != nil {
			return nil, nil, nil, nil, err
		}
	}
	r := &resolver{}
	value, _ := r.value("", object, stored, hidden, view != nil)
	result, ok := value.(map[string]any)
	if !ok || holdsText(result, RedactedValue) {
		// The marker is never stored.
		return nil, nil, nil, nil, mistake("a password place cannot be filled from what is saved here")
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	resolved = new(T)
	if err = unmarshalNumbers(raw, resolved); err != nil {
		return nil, nil, nil, nil, err
	}
	if view != nil {
		// Both sides pass through the record type, so an empty field and an absent one are one.
		if result, err = jsonMap(resolved); err != nil {
			return nil, nil, nil, nil, err
		}
		for _, name := range slices.Sorted(maps.Keys(union(result, stored))) {
			if !sameJSON(result[name], stored[name]) {
				different = append(different, name)
			}
		}
		held := map[string]bool{}
		addValues(held, any(result))
		lost = lostPlaces("", stored, hidden, held)
	}
	return resolved, different, lost, r.need, nil
}

func union(a, b map[string]any) map[string]bool {
	names := map[string]bool{}
	for name := range a {
		names[name] = true
	}
	for name := range b {
		names[name] = true
	}
	return names
}

type resolver struct{ need []string }

// value resolves one value of the file against the saved one and its masked form. A false result
// means that nothing is saved for it and the place is left out.
func (r *resolver) value(at string, in, stored, masked any, saved bool) (any, bool) {
	if !holdsText(in, RedactedValue) {
		return in, true
	}
	// What the export writes for the saved value stands for that value, and nothing else does.
	if saved && !holdsText(stored, RedactedValue) && sameJSON(in, masked) {
		return stored, true
	}
	switch v := in.(type) {
	case map[string]any:
		// Only a part that the export wrote in the same shape is looked into.
		current, _ := stored.(map[string]any)
		hidden, isObject := masked.(map[string]any)
		if !isObject {
			current = nil
		}
		why := ""
		if owner := changedOwner(v, hidden, current); current != nil && owner != "" {
			why = ": the " + owner + " changed, so type its password"
		}
		out := map[string]any{}
		for _, name := range slices.Sorted(maps.Keys(v)) {
			// An object inside has its own owners; everything else belongs to this one.
			if _, nested := v[name].(map[string]any); why != "" && !nested && holdsText(v[name], RedactedValue) {
				r.need = append(r.need, join(at, name)+why)
				continue
			}
			child, has := current[name]
			if result, ok := r.value(join(at, name), v[name], child, hidden[name], has); ok {
				out[name] = result
			}
		}
		return out, true
	case []any:
		return r.list(at, v, stored, masked)
	}
	r.need = append(r.need, at)
	return nil, false
}

// ownerFields are the fields that say whose password stands beside them.
var ownerFields = []string{"server", "user", "ssid", "username", "auth_user"}

// changedOwner names the owner field of object that does not read as it was saved. A saved owner
// that holds the marker itself never does. Names fold as the settings decoder folds them.
func changedOwner(object, masked, saved map[string]any) string {
	for _, name := range slices.Sorted(maps.Keys(union(object, masked))) {
		at := slices.IndexFunc(ownerFields, func(owner string) bool { return strings.EqualFold(owner, name) })
		if at >= 0 && (!sameJSON(object[name], masked[name]) || holdsText(saved[name], RedactedValue)) {
			return ownerFields[at]
		}
	}
	return ""
}

// list resolves the entries of a list. A position never says whose password a marker stands for: an
// entry is found where exactly one saved entry reads like it without passwords, and a variable also
// by its name.
func (r *resolver) list(at string, in []any, stored, masked any) (any, bool) {
	current, _ := stored.([]any)
	hidden, _ := masked.([]any)
	if len(hidden) != len(current) {
		current, hidden = nil, nil
	}
	out := make([]any, 0, len(in))
	for n, entry := range in {
		place := fmt.Sprintf("%s[%d]", at, n)
		if !holdsText(entry, RedactedValue) {
			out = append(out, entry)
			continue
		}
		if match, ok := onlyMatch(entry, current, hidden); ok {
			out = append(out, match)
			continue
		}
		// Actions have nothing to be told apart by but their place, so the saved one comes back only
		// where the file has as many actions and the action at that place reads the same.
		if strings.EqualFold(at, "settings.actions") && len(in) == len(current) && len(hidden) == len(current) &&
			sameJSON(entry, hidden[n]) && !holdsText(current[n], RedactedValue) {
			out = append(out, current[n])
			continue
		}
		var child, childHidden any
		saved := false
		if m, ok := variableNamed(entry, current); ok {
			child, childHidden, saved = current[m], hidden[m], true
		}
		if _, isObject := entry.(map[string]any); isObject {
			result, _ := r.value(place, entry, child, childHidden, saved)
			out = append(out, result)
			continue
		}
		// A list of texts with one that cannot be filled is left out whole: a shorter list of
		// action addresses, or an empty one, would clear addresses on the device.
		r.need = append(r.need, at)
		return nil, false
	}
	return out, true
}

// onlyMatch is the one saved entry that reads like entry in a file without passwords.
func onlyMatch(entry any, stored, masked []any) (any, bool) {
	var found any
	count := 0
	for n := range masked {
		if n < len(stored) && sameJSON(entry, masked[n]) && !holdsText(stored[n], RedactedValue) &&
			(count == 0 || !sameJSON(found, stored[n])) {
			found = stored[n]
			count++
		}
	}
	return found, count == 1
}

// variableNamed is the position of the one saved variable that has the name of entry. A variable
// with two spellings of "name" has none.
func variableNamed(entry any, stored []any) (int, bool) {
	name := func(value any) (string, bool) {
		object, _ := value.(map[string]any)
		text, names, variable := "", 0, false
		for key, child := range object {
			if strings.EqualFold(key, "name") {
				text, _ = child.(string)
				names++
			}
			variable = variable || strings.EqualFold(key, "default_value")
		}
		return text, variable && names == 1 && text != ""
	}
	wanted, ok := name(entry)
	at, count := 0, 0
	for n := range stored {
		if other, variable := name(stored[n]); variable && other == wanted {
			at, count = n, count+1
		}
	}
	return at, ok && count == 1
}

func join(at, name string) string {
	if at == "" {
		return name
	}
	return at + "." + name
}

// lostPlaces are the places of a saved password whose text the result holds nowhere. held has
// every value of the result, so the same text saved in a second place of the record is not
// reported while one of them stays.
func lostPlaces(at string, stored, masked any, held map[string]bool) []string {
	if sameJSON(stored, masked) {
		return nil
	}
	var lost []string
	switch v := stored.(type) {
	case map[string]any:
		if hidden, isObject := masked.(map[string]any); isObject {
			for _, name := range slices.Sorted(maps.Keys(v)) {
				lost = append(lost, lostPlaces(join(at, name), v[name], hidden[name], held)...)
			}
			return lost
		}
	case []any:
		if hidden, isList := masked.([]any); isList && len(hidden) == len(v) {
			for n := range v {
				lost = append(lost, lostPlaces(fmt.Sprintf("%s[%d]", at, n), v[n], hidden[n], held)...)
			}
			return lost
		}
	}
	if text, ok := canonicalJSON(stored); ok && held[text] {
		return nil
	}
	return []string{at}
}

// addValues notes value and every value inside it.
func addValues(held map[string]bool, value any) {
	if text, ok := canonicalJSON(value); ok {
		held[text] = true
	}
	switch v := value.(type) {
	case map[string]any:
		for _, child := range v {
			addValues(held, child)
		}
	case []any:
		for _, child := range v {
			addValues(held, child)
		}
	}
}
