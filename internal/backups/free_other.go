//go:build !linux

package backups

// freeSpace is not known where Mohur's server is not installed.
func freeSpace(string) (uint64, bool) { return 0, false }
