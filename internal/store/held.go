package store

import (
	"encoding/binary"
	"encoding/json"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// MaxHeld bounds the envelopes waiting for one partner that cannot be
// reached.
const MaxHeld = 5000

// Held is an envelope waiting on this server for a partner that could not be
// reached. Key keeps the order in which it was sent.
type Held struct {
	Key uint64
	Env proto.Envelope
}

// heldUntil is when held mail is dropped: QueueLifetime after this server took
// it, the same 30 days that mail for one of our own people waits.
func heldUntil(e proto.Envelope) int64 { return e.Time + int64(proto.QueueLifetime.Seconds()) }

// Hold keeps envelopes for a partner, behind any already waiting for it. It
// takes all of them or none. Each file they name is kept until the last
// envelope that names it has gone.
func (s *Store) Hold(domain string, envs []proto.Envelope) error {
	if domain == "" || len(envs) == 0 {
		return ErrRefused
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.Bucket(bucketHeld).CreateBucketIfNotExists([]byte(domain))
		if err != nil {
			return err
		}
		if b.Stats().KeyN+len(envs) > MaxHeld {
			return ErrRefused
		}
		for _, e := range envs {
			seq, err := b.NextSequence()
			if err != nil {
				return err
			}
			raw, err := json.Marshal(e)
			if err != nil {
				return err
			}
			var k [8]byte
			binary.BigEndian.PutUint64(k[:], seq)
			if err := b.Put(k[:], raw); err != nil {
				return err
			}
			for _, id := range e.Blobs {
				f, err := get[Blob](tx, bucketBlobs, id)
				if err != nil {
					continue
				}
				f.Held++
				if err := put(tx, bucketBlobs, id, f); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// unhold counts an envelope that no longer waits off the files it names. A
// file that nothing needs any more is deleted, and its id returned, so its
// bytes can be removed once tx is committed. A file no held envelope was
// counted on, as servers up to 0.2.0 kept them, is left to the sweep.
func unhold(tx *bolt.Tx, e proto.Envelope) []string {
	var freed []string
	for _, id := range e.Blobs {
		f, err := get[Blob](tx, bucketBlobs, id)
		if err != nil || f.Held == 0 {
			continue
		}
		f.Held--
		if f.Held == 0 && !f.Own {
			if tx.Bucket(bucketBlobs).Delete([]byte(id)) == nil {
				freed = append(freed, id)
			}
			continue
		}
		_ = put(tx, bucketBlobs, id, f)
	}
	return freed
}

// Holds reports whether mail waits for a partner.
func (s *Store) Holds(domain string) bool {
	found := false
	_ = s.db.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket(bucketHeld).Bucket([]byte(domain)); b != nil {
			k, _ := b.Cursor().First()
			found = k != nil
		}
		return nil
	})
	return found
}

// HeldSince returns when the oldest mail still waiting for a partner came,
// and false when none waits.
func (s *Store) HeldSince(domain string) (int64, bool) {
	var since int64
	found := false
	now := s.now().Unix()
	_ = s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketHeld).Bucket([]byte(domain))
		if b == nil {
			return nil
		}
		c := b.Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			var e proto.Envelope
			if len(k) == 8 && json.Unmarshal(v, &e) == nil && heldUntil(e) > now {
				since, found = e.Time, true
				return nil
			}
		}
		return nil
	})
	return since, found
}

// EachHeld calls f with each envelope waiting for a partner, oldest first,
// leaving out any whose time is over, until f returns false. f runs while the
// database is read, so it must not change it.
func (s *Store) EachHeld(domain string, f func(Held) bool) error {
	now := s.now().Unix()
	return s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketHeld).Bucket([]byte(domain))
		if b == nil {
			return nil
		}
		c := b.Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			var e proto.Envelope
			if len(k) != 8 || json.Unmarshal(v, &e) != nil || heldUntil(e) <= now {
				continue
			}
			if !f(Held{Key: binary.BigEndian.Uint64(k), Env: e}) {
				return nil
			}
		}
		return nil
	})
}

// Release deletes held envelopes that were delivered or will never go, with
// the files no other held envelope names. Only the envelopes as they were
// read go: a partner's mail dropped and held anew meanwhile starts its keys
// again, and a key read before may name a newer envelope.
func (s *Store) Release(domain string, hs ...Held) error {
	var freed []string
	err := s.db.Update(func(tx *bolt.Tx) error {
		freed = nil
		held := tx.Bucket(bucketHeld)
		b := held.Bucket([]byte(domain))
		if b == nil {
			return nil
		}
		for _, h := range hs {
			var k [8]byte
			binary.BigEndian.PutUint64(k[:], h.Key)
			var e proto.Envelope
			if v := b.Get(k[:]); v == nil || json.Unmarshal(v, &e) != nil || e.ID != h.Env.ID {
				continue
			}
			freed = append(freed, unhold(tx, e)...)
			if err := b.Delete(k[:]); err != nil {
				return err
			}
		}
		if k, _ := b.Cursor().First(); k == nil {
			return held.DeleteBucket([]byte(domain))
		}
		return nil
	})
	if err == nil {
		s.removeBlobFiles(freed)
	}
	return err
}

// HeldDomains lists the partners that mail waits for.
func (s *Store) HeldDomains() ([]string, error) {
	var out []string
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketHeld).ForEachBucket(func(k []byte) error {
			out = append(out, string(k))
			return nil
		})
	})
	return out, err
}

// DropHeld deletes everything waiting for a partner, with its files.
func (s *Store) DropHeld(domain string) error {
	var freed []string
	err := s.db.Update(func(tx *bolt.Tx) error {
		freed = dropHeld(tx, domain)
		return nil
	})
	if err == nil {
		s.removeBlobFiles(freed)
	}
	return err
}

// dropHeld removes a partner's held mail in tx, with the files nothing else
// needs, and returns their ids, to remove the bytes once tx is committed.
func dropHeld(tx *bolt.Tx, domain string) []string {
	held := tx.Bucket(bucketHeld)
	b := held.Bucket([]byte(domain))
	if b == nil {
		return nil
	}
	var freed []string
	_ = b.ForEach(func(_, v []byte) error {
		var e proto.Envelope
		if json.Unmarshal(v, &e) == nil {
			freed = append(freed, unhold(tx, e)...)
		}
		return nil
	})
	_ = held.DeleteBucket([]byte(domain))
	return freed
}

// sweepHeld deletes held mail whose time is over, and the buckets of
// partners that nothing waits for any more. A message with a file waits only
// as long as the file, so the file goes with it; the ids of files nothing
// needs any more are returned, to remove the bytes once tx is committed.
func sweepHeld(tx *bolt.Tx, now int64) ([]string, error) {
	held := tx.Bucket(bucketHeld)
	var empty [][]byte
	var freed []string
	err := held.ForEachBucket(func(domain []byte) error {
		b := held.Bucket(domain)
		var old [][]byte
		_ = b.ForEach(func(k, v []byte) error {
			var e proto.Envelope
			if json.Unmarshal(v, &e) != nil {
				old = append(old, append([]byte(nil), k...))
			} else if heldUntil(e) <= now {
				old = append(old, append([]byte(nil), k...))
				freed = append(freed, unhold(tx, e)...)
			}
			return nil
		})
		for _, k := range old {
			if err := b.Delete(k); err != nil {
				return err
			}
		}
		if k, _ := b.Cursor().First(); k == nil {
			empty = append(empty, append([]byte(nil), domain...))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, domain := range empty {
		if err := held.DeleteBucket(domain); err != nil {
			return nil, err
		}
	}
	return freed, nil
}
