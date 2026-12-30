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
	// The rows are read now, so that a save or a send made during the check counts.
	var devices []ListedDevice
	var open []uint
	var compared map[uint]*KeptComparison
	err := s.db.Table("devices").
		Select("id", "type", "settings", "desired_config", "config_applied", "settings_sent_at").
		Where("id IN ? AND config_applied = ?", ids, true).Find(&devices).Error
	if err == nil {
		compared, err = s.compareListed(devices)
	}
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
		if err := writeDriftLines(s.db, id, s.reporter.enhanceDifferences(c.found), true); err != nil {
			s.logger.WithFields(map[string]any{"device_id": id, "error": err.Error(), "component": "configuration"}).
				Error("Failed to renew the drift lines of a device")
		}
	}
}

// writeDriftLines is the one writer of the drift lines of a device. The lock on the device's row makes
// two writers take turns, so that one difference has one open line. With closing, an open line whose
// difference is not found is closed, but for the actions, which a stored reading does not compare.
func writeDriftLines(db *gorm.DB, deviceID uint, found []ConfigDifference, closing bool) error {
	return provider.RepeatTransaction(db, func(tx *gorm.DB) error {
		var locked []uint
		if err := tx.Table("devices").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", deviceID).Pluck("id", &locked).Error; err != nil {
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
			diff, still := fresh[line.Path]
			switch {
			case still:
				line.LastSeen, line.Severity = now, diff.Severity
				line.Occurrences++
				delete(fresh, line.Path)
			case closing && !strings.HasPrefix(line.Path, "actions."):
				line.Resolved, line.ResolvedAt = true, &now
			default:
				continue
			}
			line.UpdatedAt = now
			if err := tx.Save(&line).Error; err != nil {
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
