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
)

var restoreCmd = &cobra.Command{
	Use:           "restore <backup file>",
	Short:         "Put a backup back into the SQLite database, with no server running",
	Args:          cobra.ExactArgs(1),
	SilenceErrors: true, // main prints the error, once
	SilenceUsage:  true,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runRestore(cmd.OutOrStdout(), configFile, args[0])
	},
}

// runRestore loads only the database settings: it must work where a server cannot start, and it must
// not open or upgrade the database (initApp leaves this command alone).
func runRestore(w io.Writer, configPath, backup string) error {
	loaded, err := config.Load(configPath)
	if err != nil {
		return err
	}
	dbConfig := loaded.GetDatabaseConfig()
	path, ok := database.RestoreTarget(dbConfig)
	if !ok {
		return fmt.Errorf("restore needs a SQLite database in a plain file; the database provider here is %q", dbConfig.Provider)
	}
	live, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if err = checkBackupPath(live, backup); err != nil {
		return err
	}
	quiet, err := logging.New(logging.Config{Level: loaded.Logging.Level, Format: loaded.Logging.Format, Output: "stderr"})
	if err != nil {
		return err
	}

	unlock, err := restore.Lock(live, true)
	if errors.Is(err, restore.ErrLocked) {
		return fmt.Errorf("a shelly-manager server or command has %s open: stop it first", live)
	}
	if err != nil {
		return fmt.Errorf("cannot tell whether a server runs on %s: %w", live, err)
	}
	defer unlock()

	_, statErr := os.Stat(live)
	staged, _ := restore.Pending(live)
	name, kept := filepath.Base(backup), live+".pre-restore"
	already, err := restore.Now(context.Background(), live, backup, name, quiet)
	if err != nil {
		return restoreFailure(live, err)
	}

	say := func(format string, args ...any) { _, _ = fmt.Fprintf(w, format+"\n", args...) }
	if already {
		say("%s already holds this backup: nothing to do.", live)
	} else {
		say("Restored %s into %s.", name, live)
	}
	if os.IsNotExist(statErr) {
		say("No database file was there before.")
	} else if _, err := os.Stat(kept); err == nil {
		if already {
			// It may be from any earlier restore: this run did not touch it.
			say("The file %s, from an earlier restore, was left as it is.", kept)
		} else {
			say("The database from before the restore is kept as %s%s.", kept, keptBeside(kept))
		}
	}
	// An earlier run of this command under the same name is not news; another staged restore is.
	if staged != nil && staged.BackupID != name {
		say("The restore of %s that was staged earlier is dropped.", staged.BackupID)
	}
	return nil
}

// keptBeside names the side files that are there beside the kept copy.
func keptBeside(kept string) string {
	var there []string
	for _, side := range []string{"-wal", "-journal"} {
		if _, err := os.Stat(kept + side); err == nil {
			there = append(there, kept+side)
		}
	}
	if len(there) == 0 {
		return ""
	}
	return " (with " + strings.Join(there, " and ") + ")"
}

// checkBackupPath refuses a backup that is not there, and one of the files a restore writes itself.
func checkBackupPath(live, backup string) error {
	fi, err := os.Stat(backup)
	if err != nil {
		return fmt.Errorf("cannot read the backup: %w", err)
	}
	for _, suffix := range []string{"", ".pre-restore", ".pre-restore-wal", ".pre-restore-journal"} {
		if other, err := os.Stat(live + suffix); err == nil && os.SameFile(fi, other) {
			return fmt.Errorf("a restore replaces %s itself: copy it elsewhere first, with its -wal and -journal files", live+suffix)
		}
	}
	return nil
}

// restoreFailure says what failed, and what the failure leaves behind.
func restoreFailure(live string, cause error) error {
	if staged, err := restore.Pending(live); err == nil && staged != nil {
		cause = fmt.Errorf("%w; the restore of %s that was staged earlier still applies at the next server start", cause, staged.BackupID)
	}
	if _, err := os.Stat(live + ".pre-restore"); err == nil {
		cause = fmt.Errorf("%w; if you need %s.pre-restore, copy it elsewhere before you run restore again", cause, live)
	}
	return cause
}
