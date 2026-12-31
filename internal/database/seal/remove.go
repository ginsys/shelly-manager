package seal

import (
	"encoding/json"

	"github.com/ginsys/shelly-manager/internal/redact"
)

// Remove returns text with the mark of its place at every secret place, and at every string that is
// Gone: what a backup without passwords holds.
func Remove(text []byte, rules Rules) []byte {
	places := Places(text, rules)
	// The marks by where a named value starts.
	marks := map[int]string{}
	if json.Valid(text) {
		w := newWalker(text)
		w.text_ = func(n node, s string) {
			if Gone(s) {
				places = append(places, n.Span)
			}
		}
		w.object = func(members []member, _ bool) {
			for _, m := range members {
				if mark, ok := lostMarks[redact.FoldName(m.name)]; ok {
					marks[m.Start] = mark
				}
			}
		}
		w.value(0)
	}
	places = outermost(places)
	next := 0
	return splice(text, places, func([]byte) []byte {
		start := places[next].Start
		next++
		if mark, ok := marks[start]; ok {
			return []byte(mark)
		}
		return lost
	})
}
