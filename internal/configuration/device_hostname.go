package configuration

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

// NextDeviceVersion is the updated_at that a write of a device stores over the stored one: the clock,
// but at least a millisecond past stored. MySQL counts changed rows and keeps milliseconds, so a
// write inside the stored millisecond would count zero rows and look like a conflict, and would leave
// a PUT that read the older row passing its version check. Every writer that moves the version uses
// it (ginsys/shelly-manager#580).
func NextDeviceVersion(stored time.Time) time.Time {
	next := time.Now()
	if min := stored.Add(time.Millisecond); next.Before(min) {
		return min
	}
	return next
}

const (
	// hostnameLimit is the size of the host name columns of a device.
	hostnameLimit    = 255
	hostnameAttempts = 5
)

// readingHostname is the host name that a reading holds: a first-generation device answers it under
// device, a later one under sys.device.
func readingHostname(reading json.RawMessage) string {
	type named struct {
		Hostname string `json:"hostname"`
	}
	var parts struct {
		Device named `json:"device"`
		Sys    struct {
			Device named `json:"device"`
		} `json:"sys"`
	}
	// A part of another kind is left empty, and the other one is still read.
	_ = json.Unmarshal(reading, &parts)
	if parts.Device.Hostname != "" {
		return parts.Device.Hostname
	}
	return parts.Sys.Device.Hostname
}

// storeHostname keeps the host name that a reading holds. A reading without one that fits changes
// nothing. A host name that cannot be stored does not fail the reading.
func (s *Service) storeHostname(deviceID uint, reading json.RawMessage) {
	host := readingHostname(reading)
	if host == "" || len(host) > hostnameLimit || strings.ContainsRune(host, 0) {
		return
	}
	if err := s.writeHostname(deviceID, host); err != nil {
		s.logger.WithFields(map[string]any{
			"device_id": deviceID,
			"error":     err.Error(),
			"component": "configuration",
		}).Warn("Could not store the host name of the device")
	}
}

// writeHostname stores host. The first one of a device also becomes its name, where the record still
// has the name that a search gave it, or has no name at all (ginsys/shelly-manager#1127). Only a write
// that changes the name moves updated_at, the version of the record that a client edits.
func (s *Service) writeHostname(deviceID uint, host string) error {
	row := func() *gorm.DB { return s.db.Table("devices").Where("id = ?", deviceID) }
	for range hostnameAttempts {
		var stored struct {
			Name, SearchName, Hostname, FirstHostname string
			UpdatedAt                                 time.Time
		}
		err := row().Select("name", "search_name", "hostname", "first_hostname", "updated_at").Take(&stored).Error
		if err != nil {
			return err
		}
		if stored.FirstHostname != "" {
			if stored.Hostname == host {
				return nil
			}
			return row().UpdateColumns(map[string]any{"hostname": host}).Error
		}
		columns := map[string]any{"hostname": host, "first_hostname": host}
		write := row().Where("first_hostname = ?", "")
		// The names are compared here too: MySQL takes two that differ in case for equal.
		// Nobody typed an empty name, so it gives way with or without a mark.
		if (stored.Name == "" || stored.Name == stored.SearchName) && stored.Name != host {
			columns["name"], columns["updated_at"] = host, NextDeviceVersion(stored.UpdatedAt)
			// An old table can hold NULL as a name.
			write = write.Where("updated_at = ? AND (COALESCE(name, '') = '' OR name = search_name)", stored.UpdatedAt)
		}
		result := write.UpdateColumns(columns)
		if result.Error != nil || result.RowsAffected > 0 {
			return result.Error
		}
	}
	return errors.New("the device changed at every try")
}
