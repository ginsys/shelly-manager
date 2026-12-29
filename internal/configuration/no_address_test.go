package configuration

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A drift check gets no client for a record without an address (ginsys/shelly-manager#1153).
func TestCreateClientForDevice_NoAddress(t *testing.T) {
	service, db := setupTestService(t)
	require.NoError(t, db.Create(&Device{ID: 1, Name: "plug", MAC: "020000001153", Settings: `{"gen":1}`}).Error)

	_, err := service.createClientForDevice(1)

	require.ErrorIs(t, err, ErrNoAddress)
}
