//go:build linux

package store

import (
	"os"
	"syscall"
)

// ownLike gives the file name in root the owner and group of root itself: a
// database root puts back belongs to the account the server runs as, which
// owns its data directory. A link in name's place is changed, not followed.
func ownLike(root *os.Root, name string) error {
	info, err := root.Stat(".")
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	return root.Lchown(name, int(st.Uid), int(st.Gid))
}
