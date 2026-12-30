package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Whatever saves a login leaves it once, under the flat keys (ginsys/shelly-manager#1210). The
// "auth" of a Gen1 reading is true or false, not a login, and stays.
func TestSavingALoginLeavesItOnce(t *testing.T) {
	const older = `{"gen":1,"auth":{"username":"old","password":"oldpw"}}`
	const both = `{"gen":1,"auth_enabled":true,"auth_user":"old","auth_pass":"oldpw",` +
		`"auth":{"username":"old","password":"oldpw"}}`
	writers := []struct {
		name string
		save func(s *ShellyService, id uint) error
	}{
		{"saved by hand", func(s *ShellyService, id uint) error {
			return s.UpdateDeviceAuth(id, "new", "newpw")
		}},
		{"found by the search", func(s *ShellyService, id uint) error {
			device, err := s.DB.GetDevice(id)
			if err != nil {
				return err
			}
			s.clientMu.Lock()
			defer s.clientMu.Unlock()
			return s.saveWorkingLoginLocked(device, "new", "newpw")
		}},
	}
	for _, writer := range writers {
		for _, settings := range []string{older, both, `{"gen":1,"auth":true}`, `{"gen":1,"auth":false}`} {
			t.Run(writer.name+" over "+settings, func(t *testing.T) {
				db := createTestDB(t)
				service := NewService(db, createTestConfig())
				device := createTestDevice(t, db, "192.0.2.13:80")
				device.Settings = settings
				require.NoError(t, saveDevice(db, device))
				_, before := storedLogin(t, service, device.ID)

				require.NoError(t, writer.save(service, device.ID))

				user, after := storedLogin(t, service, device.ID)
				assert.Equal(t, "new", user)
				assert.Equal(t, "newpw", after["auth_pass"])
				if flag, ok := before["auth"].(bool); ok {
					assert.Equal(t, flag, after["auth"])
				} else {
					assert.NotContains(t, after, "auth")
				}
			})
		}
	}
}

func TestDisablingALoginKeepsTheGen1Flag(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	device := createTestDevice(t, db, "192.0.2.14:80")
	device.Settings = `{"gen":1,"auth":true}`
	require.NoError(t, saveDevice(db, device))

	require.NoError(t, service.UpdateDeviceAuth(device.ID, "", ""))

	_, settings := storedLogin(t, service, device.ID)
	assert.Equal(t, true, settings["auth"])
}
