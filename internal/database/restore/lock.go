package restore

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// ErrLocked means another program holds the lock in a way that shuts this one out.
var ErrLocked = errors.New("the database is locked by another shelly-manager program")

// LockPath is the file that a server and the restore command lock. It lies beside the database file,
// also where live is a link to it, so that the link and the file's own path meet on one lock.
func LockPath(live string) string {
	if file, err := filepath.EvalSymlinks(live); err == nil {
		live = file
	}
	return live + ".lock"
}

// Lock locks the database for this program until release is called or the process ends. A program that
// opens the database takes it shared; the restore command takes it exclusive. It does not wait:
// ErrLocked means the other kind holds it.
func Lock(live string, exclusive bool) (release func(), err error) {
	f, err := openLock(LockPath(live), exclusive)
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	if err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB); err != nil { //nolint:gosec // a descriptor fits an int
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

// ErrReplaced means that the database file is no longer the one that was locked.
var ErrReplaced = errors.New("the database file was replaced while its lock changed: start again")

// Alone is the exclusive lock of a program that changes what every other one reads.
type Alone struct {
	f    *os.File
	live string
}

// LockAlone takes the database exclusively, as Lock does.
func LockAlone(live string) (*Alone, error) {
	f, err := openLock(LockPath(live), true)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil { //nolint:gosec // a descriptor fits an int
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, err
	}
	return &Alone{f: f, live: live}, nil
}

// Share turns the lock into the shared one, for a program that has the database open. The change is not
// one step: another program can take the database in between. Whoever still holds it makes this fail
// with ErrLocked, and one that came and went, having swapped the file, with ErrReplaced.
func (a *Alone) Share() error {
	before, err := os.Stat(a.live)
	if err != nil {
		return err
	}
	if betweenLocks != nil {
		betweenLocks()
	}
	if flockErr := syscall.Flock(int(a.f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); flockErr != nil { //nolint:gosec // a descriptor fits an int
		if errors.Is(flockErr, syscall.EWOULDBLOCK) {
			return ErrLocked
		}
		return flockErr
	}
	after, err := os.Stat(a.live)
	if err == nil && !os.SameFile(before, after) {
		err = ErrReplaced
	}
	return err
}

// Release gives the lock up.
func (a *Alone) Release() { _ = a.f.Close() }

// betweenLocks is nil outside tests, which act there as another program.
var betweenLocks func()

// openLock opens the lock file, and makes it readable for every user when it has to make it. A shared
// lock needs read access only, so a server under another user than the file's owner still gets it. The
// exclusive lock opens for writing where it may, which some network filesystems require.
func openLock(path string, exclusive bool) (*os.File, error) {
	flags := os.O_RDONLY
	if exclusive {
		flags = os.O_RDWR
	}
	_, statErr := os.Stat(path)
	f, err := os.OpenFile(path, flags|os.O_CREATE, 0o644) // #nosec G302 G304 -- beside the configured database
	if errors.Is(err, os.ErrPermission) {
		return os.Open(path) // #nosec G304
	}
	if err == nil && errors.Is(statErr, os.ErrNotExist) {
		_ = f.Chmod(0o644) // whatever the umask took away
	}
	return f, err
}
