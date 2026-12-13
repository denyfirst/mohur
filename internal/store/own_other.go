//go:build !linux

package store

import "os"

// ownLike does nothing where Mohur's server is not installed as a service.
func ownLike(*os.Root, string) error { return nil }
