package provider

import (
	"errors"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

// IsLockTimeout reports whether a statement failed only because another connection held a lock, so
// that running it again can succeed: a lock wait limit that was reached, a deadlock, or a SQLite
// database that was busy. It reads the error's code, also through a sealed failure.
func IsLockTimeout(err error) bool {
	var failure *connectFailure
	if errors.As(err, &failure) {
		err = failure.cause
	}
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
