package provider

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/seal"
)

// openGORM is the only place a provider opens GORM. GORM records every error of
// an open connection (a statement, a transaction, a migration) through one
// function, (*DB).AddError, and when Config.TranslateError is set and the
// dialector implements gorm.ErrorTranslator it passes each error through
// Translate first. So one wrapped dialector seals the sites that record through
// AddError (a statement, a transaction), and the callback below re-records the
// Row callbacks' errors through it. GORM's trace line is logged after every
// callback, with the error already sealed, so the logger needs no wrapper.
// What still bypasses both is what the migrator reads from database/sql
// directly (Row().Scan, rows.ColumnTypes, rows.Close), so each provider also
// seals what Migrate returns.
func openGORM(dialector gorm.Dialector, config *gorm.Config) (*gorm.DB, error) {
	config.TranslateError = true
	db, err := gorm.Open(sealedDialector{Dialector: dialector}, config)
	if db == nil {
		return db, err
	}
	// Rows, Scan and the migrator's column reads run the Row callbacks, which
	// store the driver's error on the statement without calling AddError. Record
	// it again after "gorm:row", through AddError, so it is translated and sealed
	// like every other.
	if regErr := db.Callback().Row().After("gorm:row").Register("shelly:seal_row_error", sealRowError); regErr != nil {
		return nil, regErr
	}
	return db, err
}

// sealRowError records a Row callback's error again through AddError.
func sealRowError(db *gorm.DB) {
	if db.Error == nil {
		return
	}
	err := db.Error
	db.Error = nil
	_ = db.AddError(err)
}

// sealedDialector wraps a GORM dialector and seals the errors it translates.
//
// GORM finds three optional behaviours of a dialector by type assertion, and an
// embedded interface hides every one that is not part of gorm.Dialector: Apply
// (the PostgreSQL identifier length, the MySQL clock rounding), SavePoint and
// RollbackTo (nested transactions). The wrapper therefore always has all three
// and delegates each to the inner dialector when that has it.
//
// Migrator is not wrapped on purpose: the PostgreSQL migrator asserts its own
// dialector type, which holds only while Migrator() stays the inner one's.
type sealedDialector struct {
	gorm.Dialector
}

// Apply delegates to the inner dialector's configuration hook.
func (d sealedDialector) Apply(config *gorm.Config) error {
	if applier, ok := d.Dialector.(interface{ Apply(*gorm.Config) error }); ok {
		return applier.Apply(config)
	}
	return nil
}

// SavePoint delegates to the inner dialector.
func (d sealedDialector) SavePoint(tx *gorm.DB, name string) error {
	if inner, ok := d.Dialector.(gorm.SavePointerDialectorInterface); ok {
		return inner.SavePoint(tx, name)
	}
	return gorm.ErrUnsupportedDriver
}

// RollbackTo delegates to the inner dialector.
func (d sealedDialector) RollbackTo(tx *gorm.DB, name string) error {
	if inner, ok := d.Dialector.(gorm.SavePointerDialectorInterface); ok {
		return inner.RollbackTo(tx, name)
	}
	return gorm.ErrUnsupportedDriver
}

// Translate lets the inner dialector map the constraint errors GORM's callers
// test for (gorm.ErrDuplicatedKey, gorm.ErrForeignKeyViolated), then seals
// whatever is left.
func (d sealedDialector) Translate(err error) error {
	if translator, ok := d.Dialector.(gorm.ErrorTranslator); ok {
		err = translator.Translate(err)
	}
	return sealOpenError(err)
}

// passThrough lists the errors of fixed text that carry nothing of the
// configuration or the data and that callers test by identity.
var passThrough = []error{
	gorm.ErrRecordNotFound, gorm.ErrInvalidTransaction, gorm.ErrNotImplemented,
	gorm.ErrMissingWhereClause, gorm.ErrUnsupportedRelation, gorm.ErrPrimaryKeyRequired,
	gorm.ErrModelValueRequired, gorm.ErrModelAccessibleFieldsRequired, gorm.ErrSubQueryRequired,
	gorm.ErrInvalidData, gorm.ErrUnsupportedDriver, gorm.ErrRegistered, gorm.ErrInvalidField,
	gorm.ErrEmptySlice, gorm.ErrDryRunModeUnsupported, gorm.ErrInvalidDB, gorm.ErrInvalidValue,
	gorm.ErrInvalidValueOfLength, gorm.ErrPreloadNotAllowed, gorm.ErrDuplicatedKey,
	gorm.ErrForeignKeyViolated, gorm.ErrCheckConstraintViolated,
}

// passThroughExact are sentinels of the standard library that GORM and
// database/sql callers compare by equality.
var passThroughExact = []error{
	context.Canceled, context.DeadlineExceeded, driver.ErrBadConn,
	sql.ErrNoRows, sql.ErrTxDone, sql.ErrConnDone,
}

// Refusal is a reason of this program's own why a statement was not run. It reaches the caller as it
// is: it holds no driver text.
type Refusal struct{ Reason string }

func (r *Refusal) Error() string { return r.Reason }

// SealOperationError is sealOpenError for the code that uses the pool directly,
// outside GORM (sql.DB.Conn, QueryRowContext), where no dialector sees the error.
func SealOperationError(err error) error { return sealOpenError(err) }

// sealOpenError returns err unchanged when it is nil, an already sealed
// failure or one of the fixed sentinels above, and its classification
// otherwise. It seals by default: an error type nobody listed is reported as
// unclassified, never printed.
func sealOpenError(err error) error {
	if err == nil {
		return nil
	}
	var failure *connectFailure
	if errors.As(err, &failure) {
		return err
	}
	// Bare, so that nothing joined to it comes along.
	var refusal *Refusal
	if errors.As(err, &refusal) {
		return refusal
	}
	// It names a column and holds no driver text.
	var value *seal.ValueError
	if errors.As(err, &value) {
		return value
	}
	// The dialector's Translate joins the sentinel it chose with the driver's own
	// error ("duplicated key not allowed: ...: <driver text> (SQLSTATE 23505)"),
	// so the sentinel is returned bare: errors.Is still answers, and the driver
	// text is dropped.
	for _, sentinel := range passThrough {
		if errors.Is(err, sentinel) {
			return sentinel
		}
	}
	for _, sentinel := range passThroughExact {
		if err == sentinel {
			return err
		}
	}
	return classifyOperationError(err)
}
