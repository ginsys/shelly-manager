package database

import (
	"context"
	"time"

	"github.com/ginsys/shelly-manager/internal/configuration"
)

// SetUpDevice is a device of the list that a session set up (ginsys/shelly-manager#1123).
type SetUpDevice struct {
	DeviceID uint   `json:"deviceId"`
	Name     string `json:"name"`
	Hostname string `json:"hostname"`
	Model    string `json:"model"`
	State    string `json:"state"`
	// UpdatedAt is the version of the record that a new name is saved over.
	UpdatedAt time.Time `json:"updatedAt"`
}

// SetUpDevices returns the devices that the sessions in the database set up, each once, the newest row first: the
// order in which a session first saw the network of the device.
func (s *ProvisionerStore) SetUpDevices(ctx context.Context) ([]SetUpDevice, error) {
	db := s.db.WithContext(ctx)
	// Only a row whose device was sent its settings names one (EndJoined).
	var rows []ProvisioningSessionDevice
	if err := db.Where("device_id <> 0").Order("id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := []SetUpDevice{}
	if len(rows) == 0 {
		return out, nil
	}
	// A subquery, not a list of numbers: the drivers limit how many values one statement binds.
	named := db.Model(&ProvisioningSessionDevice{}).Select("device_id").Where("device_id <> 0")
	var devices []Device
	if err := db.Select("id", "name", "hostname", "mac", "updated_at").Where("id IN (?)", named).
		Find(&devices).Error; err != nil {
		return nil, err
	}
	listed := make(map[uint]Device, len(devices))
	for _, device := range devices {
		listed[device.ID] = device
	}
	for _, row := range rows {
		device, ok := listed[row.DeviceID]
		// Not another device that got the number of a deleted one.
		if !ok || configuration.StoredMAC(device.MAC) != configuration.StoredMAC(row.MAC) {
			continue
		}
		delete(listed, device.ID)
		out = append(out, SetUpDevice{
			DeviceID: device.ID, Name: device.Name, Hostname: device.Hostname, Model: row.Model, State: row.State,
			UpdatedAt: device.UpdatedAt,
		})
	}
	return out, nil
}
