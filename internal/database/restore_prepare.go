package database

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"slices"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// Secret is a key as text, which no format verb shows.
type Secret string

// Format writes stars for the text.
func (Secret) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte("***")) }

// RestoreKeys is what a restore knows of the keys. A restore gives what it restores the key of this
// server: a backup of another key needs that key or loses its passwords, and a readable one is encrypted.
type RestoreKeys struct {
	// Table says that the database of this server has a key table: only then does a restore change what
	// a backup holds. Server is the key of this server, nil where none is set.
	Table  bool
	Server *seal.Key
	// Old is the key of the backup as the person gave it, "" where they gave none. Without asks to
	// remove the passwords of a backup whose key nobody has. Neither is ever logged or stored.
	Old     Secret `json:"-"`
	Without bool
	// NoDatabase says that no database is there to ask for a key table: a backup that has a key row is
	// prepared then, and no other. Choose replaces the sentence that says what to do about another key.
	NoDatabase bool
	Choose     string
}

// ReadFile sets what the database file at live says about the keys, without writing to it. saved is
// the key that opens what it holds: the server's, or old where a change of key is not done yet. A file
// that cannot be read counts as none, and unreadable says so.
func (k *RestoreKeys) ReadFile(ctx context.Context, live string, old *seal.Key) (saved *seal.Key, unreadable bool, err error) {
	k.NoDatabase = true
	if _, err = os.Stat(live); errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, fmt.Errorf("find the database: %w", err)
	}
	var row *EncryptionKey
	var table bool
	uri := "file:" + (&url.URL{Path: live}).EscapedPath() + "?mode=ro"
	// With no side file the main file is the database, and reading it as one that cannot change makes
	// no -wal or -shm beside it. No program writes to it: the caller holds its lock.
	_, wal := os.Stat(live + "-wal")
	_, journal := os.Stat(live + "-journal")
	if errors.Is(wal, fs.ErrNotExist) && errors.Is(journal, fs.ErrNotExist) {
		uri += "&immutable=1"
	}
	err = onFile(ctx, uri, func(db *gorm.DB) (readErr error) {
		if table, readErr = hasKeyTable(db); readErr == nil {
			row, readErr = readEncryptionKey(db)
		}
		return readErr
	})
	if err != nil {
		return nil, true, nil
	}
	k.NoDatabase, k.Table = false, table
	switch {
	case row == nil:
	case k.Server == nil:
		return nil, false, errors.New("the database holds encrypted passwords and no encryption key is set: " +
			"set SHELLY_SECURITY_ENCRYPTION_KEY, then restore")
	case keyRefusal(row, k.Server) == nil:
		saved = k.Server
	case old != nil && keyRefusal(row, old) == nil:
		saved = old
	}
	return saved, false, nil
}

// ServerKeys is what a restore into live knows of this server. live is nil where there is no database.
func ServerKeys(ctx context.Context, live *gorm.DB, key *seal.Key) (keys RestoreKeys, err error) {
	keys.Server = key
	if live != nil {
		if keys.Table, err = hasKeyTable(live.WithContext(ctx)); err != nil {
			err = fmt.Errorf("look for the key table: %w", provider.SealOperationError(err))
		}
	}
	return keys, err
}

// SavedKey is the key that opens what the database live holds, nil where it holds nothing encrypted.
// key is the key of this server, which can be nil.
func SavedKey(ctx context.Context, live *gorm.DB, key *seal.Key) (*seal.Key, error) {
	row, err := readEncryptionKey(live.WithContext(ctx))
	switch {
	case err != nil:
		return nil, fmt.Errorf("read the key row: %w", provider.SealOperationError(err))
	case row == nil:
		return nil, nil
	case key == nil || keyRefusal(row, key) != nil:
		return nil, errors.New("the key of this server does not open the saved passwords")
	}
	return key, nil
}

func keyReason(format string, args ...any) error {
	return &restore.CheckError{Reason: fmt.Sprintf(format, args...) + " Nothing was changed."}
}

const damagedRow = "The encryption key row of this backup is damaged."

// other is the id of the key of a backup with this key row, where that is not the key of this server.
func (k RestoreKeys) other(row *EncryptionKey) (string, error) {
	if row == nil || !k.Table {
		return "", nil
	}
	damaged := keyReason(damagedRow)
	// The id is printed, so text of another shape is not.
	if !keyIDForm.MatchString(row.KeyID) || !seal.Wellformed(row.Word, len(keyWord)) {
		return "", damaged
	}
	switch {
	case k.Server != nil && keyRefusal(row, k.Server) == nil:
		return "", nil
	// The server's word under another id, or another word under its id, is not another key.
	case k.Server != nil && (row.KeyID == k.Server.ID() || decryptsWord(row, k.Server)):
		return "", damaged
	}
	return row.KeyID, nil
}

// keyChange is what a restore does to the stored values of a backup: from old, nil for readable or
// lost ones, to the key of this server.
type keyChange struct {
	old  *seal.Key
	lost bool
}

// change is what a restore of a backup with this key row has to do, or nil where it takes it as it is.
func (k RestoreKeys) change(row *EncryptionKey) (*keyChange, error) {
	other, err := k.other(row)
	switch {
	case err != nil:
		return nil, err
	case k.Without && other == "":
		return nil, keyReason("Only a backup encrypted with another key can be restored without its passwords.")
	case k.Without && k.Old != "":
		return nil, keyReason("Only one of the two can be given: the old key, or restore without the passwords.")
	case other == "":
		if k.Table && k.Server != nil && row == nil {
			return &keyChange{}, nil
		}
		return nil, nil
	case k.Server == nil:
		return nil, keyReason("This backup's passwords are encrypted with key %s, and this server has no encryption key. "+
			"Set one, then restore.", other)
	case k.Without:
		return &keyChange{lost: true}, nil
	case k.Old == "":
		return nil, keyReason("This backup's passwords are encrypted with another key (%s). %s", other,
			cmp.Or(k.Choose, "Give the old key, or restore without the passwords."))
	}
	old, err := seal.ParseKey(string(k.Old))
	if err != nil {
		return nil, keyReason("The old key is not 32 random bytes in base64.")
	}
	if keyRefusal(row, old) != nil {
		// Its word under another id, or another word under its id: the row is wrong, not the key.
		if row.KeyID == old.ID() || decryptsWord(row, old) {
			return nil, keyReason(damagedRow)
		}
		return nil, keyReason("The old key is not the key of this backup (%s).", other)
	}
	return &keyChange{old: old}, nil
}

// onFile reads the unpacked backup at path before anything writes to it.
func onFile(ctx context.Context, path string, read func(*gorm.DB) error) error {
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		return fmt.Errorf("open the backup: %w", err)
	}
	pool, err := db.DB()
	if err != nil {
		return fmt.Errorf("open the backup: %w", err)
	}
	defer func() { _ = pool.Close() }()
	return read(db.WithContext(ctx))
}

// keyFitsNeither says that no key of keys opens the restored database at live or the previous one. Going
// back gains nothing then, and would lose the restored rows: both files stay for a start with the right key.
func keyFitsNeither(live string, keys ...*seal.Key) bool {
	for _, path := range []string{live, live + ".pre-restore"} {
		// Opening a file that is not there would make an empty one.
		if _, err := os.Stat(path); err != nil {
			return false
		}
		fits := true
		_ = onFile(context.Background(), path, func(db *gorm.DB) error {
			row, err := readEncryptionKey(db)
			fits = err != nil || row == nil || slices.ContainsFunc(keys, func(key *seal.Key) bool {
				return keyRefusal(row, key) == nil
			})
			return err
		})
		if fits {
			return false
		}
	}
	return true
}

// OtherKeyOf is the id of the key of the backup file, where that is not the key of this server, and ""
// elsewhere.
func (k RestoreKeys) OtherKeyOf(ctx context.Context, file *gorm.DB) (string, error) {
	row, err := readEncryptionKey(file.WithContext(ctx))
	if err != nil {
		return "", fmt.Errorf("read the key row of the backup: %w", provider.SealOperationError(err))
	}
	return k.other(row)
}

// OtherKey is OtherKeyOf for the unpacked backup at path.
func (k RestoreKeys) OtherKey(ctx context.Context, path string) (other string, err error) {
	err = onFile(ctx, path, func(db *gorm.DB) error {
		other, err = k.OtherKeyOf(ctx, db)
		return err
	})
	return other, err
}

// HoldsNoPasswords says whether the opened file is a backup without passwords.
func HoldsNoPasswords(file *gorm.DB) (bool, error) {
	var mark int64
	if err := file.Raw("PRAGMA application_id").Scan(&mark).Error; err != nil {
		return false, fmt.Errorf("read the mark of the backup: %w", provider.SealOperationError(err))
	}
	return mark == restore.NoPasswordsMark, nil
}

// PrepareFile gives the unpacked backup at path, which is to replace a SQLite database, the key of
// this server. A backup that needs no change stays as it is, byte for byte.
func (k RestoreKeys) PrepareFile(ctx context.Context, path string, logger *logging.Logger) error {
	var change *keyChange
	err := onFile(ctx, path, func(db *gorm.DB) error {
		row, err := readEncryptionKey(db)
		if err != nil {
			return fmt.Errorf("read the key row of the backup: %w", err)
		}
		if k.NoDatabase {
			k.Table = row != nil
		}
		if change, err = k.change(row); err != nil || change == nil {
			return err
		}
		// A trigger of the file would see each value that is written into it.
		if err = RefuseForeignObjects(db); errors.Is(err, ErrForeignObject) {
			return keyReason("The file holds something a backup never holds.")
		}
		return err
	})
	if err != nil || change == nil {
		return err
	}
	switch err = notNewer(ctx, path); {
	case errors.Is(err, ErrNewerDatabase):
		return keyReason("This file is from a newer version of Shelly Manager.")
	case err != nil:
		return err
	}
	if err = restore.RoomToRewrite(path); err != nil {
		return err
	}
	// The upgrade brings the file to this version, whose columns the change goes through. The journal is
	// a file that goes with each transaction.
	opened, err := openBackupFile(provider.DatabaseConfig{Provider: "sqlite", DSN: path, LogLevel: "silent",
		Options: map[string]string{"journal_mode": "DELETE"}}, logger)
	if err != nil {
		return fmt.Errorf("open the backup: %w", err)
	}
	defer func() {
		_ = opened.Close()
		_ = os.Remove(restore.LockPath(path))
	}()
	db := opened.GetDB().WithContext(ctx)
	if err = change.run(db, k.Server); err != nil {
		return err
	}
	// The file becomes the database, so no unused part of it may hold what it held before.
	return provider.SealOperationError(db.Exec("VACUUM").Error)
}

// PrepareOpened is PrepareFile for the opened file of a put back, which is upgraded already.
func (k RestoreKeys) PrepareOpened(ctx context.Context, file *gorm.DB) error {
	file = file.WithContext(ctx)
	row, err := readEncryptionKey(file)
	if err != nil {
		return fmt.Errorf("read the key row of the backup: %w", provider.SealOperationError(err))
	}
	change, err := k.change(row)
	if err != nil || change == nil {
		return err
	}
	return change.run(file, k.Server)
}

// run changes the stored values of the file db and records key as its key.
func (c *keyChange) run(db *gorm.DB, key *seal.Key) error {
	err := provider.RepeatTransaction(db, func(tx *gorm.DB) error {
		if err := tx.AutoMigrate(&EncryptionKey{}); err != nil {
			return err
		}
		if err := passTables(tx, c.old, c.lost, key, nil); err != nil {
			return err
		}
		return writeKeyRow(tx, key, false)
	})
	if err != nil {
		return fmt.Errorf("give the backup the key of this server: %w", provider.SealOperationError(err))
	}
	return nil
}
