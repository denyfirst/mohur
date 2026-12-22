package store

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/net/publicsuffix"
)

// Incoming requests come from organizations no one here chose, so what one
// owner of domains can hold of them is bounded: one waiting request per
// owner and MaxIncoming in all, each kept IncomingKeep; and an owner whose
// request an admin declined cannot ask again for DeclinedKeep.
const (
	MaxIncoming  = 200
	IncomingKeep = 30 * 24 * time.Hour
	DeclinedKeep = 30 * 24 * time.Hour
)

// ErrTooMany refuses a request because its owner already has one waiting or
// too many requests wait.
var ErrTooMany = errors.New("too many requests waiting")

// Owner is the domain a domain is registered under, by the public suffix
// list's ICANN rules: a1.evil.com and a2.evil.com are both evil.com's. Names
// under a suffix from the list's private section, such as those of the DNS
// provider duckdns.org, are that suffix's: anyone can make them for free,
// with TXT records of their own.
func Owner(domain string) string {
	d := strings.TrimSuffix(strings.ToLower(domain), ".")
	s, icann := publicsuffix.PublicSuffix(d)
	for !icann {
		i := strings.IndexByte(s, '.')
		if i < 0 {
			break
		}
		s, icann = publicsuffix.PublicSuffix(s[i+1:])
	}
	rest, ok := strings.CutSuffix(d, "."+s)
	if !ok || rest == "" {
		return d
	}
	return rest[strings.LastIndexByte(rest, '.')+1:] + "." + s
}

// Decline refuses a waiting request, and its owner cannot ask again for
// DeclinedKeep unless our admin connects to one of its domains first. What
// is no waiting request by now, as after another admin accepted it, stays
// (ErrStale). It returns the request as it was.
func (s *Store) Decline(domain string) (Connection, error) {
	var c Connection
	now := s.now()
	err := s.db.Update(func(tx *bolt.Tx) error {
		var err error
		if c, err = get[Connection](tx, bucketConnections, domain); err != nil {
			return err
		}
		if c.State != Incoming {
			return ErrStale
		}
		if err := put(tx, bucketDeclined, Owner(domain), now.Add(DeclinedKeep).Unix()); err != nil {
			return err
		}
		return tx.Bucket(bucketConnections).Delete([]byte(domain))
	})
	return c, err
}

// Declined reports until when owner's requests are refused, or 0.
func (s *Store) Declined(owner string) int64 {
	var until int64
	_ = s.db.View(func(tx *bolt.Tx) error {
		until = declinedUntil(tx, owner, s.now().Unix())
		return nil
	})
	return until
}

func declinedUntil(tx *bolt.Tx, owner string, now int64) int64 {
	until, err := get[int64](tx, bucketDeclined, owner)
	if err != nil || until <= now {
		return 0
	}
	return until
}

// expiredRequest reports whether c is a request unanswered for too long.
func expiredRequest(c Connection, now int64) bool {
	return c.State == Incoming && c.Created+int64(IncomingKeep/time.Second) <= now
}

// dropOldRequests drops the requests unanswered for IncomingKeep.
func dropOldRequests(tx *bolt.Tx, now int64) error {
	b := tx.Bucket(bucketConnections)
	var old [][]byte
	_ = b.ForEach(func(k, v []byte) error {
		var c Connection
		if json.Unmarshal(v, &c) == nil && expiredRequest(c, now) {
			old = append(old, append([]byte(nil), k...))
		}
		return nil
	})
	for _, k := range old {
		if err := b.Delete(k); err != nil {
			return err
		}
	}
	return nil
}

// dropEndedDeclines drops the declines that no longer refuse anything.
func dropEndedDeclines(tx *bolt.Tx, now int64) error {
	b := tx.Bucket(bucketDeclined)
	var old [][]byte
	_ = b.ForEach(func(k, v []byte) error {
		var until int64
		if json.Unmarshal(v, &until) != nil || until <= now {
			old = append(old, append([]byte(nil), k...))
		}
		return nil
	})
	for _, k := range old {
		if err := b.Delete(k); err != nil {
			return err
		}
	}
	return nil
}

// roomFor refuses a new request from owner while it is declined, while
// another of its requests waits, or while MaxIncoming wait.
func roomFor(tx *bolt.Tx, owner string, now int64) error {
	if declinedUntil(tx, owner, now) != 0 {
		return ErrRefused
	}
	n, mine := 0, 0
	_ = tx.Bucket(bucketConnections).ForEach(func(_, v []byte) error {
		var c Connection
		if json.Unmarshal(v, &c) == nil && c.State == Incoming {
			n++
			if Owner(c.Domain) == owner {
				mine++
			}
		}
		return nil
	})
	if mine > 0 || n >= MaxIncoming {
		return ErrTooMany
	}
	return nil
}
