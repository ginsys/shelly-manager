package config

import (
	"encoding/base64"
	"errors"
	"regexp"
	"strings"

	"github.com/ginsys/shelly-manager/internal/database/seal"
)

// A key that is lost is named by its id, which the server says.
var lostKey = regexp.MustCompile(`^lost:[0-9a-f]{8}$`)

// ValidateEncryptionKeys stops the start on a security.encryption_key or security.encryption_key_old
// that is not what it should be, and keeps the keys for GetDatabaseConfig. The reason never holds the
// value.
func (c *Config) ValidateEncryptionKeys() error {
	const how = " is not 32 random bytes in base64: make one with openssl rand -base64 32"
	read := func(value string) (*seal.Key, error) {
		raw, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			return nil, err
		}
		return seal.NewKey(raw)
	}
	c.encryptionKey, c.oldKey, c.lostKeyID = nil, nil, ""
	if value := c.Security.EncryptionKey; value != "" {
		key, err := read(value)
		if err != nil {
			return errors.New("security.encryption_key" + how)
		}
		c.encryptionKey = key
	}
	switch old := c.Security.EncryptionKeyOld; {
	case lostKey.MatchString(old):
		c.lostKeyID = strings.TrimPrefix(old, "lost:")
	case old != "":
		key, err := read(old)
		if err != nil {
			return errors.New("security.encryption_key_old" + how)
		}
		c.oldKey = key
	}
	return nil
}
