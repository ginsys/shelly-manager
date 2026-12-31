package database

import (
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// How long a server's claim on a wait holds: for its tries, and for a job, which the same write
// starts. A job ends well inside the second (a send has 110 s).
const (
	DeviceWaitHold    = 30 * time.Second
	DeviceWaitJobHold = 5 * time.Minute
)

// Why a wait ended.
const (
	WaitDone     = "done"      // the job ran to its end; Answer says what came of a send
	WaitFailed   = "failed"    // the job ran and failed; Answer holds the refusal
	WaitNotAsked = "not_asked" // what answered was not asked to do anything; Message says why
	WaitStopped  = "stopped"
	WaitTimedOut = "timed_out"
)

// DeviceWait is a read, or a send and a read, that runs when a sleeping device answers
// (ginsys/shelly-manager#1221). One row per device, so that every server on the database answers
// alike, one of them tries the device, and a restart goes on. It holds no login. The times are Unix
// milliseconds on the database's clock (DatabaseTime); 0 is none.
type DeviceWait struct {
	DeviceID uint `gorm:"primaryKey;autoIncrement:false"`
	// RunID is one wait: a job that ends writes nothing once another wait took the row.
	RunID     string `gorm:"size:64"`
	Send      bool
	StartedAt int64
	StopsAt   int64
	Owner     string `gorm:"size:64"`
	HeldUntil int64
	JobAt     int64 // when the running job began
	WokeAt    int64 // when the last job began
	CutAt     int64 // when a job did not finish
	EndedAt   int64
	Reason    string `gorm:"size:16"`
	Message   string
	Answer    string
}

// PressDeviceWait starts a wait that stops after length. A device that waits already keeps its
// times and only takes a send on. A send pressed while a job runs, which the job may not see, is a
// new wait instead: the job writes nothing into it.
func PressDeviceWait(db *gorm.DB, deviceID uint, run string, send bool, now time.Time, length time.Duration) error {
	wait := &DeviceWait{DeviceID: deviceID, RunID: run, Send: send,
		StartedAt: now.UnixMilli(), StopsAt: now.Add(length).UnixMilli()}
	// No statement's row count says what there was: MySQL with clientFoundRows counts a row for an
	// insert that did nothing. Each one is a no-op where it does not apply.
	err := provider.RepeatTransaction(db, func(tx *gorm.DB) error {
		err := ownStatement(tx).Clauses(clause.OnConflict{DoNothing: true}).Create(wait).Error
		// The open row before an ended one is replaced: on PostgreSQL a job can end the wait between
		// two statements. The update holds an open row until the press is stored, and one that ended
		// first is replaced below.
		if err == nil && send {
			err = ownStatement(tx).Model(&DeviceWait{}).
				Where("device_id = ? AND ended_at = 0 AND job_at > 0", deviceID).Select("*").Updates(wait).Error
			if err == nil {
				err = ownStatement(tx).Model(&DeviceWait{}).
					Where("device_id = ? AND ended_at = 0", deviceID).Update("send", true).Error
			}
		}
		if err == nil {
			err = ownStatement(tx).Model(&DeviceWait{}).
				Where("device_id = ? AND ended_at > 0", deviceID).Select("*").Updates(wait).Error
		}
		return provider.SealOperationError(err)
	})
	return provider.SealOperationError(err)
}

// OpenDeviceWaits lists the waits that have not ended.
func OpenDeviceWaits(db *gorm.DB) ([]DeviceWait, error) {
	var waits []DeviceWait
	err := ownStatement(db).Where("ended_at = 0").Find(&waits).Error
	return waits, provider.SealOperationError(err)
}

// GetDeviceWait returns the wait of a device, and nil where there is none.
func GetDeviceWait(db *gorm.DB, deviceID uint) (*DeviceWait, error) {
	var wait DeviceWait
	err := ownStatement(db).Where("device_id = ?", deviceID).Take(&wait).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &wait, provider.SealOperationError(err)
}

// HoldDeviceWait claims an open wait for owner for DeviceWaitHold, and reports whether owner holds
// it. The check and the write are one statement, so two servers get one winner. wait then holds the
// row as it is, not as the caller listed it. A job that was left unfinished is noted.
func HoldDeviceWait(db *gorm.DB, wait *DeviceWait, owner string, now time.Time) (bool, error) {
	until := now.Add(DeviceWaitHold).UnixMilli()
	// Never the value that is stored: MySQL counts changed rows.
	if until == wait.HeldUntil {
		until++
	}
	result := ownStatement(db).Model(&DeviceWait{}).
		Where("device_id = ? AND run_id = ? AND ended_at = 0 AND (owner = ? OR held_until < ?)",
			wait.DeviceID, wait.RunID, owner, now.UnixMilli()).
		Updates(map[string]any{"owner": owner, "held_until": until})
	if result.Error != nil || result.RowsAffected != 1 {
		return false, provider.SealOperationError(result.Error)
	}
	row, err := GetDeviceWait(db, wait.DeviceID)
	// A stop and a new press can have put a wait there that another server holds by now.
	if err != nil || row == nil || row.Owner != owner {
		return false, err
	}
	*wait = *row
	if wait.JobAt == 0 {
		return true, nil
	}
	wait.CutAt, wait.JobAt = wait.JobAt, 0
	_, err = UpdateDeviceWait(db, wait, owner, map[string]any{"cut_at": wait.CutAt, "job_at": 0})
	return true, err
}

// UpdateDeviceWait writes values into a wait that owner holds, and reports whether it did. where
// narrows the condition further.
func UpdateDeviceWait(db *gorm.DB, wait *DeviceWait, owner string, values map[string]any, where ...any) (bool, error) {
	query := ownStatement(db).Model(&DeviceWait{}).
		Where("device_id = ? AND run_id = ? AND owner = ?", wait.DeviceID, wait.RunID, owner)
	if len(where) > 0 {
		query = query.Where(where[0], where[1:]...)
	}
	result := query.Updates(values)
	return result.RowsAffected == 1, provider.SealOperationError(result.Error)
}

// GiveUpSend takes the send, and the answer of an earlier try, off a wait that owner holds, where
// nothing saved for the device is unsent, and reports whether it did. A save and the Send pressed
// with it stay: the wait's row is locked first and the device read in a statement after that. One
// statement would on PostgreSQL judge the device as it was when it began to wait for the row.
func GiveUpSend(db *gorm.DB, wait *DeviceWait, owner string) (bool, error) {
	var done bool
	err := provider.RepeatTransaction(db, func(tx *gorm.DB) error {
		done = false
		var locked []uint
		err := ownStatement(tx).Clauses(clause.Locking{Strength: "UPDATE"}).Model(&DeviceWait{}).
			Where("device_id = ?", wait.DeviceID).Pluck("device_id", &locked).Error
		var applied int64
		if err == nil {
			err = ownStatement(tx).Model(&Device{}).Where("id = ? AND config_applied = ?", wait.DeviceID, true).
				Count(&applied).Error
		}
		if err == nil && applied > 0 {
			done, err = UpdateDeviceWait(tx, wait, owner, map[string]any{"send": false, "answer": ""})
		}
		return provider.SealOperationError(err)
	})
	return done && err == nil, provider.SealOperationError(err)
}

// StopDeviceWait ends the open wait of a device. A job that runs finishes and writes what came of it.
func StopDeviceWait(db *gorm.DB, deviceID uint, now time.Time) error {
	return provider.SealOperationError(ownStatement(db).Model(&DeviceWait{}).
		Where("device_id = ? AND ended_at = 0", deviceID).
		Updates(map[string]any{"ended_at": now.UnixMilli(), "reason": WaitStopped}).Error)
}

// ReleaseDeviceWaits gives up the claims of owner that no job runs under, so that another server,
// or the next start, takes them at once.
func ReleaseDeviceWaits(db *gorm.DB, owner string) error {
	return provider.SealOperationError(ownStatement(db).Model(&DeviceWait{}).
		Where("owner = ? AND job_at = 0 AND ended_at = 0", owner).
		Updates(map[string]any{"owner": "", "held_until": 0}).Error)
}
