package store

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// Person states.
const (
	Invited = "invited"
	Active  = "active"
)

// InviteLifetime is how long an invite code works.
const InviteLifetime = 72 * time.Hour

// Person is an employee who uses the desktop app.
type Person struct {
	Username      string `json:"username"`
	Name          string `json:"name"`
	State         string `json:"state"`
	Created       int64  `json:"created"`
	InviteExpires int64  `json:"inviteExpires,omitempty"`
	// NextDevice is the number the next device gets. Numbers only grow, so
	// no device ever has a number another one of the person's had.
	NextDevice uint32 `json:"nextDevice"`
	// Devices are the person's devices, oldest first. An active person has
	// at least one and at most proto.MaxDevices; an invited one has none.
	Devices []Device `json:"devices,omitempty"`
	// Removed are devices the person had and lost, one at a time or all with
	// a new invite, so each of them alone can be told so: the most recent
	// MaxRemoved, oldest first.
	Removed []GoneDevice `json:"removed,omitempty"`
}

// MaxRemoved bounds the removed devices kept for one person: enough to tell
// each for years, while the record stays small.
const MaxRemoved = 100

// Gone returns the person's removed device with this number, or nil.
func (p *Person) Gone(id uint32) *GoneDevice {
	for i := range p.Removed {
		if p.Removed[i].ID == id {
			return &p.Removed[i]
		}
	}
	return nil
}

// remove takes one device from the person and records it as removed now.
func (p *Person) remove(id uint32, now int64) {
	for i, d := range p.Devices {
		if d.ID != id {
			continue
		}
		p.Removed = append(p.Removed, GoneDevice{ID: d.ID, AuthKey: d.Cert.AuthKey, Removed: now})
		if len(p.Removed) > MaxRemoved {
			p.Removed = p.Removed[len(p.Removed)-MaxRemoved:]
		}
		p.Devices = append(p.Devices[:i:i], p.Devices[i+1:]...)
		return
	}
}

// UnmarshalJSON also reads a person stored before several devices, whose one
// device was kept as "device": it becomes the first of Devices, and the next
// write stores it the new way.
func (p *Person) UnmarshalJSON(b []byte) error {
	type plain Person
	var v struct {
		plain
		Device *Device `json:"device"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*p = Person(v.plain)
	if v.Device != nil && len(p.Devices) == 0 {
		p.Devices = []Device{*v.Device}
	}
	return nil
}

// Device returns the person's device with this number, or nil.
func (p *Person) Device(id uint32) *Device {
	for i := range p.Devices {
		if p.Devices[i].ID == id {
			return &p.Devices[i]
		}
	}
	return nil
}

// Device is one of a person's devices and its public keys.
type Device struct {
	ID             uint32           `json:"id"`
	Label          string           `json:"label"`
	Cert           proto.DeviceCert `json:"cert"`
	RegistrationID uint32           `json:"registrationId"`
	SignedPreKey   proto.PreKey     `json:"signedPreKey"`
	KyberPreKey    proto.PreKey     `json:"kyberPreKey"`
	PreKeys        []proto.PreKey   `json:"preKeys"`
	Joined         int64            `json:"joined"`
	// AddedBy is the person's device that approved this one; zero for a
	// device that joined with an invite.
	AddedBy uint32 `json:"addedBy,omitempty"`
	// App is the version the Mohur app on this device gave when it last
	// signed in. It is what the app says about itself.
	App string `json:"app,omitempty"`
	// Seen is the day, in UTC, the device last signed in: the Unix time of
	// that day's start. The time of day is not kept.
	Seen int64 `json:"seen,omitempty"`
}

// SeenDay is the start of the day, in UTC, that t falls on.
func SeenDay(t time.Time) int64 {
	u := t.Unix()
	return u - u%86400
}

// SignInChanges reports whether a sign-in by this device now, with this app
// version, changes what is kept about it: the version, or the day.
func (d *Device) SignInChanges(app string, now time.Time) bool {
	return d.App != app || d.Seen != SeenDay(now)
}

type invite struct {
	Username string `json:"username"`
	Expires  int64  `json:"expires"`
}

// MaxPreKeys bounds the one-time prekeys a device may keep on the server.
const MaxPreKeys = 200

func inviteKey(code string) string {
	h := sha256.Sum256([]byte(NormalizeCode(code)))
	return proto.B64(h[:])
}

// NormalizeCode removes the dashes and spaces people paste with a code.
func NormalizeCode(code string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(code))
}

// Invite creates a person, or renews the invite of one not yet active, and
// returns a new one-time code. Any earlier code for the person stops working.
// A user name that belonged to someone who left is refused with ErrLeft.
func (s *Store) Invite(username, name string) (string, Person, error) {
	code := RandomCode(15)
	now := s.now()
	var p Person
	err := s.db.Update(func(tx *bolt.Tx) error {
		if tx.Bucket(bucketLeft).Get([]byte(username)) != nil {
			return ErrLeft
		}
		existing, err := get[Person](tx, bucketPeople, username)
		switch {
		case err == ErrNotFound:
			p = Person{Username: username, Name: name, State: Invited, Created: now.Unix(), NextDevice: 1}
		case err != nil:
			return err
		case existing.State == Active:
			return ErrRefused
		default:
			p = existing
			p.Name = name
		}
		if err := dropInvites(tx, username); err != nil {
			return err
		}
		p.InviteExpires = now.Add(InviteLifetime).Unix()
		if err := put(tx, bucketInvites, inviteKey(code), invite{Username: username, Expires: p.InviteExpires}); err != nil {
			return err
		}
		return put(tx, bucketPeople, username, p)
	})
	return code, p, err
}

func dropInvites(tx *bolt.Tx, username string) error {
	b := tx.Bucket(bucketInvites)
	var drop [][]byte
	err := b.ForEach(func(k, v []byte) error {
		var in invite
		if jsonUnmarshal(v, &in) == nil && in.Username == username {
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

// Join is what a new device sends with its invite or link code. A link keeps
// it until the device is approved; the code itself is never written.
type Join struct {
	Code           string         `json:"-"`
	Label          string         `json:"label"`
	IdentityKey    string         `json:"identityKey"`
	AuthKey        string         `json:"authKey"`
	RegistrationID uint32         `json:"registrationId"`
	SignedPreKey   proto.PreKey   `json:"signedPreKey"`
	KyberPreKey    proto.PreKey   `json:"kyberPreKey"`
	PreKeys        []proto.PreKey `json:"preKeys"`
}

// Redeem spends an invite code, makes the person active and signs the device
// certificate. The code works once; a second redeem of the same code fails.
func (s *Store) Redeem(j Join, sign func(*proto.DeviceCert)) (Person, error) {
	now := s.now()
	o, _, err := s.Org()
	if err != nil {
		return Person{}, err
	}
	var p Person
	err = s.db.Update(func(tx *bolt.Tx) error {
		k := inviteKey(j.Code)
		in, err := get[invite](tx, bucketInvites, k)
		if err != nil || in.Expires <= now.Unix() {
			return ErrRefused
		}
		p, err = get[Person](tx, bucketPeople, in.Username)
		if err != nil || p.State != Invited {
			return ErrRefused
		}
		if err := tx.Bucket(bucketInvites).Delete([]byte(k)); err != nil {
			return err
		}
		d := newDevice(&p, o.Domain, j, now, sign)
		p.Devices, p.State, p.InviteExpires = []Device{d}, Active, 0
		return put(tx, bucketPeople, p.Username, p)
	})
	return p, err
}

// newDevice signs a certificate for a device the person is getting, under the
// next number, and moves the number on.
func newDevice(p *Person, domain string, j Join, now time.Time, sign func(*proto.DeviceCert)) Device {
	d := Device{ID: p.NextDevice, Label: j.Label, RegistrationID: j.RegistrationID, SignedPreKey: j.SignedPreKey, KyberPreKey: j.KyberPreKey, PreKeys: j.PreKeys, Joined: now.Unix()}
	d.Cert = proto.DeviceCert{Address: p.Username + "@" + domain, Name: p.Name, Device: d.ID, IdentityKey: j.IdentityKey, AuthKey: j.AuthKey, Issued: now.Unix()}
	sign(&d.Cert)
	p.NextDevice++
	return d
}

// AddDevice certifies one more device for an active person, approved by
// another of their devices. It is refused when the approving device is not
// theirs, when the person already has proto.MaxDevices, or when the new
// device's keys are one of theirs already. People add devices with link codes
// (ApproveLink); this is the step that does it.
func (s *Store) AddDevice(username string, by uint32, j Join, sign func(*proto.DeviceCert)) (Device, error) {
	now := s.now()
	o, _, err := s.Org()
	if err != nil {
		return Device{}, err
	}
	var d Device
	err = s.db.Update(func(tx *bolt.Tx) error {
		d, err = addDevice(tx, o.Domain, username, by, j, now, sign)
		return err
	})
	return d, err
}

func addDevice(tx *bolt.Tx, domain, username string, by uint32, j Join, now time.Time, sign func(*proto.DeviceCert)) (Device, error) {
	p, err := get[Person](tx, bucketPeople, username)
	if err != nil || !canAdd(p, by, j) {
		return Device{}, ErrRefused
	}
	d := newDevice(&p, domain, j, now, sign)
	d.AddedBy = by
	p.Devices = append(p.Devices, d)
	return d, put(tx, bucketPeople, username, p)
}

// canAdd reports whether device by of an active person may add one with j's
// keys: the person has room, none of their devices has j's identity key, and
// none they have or had has its sign-in key.
func canAdd(p Person, by uint32, j Join) bool {
	if p.State != Active || p.Device(by) == nil || len(p.Devices) >= proto.MaxDevices {
		return false
	}
	for _, x := range p.Devices {
		if x.Cert.IdentityKey == j.IdentityKey || x.Cert.AuthKey == j.AuthKey {
			return false
		}
	}
	for _, x := range p.Removed {
		if x.AuthKey == j.AuthKey {
			return false
		}
	}
	return true
}

// Person returns one person.
func (s *Store) Person(username string) (Person, error) {
	var p Person
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		p, err = get[Person](tx, bucketPeople, username)
		return err
	})
	return p, err
}

// People returns everyone, in username order.
func (s *Store) People() ([]Person, error) {
	var out []Person
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketPeople).ForEach(func(_, v []byte) error {
			var p Person
			if err := jsonUnmarshal(v, &p); err != nil {
				return err
			}
			out = append(out, p)
			return nil
		})
	})
	return out, err
}

// ResetDevice removes all of a person's devices so they can be invited again,
// for someone who lost or replaced every computer. Partners will see a new
// device when they rejoin. Each removed device is told so when it next signs
// in, and deletes what it holds.
func (s *Store) ResetDevice(username string) error {
	now := s.now().Unix()
	return s.db.Update(func(tx *bolt.Tx) error {
		p, err := get[Person](tx, bucketPeople, username)
		if err != nil {
			return err
		}
		if p.State != Active {
			return ErrRefused
		}
		for len(p.Devices) > 0 {
			p.remove(p.Devices[0].ID, now)
		}
		p.State = Invited
		if q := tx.Bucket(bucketQueue); q.Bucket([]byte(username)) != nil {
			if err := q.DeleteBucket([]byte(username)); err != nil {
				return err
			}
		}
		if err := dropLinks(tx, func(l Link) bool { return l.Username == username }); err != nil {
			return err
		}
		return put(tx, bucketPeople, username, p)
	})
}

// ErrLastDevice means the device is the person's only one. It is removed only
// with all of them, by ResetDevice, which needs the admin.
var ErrLastDevice = errors.New("the person's last device")

// RemoveDevice takes one device from an active person who has another. It can
// no longer sign in, its waiting mail is dropped, and so is a code it showed
// that no device used yet. Its number is never given again, and it is told it
// was removed when it next signs in.
func (s *Store) RemoveDevice(username string, id uint32) error {
	now := s.now().Unix()
	return s.db.Update(func(tx *bolt.Tx) error {
		p, err := get[Person](tx, bucketPeople, username)
		if err != nil || p.State != Active || p.Device(id) == nil {
			return ErrNotFound
		}
		if len(p.Devices) == 1 {
			return ErrLastDevice
		}
		p.remove(id, now)
		if err := dropQueued(tx, username, func(e proto.Envelope) bool { return e.ToDevice == id }); err != nil {
			return err
		}
		if err := dropLinks(tx, func(l Link) bool { return l.Username == username && l.By == id && l.Device == 0 }); err != nil {
			return err
		}
		return put(tx, bucketPeople, username, p)
	})
}

// DeviceSignedIn records that one of a person's devices signed in: the app
// version it gave, and the day. It writes only when either changed, so a
// device costs at most one write a day.
func (s *Store) DeviceSignedIn(username string, device uint32, app string) error {
	now := s.now()
	changes := true
	err := s.db.View(func(tx *bolt.Tx) error {
		p, err := get[Person](tx, bucketPeople, username)
		d := p.Device(device)
		if err != nil || p.State != Active || d == nil {
			return ErrRefused
		}
		changes = d.SignInChanges(app, now)
		return nil
	})
	if err != nil || !changes {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		p, err := get[Person](tx, bucketPeople, username)
		d := p.Device(device)
		if err != nil || p.State != Active || d == nil {
			return ErrRefused
		}
		if !d.SignInChanges(app, now) {
			return nil
		}
		d.App, d.Seen = app, SeenDay(now)
		return put(tx, bucketPeople, username, p)
	})
}

// TakeBundle returns a bundle for each of the person's devices, oldest first,
// and spends one one-time prekey of each that has any left.
func (s *Store) TakeBundle(username string) ([]proto.Bundle, error) {
	var out []proto.Bundle
	err := s.db.Update(func(tx *bolt.Tx) error {
		p, err := get[Person](tx, bucketPeople, username)
		if err != nil || p.State != Active || len(p.Devices) == 0 {
			return ErrNotFound
		}
		for i := range p.Devices {
			d := &p.Devices[i]
			b := proto.Bundle{Cert: d.Cert, RegistrationID: d.RegistrationID, SignedPreKey: d.SignedPreKey, KyberPreKey: d.KyberPreKey}
			if len(d.PreKeys) > 0 {
				pk := d.PreKeys[0]
				b.PreKey = &pk
				d.PreKeys = d.PreKeys[1:]
			}
			out = append(out, b)
		}
		return put(tx, bucketPeople, username, p)
	})
	return out, err
}

// AddPreKeys stores more one-time prekeys and, optionally, new signed ones.
func (s *Store) AddPreKeys(username string, device uint32, keys []proto.PreKey, signed, kyber *proto.PreKey) (int, error) {
	n := 0
	err := s.db.Update(func(tx *bolt.Tx) error {
		p, err := get[Person](tx, bucketPeople, username)
		d := p.Device(device)
		if err != nil || d == nil {
			return ErrRefused
		}
		seen := map[uint32]bool{}
		for _, k := range d.PreKeys {
			seen[k.ID] = true
		}
		for _, k := range keys {
			if !seen[k.ID] && len(d.PreKeys) < MaxPreKeys {
				d.PreKeys = append(d.PreKeys, k)
				seen[k.ID] = true
			}
		}
		if signed != nil {
			d.SignedPreKey = *signed
		}
		if kyber != nil {
			d.KyberPreKey = *kyber
		}
		n = len(d.PreKeys)
		return put(tx, bucketPeople, username, p)
	})
	return n, err
}
