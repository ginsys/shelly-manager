package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/security/secrets"
	"github.com/ginsys/shelly-manager/internal/sync"
)

var restoreCmd = &cobra.Command{
	Use:           "restore <backup file>",
	Short:         "Put a backup back into the SQLite database, with no server running",
	Args:          cobra.ExactArgs(1),
	SilenceErrors: true, // main prints the error, once
	SilenceUsage:  true,
	RunE: func(cmd *cobra.Command, args []string) error {
		without, err := cmd.Flags().GetBool(withoutPasswords)
		if err != nil {
			return err
		}
		return runRestore(cmd.OutOrStdout(), configFile, args[0], without)
	},
}

const withoutPasswords = "without-passwords"

func init() {
	restoreCmd.Flags().Bool(withoutPasswords, false,
		"restore a backup of another encryption key without its passwords, where nobody has that key")
}

// runRestore loads only the database and key settings: it must work where a server cannot start, and
// it must not open or upgrade the database (initApp leaves this command alone).
func runRestore(w io.Writer, configPath, backup string, without bool) error {
	loaded, err := config.Load(configPath)
	if err != nil {
		return err
	}
	if err = secrets.ApplyEncryptionKeys(loaded); err != nil {
		return err
	}
	if err = loaded.ValidateEncryptionKeys(); err != nil {
		return err
	}
	dbConfig := loaded.GetDatabaseConfig()
	live, ok := database.RestoreTarget(dbConfig)
	if !ok {
		return fmt.Errorf("restore needs a SQLite database in a plain file; the database provider here is %q", dbConfig.Provider)
	}
	if err = prepareDatabaseDir(live); err != nil {
		return err
	}
	// For the checks: a -wal lies beside the target of a link, and staging can remove the target. The
	// backup is read by the name given, which says how it is packed.
	source, err := filepath.EvalSymlinks(backup)
	if err != nil {
		return fmt.Errorf("cannot read the backup: %w", err)
	}
	if err = checkBackupPath(live, backup, source); err != nil {
		return err
	}
	quiet, err := logging.New(logging.Config{Level: loaded.Logging.Level, Format: loaded.Logging.Format, Output: "stderr"})
	if err != nil {
		return err
	}

	unlock, err := restore.Lock(live, true)
	if errors.Is(err, restore.ErrLocked) {
		return fmt.Errorf("another shelly-manager program is using %s: stop the server, or wait until the other command has ended", live)
	}
	if err != nil {
		return fmt.Errorf("cannot tell whether a server runs on %s: %w", live, err)
	}
	defer unlock()

	// The old key is the setting a server start takes too.
	keys := database.RestoreKeys{Server: dbConfig.Key, Without: without,
		Choose: "Set SHELLY_SECURITY_ENCRYPTION_KEY_OLD, or run again with --" + withoutPasswords + "."}
	if dbConfig.OldKey != nil {
		keys.Old = database.Secret(loaded.Security.EncryptionKeyOld)
	}
	saved, unreadable, err := keys.ReadFile(context.Background(), live, dbConfig.OldKey)
	if err != nil {
		return err
	}
	// Both given is another choice than one, so a repeat with both is refused as a first run is.
	choice := fmt.Sprintf("without=%t both=%t", without, without && dbConfig.OldKey != nil)
	if dbConfig.Key != nil {
		choice += " key=" + dbConfig.Key.ID()
	}

	_, statErr := os.Stat(live)
	staged, _ := restore.Pending(live)
	name, kept := filepath.Base(backup), live+".pre-restore"
	var need []string
	keep := func(ctx context.Context, unpacked string) (err error) {
		need, err = sync.KeepPasswordsFromFile(ctx, live, unpacked, saved)
		return err
	}
	already, err := restore.Now(context.Background(), live, backup, name, choice, quiet, keep,
		func(ctx context.Context, unpacked string) error { return keys.PrepareFile(ctx, unpacked, quiet) })
	if errors.Is(err, sync.ErrSavedUnreadable) {
		err = fmt.Errorf("the present database cannot be read, so its passwords cannot be kept. "+
			"Move %s away to restore without them", live)
	}
	if err != nil {
		return restoreFailure(live, err)
	}

	say := func(format string, args ...any) { _, _ = fmt.Fprintf(w, format+"\n", args...) }
	defer func() {
		if len(need) > 0 {
			say("These need a password:")
			for _, who := range need {
				say("  %s", who)
			}
		}
	}()
	if unreadable {
		say("The database that was there could not be read: whether it held encrypted passwords is not known.")
	}
	if already {
		say("%s already holds this backup: it was not changed.", live)
		// A run killed after the swap named nothing: a dry run names it, and stages nothing.
		if err := restore.Stage(context.Background(), live, backup, name, true, keep); err != nil {
			say("This run cannot tell whether something needs a password: %v", err)
		}
	} else {
		say("Restored %s into %s.", name, live)
	}
	if os.IsNotExist(statErr) {
		say("No database file was there before.")
	} else if exists(kept) {
		if already {
			// It may be from any earlier restore: this run did not touch it.
			say("The file %s, from an earlier restore, was left as it is.", kept)
		} else if staged != nil && staged.Kept {
			// A killed run made the copy, and it may have replaced the database since.
			say("The copy that an interrupted restore made is kept as %s%s.", kept, keptBeside(kept))
		} else {
			say("The database from before the restore is kept as %s%s.", kept, keptBeside(kept))
		}
	}
	// Also one under the same name: the name does not say that it is the same backup.
	if staged != nil {
		say("The restore of %s that was staged earlier is dropped.", staged.BackupID)
	}
	return nil
}

// prepareDatabaseDir makes the database's directory, as a server start does, so that an empty volume
// can be restored into. It refuses a path whose directory is another one once it is cleaned, as with
// ".." after a linked directory: the server opens the database behind the link, but the restore's own
// files are named with filepath.Join, which cleans.
func prepareDatabaseDir(path string) error {
	dir, _ := filepath.Split(path)
	if dir == "" {
		dir = "."
	}
	if err := os.MkdirAll(dir, 0o755); err != nil { // #nosec G301 -- the server's mode
		return fmt.Errorf("create the database directory: %w", err)
	}
	opened, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("find the database directory: %w", err)
	}
	if cleaned, err := os.Stat(filepath.Clean(dir)); err != nil || !os.SameFile(opened, cleaned) {
		return fmt.Errorf("the database path %s goes through a linked directory and '..', so its files cannot be found reliably: set the path of the real file in the configuration, then restore", path)
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// keptBeside names the side files that are there beside the kept copy.
func keptBeside(kept string) string {
	var there []string
	for _, side := range []string{"-wal", "-journal"} {
		if exists(kept + side) {
			there = append(there, kept+side)
		}
	}
	if len(there) == 0 {
		return ""
	}
	return " (with " + strings.Join(there, " and ") + ")"
}

// byHand points to the way for a database whose -wal or -journal holds changes: a restore reads one file.
const byHand = "stop the server and put it back by hand as docs/guides/export-import-system.md describes"

// checkBackupPath refuses a backup that is not there, one of the files a restore writes itself, and one
// whose changes would be left behind. source is the file that backup names once links are followed.
func checkBackupPath(live, backup, source string) error {
	fi, err := os.Stat(source)
	if err != nil {
		return fmt.Errorf("cannot read the backup: %w", err)
	}
	if other, err := os.Stat(live); err == nil && os.SameFile(fi, other) {
		return fmt.Errorf("%s is the database itself: there is nothing to restore", backup)
	}
	for _, suffix := range []string{".pre-restore", ".pre-restore-wal", ".pre-restore-journal"} {
		if other, err := os.Stat(live + suffix); err == nil && os.SameFile(fi, other) {
			return fmt.Errorf("%s is the copy a restore keeps: to go back to it, %s", live+suffix, byHand)
		}
	}
	if other, err := os.Stat(live + ".pre-restore.tmp"); err == nil && os.SameFile(fi, other) {
		return fmt.Errorf("a restore writes %s itself: copy it elsewhere first", backup)
	}
	// Staging removes its own leftovers there, so none of them can be the backup.
	if parent, err := os.Stat(filepath.Dir(source)); err == nil {
		if dir, err := os.Stat(restore.Dir(live)); err == nil && os.SameFile(parent, dir) {
			return fmt.Errorf("a restore uses the directory of %s itself: copy it elsewhere first", backup)
		}
	}
	// SQLite puts them beside the target of a link; a copy made by hand can have them beside the link.
	for _, path := range []string{backup, source} {
		for _, side := range []string{"-wal", "-journal"} {
			if other, err := os.Stat(path + side); err == nil && other.Size() > 0 {
				return fmt.Errorf("%s holds changes that a restore of %s would lose: %s", path+side, backup, byHand)
			}
		}
	}
	return nil
}

// restoreFailure says what failed, and what the failure leaves behind.
func restoreFailure(live string, cause error) error {
	if staged, err := restore.Pending(live); err == nil && staged != nil {
		cause = fmt.Errorf("%w; the restore of %s is still staged: the next server start tries to apply it", cause, staged.BackupID)
	}
	if kept := live + ".pre-restore"; exists(kept) {
		cause = fmt.Errorf("%w; if you need %s%s, copy it elsewhere before you run restore again", cause, kept, keptBeside(kept))
	}
	return cause
}
