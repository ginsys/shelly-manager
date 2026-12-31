package seal

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/ginsys/shelly-manager/internal/redact"
)

// Span is the place of one value in a text: text[Start:End].
type Span struct{ Start, End int }

// Rules are what one column hides beside what every column hides: the value under a secret key name
// (redact.SecretKey) and under "urls" (action addresses), the values of a difference whose path names
// a secret, the "default_value" beside a "name" that is a secret name, and every string with an "@".
// An "@" is not looked into: a login in front of an address has too many spellings, and a string
// sealed without need reads back byte for byte.
type Rules struct {
	// RootSlots are names that hold a credential at the root of the text only.
	RootSlots redact.Slots
	// Differences says that the column holds a list of differences, each with a text path. A text of
	// another shape cannot be searched by path and is sealed whole, as the API masks it whole.
	Differences bool
	// Texts says that the column holds a map of texts: a lost value there is a text, whatever its name.
	Texts bool
}

// RulesFor returns the rules of a column.
func RulesFor(table, column string) Rules {
	// SQLite takes a table name in any case.
	switch strings.ToLower(table) + "." + column {
	case "notification_channels.config":
		return Rules{RootSlots: redact.ChannelSlots}
	case "config_histories.changes":
		return Rules{Differences: true}
	case "provisioner_agents.metadata":
		return Rules{Texts: true}
	}
	return Rules{}
}

// Places returns the values of text that are secret, in their order and none inside another. A text
// that is not JSON cannot be searched, so it is secret as a whole.
func Places(text []byte, rules Rules) []Span {
	whole := []Span{{0, len(text)}}
	switch string(text) {
	case "", redact.Placeholder, string(lost):
		return nil
	}
	if !json.Valid(text) || rules.Differences && !differenceList(text) {
		return whole
	}
	var found []Span
	w := newWalker(text)
	w.text_ = func(n node, s string) {
		if strings.Contains(s, "@") {
			found = append(found, n.Span)
		}
	}
	w.object = func(members []member, root bool) {
		secretPath := namesSecretPath(members)
		// A template variable holds its value beside its name.
		variable := slices.ContainsFunc(members, func(m member) bool {
			return m.isString && redact.FoldName(m.name) == redact.FoldName("name") && redact.SecretKey(m.text)
		})
		for _, m := range members {
			name := redact.FoldName(m.name)
			side := name == redact.FoldName("expected") || name == redact.FoldName("actual")
			secret := redact.SecretKey(m.name) || name == redact.FoldName("urls") ||
				root && rules.RootSlots.Has(m.name) || side && secretPath ||
				variable && name == redact.FoldName("default_value")
			// The marks of a lost list and of lost headers stand as Lost does: they are no value.
			// A slice, not a string: a copy of every value at every level costs the square of the text.
			value := text[m.Start:m.End]
			if secret && m.holds() && string(value) != lostList && string(value) != lostMap {
				found = append(found, m.Span)
			}
		}
	}
	if w.value(0); w.err != nil {
		return whole
	}
	return outermost(found)
}

// SealText returns text with every secret place encrypted. A string that this key or one of replaced
// opens is encrypted too, wherever it stands: it is a copied value, which OpenText would else turn
// into the secret it holds, and which a replaced key would still open.
func (k *Key) SealText(text []byte, rules Rules, replaced ...*Key) []byte {
	places := Places(text, rules)
	for _, key := range append(replaced, k) {
		if copied, _ := key.sealedStrings(text); len(copied) > 0 {
			places = outermost(append(places, copied...))
		}
	}
	return splice(text, places, func(value []byte) []byte { return k.Seal(value) })
}

// OpenText returns text with every value that the key authenticates decrypted, one level deep. Every
// other byte stays, a value that does not open included.
func (k *Key) OpenText(text []byte) []byte {
	places, values := k.sealedStrings(text)
	next := 0
	return splice(text, places, func([]byte) []byte { next++; return values[next-1] })
}

// sealedStrings returns the places of the strings of a JSON text that the key opens, with their values.
// Only a string that starts as Seal writes it counts: one spelled with an escape there is not it.
func (k *Key) sealedStrings(text []byte) (places []Span, values [][]byte) {
	start := []byte(`"` + prefix)
	if !bytes.Contains(text, start) || !json.Valid(text) {
		return nil, nil
	}
	w := newWalker(text)
	w.text_ = func(n node, s string) {
		if !bytes.HasPrefix(text[n.Start:n.End], start) {
			return
		}
		if value, err := k.Open(s); err == nil {
			places, values = append(places, n.Span), append(values, value)
		}
	}
	if w.value(0); w.err != nil {
		return nil, nil
	}
	return places, values
}

// splice returns text with each of the places, which are in order, replaced.
func splice(text []byte, places []Span, replace func([]byte) []byte) []byte {
	if len(places) == 0 {
		return text
	}
	var out []byte
	end := 0
	for _, place := range places {
		out = append(out, text[end:place.Start]...)
		out = append(out, replace(text[place.Start:place.End])...)
		end = place.End
	}
	return append(out, text[end:]...)
}

// outermost puts the places in order and drops each one that lies inside another.
func outermost(places []Span) []Span {
	slices.SortFunc(places, func(a, b Span) int { return cmp.Or(a.Start-b.Start, b.End-a.End) })
	end := 0
	return slices.DeleteFunc(places, func(p Span) bool {
		if p.Start < end {
			return true
		}
		end = p.End
		return false
	})
}

// namesSecretPath says of the object of a difference whether a path of it names a secret. A name given
// twice counts each time.
func namesSecretPath(members []member) bool {
	for _, m := range members {
		if redact.FoldName(m.name) != redact.FoldName("path") || !m.isString {
			continue
		}
		for _, segment := range strings.Split(m.text, ".") {
			if redact.SecretKey(segment) || redact.FoldName(segment) == redact.FoldName("urls") {
				return true
			}
		}
	}
	return false
}

// differenceList reports whether text is null or a list of objects that each have a text path. It
// decodes as the API does, which takes a number of any size.
func differenceList(text []byte) bool {
	doc, ok := redact.DecodeJSON(text)
	if !ok || doc == nil {
		return ok
	}
	list, ok := doc.([]any)
	for _, item := range list {
		diff, _ := item.(map[string]any)
		if _, isText := diff["path"].(string); !isText {
			return false
		}
	}
	return ok
}
