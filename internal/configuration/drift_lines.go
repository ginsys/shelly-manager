package configuration

import (
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// RenewDriftLines brings the lines of the devices whose reading was just stored up to that reading: a
// difference that is still there is renewed, a new one gets a line and one that is gone is closed. A
// device that waits for a send, or whose reading cannot be compared, keeps its lines. A failure is
// logged: the lines never fail a check.
func (s *Service) RenewDriftLines(ids []uint) {
	if len(ids) == 0 {
		return
	}
	// A first look, without a lock, at which devices have anything to write.
	var open []uint
	compared, err := s.compareSent(s.db, ids)
	if err == nil {
		err = s.db.Model(&DriftTrend{}).Where("device_id IN ? AND resolved = ?", ids, false).
			Distinct().Pluck("device_id", &open).Error
	}
	if err != nil {
		s.logger.WithFields(map[string]any{"error": err.Error(), "component": "configuration"}).
			Error("Failed to renew the drift lines")
		return
	}
	for id, c := range compared {
		if c.Reason != "" || len(c.found) == 0 && !slices.Contains(open, id) {
			continue
		}
		// Compared again under the device's lock: another writer may have stored a newer reading.
		err := writeDriftLines(s.db, id, true, func(tx *gorm.DB) ([]ConfigDifference, bool, error) {
			now, err := s.compareSent(tx, []uint{id})
			if err != nil || now[id] == nil || now[id].Reason != "" {
				return nil, false, err
			}
			return s.reporter.enhanceDifferences(now[id].found), true, nil
		})
		if err != nil {
			s.logger.WithFields(map[string]any{"device_id": id, "error": err.Error(), "component": "configuration"}).
				Error("Failed to renew the drift lines of a device")
		}
	}
}

// compareSent compares, through db, the stored reading of each of the devices whose saved settings
// were sent. The rows are read now, so that a save or a send made during the check counts.
func (s *Service) compareSent(db *gorm.DB, ids []uint) (map[uint]*KeptComparison, error) {
	var devices []ListedDevice
	err := db.Table("devices").
		Select("id", "type", "settings", "desired_config", "config_applied", "settings_sent_at").
		Where("id IN ? AND config_applied = ?", ids, true).Find(&devices).Error
	if err != nil {
		return nil, err
	}
	through := *s
	through.db = db
	return through.compareListed(devices)
}

// writeDriftLines is the one writer of the drift lines of a device. The lock on the device's row makes
// two writers take turns, so that one difference has one open line. find gives the differences as they
// are under that lock, and false where the lines stay as they are. With closing, an open line whose
// difference is not found is closed, but for the actions, which a stored reading does not compare.
func writeDriftLines(db *gorm.DB, deviceID uint, closing bool,
	find func(tx *gorm.DB) ([]ConfigDifference, bool, error)) error {
	return provider.RepeatTransaction(db, func(tx *gorm.DB) error {
		var locked []uint
		if err := tx.Table("devices").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", deviceID).Pluck("id", &locked).Error; err != nil {
			return err
		}
		found, write, err := find(tx)
		if err != nil || !write {
			return err
		}
		var lines []DriftTrend
		if err := tx.Where("device_id = ? AND resolved = ?", deviceID, false).Find(&lines).Error; err != nil {
			return err
		}
		now := time.Now()
		fresh := make(map[string]ConfigDifference, len(found))
		for _, diff := range found {
			fresh[diff.Path] = diff
		}
		for _, line := range lines {
			changed := map[string]any{"updated_at": now}
			diff, still := fresh[line.Path]
			switch {
			case still:
				changed["last_seen"], changed["severity"] = now, diff.Severity
				changed["occurrences"] = line.Occurrences + 1
				delete(fresh, line.Path)
			// A report writes "actions" for a model that has no list of actions.
			case closing && line.Path != "actions" && !strings.HasPrefix(line.Path, "actions."):
				changed["resolved"], changed["resolved_at"] = true, &now
			default:
				continue
			}
			// Only what changes, and only while the line is open: a person can resolve it meanwhile.
			err := tx.Model(&DriftTrend{}).Where("id = ? AND resolved = ?", line.ID, false).Updates(changed).Error
			if err != nil {
				return err
			}
		}
		for _, diff := range found {
			if _, unwritten := fresh[diff.Path]; !unwritten {
				continue
			}
			delete(fresh, diff.Path)
			if err := tx.Create(&DriftTrend{
				DeviceID: deviceID, Path: diff.Path, Category: diff.Category, Severity: diff.Severity,
				FirstSeen: now, LastSeen: now, Occurrences: 1, CreatedAt: now, UpdatedAt: now,
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
