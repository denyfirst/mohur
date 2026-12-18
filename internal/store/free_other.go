//go:build !linux

package store

// FreeSpace is not known where Mohur's server is not installed.
func FreeSpace(string) (uint64, bool) { return 0, false }
