package store

import (
	"errors"
	"os"
	"path/filepath"
	"sort"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// ErrLeft means a user name belonged to someone who left. It is never given
// to anyone else, so no colleague or partner can take a new person for them.
var ErrLeft = errors.New("the user name belonged to someone who left")

// Departure records a person who left after they had a device, and so a
// certificate others may have seen. It is kept for good.
type Departure struct {
	Username string `json:"username"`
	// Name is the name others knew them by: their certificate's.
	Name string `json:"name"`
	Left int64  `json:"left"`
	// By is the admin who removed them.
	By string `json:"by"`
	// Partners are the partners who could write with them when they left,
	// the only ones told.
	Partners []string `json:"partners,omitempty"`
	// Device and AuthKey are the device they last had, so that it alone can
	// be told it was removed.
	Device  uint32 `json:"device,omitempty"`
	AuthKey string `json:"authKey,omitempty"`
	// Erase is whether, as the organization chose when they left, their app
	// deletes what it holds. A later choice does not change it.
	Erase bool `json:"erase,omitempty"`
}

// Remove takes a person out of the organization: their device, invites,
// queued messages, files waiting for them and their place on partners'
// chosen lists. Someone who ever had a device is recorded as a Departure,
// which it returns; someone only invited leaves no trace, and their user name
// is free again. Files they sent before are still delivered.
func (s *Store) Remove(username, by string) (Departure, bool, error) {
	var d Departure
	left := false
	var files []string
	err := s.db.Update(func(tx *bolt.Tx) error {
		p, err := get[Person](tx, bucketPeople, username)
		if err != nil {
			return err
		}
		if p.NextDevice > 1 {
			d = Departure{Username: username, Name: p.Name, Left: s.now().Unix(), By: by, Partners: []string{}, Erase: retentionIn(tx).EraseOnRemoval}
			if p.Device != nil {
				d.Name, d.Device, d.AuthKey = p.Device.Cert.Name, p.Device.ID, p.Device.Cert.AuthKey
			}
			err := tx.Bucket(bucketConnections).ForEach(func(_, v []byte) error {
				var c Connection
				if err := jsonUnmarshal(v, &c); err != nil {
					return err
				}
				if c.Allows(username) && (c.State == Connected || c.State == KeyChanged) {
					d.Partners = append(d.Partners, c.Domain)
				}
				return nil
			})
			if err != nil {
				return err
			}
			sort.Strings(d.Partners)
			if err := put(tx, bucketLeft, username, d); err != nil {
				return err
			}
			left = true
		}
		if err := dropInvites(tx, username); err != nil {
			return err
		}
		if q := tx.Bucket(bucketQueue); q.Bucket([]byte(username)) != nil {
			if err := q.DeleteBucket([]byte(username)); err != nil {
				return err
			}
		}
		if err := forgetAccess(tx, username); err != nil {
			return err
		}
		if o, err := get[Org](tx, bucketMeta, "org"); err == nil {
			if files, err = dropFilesFor(tx, username+"@"+o.Domain); err != nil {
				return err
			}
		}
		return tx.Bucket(bucketPeople).Delete([]byte(username))
	})
	if err != nil {
		return Departure{}, false, err
	}
	for _, id := range files {
		_ = os.Remove(filepath.Join(s.blobDir, id))
	}
	return d, left, nil
}

// dropFilesFor forgets the files waiting for an address and returns their
// names, to be removed once the change is written.
func dropFilesFor(tx *bolt.Tx, address string) ([]string, error) {
	b := tx.Bucket(bucketBlobs)
	var drop []string
	err := b.ForEach(func(k, v []byte) error {
		var f Blob
		if jsonUnmarshal(v, &f) == nil && f.To == address && proto.ID(string(k)) {
			drop = append(drop, string(k))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, id := range drop {
		if err := b.Delete([]byte(id)); err != nil {
			return nil, err
		}
	}
	return drop, nil
}

// Departure returns the record of a person who left.
func (s *Store) Departure(username string) (Departure, error) {
	var d Departure
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		d, err = get[Departure](tx, bucketLeft, username)
		return err
	})
	return d, err
}

// Departures returns everyone who left, the most recent first.
func (s *Store) Departures() ([]Departure, error) {
	var out []Departure
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketLeft).ForEach(func(_, v []byte) error {
			var d Departure
			if err := jsonUnmarshal(v, &d); err != nil {
				return err
			}
			out = append(out, d)
			return nil
		})
	})
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Left != out[j].Left {
			return out[i].Left > out[j].Left
		}
		return out[i].Username < out[j].Username
	})
	return out, err
}
