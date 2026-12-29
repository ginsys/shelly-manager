package database

import (
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// Why a search could not read the settings of a device.
const (
	ProblemLoginNeeded        = configuration.FailureLoginNeeded
	ProblemLoginRefused       = "login_refused"
	ProblemStoredLoginRefused = configuration.FailureStoredLoginRefused
	ProblemNoAnswer           = configuration.FailureNoAnswer
	ProblemReadFailed         = configuration.FailureReadFailed
	// The found device could not be stored, so there is no record to read settings for.
	ProblemNotSaved  = "not_saved"
	ProblemNoAddress = configuration.FailureNoAddress
)

// What a running search is doing. SearchChecking is the phase of a check of devices, which uses
// the same row and keeps the phase after its end: it is what tells a check from a search.
const (
	SearchScanning = "scanning"
	SearchReading  = "reading"
	SearchChecking = "checking"
)

// What a search reads as.
const (
	SearchNever   = "never"
	SearchRunning = "running"
	SearchDone    = "done"
	SearchStopped = "stopped"
	SearchFailed  = "failed"
)

// SearchStaleAfter is how long a running search may give no sign of life before it reads as
// stopped, and another one may take its place.
const SearchStaleAfter = 30 * time.Second

// deviceSearchID is the id of the row of the run. lastCheckID is the id of the row that keeps the
// last finished check, which the next search would otherwise overwrite.
const (
	deviceSearchID = 1
	lastCheckID    = 2
)

// SearchProblem is a device whose settings a search or a check could not read.
type SearchProblem struct {
	DeviceID uint   `json:"device_id"`
	Name     string `json:"name"`
	IP       string `json:"ip"`
	Reason   string `json:"reason"`
	// At is when a check began to read the device, in Unix milliseconds; a search leaves it 0.
	At int64 `json:"at,omitempty"`
	// Later marks, in the kept check of all devices, what a check of some devices found after it.
	Later bool `json:"later,omitempty"`
	// Ended marks, there too, a failure of a device that a check of some devices has read since.
	Ended bool `json:"ended,omitempty"`
}

// DeviceSearch is the last search for devices or check of devices. The run is one row, so that
// every server on the database answers alike and runs one at a time (ginsys/shelly-manager#1030).
// It holds no login.
// The times are Unix milliseconds on the database's clock (DatabaseTime), so the clocks of the
// servers do not count; EndedAt is 0 while the search has not ended.
type DeviceSearch struct {
	ID        int    `gorm:"primaryKey;autoIncrement:false"`
	RunID     string `gorm:"size:64"`
	StartedAt int64
	AliveAt   int64
	EndedAt   int64
	Phase     string `gorm:"size:16"`
	// Without a size MySQL gets a column that holds more than the 65535 bytes of TEXT.
	Networks   []string `gorm:"serializer:json"`
	Found      int
	NewDevices int
	ReadDone   int
	TimedOut   bool
	Failed     bool
	Problems   []SearchProblem `gorm:"serializer:json"`
}

// DatabaseTime is the database's clock, in whole seconds.
func DatabaseTime(db *gorm.DB) (time.Time, error) {
	var seconds int64
	err := ownStatement(db).Raw("SELECT " + databaseNow(db)).Scan(&seconds).Error
	return time.Unix(seconds, 0), provider.SealOperationError(err)
}

// Status says what the search reads as at now.
func (d *DeviceSearch) Status(now time.Time) string {
	switch {
	case d.RunID == "":
		return SearchNever
	case d.EndedAt == 0 && now.UnixMilli()-d.AliveAt > SearchStaleAfter.Milliseconds():
		return SearchStopped
	case d.EndedAt == 0:
		return SearchRunning
	case d.Failed:
		return SearchFailed
	}
	return SearchDone
}

// touch gives the search a sign of life that differs from the last one, so that a write of it
// always changes the row: MySQL counts changed rows.
func (d *DeviceSearch) touch(now time.Time) {
	d.AliveAt = max(now.UnixMilli(), d.AliveAt+1)
}

// ClaimDeviceSearch stores search as the one that runs from now, and reports false, writing
// nothing, when another one runs. The check and the write are one statement, so two servers that
// claim together get one winner.
func ClaimDeviceSearch(db *gorm.DB, search *DeviceSearch, now time.Time) (bool, error) {
	// The row is made once, as an ended search that never ran.
	none := &DeviceSearch{ID: deviceSearchID, EndedAt: 1}
	if err := ownStatement(db).Clauses(clause.OnConflict{DoNothing: true}).Create(none).Error; err != nil {
		return false, provider.SealOperationError(err)
	}
	search.ID, search.StartedAt, search.EndedAt = deviceSearchID, now.UnixMilli(), 0
	search.touch(now)
	result := ownStatement(db).Model(&DeviceSearch{}).
		Where("id = ? AND (ended_at > 0 OR alive_at < ?)", deviceSearchID, now.Add(-SearchStaleAfter).UnixMilli()).
		Select("*").Updates(search)
	return result.RowsAffected == 1, provider.SealOperationError(result.Error)
}

// SaveDeviceSearch writes the state of a running search, with a new sign of life. It reports
// false, writing nothing, when the row is another search's by now.
func SaveDeviceSearch(db *gorm.DB, search *DeviceSearch, now time.Time) (bool, error) {
	search.touch(now)
	result := ownStatement(db).Model(&DeviceSearch{}).
		Where("id = ? AND run_id = ? AND ended_at = 0", deviceSearchID, search.RunID).
		Select("*").Updates(search)
	return result.RowsAffected == 1, provider.SealOperationError(result.Error)
}

// SaveLastCheck keeps a finished check. A check of all devices takes the place of what was kept. A
// check of the devices that only names keeps the last check of all, with its end and its count, and
// puts what it found beside that check's failures. SaveLastCheck reports false, writing nothing,
// when the run's row is another run's by now. The write of the run's row comes first and holds it
// until both are written, so no other run takes it in between.
func SaveLastCheck(db *gorm.DB, check *DeviceSearch, now time.Time, only ...uint) (bool, error) {
	own := false
	err := provider.RepeatTransaction(db, func(tx *gorm.DB) error {
		var err error
		if own, err = SaveDeviceSearch(tx, check, now); err != nil || !own {
			return err
		}
		kept := *check
		// The run ends just after this write, so the kept check gets its end here.
		kept.ID, kept.EndedAt = lastCheckID, now.UnixMilli()
		if len(only) > 0 {
			before, err := LastCheck(tx)
			if err != nil {
				return err
			}
			kept = before.withSome(check.Problems, only)
		}
		return provider.SealOperationError(tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&kept).Error)
	})
	return own, provider.SealOperationError(err)
}

// withSome gives the kept check with what a check of the devices in only found. The failures of the
// check of all stay, for its count, and those of the devices in only are marked as ended. Of what
// checks of some devices added before, the entries of the devices in only go.
func (d *DeviceSearch) withSome(found []SearchProblem, only []uint) DeviceSearch {
	kept := *d
	kept.ID, kept.Phase = lastCheckID, SearchChecking
	kept.Problems = slices.DeleteFunc(slices.Clone(d.Problems), func(p SearchProblem) bool {
		return p.Later && slices.Contains(only, p.DeviceID)
	})
	for i := range kept.Problems {
		if slices.Contains(only, kept.Problems[i].DeviceID) {
			kept.Problems[i].Ended = true
		}
	}
	for _, problem := range found {
		problem.Later = true
		kept.Problems = append(kept.Problems, problem)
	}
	return kept
}

// ProblemsOfAll counts the failures of the check of all devices in the kept check.
func (d *DeviceSearch) ProblemsOfAll() int {
	count := 0
	for _, problem := range d.Problems {
		if !problem.Later {
			count++
		}
	}
	return count
}

// LastCheck returns what is kept of the finished checks. EndedAt and Found are those of the last
// check of all devices, and 0 before the first.
func LastCheck(db *gorm.DB) (*DeviceSearch, error) {
	return runRow(db, lastCheckID)
}

// LastDeviceSearch returns the last run, and one that reads as never run before the first.
func LastDeviceSearch(db *gorm.DB) (*DeviceSearch, error) {
	return runRow(db, deviceSearchID)
}

// LastRunAndCheck returns what LastDeviceSearch and LastCheck do, read by one statement, so that the
// two agree: a check that ends between two reads would be kept without being the run.
func LastRunAndCheck(db *gorm.DB) (run, check *DeviceSearch, err error) {
	var rows []DeviceSearch
	err = ownStatement(db).Where("id IN ?", []int{deviceSearchID, lastCheckID}).Find(&rows).Error
	run, check = &DeviceSearch{}, &DeviceSearch{}
	for i := range rows {
		switch rows[i].ID {
		case deviceSearchID:
			run = &rows[i]
		case lastCheckID:
			check = &rows[i]
		}
	}
	return run, check, provider.SealOperationError(err)
}

// runRow reads one row, and gives an empty one where there is none.
func runRow(db *gorm.DB, id int) (*DeviceSearch, error) {
	var search DeviceSearch
	err := ownStatement(db).Where("id = ?", id).Take(&search).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &DeviceSearch{}, nil
	}
	return &search, provider.SealOperationError(err)
}
