// Package restore replaces a SQLite database with a stored backup in two steps. Stage checks a copy
// of the backup beside the live file while the server runs and records that a restore is pending;
// ApplyPending swaps the checked copy in at the next start, before the database is opened. Now does
// both at once for the restore command, which holds the exclusive Lock. The live file is never
// replaced under a running server, because services keep the handle they took at start and nothing
// holds their writers back.
package restore

import (
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/glebarez/sqlite"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// Status values of a Result.
const (
	StatusApplied = "applied"
	StatusFailed  = "failed"
)

const (
	stagedName    = "staged.sqlite"
	pendingName   = "pending.json"
	resultName    = "result.json"
	appliedName   = "applied.json"
	requiredTable = "devices" // the one table a backup from any earlier version has; AutoMigrate adds the rest
	sqliteHeader  = "SQLite format 3\x00"
)

// mu serialises the functions that change the restore directory or read it.
var mu sync.Mutex

// freeBytes reports the space available to an unprivileged writer in dir. A variable, so a test can
// shrink it without filling a disk.
var freeBytes = func(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil //nolint:gosec // block counts are not negative
}

// reached marks the points where a killed run leaves a different state. A variable, so a test can end
// the process there.
var reached = func(string) {}

// CheckError is a backup that cannot be restored. Its Reason is safe to show to a client: it names
// no server path.
type CheckError struct {
	Reason string
	// TooLarge: the database in the file is above what may be written.
	TooLarge bool
}

func (e *CheckError) Error() string { return e.Reason }

func refuse(format string, args ...any) error {
	return &CheckError{Reason: fmt.Sprintf(format, args...)}
}

// PendingInfo describes a staged restore.
type PendingInfo struct {
	BackupID string    `json:"backup_id"`
	StagedAt time.Time `json:"staged_at"`
	SHA256   string    `json:"sha256"`
	// Kept: the .pre-restore copy holds the database from before this restore, side files included.
	// A run that finds it set does not make the copy again, so a killed run cannot lose the original.
	Kept bool `json:"kept,omitempty"`
}

// Result is what the last apply did. Its error is a fixed sentence and names no path: the detail
// goes to the log.
type Result struct {
	Status   string    `json:"status"`
	BackupID string    `json:"backup_id,omitempty"`
	At       time.Time `json:"at"`
	Error    string    `json:"error,omitempty"`
}

// Dir is the directory that holds the staged file and the markers. It sits beside the live file, so
// the final rename stays on one filesystem.
func Dir(live string) string { return live + ".restore" }

// LivePath returns the database file a SQLite DSN names, or false when the DSN is not a plain file
// path (in-memory, a file: URI, empty). The path is the part before "?", as the provider reads it.
func LivePath(dsn string) (string, bool) {
	if strings.HasPrefix(dsn, "file:") {
		return "", false
	}
	path, query, _ := strings.Cut(dsn, "?")
	// The driver hands the vfs option to SQLite, and its memdb VFS keeps the database in memory.
	options, _ := url.ParseQuery(query)
	if path == "" || path == ":memory:" || slices.Contains(options["vfs"], "memdb") {
		return "", false
	}
	return path, true
}

// Stage checks the backup at backupPath and, unless dryRun is set, stages it to replace the live
// database at the next start. A staged restore that already exists is replaced. Every check runs on
// a copy in the restore directory; a failure removes the copy and leaves the live file and any
// pending restore as they were. The copy is capped by the free space, after reserving what the apply
// will need for the copy of the live file. A staged file that exists stays until the new one is
// checked, so its bytes count as used. Each keep may write to the checked copy, also on a dry run.
func Stage(ctx context.Context, live, backupPath, backupID string, dryRun bool, keep ...Keep) error {
	mu.Lock()
	defer mu.Unlock()

	// SQLite keeps the -wal beside the file a link points to, and a restore reads, keeps and replaces
	// by this path. A linked directory does no harm: the -wal is then in that directory.
	if fi, err := os.Lstat(live); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return refuse("The database path is a link: set the path of the real file in the configuration, then restore")
	}

	dir := Dir(live)
	staged := filepath.Join(dir, stagedName)
	tmp := filepath.Join(dir, stagedName+".tmp")
	// A killed run leaves these; they are not free space until they are gone.
	removeUnpacked(dir)
	old, oldErr := readPending(dir)
	if old == nil && oldErr == nil {
		_ = os.Remove(staged)
	}
	kept := old != nil && old.Kept && exists(live+".pre-restore")
	free, err := freeBytes(filepath.Dir(live))
	if err != nil {
		return fmt.Errorf("read the free space: %w", err)
	}
	var reserve uint64
	if !kept {
		reserve = liveSize(live)
	}
	need := reserve + free/20
	if free <= need {
		return refuse("There is not enough free space beside the database: about %s are needed for the previous database, and %s are free", human(reserve), human(free))
	}
	budget := free - need

	dirExisted := exists(dir)
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create the restore directory: %w", err)
	}
	defer func() {
		removeUnpacked(dir)
		if !dirExisted {
			_ = os.Remove(dir) // only succeeds while empty
		}
	}()

	if err = expand(backupPath, tmp, budget); err != nil {
		return err
	}
	if err = checkFile(ctx, tmp); err != nil {
		return err
	}
	for _, k := range keep {
		if err = k(ctx, tmp); err != nil {
			return err
		}
	}
	if dryRun {
		return nil
	}
	if err = dropDeviceWaits(ctx, tmp); err != nil {
		return fmt.Errorf("remove the waits for devices from the staged copy: %w", err)
	}
	reached("staging")
	sum, err := fileSHA(tmp)
	if err != nil {
		return fmt.Errorf("hash the staged file: %w", err)
	}
	if err = os.Rename(tmp, staged); err != nil {
		return fmt.Errorf("stage the file: %w", err)
	}
	info := PendingInfo{BackupID: backupID, StagedAt: time.Now().UTC(), SHA256: sum, Kept: kept}
	if err = writeJSON(filepath.Join(dir, pendingName), info); err != nil {
		if !kept {
			_ = clearPending(dir) // the old marker would point at bytes this stage replaced
		} // else the old marker stays: it alone says that the kept copy is the original
		return fmt.Errorf("record the pending restore: %w", err)
	}
	return nil
}

// removeUnpacked removes the unpacked copy of a backup that is being checked, with what lies beside
// it: a Keep that writes to it can leave a journal, and a readable backup holds passwords.
func removeUnpacked(dir string) {
	for _, side := range []string{"", "-wal", "-shm", "-journal", ".lock"} {
		_ = os.Remove(filepath.Join(dir, stagedName+".tmp"+side))
	}
}

// Pending returns the staged restore, or nil when there is none.
func Pending(live string) (*PendingInfo, error) {
	mu.Lock()
	defer mu.Unlock()
	return readPending(Dir(live))
}

// LastResult returns what the last apply did, or nil when none has run.
func LastResult(live string) (*Result, error) {
	mu.Lock()
	defer mu.Unlock()
	var res Result
	found, err := readJSON(filepath.Join(Dir(live), resultName), &res)
	if err != nil || !found {
		return nil, err
	}
	return &res, nil
}

// Cancel removes a pending restore, an unreadable marker included. It reports whether there was one.
// It returns an error when the restore could not be removed, so a restore that is still pending is
// never reported as cancelled.
func Cancel(live string) (bool, error) {
	mu.Lock()
	defer mu.Unlock()
	dir := Dir(live)
	p, readErr := readPending(dir)
	if err := clearPending(dir); err != nil {
		return false, err
	}
	return p != nil || readErr != nil, nil
}

// ApplyPending swaps a staged restore into place. Call it before the database is opened. It reports
// whether the swap happened; a failure keeps the live file, records a failed Result and clears the
// pending restore, so the same failure is not retried at every start.
func ApplyPending(live string, logger *logging.Logger) bool {
	mu.Lock()
	defer mu.Unlock()

	dir := Dir(live)
	removeUnpacked(dir)
	p, err := readPending(dir)
	if err != nil {
		logger.Error("Restore not applied: the pending marker is unreadable", "error", err)
		recordResult(dir, Result{Status: StatusFailed, Error: "The pending restore marker could not be read"})
		_ = clearPending(dir)
		return false
	}
	if p == nil {
		return false
	}
	staged := filepath.Join(dir, stagedName)
	fail := func(msg string, cause error) bool {
		logger.Error("Restore not applied", "backup_id", p.BackupID, "reason", msg, "error", cause)
		_ = clearPending(dir) // first: it frees the staged file's space for the result below
		recordResult(dir, Result{Status: StatusFailed, BackupID: p.BackupID, Error: msg})
		return false
	}

	pre := live + ".pre-restore"
	done := func() bool {
		recordResult(dir, Result{Status: StatusApplied, BackupID: p.BackupID})
		reached("result")
		_ = os.Remove(filepath.Join(dir, pendingName))
		logger.Info("Restore applied", "backup_id", p.BackupID)
		return true
	}
	// Kept and no staged file: a killed run swapped it in and did not get to record that.
	if p.Kept && !exists(staged) {
		return done()
	}
	// From the copy on, the old database may lose its side files. A failure that keeps it must give
	// them back, but only while the live file still is that database: a -wal of the old database beside
	// any other file would be replayed into it.
	failKept := func(msg string, cause error) bool {
		if p.Kept && sameBytes(live, pre) {
			for _, side := range keptSides {
				if exists(pre+side) && !exists(live+side) {
					if copyErr := copyFile(pre+side, live+side); copyErr != nil {
						logger.Error("Restore could not put a file beside the old database back", "file", side, "error", copyErr)
					}
				}
			}
		}
		return fail(msg, cause)
	}

	sum, err := fileSHA(staged)
	if err != nil {
		return failKept("The staged file is missing; an earlier apply may have completed", err)
	}
	if sum != p.SHA256 {
		return failKept("The staged file changed after it was checked", nil)
	}
	// Nothing to replace, so the kept copy stays: a killed repeat must not put the backup over the
	// original. False, because nothing was swapped that a failed start could roll back.
	if !p.Kept && inPlace(live) {
		done()
		_ = os.Remove(staged)
		return false
	}
	if !p.Kept || !exists(pre) {
		if err := keepPreRestore(live); err != nil {
			return fail("The live database could not be copied, so nothing was replaced", err)
		}
		p.Kept = true
		if err := writeJSON(filepath.Join(dir, pendingName), p); err != nil {
			return fail("The restore could not be recorded, so nothing was replaced", err)
		}
		reached("kept")
	}
	for _, side := range staleSides {
		if err := os.Remove(live + side); err != nil && !os.IsNotExist(err) {
			return failKept("A file beside the old database could not be removed, so nothing was replaced", err)
		}
	}
	reached("sides")
	if fi, statErr := os.Stat(live); statErr == nil {
		_ = os.Chmod(staged, fi.Mode().Perm())
	}
	if err := os.Rename(staged, live); err != nil {
		return failKept("The staged file could not be moved into place", err)
	}
	reached("swapped")
	return done()
}

// Now stages the backup and applies it at once, or reports that the live file already holds it. Call
// it only while the lock from Lock is held exclusively. choice says what else decides what a keep
// makes of the backup.
func Now(ctx context.Context, live, backupPath, backupID, choice string, logger *logging.Logger,
	keep ...Keep) (already bool, err error) {
	source, err := fileSHA(backupPath)
	if err != nil {
		source = "" // Stage says what is wrong with the file
	}
	now := applied{Source: source, Given: choice}
	// Asked before anything is staged: a repeat that is killed would else leave other bytes pending, and
	// the next start would put them over the kept original.
	if already, err = repeated(live, now); already || err != nil {
		return already, err
	}
	if err = Stage(ctx, live, backupPath, backupID, false, keep...); err != nil {
		return false, err
	}
	if already, err = dropIfInPlace(live, now); already || err != nil {
		return already, err
	}
	if ApplyPending(live, logger) {
		return false, nil
	}
	if res, err := LastResult(live); err == nil && res != nil {
		return false, errors.New(res.Error)
	}
	return false, errors.New("the restore was not applied")
}

// inPlace reports whether the live file already holds the staged one and no side file could change
// what it holds.
func inPlace(live string) bool {
	return !hasSides(live) && sameBytes(live, filepath.Join(Dir(live), stagedName))
}

func hasSides(live string) bool {
	return slices.ContainsFunc(keptSides, func(side string) bool { return exists(live + side) })
}

// applied is what Now last made the live file from. A keep that encrypts gives other bytes at every
// run, so a repeated command is known by what went in, not by what would come out.
type applied struct {
	Source, Given, Live string
}

// repeated reports whether the live file still holds what this command last made it from, and forgets
// a staged restore then. So a repeated command leaves the kept copy of the first one alone, also after
// a run that was killed once it had swapped.
func repeated(live string, now applied) (bool, error) {
	mu.Lock()
	defer mu.Unlock()

	dir := Dir(live)
	record := filepath.Join(dir, appliedName)
	var last applied
	found, err := readJSON(record, &last)
	if err != nil {
		return false, fmt.Errorf("read %s, so nothing was replaced: %w", record, err)
	}
	if found && now.Source != "" && last.Source == now.Source && last.Given == now.Given && !hasSides(live) {
		if sum, err := fileSHA(live); err == nil && sum == last.Live {
			return true, clearPending(dir)
		}
	}
	return false, nil
}

// dropIfInPlace forgets the staged restore when the live file already holds it, and records what is
// about to be applied otherwise.
func dropIfInPlace(live string, now applied) (bool, error) {
	mu.Lock()
	defer mu.Unlock()

	dir := Dir(live)
	record := filepath.Join(dir, appliedName)
	if inPlace(live) {
		return true, clearPending(dir)
	}
	sum, err := fileSHA(filepath.Join(dir, stagedName))
	if err != nil {
		return false, fmt.Errorf("hash the staged file: %w", err)
	}
	now.Live = sum
	if err := writeJSON(record, now); err != nil {
		// The run ends here, so what it staged may not wait for the next start. A marker that says the
		// kept copy is the original stays, as in Stage.
		if staged, _ := readPending(dir); staged != nil && !staged.Kept {
			_ = clearPending(dir)
		}
		return false, fmt.Errorf("record what is restored, so nothing was replaced: %w", err)
	}
	return false, nil
}

// sameBytes reports whether both files can be read and hold the same bytes.
func sameBytes(a, b string) bool {
	x, errA := fileSHA(a)
	y, errB := fileSHA(b)
	return errA == nil && errB == nil && x == y
}

// Rollback puts the pre-restore copy back after the restored database could not be opened or
// migrated. It reports whether a copy was there to put back; the copy is moved into place, so it is
// used up. The cause goes to the log only.
func Rollback(live string, cause error, logger *logging.Logger) bool {
	mu.Lock()
	defer mu.Unlock()

	pre := live + ".pre-restore"
	if !exists(pre) {
		return false
	}
	dir := Dir(live)
	var backupID string
	var last Result
	if found, _ := readJSON(filepath.Join(dir, resultName), &last); found {
		backupID = last.BackupID
	}
	msg := "The restored database could not be opened or migrated; the previous database was put back"
	for _, side := range staleSides {
		_ = os.Remove(live + side)
	}
	// The copy is moved, not copied: the failed database still holds its disk, and a rename needs none.
	if err := os.Rename(pre, live); err != nil {
		logger.Error("Restore rollback failed", "error", err, "cause", cause)
		return false
	}
	for _, side := range keptSides {
		if exists(pre + side) {
			if err := os.Rename(pre+side, live+side); err != nil {
				logger.Error("Restore rollback could not put a file beside the database back", "file", side, "error", err)
			}
		}
	}
	recordResult(dir, Result{Status: StatusFailed, BackupID: backupID, Error: msg})
	logger.Error("Restored database could not be opened; the previous database was put back", "backup_id", backupID, "error", cause)
	return true
}

// The files SQLite keeps beside a database. A -wal or a -journal can hold committed or half-written
// pages of the old database, so the copy keeps them. All of them are removed before the new database
// is put in place: a leftover one would be replayed into it.
var (
	keptSides  = []string{"-wal", "-journal"}
	staleSides = []string{"-wal", "-journal", "-shm"}
)

// keepPreRestore keeps one copy of the live file, and of its -wal and -journal when it has them,
// beside it. The previous copy is removed first, so the copy needs no more room than the live file.
func keepPreRestore(live string) error {
	if !exists(live) {
		return nil
	}
	pre := live + ".pre-restore"
	for _, old := range append([]string{pre}, sideNames(pre)...) {
		if err := os.Remove(old); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	tmp := pre + ".tmp"
	if err := copyFile(live, tmp); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, pre); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	reached("copy")
	for _, side := range keptSides {
		if exists(live + side) {
			if err := copyFile(live+side, pre+side); err != nil {
				return err
			}
		}
	}
	return nil
}

// sideNames lists the kept side files of path.
func sideNames(path string) []string {
	names := make([]string, len(keptSides))
	for i, side := range keptSides {
		names[i] = path + side
	}
	return names
}

// maxUnpacked bounds the database that Unpack writes; a stored backup is at most 32 MiB.
const maxUnpacked = 1 << 30

// Unpack writes the database of the backup file at src to dst, and runs the checks of a restore on it.
func Unpack(ctx context.Context, src, dst string) error {
	if err := expand(src, dst, maxUnpacked); err != nil {
		return err
	}
	return checkFile(ctx, dst)
}

// expand writes the backup's database bytes to dst: a .gz or a .zip with one file is unpacked, any
// other name is copied as it is. It stops at budget bytes, so a small archive cannot fill the disk.
func expand(src, dst string, budget uint64) error {
	var in io.Reader
	switch strings.ToLower(filepath.Ext(src)) {
	case ".gz":
		f, err := os.Open(src)
		if err != nil {
			return fmt.Errorf("open the backup: %w", err)
		}
		defer func() { _ = f.Close() }()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return refuse("The backup is not a valid gzip file")
		}
		defer func() { _ = gz.Close() }()
		in = gz
	case ".zip":
		zr, err := zip.OpenReader(src)
		if err != nil {
			return refuse("The backup is not a valid zip file")
		}
		defer func() { _ = zr.Close() }()
		if len(zr.File) != 1 || zr.File[0].FileInfo().IsDir() {
			return refuse("A zip backup must hold exactly one file")
		}
		rc, err := zr.File[0].Open()
		if err != nil {
			return refuse("The backup is not a valid zip file")
		}
		defer func() { _ = rc.Close() }()
		in = rc
	default:
		f, err := os.Open(src)
		if err != nil {
			return fmt.Errorf("open the backup: %w", err)
		}
		defer func() { _ = f.Close() }()
		in = f
	}

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create the staged copy: %w", err)
	}
	cr := &readErrors{r: io.LimitReader(in, int64(budget)+1)} //nolint:gosec // a budget above the int64 range is not a real disk
	n, copyErr := io.Copy(out, cr)
	if cr.err != nil {
		_ = out.Close()
		return refuse("The backup file is damaged or not a valid archive")
	}
	if copyErr != nil {
		_ = out.Close()
		return fmt.Errorf("write the staged copy: %w", copyErr)
	}
	if uint64(n) > budget { //nolint:gosec // n is not negative
		_ = out.Close()
		return &CheckError{Reason: fmt.Sprintf("The backup is larger than the free space beside the database allows (about %s)", human(budget)), TooLarge: true}
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return fmt.Errorf("sync the staged copy: %w", err)
	}
	return out.Close()
}

// readErrors remembers an error from the source, so a damaged archive can be told from a full disk.
type readErrors struct {
	r   io.Reader
	err error
}

func (c *readErrors) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		c.err = err
	}
	return n, err
}

// checkFile runs the checks a restorable database passes: the SQLite header, a clean
// integrity_check, and the devices table. The file is opened read-only and immutable, so a backup
// whose header says WAL cannot make SQLite create -wal or -shm files beside it.
func checkFile(ctx context.Context, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open the staged copy: %w", err)
	}
	head := make([]byte, len(sqliteHeader))
	_, readErr := io.ReadFull(f, head)
	_ = f.Close()
	if readErr != nil || string(head) != sqliteHeader {
		return refuse("The file is not a SQLite database")
	}

	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	u := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro&immutable=1"}
	db, err := sql.Open(sqlite.DriverName, u.String())
	if err != nil {
		return fmt.Errorf("open the staged copy: %w", err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)

	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return refuse("The database is damaged and cannot be read")
	}
	var verdicts []string
	for rows.Next() {
		var v string
		if scanErr := rows.Scan(&v); scanErr != nil {
			_ = rows.Close()
			return refuse("The database is damaged and cannot be read")
		}
		verdicts = append(verdicts, v)
	}
	iterErr := rows.Err()
	_ = rows.Close()
	if iterErr != nil || len(verdicts) != 1 || verdicts[0] != "ok" {
		return refuse("The database failed its integrity check")
	}

	var n int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", requiredTable).Scan(&n); err != nil {
		return refuse("The database is damaged and cannot be read")
	}
	if n == 0 {
		return refuse("The database has no %s table, so it is not a Shelly Manager database", requiredTable)
	}
	return nil
}

// dropDeviceWaits empties the table of the devices that are waited for in the staged copy at path, so
// that a restored database never starts a send by itself (ginsys/shelly-manager#1221). A copy without
// the table, as a backup from before it, or without a row in it is not written.
func dropDeviceWaits(ctx context.Context, path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	open := func(query string) (*sql.DB, error) {
		u := url.URL{Scheme: "file", Path: abs, RawQuery: query}
		db, openErr := sql.Open(sqlite.DriverName, u.String())
		if openErr == nil {
			db.SetMaxOpenConns(1)
		}
		return db, openErr
	}

	read, err := open("mode=ro&immutable=1")
	if err != nil {
		return err
	}
	defer func() { _ = read.Close() }()
	var tables, waits int
	err = read.QueryRowContext(ctx,
		"SELECT count(*) FROM sqlite_master WHERE type IN ('table','view') AND name='device_waits'").Scan(&tables)
	if err == nil && tables > 0 {
		err = read.QueryRowContext(ctx, "SELECT count(*) FROM device_waits").Scan(&waits)
	}
	if err != nil || waits == 0 {
		return err
	}

	write, err := open("mode=rw")
	if err != nil {
		return err
	}
	defer func() { _ = write.Close() }()
	// Only the main file is renamed later. With a rollback journal the delete is in it at the commit; in
	// WAL mode a checkpoint that failed at the close would leave it in the -wal, and the wait would come
	// back. The server sets its own mode when it opens the file.
	for _, statement := range []string{"PRAGMA journal_mode=DELETE", "DELETE FROM device_waits"} {
		if _, err := write.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	// A trigger in the file can turn the delete into nothing without an error.
	if err := write.QueryRowContext(ctx, "SELECT count(*) FROM device_waits").Scan(&waits); err != nil {
		return err
	}
	if waits > 0 {
		return fmt.Errorf("the waiting devices could not be taken out of the backup")
	}
	return write.Close()
}

func liveSize(live string) uint64 {
	var total uint64
	for _, p := range append([]string{live}, sideNames(live)...) {
		if fi, err := os.Stat(p); err == nil {
			total += uint64(fi.Size()) //nolint:gosec // a file size is not negative
		}
	}
	return total
}

func copyFile(src, dst string) error {
	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, fi.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func fileSHA(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func readPending(dir string) (*PendingInfo, error) {
	var p PendingInfo
	found, err := readJSON(filepath.Join(dir, pendingName), &p)
	if err != nil || !found {
		return nil, err
	}
	return &p, nil
}

// clearPending removes the marker first, then the staged file, and reports the first failure. With
// the marker gone nothing is pending, whatever happens to the staged file.
func clearPending(dir string) error {
	var first error
	for _, name := range []string{pendingName, stagedName} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) && first == nil {
			first = err
		}
	}
	return first
}

func recordResult(dir string, res Result) {
	res.At = time.Now().UTC()
	path := filepath.Join(dir, resultName)
	if err := writeJSON(path, res); err != nil {
		_ = os.Remove(path) // an older result must not stand for this start
	}
}

func readJSON(path string, v any) (bool, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return false, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	return true, nil
}

func writeJSON(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func human(n uint64) string {
	const mib = 1024 * 1024
	if n < mib {
		return fmt.Sprintf("%d KiB", n/1024)
	}
	return fmt.Sprintf("%d MiB", n/mib)
}
