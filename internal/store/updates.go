package store

import (
	"strings"

	bolt "go.etcd.io/bbolt"
)

// The one update setting: whether the server asks GitHub once a day if a newer
// release exists. Off unless an admin turned it on: a missing, unreadable or
// odd value is off, because the check that asks someone else something is the
// one that has to be chosen.
var updatesDailyKey = []byte("updates-daily")

// newestReleaseKey holds the newest release that a verified list named, so a
// restart does not forget it, and after a space the key that verified it.
var newestReleaseKey = []byte("newest-release")

// UpdatesDaily reports whether the daily update check is on.
func (s *Store) UpdatesDaily() bool {
	on := false
	_ = s.db.View(func(tx *bolt.Tx) error {
		on = string(tx.Bucket(bucketMeta).Get(updatesDailyKey)) == "on"
		return nil
	})
	return on
}

// SetUpdatesDaily turns the daily update check on or off.
func (s *Store) SetUpdatesDaily(on bool) error {
	value := []byte("off")
	if on {
		value = []byte("on")
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketMeta).Put(updatesDailyKey, value)
	})
}

// NewestRelease is the newest release a check has found in a list signed with
// key, or "": none is known, or another key vouched for it.
func (s *Store) NewestRelease(key string) string {
	v := ""
	_ = s.db.View(func(tx *bolt.Tx) error {
		kept, by, _ := strings.Cut(string(tx.Bucket(bucketMeta).Get(newestReleaseKey)), " ")
		if by == key {
			v = kept
		}
		return nil
	})
	return v
}

// SetNewestRelease keeps the newest release a check has found, and the key that
// its list was signed with.
func (s *Store) SetNewestRelease(key, v string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketMeta).Put(newestReleaseKey, []byte(v+" "+key))
	})
}
