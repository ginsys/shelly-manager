package database

import (
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// A record has no address once a search found another device at the one it held
// (ginsys/shelly-manager#1153), and where it was stored without one. The column holds NULL then, so
// that the unique index lets several such records be stored, and Device.IP reads it as "". An older
// server can store "" for one such record; no lookup asks for an empty address.

// storeNoAddressAsNull is step 12.
func storeNoAddressAsNull(db *gorm.DB, _ *logging.Logger) error {
	return db.Exec("UPDATE devices SET ip = NULL WHERE ip = ''").Error
}

// ReleasedDevice is a record that lost its address to the device that a search found there.
type ReleasedDevice struct {
	ID       uint
	Name, IP string
}

// releaseAddress takes address from the record that holds it, unless that is the record keep, in the
// transaction that then gives it to the device found there. Every other column of the record stays.
// It moves updated_at, because the address is a field that a client edits. keep is 0 for a device
// that has no record yet. A record without a MAC that was added at the address since the caller
// looked for one then keeps it: the insert that follows fails, and the second try fills it in.
func releaseAddress(tx *gorm.DB, address string, keep uint) ([]ReleasedDevice, error) {
	query := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "name", "ip").
		Where("ip = ? AND id <> ?", address, keep)
	if keep == 0 {
		query = query.Where("NOT " + deviceWithoutMAC)
	}
	var holder Device
	err := query.Take(&holder).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// NULL itself: a write by column map passes no serializer.
	still := tx.Where("ip = ?", address).Session(&gorm.Session{})
	if err := writeDeviceColumns(still, holder.ID, map[string]any{"ip": nil}, true); err != nil {
		return nil, err
	}
	return []ReleasedDevice{{ID: holder.ID, Name: holder.Name, IP: holder.IP}}, nil
}
