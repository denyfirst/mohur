package store

import (
	"encoding/json"
	"errors"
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
	// Devices are the devices they had when they left, so that each of them,
	// and nothing else, can be told it was removed.
	Devices []GoneDevice `json:"devices,omitempty"`
	// Erase is whether, as the organization chose when they left, their app
	// deletes what it holds. A later choice does not change it.
	Erase bool `json:"erase,omitempty"`
}

// GoneDevice is a device that was removed: its number and the public key it
// signs in with, by which it alone can learn so.
type GoneDevice struct {
	ID      uint32 `json:"id"`
	AuthKey string `json:"authKey"`
	// Removed is when the device was taken from its person, who kept their
	// account then; zero for a device removed with its person. Such a device
	// deletes what it holds, whatever the organization chose for people who
	// leave.
	Removed int64 `json:"removed,omitempty"`
	// By is the other device of the person that removed this one; zero when
	// the admin did, or the device itself. A stolen device can do it too, so
	// the removed one hides what it holds for a while before it deletes it.
	By uint32 `json:"by,omitempty"`
	// Label and ByLabel are the names the two had, for the admin and for the
	// removed one. They are kept only with By, and go when the person leaves.
	Label   string `json:"label,omitempty"`
	ByLabel string `json:"byLabel,omitempty"`
}

// UnmarshalJSON also reads a departure recorded before several devices, which
// kept its one device as "device" and "authKey".
func (d *Departure) UnmarshalJSON(b []byte) error {
	type plain Departure
	var v struct {
		plain
		Device  uint32 `json:"device"`
		AuthKey string `json:"authKey"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*d = Departure(v.plain)
	if v.AuthKey != "" && len(d.Devices) == 0 {
		d.Devices = []GoneDevice{{ID: v.Device, AuthKey: v.AuthKey}}
	}
	return nil
}

// GoneDevice returns the departed device with this number, or nil.
func (d *Departure) GoneDevice(id uint32) *GoneDevice {
	for i := range d.Devices {
		if d.Devices[i].ID == id {
			return &d.Devices[i]
		}
	}
	return nil
}

// Remove takes a person out of the organization: their devices, invites,
// queued messages, files waiting for them and their place on partners'
// chosen lists. Someone who ever had a device is recorded as a Departure,
// which it returns; someone only invited leaves no trace, and their user name
// is free again. Files they sent before are still delivered. erase is what the
// admin was told becomes of the person's conversations; when the
// organization's choice is another by now, no one is removed (ErrStale).
func (s *Store) Remove(username, by string, erase bool) (Departure, bool, error) {
	return s.remove(username, by, func(tx *bolt.Tx, p Person) error {
		if p.NextDevice > 1 && retentionIn(tx).EraseOnRemoval != erase {
			return ErrStale
		}
		return nil
	})
}

// WithdrawInvite takes back the invite of someone who never had a device,
// which leaves no trace and frees their user name. Someone who joined
// meanwhile is not removed: ErrJoined.
func (s *Store) WithdrawInvite(username string) error {
	_, _, err := s.remove(username, "", func(_ *bolt.Tx, p Person) error {
		if p.NextDevice > 1 {
			return ErrJoined
		}
		return nil
	})
	return err
}

// remove takes a person out unless may refuses.
func (s *Store) remove(username, by string, may func(*bolt.Tx, Person) error) (Departure, bool, error) {
	var d Departure
	left := false
	var files []string
	err := s.db.Update(func(tx *bolt.Tx) error {
		p, err := get[Person](tx, bucketPeople, username)
		if err != nil {
			return err
		}
		if err := may(tx, p); err != nil {
			return err
		}
		if p.NextDevice > 1 {
			if d, err = departureOf(tx, p, by, s.now().Unix()); err != nil {
				return err
			}
			if err := put(tx, bucketLeft, username, d); err != nil {
				return err
			}
			left = true
		}
		files, err = dropPerson(tx, username)
		return err
	})
	if err != nil {
		return Departure{}, false, err
	}
	if left {
		s.departed.Add(1)
	}
	for _, id := range files {
		_ = s.blobs.Remove(id)
	}
	return d, left, nil
}

// departureOf records a person who had a device as leaving now: by whom,
// the partners who could write with them, and each of their devices.
func departureOf(tx *bolt.Tx, p Person, by string, now int64) (Departure, error) {
	d := Departure{Username: p.Username, Name: p.Name, Left: now, By: by, Partners: []string{}, Erase: retentionIn(tx).EraseOnRemoval}
	// Devices removed before stay told; others know them by the name on
	// their newest certificate.
	for _, g := range p.Removed {
		g.Label, g.ByLabel = "", ""
		d.Devices = append(d.Devices, g)
	}
	for _, x := range p.Devices {
		d.Name = x.Cert.Name
		d.Devices = append(d.Devices, GoneDevice{ID: x.ID, AuthKey: x.Cert.AuthKey})
	}
	err := tx.Bucket(bucketConnections).ForEach(func(_, v []byte) error {
		var c Connection
		if err := jsonUnmarshal(v, &c); err != nil {
			return err
		}
		if c.Allows(p.Username) && (c.State == Connected || c.State == KeyChanged) {
			d.Partners = append(d.Partners, c.Domain)
		}
		return nil
	})
	sort.Strings(d.Partners)
	return d, err
}

// dropPerson takes a person out in tx: their record, invites, link codes,
// waiting mail and place on partners' chosen lists, and the files waiting
// for them, whose names it returns, to remove the bytes once tx is written.
func dropPerson(tx *bolt.Tx, username string) ([]string, error) {
	if err := dropInvites(tx, username); err != nil {
		return nil, err
	}
	if err := dropLinks(tx, func(l Link) bool { return l.Username == username }); err != nil {
		return nil, err
	}
	if q := tx.Bucket(bucketQueue); q.Bucket([]byte(username)) != nil {
		if err := q.DeleteBucket([]byte(username)); err != nil {
			return nil, err
		}
	}
	if err := forgetAccess(tx, username); err != nil {
		return nil, err
	}
	var files []string
	if o, err := get[Org](tx, bucketMeta, "org"); err == nil {
		if files, err = dropFilesFor(tx, username+"@"+o.Domain); err != nil {
			return nil, err
		}
	}
	return files, tx.Bucket(bucketPeople).Delete([]byte(username))
}

// dropFilesFor forgets the files waiting for an address and returns their
// names, to be removed once the change is written. A file its sender also
// sent to their own other devices stays for them.
func dropFilesFor(tx *bolt.Tx, address string) ([]string, error) {
	b := tx.Bucket(bucketBlobs)
	var drop []string
	err := b.ForEach(func(k, v []byte) error {
		var f Blob
		if jsonUnmarshal(v, &f) == nil && f.To == address && !f.Own && proto.ID(string(k)) {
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

// DeparturesRecorded moves on each time a departure is recorded while this
// Store is open, so a list built from Departures can tell that it is old.
// Restore, the only other way departures change, runs with mohurd stopped.
func (s *Store) DeparturesRecorded() uint64 { return s.departed.Load() }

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
