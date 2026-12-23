package provider

import (
	"errors"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

// IsLockTimeout reports whether a statement failed only because another connection held a lock, so
// that running it again can succeed: a lock wait limit that was reached, a deadlock, or a SQLite
// database that was busy. It reads the error's code, also through a sealed failure.
func IsLockTimeout(err error) bool {
	err = driverCause(err)
	var pgErr *pgconn.PgError
	var myErr *mysql.MySQLError
	var coded interface{ Code() int }
	switch {
	case errors.As(err, &pgErr):
		return pgErr.Code == "55P03" || pgErr.Code == "40P01"
	case errors.As(err, &myErr):
		return myErr.Number == 1205 || myErr.Number == 1213
	case errors.As(err, &coded):
		// SQLITE_BUSY (5) and SQLITE_LOCKED (6), with or without an extended code.
		return coded.Code()&0xff == 5 || coded.Code()&0xff == 6
	}
	return false
}

// IsMissingTable reports whether a statement failed because a table it names does not exist. SQLite
// has no code of its own for that, so there the text is read.
func IsMissingTable(err error) bool {
	err = driverCause(err)
	var pgErr *pgconn.PgError
	var myErr *mysql.MySQLError
	var coded interface{ Code() int }
	switch {
	case errors.As(err, &pgErr):
		return pgErr.Code == "42P01"
	case errors.As(err, &myErr):
		return myErr.Number == 1146
	case errors.As(err, &coded):
		return strings.Contains(err.Error(), "no such table")
	}
	return false
}

// IsUnknownThread reports whether MySQL's KILL named a connection that is gone already.
func IsUnknownThread(err error) bool {
	var myErr *mysql.MySQLError
	return errors.As(driverCause(err), &myErr) && myErr.Number == 1094
}

// driverCause returns the driver's error inside a sealed failure, or err itself.
func driverCause(err error) error {
	var failure *connectFailure
	if errors.As(err, &failure) {
		return failure.cause
	}
	return err
}
