package configuration

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// The check of all devices is one row of the drift schedules, the one with TheCheck
// (ginsys/shelly-manager#1206), so that it holds for every server on the database. Were there ever two
// such rows, the oldest is the check.

// ErrInvalidDriftCheck wraps every refusal of a change of the check, so a caller can tell a bad
// request from a failure of the database.
var ErrInvalidDriftCheck = errors.New("invalid check")

const defaultDriftCheckCron = "0 3 * * *"

// CreateDriftCheck adds the row of the check, switched off. One statement: a column of gorm's that
// has a default takes a false bool of a struct for no value.
func CreateDriftCheck(db *gorm.DB) error {
	now := time.Now()
	return db.Model(&DriftDetectionSchedule{}).Create(map[string]any{
		"the_check": true, "name": "Scheduled check", "cron_spec": defaultDriftCheckCron,
		"enabled": false, "created_at": now, "updated_at": now,
	}).Error
}

func theCheck(db *gorm.DB) *gorm.DB { return db.Where("the_check = ?", true).Order("id") }

// driftCheckLockClass is the first key of the PostgreSQL advisory lock of the first change.
const driftCheckLockClass int32 = 0x53484d43 // "SHMC"

// lockFirstDriftCheck makes first changes wait for each other until the commit. With no row there is no
// row to lock, and PostgreSQL would let each add its own. MySQL locks the gap the row goes into, and
// RepeatTransaction runs the one it gives up for that again; SQLite has one writer.
func lockFirstDriftCheck(tx *gorm.DB) error {
	if tx.Name() != "postgres" {
		return nil
	}
	return tx.Exec("SELECT pg_advisory_xact_lock(?::int4, 0)", driftCheckLockClass).Error
}

// DriftCheck returns the row of the check. Where the database has none, which a server of an older
// release can do by deleting it, the answer is a row with no ID, switched off.
func (s *Service) DriftCheck() (*DriftDetectionSchedule, error) {
	var row DriftDetectionSchedule
	err := theCheck(s.db).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &DriftDetectionSchedule{CronSpec: defaultDriftCheckCron}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the scheduled check: %w", err)
	}
	return &row, nil
}

// ListDriftCheckRuns is the newest runs of the check, at most limit of them. The runs of the other
// stored schedules are not shown.
func (s *Service) ListDriftCheckRuns(limit int) ([]DriftRunSummary, error) {
	row, err := s.DriftCheck()
	if err != nil || row.ID == 0 {
		return []DriftRunSummary{}, err
	}
	return s.ListDriftScheduleRuns(row.ID, limit)
}

// GetDriftCheckRun returns one run of the check with what it found.
func (s *Service) GetDriftCheckRun(runID uint) (*DriftRunDetail, error) {
	row, err := s.DriftCheck()
	if err != nil {
		return nil, err
	}
	return s.GetDriftScheduleRun(row.ID, runID)
}

// SetDriftCheck switches the check on or off and sets its time; nil leaves a value as it is. A check
// that is switched on, or given another time, runs next at the next instant of its time, never at once.
func (s *Service) SetDriftCheck(enabled *bool, cronSpec *string) (*DriftDetectionSchedule, error) {
	return s.setDriftCheck(enabled, cronSpec, time.Now())
}

func (s *Service) setDriftCheck(enabled *bool, cronSpec *string, now time.Time) (*DriftDetectionSchedule, error) {
	if cronSpec != nil {
		if _, err := NextRun(*cronSpec, now); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidDriftCheck, err)
		}
	}
	err := provider.RepeatTransaction(s.db, func(tx *gorm.DB) error {
		var row DriftDetectionSchedule
		// The read after the wait for another first change has to see its row, also where the database
		// is configured for repeatable read.
		if tx.Name() == "postgres" {
			if err := tx.Exec("SET TRANSACTION ISOLATION LEVEL READ COMMITTED").Error; err != nil {
				return err
			}
		}
		// Locked until the commit: a second change waits and reads what this one wrote.
		read := func() error { return theCheck(tx.Clauses(clause.Locking{Strength: "UPDATE"})).Take(&row).Error }
		err := read()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if err = lockFirstDriftCheck(tx); err == nil {
				err = read() // the change waited for may have added it
			}
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if err = CreateDriftCheck(tx); err == nil {
				err = read()
			}
		}
		if err != nil {
			return err
		}
		on, spec := row.Enabled, row.CronSpec
		if enabled != nil {
			on = *enabled
		}
		if cronSpec != nil {
			spec = *cronSpec
		}
		// Setting what is there already does not move the next run.
		if on == row.Enabled && spec == row.CronSpec && (!on || row.NextRun != nil) {
			return nil
		}
		// The revision: a tick that read the row before this change takes no run.
		fields := map[string]any{"enabled": on, "cron_spec": spec, "next_run": nil, "revision": gorm.Expr("revision + 1")}
		if on {
			next, err := NextRun(spec, now)
			if err != nil {
				return fmt.Errorf("%w: cannot switch on: %v", ErrInvalidDriftCheck, err)
			}
			fields["next_run"] = next
		}
		return tx.Model(&DriftDetectionSchedule{}).Where("id = ?", row.ID).Updates(fields).Error
	})
	if errors.Is(err, ErrInvalidDriftCheck) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("change the scheduled check: %w", err)
	}
	return s.DriftCheck()
}
