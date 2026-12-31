package seal

import (
	"bytes"
	"encoding/json"
)

// node is a value of a text with its place.
type node struct {
	Span
	isString bool
	text     string // the string, where the value is one
	number   bool
	full     bool // an object or a list with something in it
}

// holds reports whether a secret place with this value holds something to encrypt.
func (n node) holds() bool {
	if n.isString {
		return n.text != "" && n.text != "********" && n.text != Lost
	}
	return n.number || n.full
}

type member struct {
	name string
	node
}

// walker reads a valid JSON text once, value by value.
type walker struct {
	text   []byte
	dec    *json.Decoder
	err    error
	text_  func(n node, s string)
	object func(members []member, root bool)
}

func newWalker(text []byte) *walker {
	dec := json.NewDecoder(bytes.NewReader(text))
	dec.UseNumber()
	return &walker{text: text, dec: dec}
}

// token reads the next token and returns its place. The separators before it are no part of it.
func (w *walker) token() (json.Token, Span) {
	start := int(w.dec.InputOffset())
	for start < len(w.text) && bytes.IndexByte([]byte(" \t\r\n,:"), w.text[start]) >= 0 {
		start++
	}
	token, err := w.dec.Token()
	if err != nil && w.err == nil {
		w.err = err
	}
	return token, Span{start, int(w.dec.InputOffset())}
}

// value reads the next value, depth objects and lists down.
func (w *walker) value(depth int) node {
	token, span := w.token()
	n := node{Span: span}
	switch t := token.(type) {
	case string:
		n.isString, n.text = true, t
		if w.text_ != nil {
			w.text_(n, t)
		}
	case json.Number:
		n.number = true
	case json.Delim:
		var members []member
		for w.err == nil && w.dec.More() {
			n.full = true
			var name string
			if t == '{' {
				key, _ := w.token()
				name, _ = key.(string)
			}
			child := w.value(depth + 1)
			if t == '{' && w.object != nil {
				members = append(members, member{name, child})
			}
		}
		_, closing := w.token()
		n.End = closing.End
		if t == '{' && w.object != nil {
			w.object(members, depth == 0)
		}
	}
	return n
}
