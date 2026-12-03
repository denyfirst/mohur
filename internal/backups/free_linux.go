//go:build linux

package backups

import "syscall"

// freeSpace is the room left on the disk that holds dir for an unprivileged
// writer.
func freeSpace(dir string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil || st.Bsize <= 0 {
		return 0, false
	}
	return st.Bavail * uint64(st.Bsize), true // #nosec G115 -- Bsize is positive
}
