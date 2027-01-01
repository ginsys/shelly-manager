package database

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// EncryptionKey is the one row of the table encryption_key: the key the database is encrypted with.
// An upgrade step makes the table (key_step.go); the pass that encrypts the database writes the row.
type EncryptionKey struct {
	ID    int    `gorm:"primaryKey;autoIncrement:false"`
	KeyID string `gorm:"size:8;not null"`
	// Word is keyWord encrypted with the key.
	Word string `gorm:"size:255;not null"`
	// CleanupOwed says that the database file still has to lose what it held before the pass.
	CleanupOwed bool `gorm:"not null"`
}

// TableName keeps the name of the design.
func (EncryptionKey) TableName() string { return "encryption_key" }

// keyWord is what every key row holds encrypted: a key that opens it is the database's key.
const keyWord = "shelly-manager"

// hasKeyTable looks for the table in the catalog: gorm's HasTable answers "no" for a database that does
// not answer.
func hasKeyTable(db *gorm.DB) (bool, error) {
	db = db.Session(&gorm.Session{NewDB: true})
	table := "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'encryption_key'"
	switch db.Name() {
	case "postgres":
		table = "SELECT COUNT(*) FROM pg_catalog.pg_class WHERE oid = to_regclass('encryption_key')"
	case "mysql":
		table = "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = 'encryption_key'"
	}
	var tables int
	err := db.Raw(table).Scan(&tables).Error
	return tables > 0, err
}

// StoredReadable says that passwords are stored readable: the database has no key row.
func StoredReadable(db *gorm.DB) (bool, error) {
	row, err := readEncryptionKey(db)
	return row == nil, provider.SealOperationError(err)
}

// readEncryptionKey is the key row of db, or nil where there is no table or no row.
func readEncryptionKey(db *gorm.DB) (*EncryptionKey, error) {
	db = db.Session(&gorm.Session{NewDB: true})
	if table, err := hasKeyTable(db); err != nil || !table {
		return nil, err
	}
	var count int
	if err := db.Raw("SELECT COUNT(*) FROM encryption_key").Scan(&count).Error; err != nil || count == 0 {
		return nil, err
	}
	// More than one row says nothing about the key, whatever the rows hold: an empty one reads as damaged.
	if count > 1 {
		return &EncryptionKey{}, nil
	}
	var rows []EncryptionKey
	err := db.Raw("SELECT id, key_id, word, cleanup_owed FROM encryption_key").Scan(&rows).Error
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// opensWord says whether key encrypted the word of the row, whatever id the row names.
func opensWord(row *EncryptionKey, key *seal.Key) bool {
	word, err := key.Open(row.Word)
	return err == nil && string(word) == keyWord
}

// decryptsWord says whether key made the word of the row, whatever the word holds: such a key is not lost.
func decryptsWord(row *EncryptionKey, key *seal.Key) bool {
	_, err := key.Open(row.Word)
	return err == nil
}

// keyRefusal is why a server with key, which can be nil, may not use a database with this key row, or nil.
func keyRefusal(row *EncryptionKey, key *seal.Key) error {
	switch {
	// The id is printed, so text of another shape is not. A word that no key made tells of no key.
	case !keyIDForm.MatchString(row.KeyID) || !seal.Wellformed(row.Word, len(keyWord)):
		return errKeyRowDamaged
	case key == nil:
		return refusal("No encryption key. This database was encrypted with key %s. Set SHELLY_SECURITY_ENCRYPTION_KEY "+
			"or SHELLY_SECURITY_ENCRYPTION_KEY_FILE to that key. If it is lost, set a new key: the server then says how to go on.", row.KeyID)
	// A key that made the word under another id is the row's: a loss is not offered then.
	case row.KeyID != key.ID() && !decryptsWord(row, key):
		return refusal("This database was encrypted with key %[1]s, and the key that is set is %[2]s. Nothing was changed. "+
			"Set the right key. To replace the key, also give the old one in SHELLY_SECURITY_ENCRYPTION_KEY_OLD. If the old key "+
			"is lost, set SHELLY_SECURITY_ENCRYPTION_KEY_OLD=lost:%[1]s: the stored passwords are then removed.", row.KeyID, key.ID())
	case row.KeyID != key.ID() || !opensWord(row, key):
		return errKeyRowDamaged
	}
	return nil
}

var keyIDForm = regexp.MustCompile(`^[0-9a-f]{8}$`)

// refusal is an error that a refused write gives to its caller as it is.
func refusal(format string, args ...any) error {
	return &provider.Refusal{Reason: fmt.Sprintf(format, args...)}
}

var (
	errKeyRowDamaged = refusal("The encryption key row of this database is damaged. Nothing was changed.")
	errKeyRowGone    = refusal("The encryption key row of this database is gone. This server stops.")
	errEncryptedNow  = refusal("This database was encrypted while this server ran: start it again.")
)

// keyWatch holds what one open database knows of its key.
type keyWatch struct {
	key *seal.Key
	// server says that a server start is opening the database, which may change the key: old is the
	// key it replaces, lostID the id of a key that is lost.
	server bool
	old    *seal.Key
	lostID string
	// used says that the key row was there at the start, so the key is in use.
	used    bool
	logger  *logging.Logger
	failing bool
	// refused is why the key no longer fits, set before lost is closed.
	refused atomic.Pointer[error]
	lost    chan struct{}
}

// atStart compares the key with the database and, where they fit, switches it on. It runs before the
// first write, and for a server once more when it is listed: the key can change in between.
func (w *keyWatch) atStart(db *gorm.DB) error {
	ctx, done := context.WithTimeout(context.Background(), serverRenewLimit)
	defer done()
	row, err := readEncryptionKey(db.WithContext(ctx))
	switch {
	case err != nil:
		return fmt.Errorf("read the encryption key row: %w", provider.SealOperationError(err))
	case row == nil && w.used:
		return errKeyRowGone
	case row == nil:
		return nil
	}
	if why := w.refusal(row); why != nil || w.used {
		return why
	}
	w.used = true
	return seal.Use(db, w.key, baseModels()...)
}

// refusal is keyRefusal for the set key. A row that is damaged for the old key is damaged: what is said of
// a lost key would take passwords that the old key may open.
func (w *keyWatch) refusal(row *EncryptionKey) error {
	why := keyRefusal(row, w.key)
	if why != nil && w.old != nil && errors.Is(keyRefusal(row, w.old), errKeyRowDamaged) {
		return errKeyRowDamaged
	}
	return why
}

// atRenewal is why a running server has to stop, or nil. A database that does not answer changes nothing.
func (w *keyWatch) atRenewal(ctx context.Context, db *gorm.DB) error {
	row, err := readEncryptionKey(db.WithContext(ctx))
	if err != nil {
		if !w.failing && ctx.Err() != context.Canceled {
			w.logger.WithFields(map[string]any{"error": provider.SealOperationError(err).Error(), "component": "database"}).
				Warn("Failed to read the encryption key row")
		}
		w.failing = true
		return nil
	}
	w.failing = false
	switch {
	case row == nil && w.used:
		return errKeyRowGone
	case row == nil:
		return nil
	}
	if why := w.refusal(row); why != nil || w.used {
		return why
	}
	return errEncryptedNow
}

// passRefusal marks the context of a write that a server with a lost key still makes.
type passRefusal struct{}

// refuseWrites makes every write through db fail once w has a refusal, so that nothing more is written
// with a key that is no longer the database's, or readable into one that is encrypted.
func (w *keyWatch) refuseWrites(db *gorm.DB) error {
	refuse := func(tx *gorm.DB) {
		if why := w.refused.Load(); why != nil && tx.Statement.Context.Value(passRefusal{}) == nil {
			_ = tx.AddError(*why)
		}
	}
	const name = "key:refuse"
	calls := db.Callback()
	return errors.Join(
		calls.Create().Before("gorm:create").Register(name, refuse),
		calls.Update().Before("gorm:update").Register(name, refuse),
		calls.Delete().Before("gorm:delete").Register(name, refuse),
		calls.Raw().Before("gorm:raw").Register(name, refuse),
	)
}

// WriteEncryptionKey records key as the key of db. The table must be there.
func WriteEncryptionKey(db *gorm.DB, key *seal.Key) error { return writeKeyRow(db, key, false) }

func writeKeyRow(db *gorm.DB, key *seal.Key, cleanupOwed bool) error {
	// A row under another number is read as the key row: beside it a second one would be made.
	if err := db.Exec("DELETE FROM encryption_key WHERE id <> 1").Error; err != nil {
		return err
	}
	row := EncryptionKey{
		ID: 1, KeyID: key.ID(), Word: strings.Trim(string(key.Seal([]byte(keyWord))), `"`), CleanupOwed: cleanupOwed,
	}
	if err := db.Save(&row).Error; err != nil {
		return err
	}
	// A write that the database reports and did not make would leave the row of another key.
	switch stored, err := readEncryptionKey(db); {
	case err != nil:
		return err
	case stored == nil || *stored != row:
		return notWritten(row.TableName(), "word")
	}
	return nil
}
