package store

import (
	"encoding/json"
	"slices"

	bolt "go.etcd.io/bbolt"
)

// Retention is what an organization chose to keep: how long its people's
// apps keep messages, and whether the app of someone removed deletes their
// conversations. The zero value keeps everything, as Mohur did before.
type Retention struct {
	// Days is how long apps keep a message after it arrived or was written;
	// 0 is no limit.
	Days int `json:"days"`
	// EraseOnRemoval makes a removed person's app delete their conversations
	// the next time it connects.
	EraseOnRemoval bool `json:"eraseOnRemoval"`
}

// RetentionDays are the choices for Days, the longest first.
var RetentionDays = []int{0, 365, 180, 90, 30, 7}

// Valid reports whether Days is one of the choices.
func (r Retention) Valid() bool { return slices.Contains(RetentionDays, r.Days) }

var retentionKey = []byte("retention")

// Retention returns the organization's choice. A missing, unreadable or odd
// value keeps everything, so nothing is ever deleted by surprise.
func (s *Store) Retention() Retention {
	var r Retention
	_ = s.db.View(func(tx *bolt.Tx) error {
		r = retentionIn(tx)
		return nil
	})
	return r
}

// retentionIn reads the choice within a transaction, as Retention does.
func retentionIn(tx *bolt.Tx) Retention {
	var r Retention
	if v := tx.Bucket(bucketMeta).Get(retentionKey); v == nil || json.Unmarshal(v, &r) != nil || !r.Valid() {
		return Retention{}
	}
	return r
}

// SetRetention records the organization's choice, and reports whether it
// changed. was is the choice the admin saw: when another holds by now,
// nothing changes (ErrStale), so a shorter time, which deletes messages for
// good, is never set over a choice that the admin did not see.
func (s *Store) SetRetention(was, r Retention) (bool, error) {
	if !r.Valid() {
		return false, ErrRefused
	}
	b, err := json.Marshal(r)
	if err != nil {
		return false, err
	}
	changed := false
	err = s.db.Update(func(tx *bolt.Tx) error {
		switch retentionIn(tx) {
		case r:
			return nil
		case was:
			changed = true
			return tx.Bucket(bucketMeta).Put(retentionKey, b)
		default:
			return ErrStale
		}
	})
	return changed && err == nil, err
}
