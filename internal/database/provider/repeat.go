package provider

import (
	"context"
	"database/sql"
	"time"

	"gorm.io/gorm"
)

// A write that another connection's lock ended is tried this many times, with a pause between two
// tries that doubles each time.
const (
	repeatTries = 3
	repeatPause = 100 * time.Millisecond
)

// Repeat runs do again while it fails only because another connection held a lock (IsLockTimeout).
// do starts from nothing each time, and nothing it does outside the database may repeat. After the
// last try, or where ctx ends during a pause, the database's error is returned.
func Repeat(ctx context.Context, do func() error) error {
	pause := repeatPause
	for try := 1; ; try++ {
		err := do()
		if try == repeatTries || !IsLockTimeout(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(pause):
		}
		pause *= 2
	}
}

// RepeatTransaction is db.Transaction under Repeat, with db's context. Every transaction of a running
// server goes through it: an upgrade step that alters a table makes MySQL end a transaction that read
// the table and then writes it.
//
// Inside a transaction it runs fn once: the database may have ended the outer transaction, so only
// that one can be repeated. For the same reason fn returns every lock error it meets. options are
// those of db.Transaction.
func RepeatTransaction(db *gorm.DB, fn func(tx *gorm.DB) error, options ...*sql.TxOptions) error {
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return db.Transaction(fn, options...)
	}
	return Repeat(db.Statement.Context, func() error { return db.Transaction(fn, options...) })
}
