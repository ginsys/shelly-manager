package configuration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"unicode"
)

// maxPathDepth is the longest path that can address a field of DeviceConfiguration, with a wide
// margin. A null below it is not kept, so a body of deeply nested arrays costs no memory.
const maxPathDepth = 16

// NullPaths lists the path of every field that a raw JSON body sets to null. A decoded struct
// cannot tell null from an omitted field, so the raw text is read. Keys are lower case, because the
// decoder matches keys without regard to case, so the keys keep their own spelling here and
// RemovePaths folds them the way the decoder does. A path through an array holds the index of the
// element. A key that appears twice in one object, in any casing, is an error: the struct decode
// and this reading could not agree on which one wins.
func NullPaths(raw []byte) ([][]string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var paths [][]string
	var path []string
	if err := readNulls(dec, &path, &paths); err != nil {
		return nil, err
	}
	return paths, nil
}

// readNulls keeps one path stack for the whole body. A path is copied only when it is recorded, so
// a deep body costs memory in proportion to its size and never to its depth times its null count.
func readNulls(dec *json.Decoder, path *[]string, paths *[][]string) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch t := tok.(type) {
	case nil:
		if n := len(*path); n > 0 && n <= maxPathDepth {
			*paths = append(*paths, append([]string{}, *path...))
		}
	case json.Delim:
		switch t {
		case '{':
			seen := map[string]bool{}
			for dec.More() {
				keyTok, keyErr := dec.Token()
				if keyErr != nil {
					return keyErr
				}
				key := keyTok.(string)
				if folded := foldKey(key); seen[folded] {
					return fmt.Errorf("duplicate key %q", key)
				} else {
					seen[folded] = true
				}
				*path = append(*path, key)
				err = readNulls(dec, path, paths)
				*path = (*path)[:len(*path)-1]
				if err != nil {
					return err
				}
			}
		case '[':
			for i := 0; dec.More(); i++ {
				// Past the longest address the index is never read, so it is not formatted.
				index := ""
				if len(*path) < maxPathDepth {
					index = strconv.Itoa(i)
				}
				*path = append(*path, index)
				err = readNulls(dec, path, paths)
				*path = (*path)[:len(*path)-1]
				if err != nil {
					return err
				}
			}
		}
		if _, err := dec.Token(); err != nil && err != io.EOF {
			return err
		}
	}
	return nil
}

// foldKey maps each rune to the smallest rune of its case-folding orbit, so two keys get the same
// result exactly when strings.EqualFold says they are equal.
func foldKey(s string) string {
	var b strings.Builder
	for _, r := range s {
		smallest := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < smallest {
				smallest = f
			}
		}
		b.WriteRune(smallest)
	}
	return b.String()
}

// RemovePaths removes the fields at the given paths from config. An optional field (a pointer) is
// removed. A plain field returns to its zero value, and one without omitempty is still written.
// A section that a removal leaves with no JSON content is removed too. A path that is not stored
// changes nothing, and neither does the section around it.
func RemovePaths(config *DeviceConfiguration, paths [][]string) {
	for _, path := range paths {
		removeAt(reflect.ValueOf(config), path)
	}
}

// DropEmptied removes each section on the way to path that holds nothing, the innermost first. It is
// for a field the decoder has already left out, which RemovePaths sees no removal of.
func DropEmptied(config *DeviceConfiguration, path []string) {
	dropEmptied(reflect.ValueOf(config), path)
}

func dropEmptied(v reflect.Value, path []string) {
	v = reflect.Indirect(v)
	if len(path) < 2 || v.Kind() != reflect.Struct {
		return
	}
	field, ok := fieldByJSONName(v, path[0])
	if !ok || field.Kind() != reflect.Pointer || field.IsNil() {
		return
	}
	dropEmptied(field, path[1:])
	if writesNothing(field.Interface()) {
		field.SetZero()
	}
}

// removeAt reports whether it removed a field below v.
func removeAt(v reflect.Value, path []string) bool {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return false
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Struct:
		field, ok := fieldByJSONName(v, path[0])
		if !ok {
			return false
		}
		if len(path) == 1 {
			if field.IsZero() {
				return false
			}
			field.Set(reflect.Zero(field.Type()))
			return true
		}
		if !removeAt(field, path[1:]) {
			return false
		}
		if field.Kind() == reflect.Pointer && !field.IsNil() && writesNothing(field.Interface()) {
			field.Set(reflect.Zero(field.Type()))
		}
		return true
	case reflect.Slice:
		i, err := strconv.Atoi(path[0])
		if err != nil || i < 0 || i >= v.Len() || len(path) == 1 {
			return false
		}
		return removeAt(v.Index(i), path[1:])
	}
	return false
}

// writesNothing reports whether a section has no JSON content. A field without omitempty is
// content even at its zero value, so the zero struct is not always empty.
func writesNothing(section any) bool {
	data, err := json.Marshal(section)
	return err == nil && string(data) == "{}"
}

// fieldByJSONName finds the settable field that the decoder fills for key.
func fieldByJSONName(v reflect.Value, key string) (reflect.Value, bool) {
	for i := 0; i < v.NumField(); i++ {
		sf := v.Type().Field(i)
		if sf.PkgPath != "" {
			continue
		}
		name, _, _ := strings.Cut(sf.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = sf.Name
		}
		if strings.EqualFold(name, key) {
			return v.Field(i), true
		}
	}
	return reflect.Value{}, false
}
