package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
)

const (
	// upgradeWaitLimit is how long a start waits, in total, for the upgrade lock and for table
	// locks. It is the time a server has to become ready.
	upgradeWaitLimit = 15 * time.Minute
	// A table lock is waited for only briefly, so that requests never queue long behind the upgrade.
	// PostgreSQL's limit is below its deadlock_timeout of 1s, so the upgrade gives up before a
	// request of a running server can be chosen as the victim of a deadlock. MySQL counts whole seconds.
	postgresTableLockLimit = "SET lock_timeout = '500ms'"
	// autocommit is set because a DSN may switch it off, and the record would be lost with the connection.
	mysqlTableLockLimit = "SET SESSION lock_wait_timeout = 1, innodb_lock_wait_timeout = 1, autocommit = 1"
	// The advisory lock that one upgrading server holds. The first number is not the apply lock's.
	postgresUpgradeLock = "SELECT pg_try_advisory_lock(1397247317, 1)"
	// MySQL's lock names are server-wide and at most 64 characters long.
	mysqlUpgradeLock = "SELECT GET_LOCK(CONCAT('sm-upgrade:', LEFT(SHA2(DATABASE(), 256), 40)), 0)"
)

var (
	// stepLimit bounds one try of a step, and of the record of what a step needs, on PostgreSQL and
	// MySQL: a statement the server never answers ends the start instead of hanging it.
	stepLimit = upgradeWaitLimit
	// upgradeQueryLimit bounds a statement that only asks or ends. Both are variables for the tests.
	upgradeQueryLimit = 10 * time.Second
)

// bounded runs do on conn with a time limit. A connection whose statement ran out of time is gone,
// and with it the upgrade: the start fails.
func bounded(conn *gorm.DB, limit time.Duration, do func(conn *gorm.DB) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	err := do(conn.WithContext(ctx))
	if err != nil && ctx.Err() != nil {
		return fmt.Errorf("not finished after %s: %w", limit, err)
	}
	return err
}

// asking runs on conn a statement that only asks, or that creates the step record, within
// upgradeQueryLimit. SQLite is not time limited.
func asking(conn *gorm.DB, do func(conn *gorm.DB) error) error {
	if conn.Name() == "sqlite" {
		return do(conn)
	}
	return bounded(conn, upgradeQueryLimit, do)
}

// upgradeTransaction runs fn in a transaction. On MySQL, on the upgrade's own connection, it is
// written out as statements: the driver does not watch the time limit during the COMMIT or ROLLBACK
// of a database/sql transaction, so a server that answers neither would hang the start. fn must not
// open a transaction of its own there: that would commit this one.
func upgradeTransaction(db *gorm.DB, fn func(tx *gorm.DB) error, options ...*sql.TxOptions) error {
	if _, pinned := db.Statement.ConnPool.(*sql.Conn); !pinned || db.Name() != "mysql" {
		return db.Transaction(fn, options...)
	}
	tx := db.Session(&gorm.Session{NewDB: true, SkipDefaultTransaction: true})
	if err := tx.Exec("START TRANSACTION").Error; err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Exec("ROLLBACK").Error // a connection that cannot do this is gone, and the upgrade with it
		return err
	}
	return tx.Exec("COMMIT").Error
}

// upgradeWait counts the time one start spends waiting and says so in the log every 10 seconds.
type upgradeWait struct {
	logger         *logging.Logger
	limit, spent   time.Duration
	reportedAt     time.Duration
	reportedBefore bool
	sleep          func(time.Duration) // time.Sleep where nil
}

// pause sleeps before the next try. It reports false when the limit is used up.
func (w *upgradeWait) pause(what string, tried, delay time.Duration) bool {
	w.spent += tried
	if w.spent >= w.limit {
		return false
	}
	if !w.reportedBefore || w.spent-w.reportedAt >= 10*time.Second {
		w.reportedBefore, w.reportedAt = true, w.spent
		w.logger.WithFields(map[string]any{"waited": w.spent.Round(time.Second).String(), "limit": w.limit.String(), "component": "database"}).
			Info("Database upgrade is waiting for " + what)
	}
	sleep := w.sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	// The time the pause really took counts: a stalled process or a paused machine sleeps longer.
	slept := time.Now()
	sleep(min(delay, w.limit-w.spent))
	w.spent += time.Since(slept)
	return w.spent < w.limit // no try starts after the limit
}

// retry runs do again for as long as it fails only because another connection holds a lock.
func (w *upgradeWait) retry(what string, do func() error) error {
	delay := time.Second
	for {
		started := time.Now()
		err := do()
		if err == nil || !provider.IsLockTimeout(err) {
			return err
		}
		if !w.pause(what, time.Since(started), delay) {
			return fmt.Errorf("gave up after waiting %s for %s: %w", w.limit, what, err)
		}
		delay = min(2*delay, 10*time.Second)
	}
}

// withUpgradeLock runs do while this server holds the upgrade lock. do gets the one connection that
// holds the lock and runs every statement on it: a server that loses the connection loses the means
// to go on. SQLite has no such lock; there each step holds the database's write lock.
func withUpgradeLock(db *gorm.DB, wait *upgradeWait, do func(conn *gorm.DB) error) error {
	return db.Connection(func(conn *gorm.DB) error {
		// Connection hands over a session in which every call adds to the same statement, so a table
		// name of one query would reach the next. Each call gets its own statement on the same connection.
		conn = conn.Session(&gorm.Session{NewDB: true})
		var try, limit string
		switch conn.Name() {
		case "postgres":
			try, limit = postgresUpgradeLock, postgresTableLockLimit
		case "mysql":
			try, limit = mysqlUpgradeLock, mysqlTableLockLimit
		default:
			return do(conn)
		}
		pinned, ok := conn.Statement.ConnPool.(*sql.Conn)
		if !ok {
			return fmt.Errorf("the upgrade lock needs a connection of its own")
		}
		// The connection is thrown away afterwards: that releases the lock and the session settings.
		defer func() { _ = pinned.Raw(func(any) error { return driver.ErrBadConn }) }()

		for {
			started := time.Now()
			var locked sql.NullBool
			ctx, cancel := context.WithTimeout(context.Background(), upgradeQueryLimit)
			err := pinned.QueryRowContext(ctx, try).Scan(&locked)
			cancel()
			if err != nil {
				return fmt.Errorf("failed to take the upgrade lock: %w", provider.SealOperationError(err))
			}
			if locked.Bool {
				break
			}
			if !wait.pause("another server to finish the upgrade", time.Since(started), 500*time.Millisecond) {
				return fmt.Errorf("another server still holds the upgrade lock after %s", wait.limit)
			}
		}
		if err := asking(conn, func(conn *gorm.DB) error { return conn.Exec(limit).Error }); err != nil {
			return fmt.Errorf("failed to limit the wait for table locks: %w", err)
		}
		return do(conn)
	})
}
