package configuration

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/schema"
)

// This package's own imports register the sealing serializers. Without them gorm's own "json" serializer
// would store the column readable, and "text" would not be known. No test here imports package seal.
func TestSealingSerializersAreRegistered(t *testing.T) {
	for _, column := range []struct {
		model any
		field string
	}{{&DriftDetectionRun{}, "Results"}, {&Device{}, "Settings"}, {&DesiredConfigHistory{}, "NewDesired"}} {
		parsed, err := schema.Parse(column.model, &sync.Map{}, schema.NamingStrategy{})
		require.NoError(t, err)
		assert.Equal(t, "seal.sealing", fmt.Sprintf("%T", parsed.LookUpField(column.field).Serializer), column.field)
	}
}
