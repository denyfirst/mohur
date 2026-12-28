package store

import (
	"encoding/json"
	"time"

	bolt "go.etcd.io/bbolt"
)

// A server owes a partner it could not reach the one notice that makes the
// partner's state agree with ours: our request, our acceptance, or that the
// connection ended. The notice is sent again until it arrives, is refused
// for good, no longer fits our state, or OwedKeep has passed.
const (
	OweConnect    = "connect"
	OweAccept     = "accept"
	OweDisconnect = "disconnect"
	OwedKeep      = 30 * 24 * time.Hour
)

// Owed is a notice owed to a partner, with the connection as it was when the
// notice was owed: a disconnect outlives the connection it ends.
type Owed struct {
	What  string     `json:"what"`
	Conn  Connection `json:"conn"`
	Since int64      `json:"since"`
}

// Owe records that we owe c's partner the notice what, in place of any other
// we owed it.
func (s *Store) Owe(c Connection, what string) error {
	now := s.now().Unix()
	return s.db.Update(func(tx *bolt.Tx) error {
		return put(tx, bucketOwed, c.Domain, Owed{What: what, Conn: c, Since: now})
	})
}

// OwedAll returns every notice owed, one per partner.
func (s *Store) OwedAll() ([]Owed, error) {
	var out []Owed
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketOwed).ForEach(func(_, v []byte) error {
			var o Owed
			if json.Unmarshal(v, &o) != nil {
				return nil // unreadable: never sent, and dropped by the next Owe
			}
			out = append(out, o)
			return nil
		})
	})
	return out, err
}

// Paid forgets the notice o, unless another was owed to that partner since.
func (s *Store) Paid(o Owed) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		cur, err := get[Owed](tx, bucketOwed, o.Conn.Domain)
		if err == ErrNotFound {
			return nil
		}
		if err != nil {
			return err
		}
		if cur.What != o.What || cur.Since != o.Since {
			return nil
		}
		return forgetOwed(tx, o.Conn.Domain)
	})
}

// forgetOwed drops what we owed a partner: something newer between us made
// it moot.
func forgetOwed(tx *bolt.Tx, domain string) error {
	return tx.Bucket(bucketOwed).Delete([]byte(domain))
}

// oweHandshakes runs when a database from before owed notices is opened, and
// when a copy is put back: whether its partners received our requests and
// acceptances, or answered since, is not known, so each is sent again. A
// partner answers a repeated one as it did the first; one that had missed it
// now agrees with us. It returns the partners asked again.
func oweHandshakes(tx *bolt.Tx, now int64) ([]string, error) {
	conns, err := allConnections(tx)
	if err != nil {
		return nil, err
	}
	var asked []string
	for _, c := range conns {
		what := OweConnect
		switch c.State {
		case Outgoing:
			asked = append(asked, c.Domain)
		case Connected:
			what = OweAccept
		default:
			continue
		}
		if err := put(tx, bucketOwed, c.Domain, Owed{What: what, Conn: c, Since: now}); err != nil {
			return nil, err
		}
	}
	return asked, nil
}
