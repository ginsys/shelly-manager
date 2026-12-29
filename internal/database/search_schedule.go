package database

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// searchScheduleID is the id of the one row of SearchSchedule.
const searchScheduleID = 1

// MovedDevice is a known device whose address a search changed. From is "" where the address was not
// known before, and To where it is not known now.
type MovedDevice struct {
	Name string `json:"name"`
	From string `json:"from"`
	To   string `json:"to"`
}

// SearchSchedule is the search that the server starts by itself, and what the last searches found:
// one row, so that it holds for every server on the database (ginsys/shelly-manager#1126). The times
// are Unix milliseconds on the database's clock. Each writer changes its own columns only, so that
// none takes another's change back.
type SearchSchedule struct {
	ID      int `gorm:"primaryKey;autoIncrement:false"`
	Enabled bool
	NextDue int64
	// LastSearchAt is the end of the last search that finished. ChangedAt, NewNames and Moved are of
	// the last one that added a device or found one at a new address.
	LastSearchAt int64
	ChangedAt    int64
	NewNames     []string      `gorm:"serializer:json"`
	Moved        []MovedDevice `gorm:"serializer:json"`
}

// SearchScheduleState returns the row.
func SearchScheduleState(db *gorm.DB) (*SearchSchedule, error) {
	var schedule SearchSchedule
	err := ownStatement(db).Where("id = ?", searchScheduleID).Take(&schedule).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &SearchSchedule{}, nil
	}
	return &schedule, provider.SealOperationError(err)
}

// SetSearchByItself turns the switch on or off. Turning it on makes a search due at once; setting
// what it is already changes nothing.
func SetSearchByItself(db *gorm.DB, on bool) error {
	return provider.SealOperationError(ownStatement(db).Model(&SearchSchedule{}).
		Where("id = ? AND enabled <> ?", searchScheduleID, on).
		Updates(map[string]any{"enabled": on, "next_due": 0}).Error)
}

// ClaimDueSearch reports true where the switch is on and a search is due at now, and moves the next
// one to every later. The check and the write are one statement, so of two servers one gets the turn.
func ClaimDueSearch(db *gorm.DB, now time.Time, every time.Duration) (bool, error) {
	result := ownStatement(db).Model(&SearchSchedule{}).
		Where("id = ? AND enabled = ? AND next_due <= ?", searchScheduleID, true, now.UnixMilli()).
		Updates(map[string]any{"next_due": now.Add(every).UnixMilli()})
	return result.RowsAffected == 1, provider.SealOperationError(result.Error)
}

// SaveSearchFinished keeps the end of a search that finished.
func SaveSearchFinished(db *gorm.DB, now time.Time) error {
	return provider.SealOperationError(ownStatement(db).Model(&SearchSchedule{}).
		Where("id = ?", searchScheduleID).
		Updates(map[string]any{"last_search_at": now.UnixMilli()}).Error)
}

// SaveSearchChange keeps what a search added and moved, in place of the change kept before.
func SaveSearchChange(db *gorm.DB, now time.Time, added []string, moved []MovedDevice) error {
	return provider.SealOperationError(ownStatement(db).Model(&SearchSchedule{}).
		Where("id = ?", searchScheduleID).
		Select("changed_at", "new_names", "moved").
		Updates(&SearchSchedule{ChangedAt: now.UnixMilli(), NewNames: added, Moved: moved}).Error)
}
