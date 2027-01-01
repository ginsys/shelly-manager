package sync

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ginsys/shelly-manager/internal/configuration"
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

// sameJSON compares two values as JSON, a number as it is written.
func sameJSON(a, b any) bool {
	left, leftOK := canonicalJSON(a)
	right, rightOK := canonicalJSON(b)
	return leftOK && rightOK && left == right
}

// canonicalJSON is the one text of a decoded JSON value.
func canonicalJSON(value any) (string, bool) {
	raw, err := json.Marshal(value)
	return string(raw), err == nil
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
	r := &resolver{marker: RedactedValue}
	value, _ := r.value("", object, stored, hidden, view != nil, "")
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
		lost = lostPlaces("", stored, hidden, result, nil)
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

// resolver fills the places that hold marker. keep: a place nothing is saved for stays as the file
// has it, and is otherwise left out.
type resolver struct {
	marker string
	keep   bool
	need   []string
	// also are fields that say where a password is sent in this record, beside boundFields.
	also []string
	// moved: something that decides a server of the merged configuration changed, so only a server or a
	// network beside a password says that it still goes where it did.
	moved bool
	// template: where moved, not even that, because a device can put another server over a template's.
	template bool
}

// movedWhy is the reason around a value of the merged configuration where moved.
const movedWhy = ": a server, user or network changed"

// value resolves one value of the file against the saved one and its masked form. A false result
// means that nothing is saved for it and the place is left out. why is set where an owner around the
// value changed: no marker under that owner is filled.
func (r *resolver) value(at string, in, stored, masked any, saved bool, why string) (any, bool) {
	if !holdsText(in, r.marker) {
		return in, true
	}
	// A part with owners of its own answers for itself; everything else belongs to those around it.
	if !r.bareMarker(in) {
		why = ""
	}
	// What the export writes for the saved value stands for that value, and nothing else does.
	if why == "" && saved && !holdsText(stored, r.marker) && sameJSON(in, masked) {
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
		changed := func(owner string) string { return ": the " + owner + " changed, so type its password" }
		if owner := r.changedOwner(v, hidden, current, slices.Concat(boundFields, r.also)); current != nil && owner != "" {
			why = changed(owner)
		}
		out := map[string]any{}
		for _, name := range slices.Sorted(maps.Keys(v)) {
			child, has := current[name]
			// The name of a variable says whether its default_value is a password, and says nothing of
			// what stands beside it. Under a new name nothing saved for the default_value is used, also
			// not where it has a server of its own.
			childWhy := why
			// The device's own login, at the top of a column (Gen1 names it login), goes with the device,
			// and an address names its server itself.
			login := (strings.EqualFold(name, "auth") || strings.EqualFold(name, "login")) && !strings.ContainsAny(at, ".[")
			if why == movedWhy && (login || strings.Contains(strings.ToLower(name), "urls")) {
				childWhy = ""
			}
			if current != nil && strings.EqualFold(name, "default_value") &&
				r.changedOwner(v, hidden, current, []string{"name"}) != "" {
				child, has, childWhy = nil, false, cmp.Or(why, changed("name"))
			}
			if result, ok := r.value(join(at, name), v[name], child, hidden[name], has, childWhy); ok {
				out[name] = result
			}
		}
		return out, true
	case []any:
		return r.list(at, v, stored, masked, why)
	}
	r.need = append(r.need, at+why)
	return r.unfilled(in)
}

// unfilled is what a place is that nothing saved fills.
func (r *resolver) unfilled(in any) (any, bool) {
	if r.keep {
		return in, true
	}
	return nil, false
}

// bareMarker reports whether the marker stands in value outside any object that has an owner field.
// A field that holds null names no owner.
func (r *resolver) bareMarker(value any) bool {
	switch v := value.(type) {
	case string:
		return strings.Contains(v, r.marker)
	case []any:
		return slices.ContainsFunc(v, r.bareMarker)
	case map[string]any:
		for name, child := range v {
			owner := ownerField(name)
			if child != nil && owner != "" && (!r.moved || !r.template && (owner == "server" || owner == "ssid")) {
				return false
			}
		}
		return slices.ContainsFunc(slices.Collect(maps.Keys(v)), func(name string) bool {
			// An address names its server itself.
			return (!r.moved || !strings.Contains(strings.ToLower(name), "urls")) && r.bareMarker(v[name])
		})
	}
	return false
}

// ownerFields are the fields that say whose password stands beside them.
var ownerFields = []string{"server", "user", "ssid", "username", "auth_user"}

// ownerField is the owner field that name spells, or "". Names fold as the settings decoder folds them.
func ownerField(name string) string {
	at := slices.IndexFunc(ownerFields, func(owner string) bool { return strings.EqualFold(owner, name) })
	if at < 0 {
		return ""
	}
	return ownerFields[at]
}

// boundFields say where a password is sent: its owners, and what a rollback binds a secret to. A
// port says nothing by itself, so it makes no part answer for itself as an owner does.
var boundFields = append(configuration.SecretBindingFields(), ownerFields...)

// changedOwner names the field of bound in object that does not read as it was saved. A saved field
// that holds the marker itself never does.
func (r *resolver) changedOwner(object, masked, saved map[string]any, bound []string) string {
	for _, name := range slices.Sorted(maps.Keys(union(object, masked))) {
		at := slices.IndexFunc(bound, func(field string) bool { return strings.EqualFold(field, name) })
		if at >= 0 && (!sameJSON(object[name], masked[name]) || holdsText(saved[name], r.marker)) {
			return bound[at]
		}
	}
	return ""
}

// list resolves the entries of a list. A position never says whose password a marker stands for: an
// entry is found where exactly one saved entry reads like it without passwords, and a variable also
// by its name.
func (r *resolver) list(at string, in []any, stored, masked any, why string) (any, bool) {
	current, _ := stored.([]any)
	hidden, _ := masked.([]any)
	if len(hidden) != len(current) {
		current, hidden = nil, nil
	}
	out := make([]any, 0, len(in))
	taken := map[int]bool{}
	for n, entry := range in {
		place := fmt.Sprintf("%s[%d]", at, n)
		if !holdsText(entry, r.marker) {
			out = append(out, entry)
			continue
		}
		// Under a changed owner a whole saved entry comes back only where it has its own.
		whole := why == "" || !r.bareMarker(entry)
		if match, ok := r.onlyMatch(entry, current, hidden, taken); ok && whole {
			out = append(out, match)
			continue
		}
		// Actions have nothing to be told apart by but their place, so the saved one comes back only
		// where the file has as many actions and the action at that place reads the same.
		if whole && strings.EqualFold(at, "settings.actions") && len(in) == len(current) && len(hidden) == len(current) &&
			sameJSON(entry, hidden[n]) && !holdsText(current[n], r.marker) {
			out = append(out, current[n])
			continue
		}
		var child, childHidden any
		saved := false
		if m, ok := variableNamed(entry, current); ok {
			child, childHidden, saved = current[m], hidden[m], true
		}
		if _, isObject := entry.(map[string]any); isObject {
			result, _ := r.value(place, entry, child, childHidden, saved, why)
			out = append(out, result)
			continue
		}
		// A list of texts with one that cannot be filled is left out whole: a shorter list of
		// action addresses, or an empty one, would clear addresses on the device.
		r.need = append(r.need, at+why)
		return r.unfilled(in)
	}
	return out, true
}

// onlyMatch is the one saved entry that reads like entry in a file without passwords. In a restore a
// saved entry fills one place: taken has those that did.
func (r *resolver) onlyMatch(entry any, stored, masked []any, taken map[int]bool) (any, bool) {
	var found any
	at, count := 0, 0
	for n := range masked {
		if !taken[n] && n < len(stored) && sameJSON(entry, masked[n]) && !holdsText(stored[n], r.marker) &&
			(count == 0 || !sameJSON(found, stored[n])) {
			found, at = stored[n], n
			count++
		}
	}
	if count == 1 {
		taken[at] = r.keep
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

// lostPlaces are the places of a saved password whose text the result no longer holds there. In an
// object the place counts. The entries of a list can move, so inside one held counts every value of
// that list of the result, the text anywhere in it counts, and each saved place takes one.
func lostPlaces(at string, stored, masked, result any, held map[string]int) []string {
	if sameJSON(stored, masked) {
		return nil
	}
	var lost []string
	switch v := stored.(type) {
	case map[string]any:
		if hidden, isObject := masked.(map[string]any); isObject {
			object, _ := result.(map[string]any)
			for _, name := range slices.Sorted(maps.Keys(v)) {
				lost = append(lost, lostPlaces(join(at, name), v[name], hidden[name], object[name], held)...)
			}
			return lost
		}
	case []any:
		if hidden, isList := masked.([]any); isList && len(hidden) == len(v) {
			if held == nil {
				held = map[string]int{}
				addValues(held, result)
			}
			for n := range v {
				lost = append(lost, lostPlaces(fmt.Sprintf("%s[%d]", at, n), v[n], hidden[n], nil, held)...)
			}
			return lost
		}
	}
	if held == nil && sameJSON(stored, result) {
		return nil
	}
	if text, ok := canonicalJSON(stored); ok && held[text] > 0 {
		held[text]--
		return nil
	}
	return []string{at}
}

// addValues counts value and every value inside it.
func addValues(held map[string]int, value any) {
	if text, ok := canonicalJSON(value); ok {
		held[text]++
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
