package database

import (
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// driftCheckGrace is how overdue the run after a schedule's last one may be at the upgrade, so that
// a server that was down for it keeps its check on.
const driftCheckGrace = 7 * 24 * time.Hour

// createDriftCheck is step 19: one row of the drift schedules becomes the check of all devices
// (ginsys/shelly-manager#1206). It is the oldest one that is switched on, with its time, and where
// none is, a new one that is off. The others stay as they are and no longer run.
//
// The check stays on only where a timer ran a switched-on schedule until shortly before, so that no
// server starts to read devices by the upgrade. Only a timer writes last_run; next_run says nothing,
// as a change of a schedule sets it on a server with no timer too.
func createDriftCheck(db *gorm.DB, _ *logging.Logger) error {
	if !db.Migrator().HasColumn(&configuration.DriftDetectionSchedule{}, "the_check") {
		if err := db.Migrator().AddColumn(&configuration.DriftDetectionSchedule{}, "TheCheck"); err != nil {
			return provider.SealOperationError(err)
		}
	}
	var marked int64
	if err := db.Model(&configuration.DriftDetectionSchedule{}).Where("the_check = ?", true).Count(&marked).Error; err != nil {
		return provider.SealOperationError(err)
	}
	if marked > 0 {
		return nil
	}
	var on []configuration.DriftDetectionSchedule
	if err := db.Select("id", "cron_spec", "last_run").Where("enabled = ?", true).Order("id").Find(&on).Error; err != nil {
		return provider.SealOperationError(err)
	}
	if len(on) == 0 {
		return provider.SealOperationError(configuration.CreateDriftCheck(db))
	}
	since := time.Now().Add(-driftCheckGrace)
	ran := slices.ContainsFunc(on, func(schedule configuration.DriftDetectionSchedule) bool {
		if schedule.LastRun == nil {
			return false
		}
		next, err := configuration.NextRun(schedule.CronSpec, *schedule.LastRun)
		return err == nil && next.After(since)
	})
	fields := map[string]any{"the_check": true, "revision": gorm.Expr("revision + 1")}
	if !ran {
		fields["enabled"], fields["next_run"] = false, nil
	}
	marking := db.Model(&configuration.DriftDetectionSchedule{}).Where("id = ?", on[0].ID).Updates(fields)
	if marking.Error == nil && marking.RowsAffected == 0 {
		// Not sealed: a fixed text, and the person who starts the server reads it.
		return errors.New("the chosen drift schedule was deleted during the upgrade; start again")
	}
	return provider.SealOperationError(marking.Error)
}
