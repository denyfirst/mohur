//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || windows)

package store

import (
	"errors"
	"os"
)

// lockDatabase refuses: there is no lock Mohur knows how to take here.
func lockDatabase(*os.Root, string) (func(), error) {
	return nil, errors.New("restore runs on Linux, BSD, macOS and Windows")
}
