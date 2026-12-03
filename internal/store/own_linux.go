//go:build linux

package store

import (
	"os"
	"syscall"
)

// ownLike gives path the owner and group of dir: a database root puts back
// belongs to the account the server runs as, which owns its data directory.
func ownLike(path, dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	return os.Chown(path, int(st.Uid), int(st.Gid))
}
