//go:build windows

package store

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// lockDatabase looks for the lock bbolt takes on its database while mohurd
// runs, on the same byte range, and returns ErrRunning while mohurd has it.
// It cannot hold the lock, as it does elsewhere: Windows does not replace a
// file that is open. Mohur runs as a server only on Linux.
func lockDatabase(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0) // #nosec G304 -- the database in the data directory
	if errors.Is(err, os.ErrNotExist) {
		return func() {}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := windows.Handle(f.Fd())
	last := &windows.Overlapped{Offset: ^uint32(0), OffsetHigh: ^uint32(0)}
	err = windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, last)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return nil, ErrRunning
	}
	if err != nil {
		return nil, err
	}
	_ = windows.UnlockFileEx(h, 0, 1, 0, last)
	return func() {}, nil
}
