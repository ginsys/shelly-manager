package seal

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/ginsys/shelly-manager/internal/redact"
)

// ErrGone is what a refusal of a lost or still encrypted value is, for errors.Is.
var ErrGone = errors.New("the value is not saved here")

// goneError names the place of such a value, never the value.
type goneError struct{ place string }

func (e goneError) Error() string {
	name := e.place[strings.LastIndex(e.place, ".")+1:]
	lower := strings.ToLower(name)
	what := "text"
	switch {
	case strings.Contains(lower, "url") || lower == "recipients" || lower == "server" || lower == "host" || lower == "address":
		what = "address"
	case redact.SecretKey(name) || lower == "headers":
		what = "password"
	}
	return e.place + ": This " + what + " is not saved here. Type it again."
}

func (goneError) Is(target error) bool { return target == ErrGone }

// Refusal is the sentence for a person where err refuses such a value, else "". What wraps the
// refusal is left out.
func Refusal(err error) string {
	var gone goneError
	if errors.As(err, &gone) {
		return gone.Error()
	}
	return ""
}

// Gone reports whether a text that a reader got is no value: it is lost, or it is still encrypted,
// which takes prefix and at least a nonce (12 bytes) and a tag (16 bytes).
func Gone(text string) bool {
	if text == Lost {
		return true
	}
	encoded, ok := strings.CutPrefix(text, prefix)
	if !ok {
		return false
	}
	sealed, err := encoding.DecodeString(encoded)
	return err == nil && len(sealed) >= 28
}

// Check refuses the value of place where it is Gone. Every point that uses a stored value calls this
// or CheckJSON first.
func Check(place, value string) error {
	if Gone(value) {
		return goneError{place}
	}
	return nil
}

// CheckJSON refuses a text in which any string is Gone, and names the first such place. whole names
// the place where the text itself is gone.
func CheckJSON(whole string, text []byte) error {
	doc, ok := redact.DecodeJSON(text)
	if !ok {
		return Check(whole, string(text))
	}
	place, found := gonePlace("", doc)
	if !found {
		// The decoded text keeps one of two members of one name, and a reader can take the other.
		w := newWalker(text)
		w.text_ = func(_ node, s string) { found = found || Gone(s) }
		if w.value(0); !found {
			return nil
		}
	}
	if place == "" {
		place = whole
	}
	return goneError{place}
}

func gonePlace(place string, node any) (string, bool) {
	switch v := node.(type) {
	case string:
		return place, Gone(v)
	case []any:
		for _, child := range v {
			if found, ok := gonePlace(place, child); ok {
				return found, true
			}
		}
	case map[string]any:
		for _, name := range slices.Sorted(maps.Keys(v)) {
			child := name
			switch {
			// A lost list or map holds the mark as its name too: the place is the one that holds it.
			case name == Lost:
				child = place
			case place != "":
				child = place + "." + name
			}
			if found, ok := gonePlace(child, v[name]); ok {
				return found, true
			}
		}
	}
	return "", false
}
