package restore

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

// NoPasswordsMark is the application id that a SQLite database without passwords carries. A server
// start takes it away: a live database holds passwords again as soon as somebody types one.
const NoPasswordsMark = 0x53484e50

// ErrNoPasswords is the refusal of a backup that holds no passwords.
var ErrNoPasswords = &CheckError{Reason: "This backup holds no passwords, and this version cannot restore it yet. Nothing was changed."}

const (
	// headerSize reaches past the application id, which stands at byte 68 of a SQLite file.
	headerSize = 72
	// zipHeaderSize is the fixed part of the header before a file in a zip archive.
	zipHeaderSize = 30
)

// StartSize is how much of the start of a file HoldsNoPasswords needs.
const StartSize = 4096

// HoldsNoPasswords reports whether start is the start of a database that holds no passwords, or of the
// gzip or zip file of one.
func HoldsNoPasswords(start []byte) bool {
	var packed io.Reader
	switch {
	case bytes.HasPrefix(start, []byte{0x1f, 0x8b}):
		reader, err := gzip.NewReader(bytes.NewReader(start))
		if err != nil {
			return false
		}
		packed = reader
	case bytes.HasPrefix(start, []byte("PK\x03\x04")) && len(start) >= zipHeaderSize:
		// The sizes of the name and of the extra field say where the file's own bytes begin.
		data := zipHeaderSize + int(binary.LittleEndian.Uint16(start[26:])) + int(binary.LittleEndian.Uint16(start[28:]))
		if data > len(start) {
			return false
		}
		packed = bytes.NewReader(start[data:])
		if binary.LittleEndian.Uint16(start[8:]) == zip.Deflate {
			packed = flate.NewReader(packed)
		}
	}
	if packed != nil {
		header := make([]byte, headerSize)
		// A cut file ends in an error, after what it held.
		n, _ := io.ReadFull(packed, header)
		start = header[:n]
	}
	return len(start) >= headerSize && bytes.HasPrefix(start, []byte("SQLite format 3\x00")) &&
		binary.BigEndian.Uint32(start[68:]) == NoPasswordsMark
}

// FileHoldsNoPasswords is HoldsNoPasswords of the file at path.
func FileHoldsNoPasswords(path string) (bool, error) {
	file, err := os.Open(path) // #nosec G304 -- the caller's own file, checked by it
	if err != nil {
		return false, err
	}
	defer func() { _ = file.Close() }()
	start := make([]byte, StartSize)
	n, err := io.ReadFull(file, start)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return false, err
	}
	return HoldsNoPasswords(start[:n]), nil
}

// CheckHoldsPasswords refuses the backup file at path where it holds no passwords.
func CheckHoldsPasswords(_ context.Context, path string) error {
	without, err := FileHoldsNoPasswords(path)
	if err != nil {
		return fmt.Errorf("read the start of the backup: %w", err)
	}
	if without {
		return ErrNoPasswords
	}
	return nil
}
