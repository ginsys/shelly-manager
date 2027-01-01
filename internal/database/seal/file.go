package seal

import (
	"bytes"
	"slices"
	"strings"
)

// A stored file is one line of text, which says that it is encrypted and with which key, and then the
// encrypted bytes. The line is authenticated with them.
const (
	fileMark = "shelly-enc:v1 "
	fileHead = len(fileMark) + 8 + len(" n\n")
)

// SealFile returns data encrypted. withoutPasswords is noted in its line, so that it is known without
// opening the file. The result uses the memory of data: the caller uses data no more.
func (k *Key) SealFile(data []byte, withoutPasswords bool) []byte {
	note := "0"
	if withoutPasswords {
		note = "1"
	}
	head := []byte(fileMark + k.id + " " + note + "\n")
	n := len(data)
	buffer := slices.Grow(data, fileHead+k.aead.Overhead())[:fileHead+n]
	copy(buffer[fileHead:], buffer[:n])
	copy(buffer, head)
	return k.aead.Seal(buffer[:fileHead], nil, buffer[fileHead:], head)
}

// Marked reports whether the bytes start as a stored file that is encrypted whole does.
func Marked(start []byte) bool { return bytes.HasPrefix(start, []byte(fileMark)) }

// FileKey reads the line at the start of a stored file: the id of its key, and whether it was noted to
// hold no password. sealed is false for bytes that have no such line.
func FileKey(start []byte) (id string, withoutPasswords, sealed bool) {
	if len(start) < fileHead || !Marked(start) || start[fileHead-3] != ' ' || start[fileHead-1] != '\n' {
		return "", false, false
	}
	// The id goes into messages: it is shown only where the line is one that SealFile writes.
	id = string(start[len(fileMark) : len(fileMark)+8])
	note := start[fileHead-2]
	if strings.Trim(id, "0123456789abcdef") != "" || (note != '0' && note != '1') {
		return "", false, false
	}
	return id, note == '1', true
}

// OpenFile returns the file that SealFile encrypted. It uses the memory of sealed.
func (k *Key) OpenFile(sealed []byte) ([]byte, error) {
	// The line with the key id is authenticated, so another key fails here too.
	if _, _, ok := FileKey(sealed); !ok {
		return nil, errRefused
	}
	data, err := k.aead.Open(sealed[fileHead:fileHead], nil, sealed[fileHead:], sealed[:fileHead])
	if err != nil {
		return nil, errRefused
	}
	return data, nil
}
