package config

import (
	"encoding/base64"
	"errors"
	"regexp"

	"github.com/ginsys/shelly-manager/internal/database/seal"
)

// A key that is lost is named by its id, which the server says.
var lostKey = regexp.MustCompile(`^lost:[0-9a-f]{8}$`)

// ValidateEncryptionKeys stops the start on a security.encryption_key or security.encryption_key_old
// that is not what it should be, and keeps the key for GetDatabaseConfig. The reason never holds the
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
	c.encryptionKey = nil
	if value := c.Security.EncryptionKey; value != "" {
		key, err := read(value)
		if err != nil {
			return errors.New("security.encryption_key" + how)
		}
		c.encryptionKey = key
	}
	if old := c.Security.EncryptionKeyOld; old != "" && !lostKey.MatchString(old) {
		if _, err := read(old); err != nil {
			return errors.New("security.encryption_key_old" + how)
		}
	}
	return nil
}
