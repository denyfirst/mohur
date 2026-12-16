package store

import (
	"encoding/json"
	"time"

	bolt "go.etcd.io/bbolt"
)

// When a connection ends here, the partner may not hear it: the notice was
// given up, or the connection ended before notices were sent again. The
// partner's keys are kept for EndedKeep, so a request it signs after can be
// answered that there is no connection. No one without the key learns
// anything from it.
const EndedKeep = 365 * 24 * time.Hour

type endedKeys struct {
	Keys  []string `json:"keys"`
	Until int64    `json:"until"`
}

// EndedKeys returns the keys of the connection that ended with domain, while
// they are kept.
func (s *Store) EndedKeys(domain string) ([]string, error) {
	now := s.now().Unix()
	var e endedKeys
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		e, err = get[endedKeys](tx, bucketEnded, domain)
		return err
	})
	if err != nil {
		return nil, err
	}
	if e.Until <= now || len(e.Keys) == 0 {
		return nil, ErrNotFound
	}
	return e.Keys, nil
}

// keepEnded keeps the keys of connection c, which ends now: its key, and a
// new one it showed that was not accepted yet.
func keepEnded(tx *bolt.Tx, c Connection, now int64) error {
	var keys []string
	for _, k := range []string{c.Key, c.NewKey} {
		if k != "" {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return put(tx, bucketEnded, c.Domain, endedKeys{Keys: keys, Until: now + int64(EndedKeep/time.Second)})
}

// dropEndedKeys forgets the keys kept past EndedKeep, and any that cannot be
// read.
func dropEndedKeys(tx *bolt.Tx, now int64) error {
	b := tx.Bucket(bucketEnded)
	var drop [][]byte
	err := b.ForEach(func(k, v []byte) error {
		var e endedKeys
		if json.Unmarshal(v, &e) != nil || e.Until <= now {
			drop = append(drop, append([]byte(nil), k...))
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, k := range drop {
		if err := b.Delete(k); err != nil {
			return err
		}
	}
	return nil
}
