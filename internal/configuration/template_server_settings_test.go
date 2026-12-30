package configuration

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/logging"
)

const madeUpServerValue = "made-up-server-value"

// applyRig is a service with one device and a log that the test can read.
func applyRig(t *testing.T) (*Service, func() string) {
	t.Helper()
	logFile := filepath.Join(t.TempDir(), "apply.log")
	logger, err := logging.New(logging.Config{Level: logging.LevelDebug, Format: "json", Output: logFile})
	require.NoError(t, err)
	db := setupTestDB(t)
	createTestDevice(t, db, 1, "Test Device", "SHSW-1")
	return NewService(db, logger), func() string {
		logged, err := os.ReadFile(logFile)
		require.NoError(t, err)
		return string(logged)
	}
}

func applyText(t *testing.T, service *Service, text string) error {
	t.Helper()
	template := &ConfigTemplate{Name: text, DeviceType: "SHSW-1", Generation: 1, Config: json.RawMessage(text)}
	require.NoError(t, service.db.Create(template).Error)
	return service.ApplyTemplate(1, template.ID, map[string]interface{}{"custom": map[string]interface{}{}})
}

// storedRows is every device configuration and history row, as text.
func storedRows(t *testing.T, service *Service) string {
	t.Helper()
	var configs []DeviceConfig
	var history []ConfigHistory
	require.NoError(t, service.db.Find(&configs).Error)
	require.NoError(t, service.db.Find(&history).Error)
	text, err := json.Marshal([]interface{}{configs, history})
	require.NoError(t, err)
	return string(text)
}

func TestApplyTemplate_RefusesServerSettings(t *testing.T) {
	// The template texts use backticks: an escaped quote inside a template action does not parse.
	cases := []struct {
		way, set, named, template string
	}{
		{"env", "SHELLY_TEST_KEY", "SHELLY_TEST_KEY", "{{env `SHELLY_TEST_KEY`}}"},
		{"envOr", "SHELLY_TEST_KEY", "SHELLY_TEST_KEY", "{{envOr `SHELLY_TEST_KEY` `fallback`}}"},
		{"envOr of an unset name", "SHELLY_TEST_KEY", "SHELLY_TEST_UNSET", "{{envOr `SHELLY_TEST_UNSET` `fallback`}}"},
		{"expandenv $NAME", "SHELLY_TEST_KEY", "SHELLY_TEST_KEY", "{{expandenv `$SHELLY_TEST_KEY`}}"},
		{"expandenv ${NAME}", "SHELLY_TEST_KEY", "SHELLY_TEST_KEY", "{{expandenv `${SHELLY_TEST_KEY}`}}"},
		{"expandenv in longer text", "SHELLY_TEST_KEY", "SHELLY_TEST_KEY", "{{expandenv `tcp://$SHELLY_TEST_KEY:1883`}}"},
		{"expandenv after a readable name", "SHELLY_TEST_KEY", "SHELLY_TEST_KEY",
			"{{expandenv `$TEMPLATE_TEST_HOST $SHELLY_TEST_KEY $SHELLY_TEST_SECOND`}}"},
		{"name built with printf", "SHELLY_TEST_KEY", "SHELLY_TEST_KEY", "{{env (printf `%s_%s` `SHELLY` `TEST_KEY`)}}"},
		{"_FILE name", "SHELLY_TEST_KEY_FILE", "SHELLY_TEST_KEY_FILE", "{{env `SHELLY_TEST_KEY_FILE`}}"},
		{"lower case", "shelly_test_key", "shelly_test_key", "{{env `shelly_test_key`}}"},
	}
	for _, tc := range cases {
		for _, stored := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, stored=%t", tc.way, stored), func(t *testing.T) {
				t.Setenv(tc.set, madeUpServerValue)
				t.Setenv("TEMPLATE_TEST_HOST", "broker")
				service, logged := applyRig(t)
				if stored {
					require.NoError(t, applyText(t, service, `{"v": "before"}`))
				}
				before := storedRows(t, service)

				err := applyText(t, service, `{"v": "`+tc.template+`"}`)

				require.Error(t, err)
				assert.Contains(t, err.Error(), "The template reads "+tc.named+
					", a setting of this server. A template cannot read it.")
				assert.Equal(t, before, storedRows(t, service))
				assert.NotContains(t, err.Error(), madeUpServerValue)
				assert.Contains(t, logged(), tc.named, "the control: the refusal was logged")
				assert.NotContains(t, logged(), madeUpServerValue)
			})
		}
	}
}

func TestApplyTemplate_ReadsOtherNames(t *testing.T) {
	t.Setenv("TEMPLATE_TEST_HOST", "broker")
	t.Setenv("MY_SHELLY_HOST", "other")
	service, _ := applyRig(t)

	require.NoError(t, applyText(t, service, `{"env": "{{env `+"`TEMPLATE_TEST_HOST`"+`}}",`+
		`"envOr": "{{envOr `+"`TEMPLATE_TEST_UNSET` `fallback`"+`}}",`+
		`"expandenv": "{{expandenv `+"`x-${TEMPLATE_TEST_HOST}-$MY_SHELLY_HOST`"+`}}"}`))

	config, err := service.GetDeviceConfig(1)
	require.NoError(t, err)
	assert.JSONEq(t, `{"env": "broker", "envOr": "fallback", "expandenv": "x-broker-other"}`, string(config.Config))
}

func TestApplyTemplate_OtherSubstitutionFailuresKeepTheText(t *testing.T) {
	service, _ := applyRig(t)
	text := "{\"v\": \"{{requiredMsg `` `a value is needed`}}\"}"

	require.NoError(t, applyText(t, service, text))

	config, err := service.GetDeviceConfig(1)
	require.NoError(t, err)
	assert.JSONEq(t, text, string(config.Config))
}
