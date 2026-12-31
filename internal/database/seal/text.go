package seal

import (
	"bytes"
	"cmp"
	"encoding/json"
	"regexp"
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

// SealText returns text with every secret place encrypted. A string that this key already opens is
// encrypted too, wherever it stands: OpenText would else turn a copied value into the secret it holds.
func (k *Key) SealText(text []byte, rules Rules) []byte {
	places := Places(text, rules)
	if copied, _ := k.sealedStrings(text); len(copied) > 0 {
		places = outermost(append(places, copied...))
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

// holdsLogin reports whether s is an address with "user:password@" in it.
func holdsLogin(s string) bool {
	// Only a scheme is cut off: "user:password@host/?next=http://…" starts with the login.
	if scheme, rest, ok := strings.Cut(s, "://"); ok && !strings.ContainsAny(scheme, ":@/") {
		s = rest
	}
	at := strings.LastIndex(s, "@")
	if at <= 0 || !strings.Contains(s[:at], ":") {
		return false
	}
	// In "host:8443/users/a@example.com" the @ is in the path: what is before it is a host and a port.
	// A text that goes on after the address, with a space or a second address, is not read that way.
	end := strings.IndexAny(s, "/?#")
	return end < 0 || !hostAndPort.MatchString(s[:end]) || strings.ContainsAny(s, " \t\r\n,;") || strings.Contains(s, "://")
}

// hostAndPort is a host with a port, or an IPv6 host with or without one.
var hostAndPort = regexp.MustCompile(`^([^:@]+:[0-9]+|\[[^\]@]*\](:[0-9]+)?)$`)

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
