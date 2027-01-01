package restore

import (
	"fmt"
	"os"
	"path/filepath"
)

// RoomToRewrite refuses where a disk is too small to rewrite the database at path, so the rewrite does
// not take the room that the running database needs. SQLite asks up to twice the size of a database for
// VACUUM, and one more size is for what encrypting adds. Its temporary copy can be on another disk.
func RoomToRewrite(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("read the size of the file: %w", err)
	}
	size := uint64(fi.Size()) //nolint:gosec // a file size is not negative
	for _, disk := range []struct {
		dir, where string
		sizes      uint64
	}{{filepath.Dir(path), "beside the database", 3}, {tempDir(), "in the temporary directory", 2}} {
		free, err := freeBytes(disk.dir)
		if err != nil {
			return fmt.Errorf("read the free space: %w", err)
		}
		// A twentieth stays free, as when the file is unpacked.
		if need := disk.sizes * size; free-free/20 < need {
			return refuse("There is not enough free space %s to rewrite this backup: about %s are needed, and %s are free. "+
				"Nothing was changed.", disk.where, human(need), human(free))
		}
	}
	return nil
}

// tempDir is where SQLite makes its temporary files, in the order that it looks.
func tempDir() string {
	for _, dir := range []string{os.Getenv("SQLITE_TMPDIR"), os.Getenv("TMPDIR"), "/var/tmp", "/usr/tmp", "/tmp"} {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			return dir
		}
	}
	return "."
}
