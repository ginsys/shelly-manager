package seal

import "encoding/json"

// Remove returns text with the mark of its place at every secret place, and at every string that is
// Gone: what a backup without passwords holds.
func Remove(text []byte, rules Rules) []byte {
	places := Places(text, rules)
	if json.Valid(text) {
		w := newWalker(text)
		w.text_ = func(n node, s string) {
			if Gone(s) {
				places = append(places, n.Span)
			}
		}
		w.value(0)
	}
	return markAt(text, outermost(places), rules)
}
