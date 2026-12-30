package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sampleFile = "../../configs/shelly-manager.yaml"

// decodeExactly reads the file alone, with no defaults and no environment, and reports each key with no
// field. With complete it also reports each field with no line in the file.
func decodeExactly(t *testing.T, path string, complete bool) error {
	t.Helper()
	v := viper.New()
	v.SetConfigFile(path)
	require.NoError(t, v.ReadInConfig())
	return v.Unmarshal(&Config{}, func(c *mapstructure.DecoderConfig) {
		c.ErrorUnused = true
		c.ErrorUnset = complete
		c.IgnoreUntaggedFields = true // the record of where values came from is no setting
	})
}

// The sample shows every setting and no other, and no other file in configs/ holds a setting the
// programs do not know.
func TestSampleConfigurationNamesEverySetting(t *testing.T) {
	assert.NoError(t, decodeExactly(t, sampleFile, true), sampleFile)

	files, err := filepath.Glob("../../configs/*.yaml")
	require.NoError(t, err)
	require.Contains(t, files, sampleFile)
	for _, path := range files {
		assert.NoError(t, decodeExactly(t, path, false), path)
	}
}

// Every setting has a registered default. One without it is not read from the environment when the
// file does not name it.
func TestEverySettingHasADefault(t *testing.T) {
	viper.Reset()
	defer viper.Reset()
	setDefaults()

	assert.NoError(t, viper.Unmarshal(&Config{}, func(c *mapstructure.DecoderConfig) {
		c.ErrorUnset = true
		c.IgnoreUntaggedFields = true
	}))
}

func TestMailSettingFromTheEnvironmentAlone(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "empty.yaml")
	require.NoError(t, os.WriteFile(empty, nil, 0o600))
	t.Setenv("SHELLY_NOTIFICATIONS_EMAIL_SMTP_USER", "mailer")

	cfg, err := Load(empty)
	require.NoError(t, err)
	assert.Equal(t, "mailer", cfg.Notifications.Email.SMTPUser)
}

// The sample changes nothing: with it the programs run as with no file, except where named here.
func TestSampleConfigurationIsTheDefaults(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "empty.yaml")
	require.NoError(t, os.WriteFile(empty, nil, 0o600))
	want, err := Load(empty)
	require.NoError(t, err)

	// The sample names the usual submission port; the program has no default for it.
	want.Notifications.Email.SMTPPort = 587

	got, err := Load(sampleFile)
	require.NoError(t, err)
	// The values are compared; the two loads differ in where they came from.
	want.origins, want.file, got.origins, got.file = nil, "", nil, ""
	assert.Equal(t, want, got)
}
