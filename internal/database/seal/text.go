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
// a secret, and an address with a login in it.
type Rules struct {
	// RootSlots are names that hold a credential at the root of the text only.
	RootSlots redact.Slots
	// Differences says that the column holds a list of differences, each with a text path. A text of
	// another shape cannot be searched by path and is sealed whole, as the API masks it whole.
	Differences bool
}

// RulesFor returns the rules of a column.
func RulesFor(table, column string) Rules {
	switch table + "." + column {
	case "notification_channels.config":
		return Rules{RootSlots: redact.ChannelSlots}
	case "config_histories.changes":
		return Rules{Differences: true}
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
		if holdsLogin(s) {
			found = append(found, n.Span)
		}
	}
	w.object = func(members []member, root bool) {
		secretPath, serverPath := pathsOf(members)
		for _, m := range members {
			name := redact.FoldName(m.name)
			side := name == redact.FoldName("expected") || name == redact.FoldName("actual")
			switch {
			case redact.SecretKey(m.name) || name == redact.FoldName("urls") ||
				root && rules.RootSlots.Has(m.name) || side && secretPath:
				if m.holds() {
					found = append(found, m.Span)
				}
			case m.isString && strings.Contains(m.text, "@") &&
				(name == redact.FoldName("server") || side && serverPath):
				// The broker address takes a login with no password too.
				found = append(found, m.Span)
			}
		}
	}
	if w.value(0); w.err != nil {
		return whole
	}
	return outermost(found)
}

// SealText returns text with every secret place encrypted.
func (k *Key) SealText(text []byte, rules Rules) []byte {
	return splice(text, Places(text, rules), func(value []byte) []byte { return k.Seal(value) })
}

// OpenText returns text with every value that the key authenticates decrypted. Every other byte stays,
// a value that does not open included.
func (k *Key) OpenText(text []byte) []byte {
	if !bytes.Contains(text, []byte(prefix)) || !json.Valid(text) {
		return text
	}
	var places []Span
	var values [][]byte
	w := newWalker(text)
	w.text_ = func(n node, s string) {
		if value, err := k.Open(s); err == nil {
			places, values = append(places, n.Span), append(values, value)
		}
	}
	if w.value(0); w.err != nil {
		return text
	}
	next := 0
	return splice(text, places, func([]byte) []byte { next++; return values[next-1] })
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

// holdsLogin reports whether s is an address with "user:password@" in it.
func holdsLogin(s string) bool {
	if _, rest, ok := strings.Cut(s, "://"); ok {
		s = rest
	}
	at := strings.LastIndex(s, "@")
	return at > 0 && strings.Contains(s[:at], ":")
}

// pathsOf says of the object of a difference whether a path of it names a secret, or the broker
// address. A name given twice counts each time.
func pathsOf(members []member) (secret, server bool) {
	for _, m := range members {
		if redact.FoldName(m.name) != redact.FoldName("path") || !m.isString {
			continue
		}
		segments := strings.Split(m.text, ".")
		for _, segment := range segments {
			if redact.SecretKey(segment) || redact.FoldName(segment) == redact.FoldName("urls") {
				secret = true
			}
		}
		server = server || redact.FoldName(segments[len(segments)-1]) == redact.FoldName("server")
	}
	return secret, server
}

// differenceList reports whether text is null or a list of objects that each have a text path.
func differenceList(text []byte) bool {
	var list []map[string]any
	if json.Unmarshal(text, &list) != nil {
		return false
	}
	for _, item := range list {
		if _, ok := item["path"].(string); !ok {
			return false
		}
	}
	return true
}
