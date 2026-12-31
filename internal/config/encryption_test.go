package config

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateEncryptionKeys(t *testing.T) {
	// Made-up keys.
	good := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	short := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 16))
	long := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3}, 33))
	for _, c := range []struct {
		key, old, refused string
	}{
		{},
		{key: good},
		{key: good, old: good},
		{key: good, old: "lost:0123abcd"},
		{old: "lost:0123abcd"},
		{key: short, refused: "security.encryption_key"},
		{key: long, refused: "security.encryption_key"},
		{key: "made-up words, not base64", refused: "security.encryption_key"},
		{key: " " + good, refused: "security.encryption_key"},
		{key: "lost:0123abcd", refused: "security.encryption_key"},
		{key: good, old: short, refused: "security.encryption_key_old"},
		{key: good, old: "lost:", refused: "security.encryption_key_old"},
		{key: good, old: "lost:0123ABCD", refused: "security.encryption_key_old"},
		{key: good, old: "lost:0123abcde", refused: "security.encryption_key_old"},
	} {
		cfg := &Config{}
		cfg.Security.EncryptionKey, cfg.Security.EncryptionKeyOld = c.key, c.old
		err := cfg.ValidateEncryptionKeys()
		if c.refused == "" {
			require.NoError(t, err, "key %q, old %q", c.key, c.old)
			assert.Equal(t, c.key != "", cfg.GetDatabaseConfig().Key != nil)
			continue
		}
		require.Error(t, err, "key %q, old %q", c.key, c.old)
		assert.Contains(t, err.Error(), c.refused+" is not 32 random bytes in base64")
		assert.Contains(t, err.Error(), "openssl rand -base64 32")
		for _, value := range []string{c.key, c.old} {
			if value != "" {
				assert.NotContains(t, err.Error(), value)
			}
		}
	}
}

// The key prints as its id wherever the database settings are printed.
func TestEncryptionKeyIsNotPrinted(t *testing.T) {
	cfg := &Config{}
	cfg.Security.EncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{'k'}, 32))
	require.NoError(t, cfg.ValidateEncryptionKeys())
	db := cfg.GetDatabaseConfig()
	require.NotNil(t, db.Key)
	encoded, err := json.Marshal(db)
	require.NoError(t, err)
	for _, printed := range []string{
		fmt.Sprintf("%v %+v %#v %s", db, db, db, db), fmt.Sprintf("%v %+v %#v %s", db.Key, db.Key, db.Key, db.Key),
		fmt.Sprintf("%v %+v %#v", *db.Key, *db.Key, *db.Key), string(encoded),
	} {
		assert.NotContains(t, printed, cfg.Security.EncryptionKey)
		assert.NotContains(t, printed, "kkkk")
		assert.NotContains(t, printed, "107 107", "the bytes of the key")
		assert.NotContains(t, printed, "aead")
	}
	assert.Equal(t, "encryption key "+db.Key.ID(), fmt.Sprintf("%+v", db.Key))
}
