package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/notification"
	"github.com/ginsys/shelly-manager/internal/redact"
)

// The pass is what a server start does when the stored passwords are not as its settings say: it
// encrypts them, encrypts them with another key, or marks them lost, in one transaction and while no
// other server writes.

const oldKeyVar = "SHELLY_SECURITY_ENCRYPTION_KEY_OLD"

var (
	// passWaitLimit is how long a pass waits for the servers that run to stop, and passRetryEvery
	// how often it looks. Both are variables for the tests.
	passWaitLimit  = upgradeWaitLimit
	passRetryEvery = 2 * time.Second
)

// settled stops a start over the settings, not over the database: a restore that was applied stays.
type settled struct{ error }

func (s settled) Unwrap() error { return s.error }

var (
	errRemoveOld        = settled{refusal("Remove " + oldKeyVar + " and start again.")}
	errServerRuns       = errors.New("a server runs on this database")
	errChangeElsewhere  = errors.New("a restore or a key change is running on this database: start again when it has ended")
	errServerStaysAfter = refusal("A server is still running on this database. No stored password was changed. Stop every server, then start this one.")
)

// change is what a pass does: from no key or from old, or from the lost key id.
type change struct {
	old  *seal.Key
	lost string
}

// lookAtKeyRow says whether db has the key table, and reads its row.
func lookAtKeyRow(db *gorm.DB) (table bool, row *EncryptionKey, err error) {
	ctx, done := context.WithTimeout(context.Background(), serverRenewLimit)
	defer done()
	db = db.WithContext(ctx)
	if table, err = hasKeyTable(db); err == nil && table {
		row, err = readEncryptionKey(db)
	}
	if err != nil {
		err = fmt.Errorf("read the encryption key row: %w", provider.SealOperationError(err))
	}
	return table, row, err
}

// due is the change that this start has to make, or nil. Only a server start is given a change.
func (w *keyWatch) due(table bool, row *EncryptionKey) *change {
	switch {
	case !w.server || w.key == nil || !table:
		return nil
	case row == nil:
		if w.lostID != "" {
			return nil
		}
		return &change{}
	// The word decides, not the id alone: two keys can share the short id.
	case !keyIDForm.MatchString(row.KeyID) || keyRefusal(row, w.key) == nil:
		return nil
	case w.old != nil && keyRefusal(row, w.old) == nil:
		return &change{old: w.old}
	// Nothing is lost that the set key opens, and a set key whose own id the row names is not a lost
	// one: such a row is damaged.
	case w.lostID == row.KeyID && !errors.Is(keyRefusal(row, w.key), errKeyRowDamaged):
		return &change{lost: row.KeyID}
	}
	return nil
}

// stays refuses a lost key id that there is nothing to do with: it cannot stay in the settings.
func (w *keyWatch) stays(table bool, row *EncryptionKey) error {
	if w.lostID == "" || !table || row != nil && keyRefusal(row, w.key) != nil {
		return nil
	}
	return errRemoveOld
}

// keyState is what a start knows of the key row before it writes anything.
type keyState struct{ table, due, owed bool }

// beforeStart is atStart for a row that may be one a server start changes: such a row passes.
func (w *keyWatch) beforeStart(db *gorm.DB) (keyState, error) {
	table, row, err := lookAtKeyRow(db)
	if err != nil {
		return keyState{}, err
	}
	if err = w.stays(table, row); err != nil {
		return keyState{}, err
	}
	state := keyState{table: table, due: w.due(table, row) != nil, owed: row != nil && row.CleanupOwed}
	if !state.due {
		err = w.atStart(db)
	}
	return state, err
}

// changeKey makes the change that is due, and removes what an earlier one left in the file.
func (w *keyWatch) changeKey(db *gorm.DB, lock *fileLock) error {
	table, row, err := lookAtKeyRow(db)
	if err != nil {
		return err
	}
	if !table {
		return nil
	}
	if err = w.stays(table, row); err != nil {
		return err
	}
	due := w.due(table, row) != nil
	owed := db.Name() == "sqlite" && row != nil && row.CleanupOwed
	var made *change
	work := func(db *gorm.DB) error {
		if due {
			if made, err = w.pass(db, lock); err != nil {
				return err
			}
			reached("passed", db)
		}
		if made != nil && db.Name() == "sqlite" || owed {
			cleanUp(db, lock, w.logger)
		}
		return nil
	}
	if db.Name() == "sqlite" && lock.alone != nil && (due || owed) {
		err = atDeleteJournal(db, work)
	} else {
		err = work(db)
	}
	if err != nil {
		return err
	}
	log := w.logger.WithFields(map[string]any{"component": "database"})
	switch {
	case made == nil:
	case made.lost != "":
		return settled{refusal("The passwords stored with key %s are removed. Remove %s and start again.", made.lost, oldKeyVar)}
	case made.old != nil:
		log.Info("Passwords encrypted again with key " + w.key.ID() + ". Remove " + oldKeyVar + ".")
		return nil
	default:
		log.Info("Stored passwords are now encrypted with key " + w.key.ID() +
			". Keep a copy of that key: without it the passwords cannot be read.")
	}
	if w.server && w.old != nil {
		log.Warn(oldKeyVar + " is set and not needed. Remove it.")
	}
	return nil
}

// pass makes the change in one transaction and says which it made: nil where another server made it
// first. SQLite takes the exclusive lock for it; the others wait until no server is listed.
func (w *keyWatch) pass(db *gorm.DB, lock *fileLock) (made *change, err error) {
	var at string // what the pass does, for a database that stops answering
	in := func(tx *gorm.DB) (failed error) {
		made, at = nil, "looking at what has to change"
		table, row, readErr := lookAtKeyRow(tx)
		if readErr != nil {
			return readErr
		}
		due := w.due(table, row)
		if due == nil {
			// Another server can have removed the passwords since this start looked.
			return w.stays(table, row)
		}
		if tx.Name() != "sqlite" {
			servers, listErr := runningServers(tx)
			if listErr != nil {
				return listErr
			}
			if len(servers) > 0 {
				return errServerRuns
			}
		}
		if tx.Name() == "mysql" {
			// A sealed value is longer than the text: one that does not fit has to fail, not be cut.
			at = "setting the SQL mode"
			back, strictErr := strictMySQL(tx)
			if strictErr != nil {
				return provider.SealOperationError(strictErr)
			}
			defer func() {
				if failed == nil {
					at = "setting the SQL mode back"
					reached("resetting", tx)
				}
				failed = errors.Join(failed, back())
			}()
		}
		at = "changing the stored passwords"
		log := w.logger.WithFields(map[string]any{"component": "database"})
		log.Info("Changing the stored passwords. Nothing is changed until this has finished; " +
			"a start that is interrupted begins again.")
		progress := func(done, total int) { log.Info(fmt.Sprintf("Stored export %d of %d done", done, total)) }
		if err = passTables(tx, due.old, due.lost != "", w.key, progress); err != nil {
			return fmt.Errorf("change the stored passwords: %w", provider.SealOperationError(err))
		}
		at = "writing the encryption key row"
		if err = writeKeyRow(tx, w.key, tx.Name() == "sqlite"); err != nil {
			return fmt.Errorf("write the encryption key row: %w", provider.SealOperationError(err))
		}
		reached("passing", tx)
		made = due
		return nil
	}
	if db.Name() == "sqlite" {
		if !lock.exclusive() {
			return nil, lock.busy()
		}
		err = db.Transaction(in)
		return made, err
	}

	wait := &upgradeWait{logger: w.logger, limit: passWaitLimit}
	for waiting, since := false, time.Now(); ; {
		err = withUpgradeLock(db, wait, func(conn *gorm.DB) error {
			return wait.retry("the stored passwords", func() error {
				at = "starting the transaction"
				return answered(conn, &at, func(conn *gorm.DB) error {
					return upgradeTransaction(conn, func(tx *gorm.DB) error {
						// A server that lists itself now waits for the end of this transaction.
						at = "locking the server record"
						var step int
						if lockErr := tx.Raw("SELECT oldest_step FROM server_requirement WHERE id = 1 FOR UPDATE").Scan(&step).Error; lockErr != nil {
							return lockErr
						}
						if stop := in(tx); stop != nil {
							return stop
						}
						at = "committing the change"
						reached("committing", tx)
						return nil
					}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
				})
			})
		})
		switch {
		case !errors.Is(err, errServerRuns):
			return made, err
		case time.Since(since) >= passWaitLimit:
			return nil, errServerStaysAfter
		case !waiting:
			waiting = true
			what := "the stored passwords are encrypted"
			if w.lostID != "" {
				what = "the passwords of the lost key are removed"
			}
			w.logger.WithFields(map[string]any{"component": "database", "limit": passWaitLimit.String()}).
				Info("Waiting for a running server to stop before " + what)
		}
		time.Sleep(passRetryEvery)
	}
}

// answered runs do on conn and gives up where no statement has ended for stepLimit: each statement
// and each wait for a lock has a limit, and the whole pass has none. The connection is gone then, and
// the transaction with it.
func answered(conn *gorm.DB, at *string, do func(conn *gorm.DB) error) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	limit := stepLimit
	timer := time.AfterFunc(limit, cancel)
	defer timer.Stop()
	err := do(conn.Session(&gorm.Session{NewDB: true, Context: ctx, Logger: answers{conn.Logger, timer, limit}}))
	var said *provider.Refusal
	switch {
	case err == nil || errors.As(err, &said):
		return err
	case ctx.Err() != nil:
		return fmt.Errorf("no answer from the database within %s while %s: %w", limit, *at, err)
	}
	// A driver can have a limit of its own that ends a wait first: the step is named all the same.
	return fmt.Errorf("while %s: %w", *at, err)
}

// answers starts the time limit again after each statement: gorm calls Trace when one has ended.
type answers struct {
	gormlogger.Interface
	timer *time.Timer
	limit time.Duration
}

func (a answers) Trace(ctx context.Context, begin time.Time, statement func() (string, int64), err error) {
	a.timer.Reset(a.limit)
	a.Interface.Trace(ctx, begin, statement, err)
}

func (a answers) LogMode(level gormlogger.LogLevel) gormlogger.Interface {
	a.Interface = a.Interface.LogMode(level)
	return a
}

// ParamsFilter is how gorm asks which bound values a logged statement may show: the wrapped
// logger's answer, and none where it has no answer. Without it every value is logged.
func (a answers) ParamsFilter(ctx context.Context, sql string, params ...any) (string, []any) {
	if filter, ok := a.Interface.(gorm.ParamsFilter); ok {
		return filter.ParamsFilter(ctx, sql, params...)
	}
	return sql, nil
}

// atDeleteJournal runs work while SQLite keeps its journal in a file that it removes after each
// transaction, and then sets the configured mode again: with a journal in memory or none a killed
// pass stays half done, and a journal that is kept holds what was there before. A write-ahead file
// stays as it is. The mode belongs to one connection, so work runs on that one.
func atDeleteJournal(db *gorm.DB, work func(*gorm.DB) error) error {
	return db.Connection(func(one *gorm.DB) (err error) {
		conn := one.Session(&gorm.Session{NewDB: true})
		var mode string
		if err = conn.Raw("PRAGMA journal_mode").Scan(&mode).Error; err != nil {
			return fmt.Errorf("read the journal mode: %w", provider.SealOperationError(err))
		}
		if mode != "wal" && mode != "delete" {
			if err = setJournalMode(conn, "delete"); err != nil {
				return err
			}
			defer func() {
				reached("restoring", conn)
				back := setJournalMode(conn, mode)
				// Where the work is done, this says nothing about the database: an applied restore stays.
				if back != nil && err == nil {
					back = settled{back}
				}
				err = errors.Join(err, back)
			}()
		}
		return work(conn)
	})
}

func setJournalMode(db *gorm.DB, mode string) error {
	var now string
	err := db.Raw("PRAGMA journal_mode = " + mode).Scan(&now).Error
	if err == nil && now != mode {
		err = fmt.Errorf("it stays %s", now)
	}
	if err != nil {
		return fmt.Errorf("set the journal mode %s: %w", mode, provider.SealOperationError(err))
	}
	return nil
}

// cleanUp rewrites a SQLite file, so that what it held before the pass is in none of its pages.
func cleanUp(db *gorm.DB, lock *fileLock, logger *logging.Logger) {
	run := func() error {
		if !lock.exclusive() {
			return errors.New("another program has the database open")
		}
		if err := db.Exec("VACUUM").Error; err != nil {
			return err
		}
		var checkpoint struct{ Busy int }
		if err := db.Raw("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&checkpoint).Error; err != nil {
			return err
		}
		if checkpoint.Busy != 0 {
			return errors.New("the write-ahead file is in use")
		}
		return db.Exec("UPDATE encryption_key SET cleanup_owed = ?", false).Error
	}
	if err := run(); err != nil {
		logger.WithFields(map[string]any{"error": provider.SealOperationError(err).Error(), "component": "database"}).
			Warn("The database file can still hold what it held before the passwords were encrypted. A later server start removes that.")
	}
}

// passTables rewrites every sealed column of tx from old, nil for readable, to key. lost marks what was
// encrypted with a key that is gone, and ends the tasks that wait for such a value. It takes no
// server: the caller sees to it that nobody else writes. progress, where one is given, hears of each
// stored export that is done.
func passTables(tx *gorm.DB, old *seal.Key, lost bool, key *seal.Key, progress func(done, total int)) error {
	// Before the columns: the passwords of a task are removed while none is sealed as part of more.
	if lost {
		if err := endTasks(tx); err != nil {
			return err
		}
	}
	columns, err := sealedColumns(tx)
	if err != nil {
		return err
	}
	for _, column := range columns {
		rules := seal.RulesFor(column.table, column.name)
		err = column.rewrite(tx, func(text []byte) []byte {
			if old != nil {
				return key.SealText(old.OpenText(text), rules, old)
			}
			if lost {
				text = key.LoseText(text, rules)
			}
			return key.SealText(text, rules)
		})
		if err != nil {
			return fmt.Errorf("%s.%s: %w", column.table, column.name, err)
		}
	}
	if err = passFiles(tx, old, lost, key, progress); err != nil {
		return err
	}
	_, err = notification.RemoveLegacyDeliveryErrors(tx)
	return err
}

type secretColumn struct{ table, id, name string }

// sealedColumns are the columns of the models that are stored sealed. A test holds that none is
// listed twice: the pass would encrypt it twice.
func sealedColumns(db *gorm.DB) ([]secretColumn, error) {
	var columns []secretColumn
	for _, model := range baseModels() {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(model); err != nil {
			return nil, err
		}
		for _, field := range stmt.Schema.Fields {
			if !seal.Sealed(field) {
				continue
			}
			if len(stmt.Schema.PrimaryFields) != 1 {
				return nil, fmt.Errorf("the table %s has no primary key of one column", stmt.Schema.Table)
			}
			columns = append(columns, secretColumn{stmt.Schema.Table, stmt.Schema.PrimaryFields[0].DBName, field.DBName})
		}
	}
	return columns, nil
}

// SealedColumns names, for each table, the columns that are stored sealed.
func SealedColumns(db *gorm.DB) (map[string][]string, error) {
	columns, err := sealedColumns(db)
	if err != nil {
		return nil, err
	}
	named := map[string][]string{}
	for _, column := range columns {
		named[column.table] = append(named[column.table], column.name)
	}
	return named, nil
}

// passPage is how many values are held in memory at once.
const passPage = 100

// rewrite puts each value of the column through change, and writes those that changed.
func (c secretColumn) rewrite(tx *gorm.DB, change func([]byte) []byte) error {
	quote := tx.Statement.Quote
	table, id, name := quote(c.table), quote(c.id), quote(c.name)
	var last any
	for {
		query, args := "SELECT "+id+", "+name+" FROM "+table+" WHERE "+name+" IS NOT NULL", []any{}
		if last != nil {
			query, args = query+" AND "+id+" > ?", []any{last}
		}
		ids, values, err := readPage(tx, query+" ORDER BY "+id+" LIMIT ?", append(args, passPage))
		if err != nil {
			return err
		}
		for i, value := range values {
			if changed := string(change([]byte(value))); changed != value {
				// As a string: PostgreSQL stores bytes given to a text column as their hex.
				if err := tx.Exec("UPDATE "+table+" SET "+name+" = ? WHERE "+id+" = ?", changed, ids[i]).Error; err != nil {
					return err
				}
				reached("written", tx)
				// A database can report a write that it did not make, or make another one: what is there counts.
				var stored sql.NullString
				err := tx.Raw("SELECT "+name+" FROM "+table+" WHERE "+id+" = ?", ids[i]).Row().Scan(&stored)
				switch {
				case err != nil && !errors.Is(err, sql.ErrNoRows):
					return err
				case stored.String != changed:
					return notWritten(c.table, c.name)
				}
			}
		}
		if len(values) < passPage {
			return nil
		}
		last = ids[len(ids)-1]
	}
}

// notWritten ends a pass where a value does not read back as it was written. The value is never named.
func notWritten(table, column string) error {
	return refusal("A stored password could not be written. No stored password was changed. The column is %s.%s.", table, column)
}

// readPage reads all of a page before it returns: SQLite has one connection.
func readPage(tx *gorm.DB, query string, args []any) (ids []any, values []string, err error) {
	rows, err := tx.Raw(query, args...).Rows()
	if err != nil {
		return nil, nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var id any
		var value string
		if err := rows.Scan(&id, &value); err != nil {
			return nil, nil, err
		}
		// MySQL gives bytes for a text key.
		if text, ok := id.([]byte); ok {
			id = string(text)
		}
		ids, values = append(ids, id), append(values, value)
	}
	return ids, values, rows.Err()
}

// endTasks fails the tasks that are not over and takes their passwords out: they were lost.
func endTasks(tx *gorm.DB) error {
	// ended() says what is over, not the database: an agent reports a status in its own words, and a
	// MySQL column can compare them without case.
	var last any
	for {
		query, args := "SELECT id, COALESCE(status, '') FROM provisioning_tasks", []any{}
		if last != nil {
			query, args = query+" WHERE id > ?", []any{last}
		}
		ids, statuses, err := readPage(tx, query+" ORDER BY id LIMIT ?", append(args, passPage))
		if err != nil {
			return err
		}
		for i, status := range statuses {
			if ended(status) {
				continue
			}
			if err := endTask(tx, ids[i]); err != nil {
				return err
			}
		}
		if len(statuses) < passPage {
			return nil
		}
		last = ids[len(ids)-1]
	}
}

func endTask(tx *gorm.DB, id any) error {
	var stored sql.NullString
	if err := tx.Raw("SELECT config FROM provisioning_tasks WHERE id = ?", id).Row().Scan(&stored); err != nil {
		return err
	}
	doc, _ := redact.DecodeJSON([]byte(stored.String))
	config, _ := doc.(map[string]any)
	if config == nil {
		config = map[string]any{}
	}
	task := ProvisioningTask{Config: config}
	dropOutcome(&task)
	removeSecrets(&task)
	config["_error"] = "This task ended because the encryption key was lost. Create the task again."
	text, err := json.Marshal(config)
	if err != nil {
		return err
	}
	if err = tx.Exec("UPDATE provisioning_tasks SET status = 'failed', config = ?, updated_at = ? WHERE id = ?",
		string(text), time.Now(), id).Error; err != nil {
		return err
	}
	// Read back as every write of the pass is: a task that stays open would be handed out.
	var status, written sql.NullString
	err = tx.Raw("SELECT status, config FROM provisioning_tasks WHERE id = ?", id).Row().Scan(&status, &written)
	switch {
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return err
	case status.String != "failed":
		return notWritten("provisioning_tasks", "status")
	case written.String != string(text):
		return notWritten("provisioning_tasks", "config")
	}
	return nil
}

// fileLock is the lock a program holds on a SQLite file for as long as it has it open.
type fileLock struct {
	file   string         // "" where no SQLite file is locked
	alone  *restore.Alone // the exclusive lock, while it is held
	shared func()
}

// exclusive says whether no other program has the database open.
func (l *fileLock) exclusive() bool { return l.file == "" || l.alone != nil }

// busy is why a pass cannot run while the lock is shared.
func (l *fileLock) busy() error {
	return settled{refusal("Another program has this database open, so the stored passwords cannot be encrypted. No stored "+
		"password was changed. Stop every other shelly-manager program, then start again. The lock file is %s.", restore.LockPath(l.file))}
}

// share lets others in again, where the lock was exclusive.
func (l *fileLock) share() error {
	if l.alone == nil {
		return nil
	}
	err := l.alone.Share()
	switch {
	// Settled: another program has the file by now, so no restore is put back over it.
	case errors.Is(err, restore.ErrLocked):
		return settled{errChangeElsewhere}
	case err != nil:
		return settled{err}
	}
	l.shared, l.alone = l.alone.Release, nil
	return nil
}

func (l *fileLock) release() {
	if l.alone != nil {
		l.alone.Release()
	}
	if l.shared != nil {
		l.shared()
	}
}
