package seal

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A stored file comes back byte for byte with its key, and not at all when any byte of it changed.
func TestFile(t *testing.T) {
	key, err := NewKey(bytes.Repeat([]byte{1}, 32))
	require.NoError(t, err)
	other, err := NewKey(bytes.Repeat([]byte{2}, 32))
	require.NoError(t, err)

	for _, plain := range []string{"", "made-up file"} {
		sealed := key.SealFile([]byte(plain), true)
		assert.NotContains(t, string(sealed), "made-up")
		id, without, ok := FileKey(sealed)
		require.True(t, ok)
		assert.Equal(t, key.ID(), id)
		assert.True(t, without)

		_, err = other.OpenFile(bytes.Clone(sealed))
		assert.Error(t, err)
		for i := range sealed {
			changed := bytes.Clone(sealed)
			changed[i] ^= 1
			_, err = key.OpenFile(changed)
			assert.Error(t, err, "byte %d of %d changed", i, len(sealed))
		}
		got, openErr := key.OpenFile(sealed)
		require.NoError(t, openErr)
		assert.Equal(t, plain, string(got))
	}

	_, without, ok := FileKey(key.SealFile(nil, false))
	assert.True(t, ok)
	assert.False(t, without)
	for _, no := range []string{"", "shelly-enc:v1 ", "SQLite format 3\x00 and more bytes", "shelly-enc:v1 12345678 1 no end of line"} {
		_, _, ok = FileKey([]byte(no))
		assert.False(t, ok, "%q", no)
		_, err = key.OpenFile([]byte(no))
		assert.Error(t, err, "%q", no)
	}
}
