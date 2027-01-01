// Package seal encrypts single values of a stored text: the value at a secret place is replaced by a
// JSON string "enc:v1:<base64 nonce+ciphertext>", and every other byte of the text stays. It acts on a
// database only after Use gave that database a key.
package seal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Lost stands for a value that no key can open any more. Writing it leaves it as it is.
const Lost = "enc:lost"

const prefix = "enc:v1:"

// errRefused says nothing of the value or the key.
var errRefused = errors.New("the encrypted value cannot be opened: it is damaged, or of another key")

var encoding = base64.StdEncoding.Strict()

// Key encrypts and decrypts the values of one database.
type Key struct {
	aead cipher.AEAD
	id   string
}

// ParseKey reads a key as an operator writes it: 32 bytes in base64. The error can name a byte of text,
// so it is never shown.
func ParseKey(text string) (*Key, error) {
	raw, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return nil, err
	}
	return NewKey(raw)
}

// NewKey makes a key of 32 bytes (AES-256-GCM).
func NewKey(raw []byte) (*Key, error) {
	if len(raw) != 32 {
		return nil, fmt.Errorf("an encryption key is 32 bytes, not %d", len(raw))
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	fingerprint := sha256.Sum256(raw)
	return &Key{aead: aead, id: hex.EncodeToString(fingerprint[:])[:8]}, nil
}

// ID names the key without giving anything of it away: the first 8 characters of its fingerprint.
func (k *Key) ID() string { return k.id }

// String and GoString show the id only, so that a printed configuration gives nothing of the key away.
func (k Key) String() string { return "encryption key " + k.id }

// GoString is String, for %#v.
func (k Key) GoString() string { return k.String() }

// Seal returns value encrypted, as the JSON string that takes its place in a text.
func (k *Key) Seal(value []byte) []byte {
	sealed := k.aead.Seal(nil, nil, value, nil)
	text := append([]byte(`"`+prefix), encoding.AppendEncode(nil, sealed)...)
	return append(text, '"')
}

// Wellformed says whether some key could have made stored of n bytes: a nonce, those bytes and a tag.
func Wellformed(stored string, n int) bool {
	encoded, ok := strings.CutPrefix(stored, prefix)
	sealed, err := encoding.DecodeString(encoded)
	return ok && err == nil && len(sealed) == 12+n+16
}

// Open returns the value of the text of such a JSON string, without its quotes.
func (k *Key) Open(stored string) ([]byte, error) {
	encoded, ok := strings.CutPrefix(stored, prefix)
	if !ok {
		return nil, errRefused
	}
	sealed, err := encoding.DecodeString(encoded)
	if err != nil {
		return nil, errRefused
	}
	value, err := k.aead.Open(nil, nil, sealed, nil)
	if err != nil {
		return nil, errRefused
	}
	return value, nil
}

// lost is Lost as it stands in a text.
var lost, _ = json.Marshal(Lost)
