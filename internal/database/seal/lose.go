package seal

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/ginsys/shelly-manager/internal/redact"
)

// The marks of a lost value that stood where a list of texts or a map of texts is read.
const (
	lostList = `["` + Lost + `"]`
	lostMap  = `{"` + Lost + `":"` + Lost + `"}`
)

// lostMarks are the marks by the folded name of a place; every other place takes Lost as a text.
var lostMarks = map[string]string{
	redact.FoldName("urls"):        lostList,
	redact.FoldName("secret_urls"): lostList,
	redact.FoldName("headers"):     lostMap,
}

// LoseText returns text with every value marked that is Gone and that the key does not open: it was
// encrypted with a key that is lost, and no reader can tell it from a text that only looks like one. A
// typed text that is too short, or no base64, is not Gone and stays. A text that is not JSON is marked
// only where it is such a value as a whole, as CheckJSON reads it.
func (k *Key) LoseText(text []byte, rules Rules) []byte {
	gone := func(value string) bool {
		_, err := k.Open(value)
		return err != nil && value != Lost && Gone(value)
	}
	if !json.Valid(text) {
		if gone(string(text)) {
			return lost
		}
		return text
	}
	found := map[Span][]byte{}
	w := newWalker(text)
	w.text_ = func(n node, s string) {
		if gone(s) {
			found[n.Span] = lost
		}
	}
	w.object = func(members []member, _ bool) {
		for _, m := range members {
			if mark, ok := lostMarks[redact.FoldName(m.name)]; ok && !rules.Texts && found[m.Span] != nil {
				found[m.Span] = []byte(mark)
			}
		}
	}
	w.value(0)
	places := slices.SortedFunc(maps.Keys(found), func(a, b Span) int { return a.Start - b.Start })
	next := 0
	return splice(text, places, func([]byte) []byte { next++; return found[places[next-1]] })
}
