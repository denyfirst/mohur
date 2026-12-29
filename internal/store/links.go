package store

import (
	"errors"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// LinkLifetime is how long a link code works, the approval included. A device
// approved in that time may take its certificate whenever it comes back.
const LinkLifetime = 10 * time.Minute

// Link is a person's way of adding a device: a one-time code that one of
// their devices shows, the keys the new device sends with it, and the
// approval. It is stored under the code's hash. A person has at most one
// link not yet approved; a new code replaces it.
type Link struct {
	Username string `json:"username"`
	// By is the device that showed the code. Only it sees what the new
	// device sent, and only it approves.
	By uint32 `json:"by"`
	// ID is what the approval signs besides the new device's keys, so it
	// counts for this link alone.
	ID string `json:"id"`
	// Expires is when a link not approved by then is over.
	Expires int64 `json:"expires"`
	// Asked is what the new device sent with the code; nil until then. The
	// code is spent then: no other keys are taken with it.
	Asked *Join `json:"asked,omitempty"`
	// Device is the number the new device got when it was approved; zero
	// until then. The link stays until that device first signs in, so it
	// holds its certificate, or is removed.
	Device uint32 `json:"device,omitempty"`
}

// over reports whether the link's time ran out. An approved one has no end:
// the person added that device, and it counts as theirs, so it must not hear
// that it was not added (C19).
func (l Link) over(now int64) bool { return l.Device == 0 && l.Expires <= now }

// ErrIsLink and ErrIsInvite mean that a code works, but not here: it adds a
// device, or it is an invite. Neither spends the code.
var (
	ErrIsLink   = errors.New("the code adds a device and is no invite")
	ErrIsInvite = errors.New("the code is an invite and adds no device")
)

// isLink reports whether k is the key of a link code a new device could
// still use.
func isLink(tx *bolt.Tx, k string, now int64) bool {
	l, err := get[Link](tx, bucketLinks, k)
	return err == nil && l.Asked == nil && !l.over(now)
}

// ErrMostDevices means a person has proto.MaxDevices, the most one can have.
var ErrMostDevices = errors.New("the person has the most devices one can have")

// NewLink makes a one-time code with which a person adds a device, shown on
// their device by. A code of theirs not yet approved stops working. It is
// refused when by is not a device of the active person (ErrRefused), when they
// have proto.MaxDevices (ErrMostDevices), and when no computer could be added
// with it: they used every number (ErrNoNumbers, F31) or added too many in the
// last day (ErrManyAdded).
func (s *Store) NewLink(username string, by uint32) (string, Link, error) {
	code := RandomCode(15)
	l := Link{Username: username, By: by, ID: RandomCode(16), Expires: s.now().Add(LinkLifetime).Unix()}
	err := s.db.Update(func(tx *bolt.Tx) error {
		p, err := get[Person](tx, bucketPeople, username)
		switch {
		case err != nil:
			return refusedIfMissing(err)
		case p.State != Active || p.Device(by) == nil:
			return ErrRefused
		case len(p.Devices) >= proto.MaxDevices:
			return ErrMostDevices
		}
		if err := p.mayAdd(s.now().Unix()); err != nil {
			return err
		}
		if err := dropLinks(tx, func(x Link) bool { return x.Username == username && x.Device == 0 }); err != nil {
			return err
		}
		return put(tx, bucketLinks, inviteKey(code), l)
	})
	return code, l, err
}

// AskLink spends a link code for a new device: what it sends waits for the
// approval of the device that showed the code. The code is taken once, while
// it works, and only while the person could add a device with these keys. A
// device that asks again with the same keys, after an answer was lost, hears
// the same and changes nothing, also once it was approved. An invite that
// works is told apart (ErrIsInvite).
func (s *Store) AskLink(code string, j Join) (Link, error) {
	now := s.now().Unix()
	var l Link
	err := s.db.Update(func(tx *bolt.Tx) error {
		k := inviteKey(code)
		var err error
		l, err = get[Link](tx, bucketLinks, k)
		if errors.Is(err, ErrNotFound) && isInvite(tx, k, now) {
			return ErrIsInvite
		}
		if err != nil || l.over(now) {
			return ErrRefused
		}
		if l.Asked != nil && (l.Asked.AuthKey != j.AuthKey || l.Asked.IdentityKey != j.IdentityKey) {
			return ErrRefused
		}
		p, err := get[Person](tx, bucketPeople, l.Username)
		if err != nil {
			return refusedIfMissing(err)
		}
		if l.Asked != nil {
			if l.Device != 0 && (p.State != Active || p.Device(l.Device) == nil) {
				return ErrRefused
			}
			return nil
		}
		if !canAdd(p, l.By, j) {
			return ErrRefused
		}
		j.Code = ""
		l.Asked = &j
		return put(tx, bucketLinks, k, l)
	})
	return l, err
}

// WaitingLink returns the link a person's device showed that is not yet
// approved and still works, or ErrNotFound.
func (s *Store) WaitingLink(username string, by uint32) (Link, error) {
	now := s.now().Unix()
	var l Link
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		_, l, err = findLink(tx, func(x Link) bool {
			return x.Username == username && x.By == by && x.Device == 0 && x.Expires > now
		})
		return err
	})
	return l, err
}

// ApproveLink certifies the device that asked with a person's link, once
// their device by approved it: the link with this id, still working and not
// yet approved. The link then waits for the new device to take its
// certificate.
func (s *Store) ApproveLink(username string, by uint32, id string, sign func(*proto.DeviceCert)) (Device, error) {
	now := s.now()
	o, _, err := s.Org()
	if err != nil {
		return Device{}, err
	}
	var d Device
	err = s.db.Update(func(tx *bolt.Tx) error {
		k, l, err := findLink(tx, func(x Link) bool { return x.Username == username && x.By == by && x.ID == id })
		if err != nil || l.Expires <= now.Unix() || l.Asked == nil || l.Device != 0 {
			return ErrRefused
		}
		if d, err = addDevice(tx, o.Domain, username, by, *l.Asked, now, sign); err != nil {
			return err
		}
		// What is kept is what the new device shows when it asks for its
		// certificate; its one-time prekeys are with the device now.
		l.Asked.PreKeys = nil
		l.Device = d.ID
		return put(tx, bucketLinks, string(k), l)
	})
	return d, err
}

// CancelLink drops the link a person's device showed, unless it was approved.
func (s *Store) CancelLink(username string, by uint32) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return dropLinks(tx, func(l Link) bool { return l.Username == username && l.By == by && l.Device == 0 })
	})
}

// LinkResult tells the device that asked with a link code, by the sign-in
// key it sent, what became of it: the certificate once approved, a zero one
// while it waits, and ErrRefused when the code does not work, was cancelled,
// was taken by other keys, or the device was removed or signed in since.
func (s *Store) LinkResult(code, authKey string) (proto.DeviceCert, error) {
	now := s.now().Unix()
	var cert proto.DeviceCert
	err := s.db.View(func(tx *bolt.Tx) error {
		l, err := get[Link](tx, bucketLinks, inviteKey(code))
		if err != nil || l.over(now) || l.Asked == nil || l.Asked.AuthKey != authKey {
			return ErrRefused
		}
		if l.Device == 0 {
			return nil
		}
		p, err := get[Person](tx, bucketPeople, l.Username)
		if err != nil {
			return refusedIfMissing(err)
		}
		d := p.Device(l.Device)
		if p.State != Active || d == nil {
			return ErrRefused
		}
		cert = d.Cert
		return nil
	})
	return cert, err
}

// findLink returns the first link that matches, with its key.
func findLink(tx *bolt.Tx, match func(Link) bool) ([]byte, Link, error) {
	var key []byte
	var found Link
	err := tx.Bucket(bucketLinks).ForEach(func(k, v []byte) error {
		var l Link
		if key == nil && jsonUnmarshal(v, &l) == nil && match(l) {
			key, found = append([]byte(nil), k...), l
		}
		return nil
	})
	if err == nil && key == nil {
		err = ErrNotFound
	}
	return key, found, err
}

// dropLinks deletes the links that match, and any that cannot be read.
func dropLinks(tx *bolt.Tx, match func(Link) bool) error {
	b := tx.Bucket(bucketLinks)
	var drop [][]byte
	err := b.ForEach(func(k, v []byte) error {
		var l Link
		if jsonUnmarshal(v, &l) != nil || match(l) {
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
