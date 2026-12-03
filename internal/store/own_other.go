//go:build !linux

package store

// ownLike does nothing where Mohur's server is not installed as a service.
func ownLike(_, _ string) error { return nil }
