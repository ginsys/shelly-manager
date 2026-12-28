package configuration

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An answer that holds no settings is not a reading: it must not take the place of the last good one.
func TestImportFromDevice_AnAnswerThatIsNoObjectKeepsTheLastReading(t *testing.T) {
	for _, raw := range []string{`null`, `["a"]`, `"text"`, `not json`} {
		t.Run(raw, func(t *testing.T) {
			service, db := setupTestService(t)
			createTestDevice(t, db, 1, "Porch", "SHSW-25")
			good := readDevice(t, service, 1, gen1Reading)

			_, err := service.ImportFromDevice(1, readClient{generation: 1, raw: raw})

			require.Error(t, err)
			kept, err := service.GetDeviceConfig(1)
			require.NoError(t, err)
			assert.Equal(t, string(good.Config), string(kept.Config))
			assert.Len(t, readingHistory(t, db), 1)
		})
	}
}
