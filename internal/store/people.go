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
	// First is the number NextDevice began at, when a restore had moved the
	// numbers of everyone new on: then NextDevice alone does not tell that
	// the person ever had a device (F9). Zero when it began at 1, or when the
	// person may have had devices the database does not know.
	First uint32 `json:"first,omitempty"`
	// Devices are the person's devices, oldest first. An active person has
	// at least one and at most proto.MaxDevices; an invited one has none.
	Devices []Device `json:"devices,omitempty"`
	// Removed are devices the person had and lost, one at a time or all with
	// a new invite, so each of them alone can be told so: the most recent
	// MaxRemoved, oldest first.
	Removed []GoneDevice `json:"removed,omitempty"`
	// Added is when the person's computers of the last day were added with a
	// code, removed ones too: at most AddsPerDay (F32).
	Added []int64 `json:"added,omitempty"`
}

// AddsPerDay is how many computers one person can add with codes in a day. No
// one needs as many, and each takes one of the person's numbers for good:
// whoever holds a computer that was left unlocked could use them all up in
// minutes, and New device would have none to give (F32).
const AddsPerDay = 10

// addedLately returns the times in Added within a day of now, on either side,
// as the clock may have been set back since.
func (p *Person) addedLately(now int64) []int64 {
	const day = 24 * 3600
	var out []int64
	for _, at := range p.Added {
		if at > now-day && at < now+day {
			out = append(out, at)
		}
	}
	return out
}

// mayAdd says why the person can add no computer now, or nil: they used every
// number, or added AddsPerDay in the last day.
func (p *Person) mayAdd(now int64) error {
	if p.NextDevice > proto.MaxDeviceID {
		return ErrNoNumbers
	}
	if len(p.addedLately(now)) >= AddsPerDay {
		return ErrManyAdded
	}
	return nil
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

// HadDevice reports whether the person has or had a device, or may have had
// one a restored database does not know.
func (p *Person) HadDevice() bool { return p.NextDevice > max(1, p.First) }

// remove takes one device from the person and records it as removed now, by
// the person's device by, or by the admin when that is zero.
func (p *Person) remove(id uint32, now int64, by uint32) {
	for i, d := range p.Devices {
		if d.ID != id {
			continue
		}
		g := GoneDevice{ID: d.ID, AuthKey: d.Cert.AuthKey, Removed: now}
		if other := p.Device(by); other != nil && by != id {
			g.By, g.Label, g.ByLabel = by, d.Label, other.Label
		}
		p.Removed = append(p.Removed, g)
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

// DeviceIDs is the numbers of the devices the person has, oldest first.
func (p *Person) DeviceIDs() []uint32 {
	out := make([]uint32, len(p.Devices))
	for i, d := range p.Devices {
		out[i] = d.ID
	}
	return out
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
	// A spent invite keeps the keys of the device that joined with it until
	// it would have expired, so a join whose answer was lost is answered
	// again with the same certificate, and anyone else is refused.
	Device      uint32 `json:"device,omitempty"`
	IdentityKey string `json:"identityKey,omitempty"`
	AuthKey     string `json:"authKey,omitempty"`
}

// ErrInvited means a new invite named someone already invited, whom it
// returns: a new invite never takes over someone's record.
var ErrInvited = errors.New("already invited")

// ErrNameKept means a renewal would change the name of someone who had a
// device; colleagues and partners know them by it.
var ErrNameKept = errors.New("the name of someone who had a device stays")

// ErrJoined means an invite was to be withdrawn, but the person joined with
// it meanwhile.
var ErrJoined = errors.New("joined meanwhile")

// ErrPartners means a partner chosen for someone is not on the partner list,
// or has as many people chosen as it may.
var ErrPartners = errors.New("a partner cannot be chosen")

// ErrNoNumbers means a person used every device number there is
// (proto.MaxDeviceID), so no device can be added for them: not with an
// invite, and not with a link code.
var ErrNoNumbers = errors.New("every device number is used")

// ErrManyAdded means a person added AddsPerDay computers in the last day.
var ErrManyAdded = errors.New("the person added the most computers one can in a day")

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

// Invite makes a new person and returns their one-time code.
func (s *Store) Invite(username, name string) (string, Person, error) {
	code, p, _, err := s.NewInvite(username, name, nil)
	return code, p, err
}

// NewInvite makes a new person, who they may write with and their one-time
// code, all in one change, and returns the partners whose chosen lists
// changed. A user name someone has now is refused: ErrInvited with that
// person, or ErrRefused for someone active. One that belonged to someone who
// left is refused with ErrLeft.
func (s *Store) NewInvite(username, name string, partners []string) (string, Person, []string, error) {
	code := RandomCode(15)
	var p Person
	var changed []string
	err := s.db.Update(func(tx *bolt.Tx) error {
		if tx.Bucket(bucketLeft).Get([]byte(username)) != nil {
			return ErrLeft
		}
		existing, err := get[Person](tx, bucketPeople, username)
		switch {
		case err == nil && existing.State == Active:
			return ErrRefused
		case err == nil:
			p = existing
			return ErrInvited
		case err != ErrNotFound:
			return err
		}
		next, known, err := firstDevice(tx, username)
		if err != nil {
			return err
		}
		if next > proto.MaxDeviceID {
			return ErrNoNumbers
		}
		p = Person{Username: username, Name: name, State: Invited, Created: s.now().Unix(), NextDevice: next}
		if !known && next > 1 {
			p.First = next
		}
		changed, err = s.invite(tx, &p, code, partners)
		return err
	})
	if err != nil {
		return "", p, nil, err
	}
	return code, p, changed, nil
}

// RenewInvite gives someone not active a new one-time code, and with
// partners not nil who they may write with, in one change. created is the
// record's Created as the admin saw it: a record withdrawn and made again
// meanwhile is not renewed (ErrNotFound); was are the partners the admin saw,
// and when they are others by now, no invite is made (ErrStale). Someone who
// had a device keeps their name (ErrNameKept); someone active is refused
// (ErrRefused).
func (s *Store) RenewInvite(username, name string, created int64, was, partners []string) (string, Person, []string, error) {
	code := RandomCode(15)
	var p Person
	var changed []string
	err := s.db.Update(func(tx *bolt.Tx) error {
		var err error
		p, err = get[Person](tx, bucketPeople, username)
		switch {
		case err != nil:
			return err
		case p.Created != created:
			return ErrNotFound
		case p.State == Active:
			return ErrRefused
		case p.HadDevice() && name != p.Name:
			return ErrNameKept
		case p.NextDevice > proto.MaxDeviceID:
			return ErrNoNumbers
		}
		if partners != nil {
			if err := partnersStill(tx, username, was, partners); err != nil {
				return err
			}
		}
		p.Name = name
		changed, err = s.invite(tx, &p, code, partners)
		return err
	})
	if err != nil {
		return "", p, nil, err
	}
	return code, p, changed, nil
}

// invite stops any code the person has, gives them code and keeps them; with
// partners not nil, it also sets who they may write with.
func (s *Store) invite(tx *bolt.Tx, p *Person, code string, partners []string) ([]string, error) {
	if err := dropInvites(tx, p.Username); err != nil {
		return nil, err
	}
	p.InviteExpires = s.now().Add(InviteLifetime).Unix()
	if err := put(tx, bucketInvites, inviteKey(code), invite{Username: p.Username, Expires: p.InviteExpires}); err != nil {
		return nil, err
	}
	if err := put(tx, bucketPeople, p.Username, *p); err != nil {
		return nil, err
	}
	if partners == nil {
		return nil, nil
	}
	changed, err := setPartners(tx, p.Username, partners)
	if errors.Is(err, ErrRefused) {
		return nil, ErrPartners
	}
	return changed, err
}

// isInvite reports whether k is the key of an invite no one has used yet.
func isInvite(tx *bolt.Tx, k string, now int64) bool {
	in, err := get[invite](tx, bucketInvites, k)
	return err == nil && in.Device == 0 && in.Expires > now
}

// CodeName returns the name an invite or a link code is kept under, whether it
// still works or not, or "" for a code this server never made or has
// forgotten. The name is a hash: the code itself is not kept.
func (s *Store) CodeName(code string) string {
	k := inviteKey(code)
	name := ""
	_ = s.db.View(func(tx *bolt.Tx) error {
		if tx.Bucket(bucketInvites).Get([]byte(k)) != nil || tx.Bucket(bucketLinks).Get([]byte(k)) != nil {
			name = k
		}
		return nil
	})
	return name
}

func dropInvites(tx *bolt.Tx, username string) error {
	return dropInvitesWhere(tx, func(in invite) bool { return in.Username == username })
}

func dropInvitesWhere(tx *bolt.Tx, drops func(invite) bool) error {
	b := tx.Bucket(bucketInvites)
	var drop [][]byte
	err := b.ForEach(func(k, v []byte) error {
		var in invite
		if jsonUnmarshal(v, &in) != nil || drops(in) {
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
// certificate, which it returns with the device. The code makes one device:
// asked again with the same keys before it would have expired, after an
// answer was lost, it returns the same device; anything else is refused. A
// link code that works is told apart (ErrIsLink).
func (s *Store) Redeem(j Join, sign func(*proto.DeviceCert)) (Person, Device, error) {
	now := s.now()
	o, _, err := s.Org()
	if err != nil {
		return Person{}, Device{}, err
	}
	var p Person
	var d Device
	err = s.db.Update(func(tx *bolt.Tx) error {
		k := inviteKey(j.Code)
		in, err := get[invite](tx, bucketInvites, k)
		if errors.Is(err, ErrNotFound) && isLink(tx, k, now.Unix()) {
			return ErrIsLink
		}
		if err != nil || in.Expires <= now.Unix() {
			return ErrRefused
		}
		p, err = get[Person](tx, bucketPeople, in.Username)
		if err != nil {
			return refusedIfMissing(err)
		}
		if in.Device != 0 {
			x := p.Device(in.Device)
			if p.State != Active || x == nil || j.AuthKey == "" || j.IdentityKey == "" ||
				in.AuthKey != j.AuthKey || in.IdentityKey != j.IdentityKey ||
				x.Cert.AuthKey != j.AuthKey || x.Cert.IdentityKey != j.IdentityKey {
				return ErrRefused
			}
			d = *x
			return nil
		}
		if p.State != Invited {
			return ErrRefused
		}
		if p.NextDevice > proto.MaxDeviceID {
			return ErrNoNumbers
		}
		d = newDevice(&p, o.Domain, j, now, sign)
		p.Devices, p.State, p.InviteExpires = []Device{d}, Active, 0
		in.Device, in.IdentityKey, in.AuthKey = d.ID, j.IdentityKey, j.AuthKey
		if err := put(tx, bucketInvites, k, in); err != nil {
			return err
		}
		return put(tx, bucketPeople, p.Username, p)
	})
	if err != nil {
		return Person{}, Device{}, err
	}
	return p, d, nil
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
// theirs, when the person already has proto.MaxDevices, when they can add none
// now (mayAdd), or when the new device's keys are one of theirs already. People add devices with link codes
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
	if err != nil {
		return Device{}, refusedIfMissing(err)
	}
	if !canAdd(p, by, j) {
		return Device{}, ErrRefused
	}
	if err := p.mayAdd(now.Unix()); err != nil {
		return Device{}, err
	}
	d := newDevice(&p, domain, j, now, sign)
	d.AddedBy = by
	p.Added = append(p.addedLately(now.Unix()), now.Unix())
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

// ResetDevice removes all of a person's devices and gives them a new invite,
// whose code it returns, in one change, for someone who lost or replaced
// every computer. Partners will see a new device when they rejoin. Each
// removed device is told so when it next signs in, and deletes what it holds.
func (s *Store) ResetDevice(username string) (string, Person, error) {
	code := RandomCode(15)
	now := s.now().Unix()
	var p Person
	err := s.db.Update(func(tx *bolt.Tx) error {
		var err error
		p, err = get[Person](tx, bucketPeople, username)
		if err != nil {
			return err
		}
		if p.State != Active {
			return ErrRefused
		}
		if p.NextDevice > proto.MaxDeviceID {
			return ErrNoNumbers
		}
		for len(p.Devices) > 0 {
			p.remove(p.Devices[0].ID, now, 0)
		}
		// Who used up the day's computers may be who took this one.
		p.State, p.Added = Invited, nil
		if q := tx.Bucket(bucketQueue); q.Bucket([]byte(username)) != nil {
			if err := q.DeleteBucket([]byte(username)); err != nil {
				return err
			}
		}
		if err := dropLinks(tx, func(l Link) bool { return l.Username == username }); err != nil {
			return err
		}
		_, err = s.invite(tx, &p, code, nil)
		return err
	})
	if err != nil {
		return "", p, err
	}
	return code, p, nil
}

// ErrLastDevice means the device is the person's only one. It is removed only
// with all of them, by ResetDevice, which needs the admin.
var ErrLastDevice = errors.New("the person's last device")

// RemoveDevice takes one device from an active person who has another. It can
// no longer sign in, its waiting mail is dropped, and so are a code it showed
// that added no device yet and the link it was added with. Its number is never given again, and it is told it
// was removed when it next signs in. by is the person's device that removes
// it, which must still be theirs (ErrRefused), or zero for the admin.
func (s *Store) RemoveDevice(username string, id, by uint32) error {
	now := s.now().Unix()
	return s.db.Update(func(tx *bolt.Tx) error {
		p, err := get[Person](tx, bucketPeople, username)
		if err != nil {
			return err
		}
		if p.State != Active || p.Device(id) == nil {
			return ErrNotFound
		}
		if by != 0 && p.Device(by) == nil {
			return ErrRefused
		}
		if len(p.Devices) == 1 {
			return ErrLastDevice
		}
		p.remove(id, now, by)
		if err := dropQueued(tx, username, func(e proto.Envelope) bool { return e.ToDevice == id }); err != nil {
			return err
		}
		if err := dropLinks(tx, func(l Link) bool { return l.Username == username && (l.Device == id || l.Device == 0 && l.By == id) }); err != nil {
			return err
		}
		return put(tx, bucketPeople, username, p)
	})
}

// DeviceSignedIn records that one of a person's devices signed in: the app
// version it gave, and the day. It writes only when either changed, so a
// device costs at most one write a day. A device that signs in holds its
// certificate, so the link it was added with goes. A device that is no longer
// theirs is refused (ErrRefused).
func (s *Store) DeviceSignedIn(username string, device uint32, app string) error {
	now := s.now()
	changes := true
	err := s.db.View(func(tx *bolt.Tx) error {
		p, err := get[Person](tx, bucketPeople, username)
		if err != nil {
			return refusedIfMissing(err)
		}
		d := p.Device(device)
		if p.State != Active || d == nil {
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
		if err != nil {
			return refusedIfMissing(err)
		}
		d := p.Device(device)
		if p.State != Active || d == nil {
			return ErrRefused
		}
		if !d.SignInChanges(app, now) {
			return nil
		}
		d.App, d.Seen = app, SeenDay(now)
		if err := dropLinks(tx, func(l Link) bool { return l.Username == username && l.Device == device }); err != nil {
			return err
		}
		return put(tx, bucketPeople, username, p)
	})
}

// TakeBundle returns a bundle for each of the person's devices that want
// names, oldest first. With spend, each of them that has a one-time prekey
// left gives one up; without, the bundles have none and nothing is changed.
// ErrNotFound is a person who is not here or has no device; a person whose
// devices want names none of is no bundles.
func (s *Store) TakeBundle(username string, want func(device uint32) bool, spend bool) ([]proto.Bundle, error) {
	out := []proto.Bundle{}
	take := func(tx *bolt.Tx) error {
		p, err := get[Person](tx, bucketPeople, username)
		if err != nil || p.State != Active || len(p.Devices) == 0 {
			return ErrNotFound
		}
		spent := false
		for i := range p.Devices {
			d := &p.Devices[i]
			if !want(d.ID) {
				continue
			}
			b := proto.Bundle{Cert: d.Cert, RegistrationID: d.RegistrationID, SignedPreKey: d.SignedPreKey, KyberPreKey: d.KyberPreKey}
			if spend && len(d.PreKeys) > 0 {
				spent = true
				pk := d.PreKeys[0]
				b.PreKey = &pk
				d.PreKeys = d.PreKeys[1:]
			}
			out = append(out, b)
		}
		if !spent {
			return nil
		}
		return put(tx, bucketPeople, username, p)
	}
	var err error
	if spend {
		err = s.db.Update(take)
	} else {
		err = s.db.View(take)
	}
	if err != nil {
		return nil, err
	}
	return out, nil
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
