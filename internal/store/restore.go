package store

import (
	"bytes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// A copy put back must never undo what was taken away after it was made: a
// removed device signing in again, someone who left back on partners' lists,
// a partner disconnected for abuse reconnected, old admin credentials working
// again. Nor may it give a device number twice, since apps that saw the first
// device under that number refuse any other for good.
//
// When the database a copy replaces opens with this instance key and is this
// organization's, Restore reads it and carries forward what only ever shrinks:
// departures, removed devices, withdrawn invites, disconnected and paused
// partners, the people chosen for each partner, spent recovery and reset
// codes; and each person's next device number, which only grows. What was
// added since is not carried: people and devices that joined, partners that
// connected, new admin credentials. They join, connect or reset again.
//
// The database a copy replaces may itself be the older of the two: a restore
// is undone, or a newer copy is put back after an older one. What it does not
// know was then never taken away. So each restore writes down the time it
// took out of the database (lostSpan), and who or what joined in such a time
// and is missing with no record of its removal comes back (F1). Without one,
// what is missing counts as removed.
//
// When there is no such database, as on a new server after the old one was
// lost, or when it is damaged, nothing tells what happened since. Every device
// number then moves on by RestoreGap, and the admin signs in again only after
// a reset; what else may be back, Restore reports for the operator to undo.

// RestoreGap is how far device numbers move on when a copy is put back with
// nothing to tell which numbers were given since it was made.
const RestoreGap = 32

// maxFloor bounds the first device number of new people, so that after any
// number of restores a new person still has RestoreGap numbers to use.
const maxFloor = proto.MaxDeviceID - RestoreGap + 1

// firstDevice returns the first device number for a new person with this
// user name: above every number a restore found may have been given to it.
// known is whether a restore found that name's devices.
func firstDevice(tx *bolt.Tx, username string) (first uint32, known bool, err error) {
	floor, floors, err := deviceFloors(tx)
	if err != nil {
		return 0, false, err
	}
	return max(1, floor, floors[username]), floors[username] > 0, nil
}

// deviceFloors returns the first device number for anyone new, and for user
// names that may have had devices a restored copy does not know.
func deviceFloors(tx *bolt.Tx) (uint32, map[string]uint32, error) {
	floor, err := get[uint32](tx, bucketMeta, "device-floor")
	if err != nil && !errors.Is(err, ErrNotFound) {
		return 0, nil, err
	}
	floors, err := get[map[string]uint32](tx, bucketMeta, "device-floors")
	if err != nil && !errors.Is(err, ErrNotFound) {
		return 0, nil, err
	}
	if floors == nil {
		floors = map[string]uint32{}
	}
	return floor, floors, nil
}

// lostSpan is a time a restore took out of the database: from when the copy
// was made to when it was put back. What joined then, the database never
// knew, so its absence says nothing of a removal.
type lostSpan struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
	// Blind is a restore with nothing to compare: what was removed after the
	// copy was made is not known either.
	Blind bool `json:"blind,omitempty"`
}

func lostSpans(tx *bolt.Tx) ([]lostSpan, error) {
	spans, err := get[[]lostSpan](tx, bucketMeta, "lost-spans")
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	return spans, nil
}

// addLostSpan writes down the time this restore takes out of the database,
// beside those the copy knew. It covers what the replaced database old shows
// was added since, also when a wrong clock dated that outside of it.
func addLostSpan(tx *bolt.Tx, old *replaced, made, now int64) error {
	s := lostSpan{From: min(made, now), To: max(made, now), Blind: old == nil}
	cover := func(t int64) {
		if t > 0 {
			s.From, s.To = min(s.From, t), max(s.To, t)
		}
	}
	if old != nil {
		for u, o := range old.people {
			p, err := get[Person](tx, bucketPeople, u)
			if errors.Is(err, ErrNotFound) {
				cover(o.Created)
			} else if err != nil {
				return err
			}
			for _, d := range o.Devices {
				if p.Device(d.ID) == nil {
					cover(d.Joined)
				}
			}
		}
	}
	spans, err := lostSpans(tx)
	if err != nil {
		return err
	}
	return put(tx, bucketMeta, "lost-spans", append(spans, s))
}

// lostRemoved returns the devices removed from people a restore took out of
// the database, by user name: such a device stays removed when a newer copy
// brings the person back.
func lostRemoved(tx *bolt.Tx) (map[string][]GoneDevice, error) {
	gone, err := get[map[string][]GoneDevice](tx, bucketMeta, "lost-removed")
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if gone == nil {
		gone = map[string][]GoneDevice{}
	}
	return gone, nil
}

// mergeGone returns the removed devices of both lists, those in a as they
// are there, oldest first and the newest MaxRemoved of them.
func mergeGone(a, b []GoneDevice) []GoneDevice {
	out := slices.Clone(a)
	for _, g := range b {
		if !slices.ContainsFunc(a, func(x GoneDevice) bool { return x.ID == g.ID }) {
			out = append(out, g)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Removed < out[j].Removed })
	if len(out) > MaxRemoved {
		out = out[len(out)-MaxRemoved:]
	}
	return out
}

func putDeviceFloors(tx *bolt.Tx, floor uint32, floors map[string]uint32) error {
	if err := put(tx, bucketMeta, "device-floor", floor); err != nil {
		return err
	}
	return put(tx, bucketMeta, "device-floors", floors)
}

// restoredAt returns when a copy was last put back, or 0.
func restoredAt(tx *bolt.Tx) int64 {
	t, _ := get[int64](tx, bucketMeta, "restored")
	return t
}

// replaced is what Restore reads from the database a copy replaces.
type replaced struct {
	people map[string]Person
	left   map[string]Departure
	conns  map[string]Connection
	admins map[string]Admin
	// declined is until when each owner's requests are refused.
	declined map[string]int64
	// owed is what each partner was still owed.
	owed map[string]Owed
	// ended are the keys of partners whose connection ended.
	ended  map[string]endedKeys
	spent  resetSpent
	floor  uint32
	floors map[string]uint32
	// restored is when a copy was last put back as this database, spans the
	// times that and earlier restores took out of it, and gone the devices
	// removed from people they took out.
	restored int64
	spans    []lostSpan
	gone     map[string][]GoneDevice
}

// neverKnew reports whether what joined at t may be missing from old because
// a restore took that time out, rather than removed from it, and whether one
// with nothing to compare did. A time after a span counts too, as a clock may
// have been wrong: what joined later and was removed left a record.
func (old *replaced) neverKnew(t int64) (never, blind bool) {
	for _, s := range old.spans {
		if t > 0 && s.From <= t {
			never, blind = true, blind || s.Blind
		}
	}
	return never, blind
}

// invitedInSpan reports whether someone invited at t, who never joined, was
// invited in a time a restore took out. A withdrawn invite leaves no record,
// so unlike neverKnew it takes no later time.
func (old *replaced) invitedInSpan(t int64) bool {
	return slices.ContainsFunc(old.spans, func(s lostSpan) bool { return s.From <= t && t <= s.To })
}

var errNoOrg = fmt.Errorf("%w: it holds no organization", ErrNotACopy)

// readReplaced reads the database in root that a copy is to replace, if it is
// a whole database of the organization org opened with this instance key. It
// reads a copy of the file, checked as a copy is. Otherwise it returns nil and
// why the database is not read; an error means nothing could be decided, such
// as a full disk. It also returns the newest release that opened the
// database, whoever's it is, when that can be read.
func readReplaced(root *os.Root, dir string, aead cipher.AEAD, org Org) (*replaced, string, string, error) {
	if _, err := root.Lstat("mohur.db"); errors.Is(err, os.ErrNotExist) {
		return nil, "there was none", "", nil
	} else if err != nil {
		return nil, "", "", err
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return nil, "", "", err
	}
	name := ".mohur-replaced-" + hex.EncodeToString(random)
	defer func() { _ = root.Remove(name) }()
	if err := copyWithin(root, "mohur.db", name); err != nil {
		return nil, "", "", err
	}
	path := filepath.Join(dir, name)
	last := releaseIn(path)
	o, _, err := checkFile(path, aead, nil, false)
	switch {
	case errors.Is(err, ErrOtherKey):
		return nil, "it opens only with another instance key", last, nil
	case errors.Is(err, errNoOrg):
		return nil, "it holds no organization yet", last, nil
	case errors.Is(err, ErrNotACopy):
		return nil, "it is damaged", last, nil
	case err != nil:
		return nil, "", "", err
	}
	if o.Domain != org.Domain || !bytes.Equal(o.Pub, org.Pub) {
		return nil, "it is another organization's, " + o.Domain, last, nil
	}
	var old *replaced
	err = guarded(func() error {
		var err error
		old, err = loadReplaced(path)
		return err
	})
	if err != nil {
		return nil, "it is damaged", last, nil
	}
	return old, "", last, nil
}

func loadReplaced(path string) (*replaced, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: time.Second, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer db.Close()
	old := &replaced{people: map[string]Person{}, left: map[string]Departure{}, conns: map[string]Connection{}, admins: map[string]Admin{}, declined: map[string]int64{}, owed: map[string]Owed{}, ended: map[string]endedKeys{}}
	err = db.View(func(tx *bolt.Tx) error {
		each := func(bucket []byte, f func(k string, v []byte) error) error {
			b := tx.Bucket(bucket)
			if b == nil {
				return nil
			}
			return b.ForEach(func(k, v []byte) error {
				if v == nil {
					return nil // a nested bucket
				}
				return f(string(k), v)
			})
		}
		err := each(bucketPeople, func(k string, v []byte) error {
			var p Person
			err := jsonUnmarshal(v, &p)
			old.people[k] = p
			return err
		})
		if err == nil {
			err = each(bucketLeft, func(k string, v []byte) error {
				var d Departure
				err := jsonUnmarshal(v, &d)
				old.left[k] = d
				return err
			})
		}
		if err == nil {
			err = each(bucketConnections, func(k string, v []byte) error {
				var c Connection
				err := jsonUnmarshal(v, &c)
				old.conns[k] = c
				return err
			})
		}
		if err == nil {
			err = each(bucketDeclined, func(k string, v []byte) error {
				var until int64
				err := jsonUnmarshal(v, &until)
				old.declined[k] = until
				return err
			})
		}
		if err == nil {
			err = each(bucketOwed, func(k string, v []byte) error {
				var o Owed
				if jsonUnmarshal(v, &o) == nil {
					old.owed[k] = o
				}
				return nil
			})
		}
		if err == nil {
			err = each(bucketEnded, func(k string, v []byte) error {
				var e endedKeys
				if jsonUnmarshal(v, &e) == nil {
					old.ended[k] = e
				}
				return nil
			})
		}
		if err == nil {
			err = each(bucketAdmins, func(k string, v []byte) error {
				var a Admin
				err := jsonUnmarshal(v, &a)
				old.admins[k] = a
				return err
			})
		}
		if err != nil {
			return err
		}
		if old.spent, err = spentCodes(tx); err != nil {
			return err
		}
		old.restored = restoredAt(tx)
		if old.spans, err = lostSpans(tx); err != nil {
			return err
		}
		if old.gone, err = lostRemoved(tx); err != nil {
			return err
		}
		old.floor, old.floors, err = deviceFloors(tx)
		return err
	})
	return old, err
}

// copyWithin copies the regular file from to a new file to, both named in
// root, and syncs it.
func copyWithin(root *os.Root, from, to string) error {
	info, err := root.Lstat(from)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", from)
	}
	in, err := root.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	return copyInto(root, to, in)
}

// keepRemovals carries into the copy, in tx, what was taken away since it was
// made, as the replaced database old shows it.
func keepRemovals(tx *bolt.Tx, old *replaced, now int64, r *Restored) error {
	// People who left since stay gone, and their user names stay theirs.
	for _, u := range sortedKeys(old.left) {
		if tx.Bucket(bucketLeft).Get([]byte(u)) != nil {
			continue
		}
		if err := put(tx, bucketLeft, u, old.left[u]); err != nil {
			return err
		}
		if tx.Bucket(bucketPeople).Get([]byte(u)) != nil {
			if _, err := dropPerson(tx, u); err != nil {
				return err
			}
		}
		r.LeftSince = append(r.LeftSince, u)
	}

	people, err := allPeople(tx)
	if err != nil {
		return err
	}
	for _, p := range people {
		o, ok := old.people[p.Username]
		never, blind := old.neverKnew(p.Created)
		if !p.HadDevice() {
			never = old.invitedInSpan(p.Created)
		}
		if !ok && never {
			// Invited in a time a restore took out, and not recorded as
			// gone: they come back, past every number given meanwhile.
			o = Person{NextDevice: max(old.floor, old.floors[p.Username])}
			r.Back = append(r.Back, p.Username)
			r.Blind = r.Blind || blind
		} else if !ok {
			// Not in the replaced database, and not recorded as gone: an
			// invite withdrawn since, which leaves no trace. Someone who had
			// a device leaves only with a departure, so such a person is
			// recorded as leaving now.
			if p.HadDevice() {
				d, err := departureOf(tx, p, "", now)
				if err != nil {
					return err
				}
				if err := put(tx, bucketLeft, p.Username, d); err != nil {
					return err
				}
				r.LeftSince = append(r.LeftSince, p.Username)
			} else {
				r.Withdrawn = append(r.Withdrawn, p.Username)
			}
			if _, err := dropPerson(tx, p.Username); err != nil {
				return err
			}
			continue
		}
		p.NextDevice = max(p.NextDevice, o.NextDevice)
		o.Removed = mergeGone(o.Removed, old.gone[p.Username])
		same := func(d Device) bool {
			x := o.Device(d.ID)
			return x != nil && x.Cert.AuthKey == d.Cert.AuthKey
		}
		// A New device since the last restore took every device the person
		// had, so it stands for those the database did not know too. And of
		// so many removed devices the oldest records are gone.
		all := len(o.Removed) >= MaxRemoved || !slices.ContainsFunc(p.Devices, same) &&
			slices.ContainsFunc(o.Removed, func(g GoneDevice) bool { return ok && g.By == 0 && g.Removed >= old.restored })
		for _, d := range slices.Clone(p.Devices) {
			if same(d) {
				continue
			}
			g := o.Gone(d.ID)
			if never, blind := old.neverKnew(d.Joined); never && g == nil && o.Device(d.ID) == nil && !all {
				// Added in a time a restore took out.
				if ok {
					r.DevicesBack++
				}
				r.Blind = r.Blind || blind
				continue
			}
			// Removed since, alone or with a New device.
			if g != nil && g.Removed > 0 {
				p.remove(d.ID, g.Removed, 0)
				last := &p.Removed[len(p.Removed)-1]
				last.By, last.Label, last.ByLabel = g.By, g.Label, g.ByLabel
			} else {
				p.remove(d.ID, now, 0)
			}
			if err := dropQueued(tx, p.Username, func(e proto.Envelope) bool { return e.ToDevice == d.ID }); err != nil {
				return err
			}
			r.DevicesRemoved++
		}
		p.Removed = mergeGone(p.Removed, o.Removed)
		if p.State == Active && len(p.Devices) == 0 {
			// Every device went since: they join again with a new invite.
			p.State = Invited
		}
		if err := put(tx, bucketPeople, p.Username, p); err != nil {
			return err
		}
	}

	// People who joined since are not in the copy; the numbers their devices
	// had stay taken, for when they are invited again.
	floor, floors, err := deviceFloors(tx)
	if err != nil {
		return err
	}
	floor = max(floor, old.floor)
	for u, f := range old.floors {
		floors[u] = max(floors[u], f)
	}
	// So do the records of the devices they lost.
	gone, err := lostRemoved(tx)
	if err != nil {
		return err
	}
	for u, g := range old.gone {
		gone[u] = mergeGone(gone[u], g)
	}
	for u, o := range old.people {
		if tx.Bucket(bucketPeople).Get([]byte(u)) == nil && tx.Bucket(bucketLeft).Get([]byte(u)) == nil && o.HadDevice() {
			floors[u] = max(floors[u], o.NextDevice)
			if len(o.Removed) > 0 {
				gone[u] = mergeGone(gone[u], o.Removed)
			}
		}
	}
	if err := putDeviceFloors(tx, floor, floors); err != nil {
		return err
	}
	if err := put(tx, bucketMeta, "lost-removed", gone); err != nil {
		return err
	}

	if err := keepPartnerRemovals(tx, old, now, r); err != nil {
		return err
	}
	if err := endPartnersMadeSince(tx, old, now, r); err != nil {
		return err
	}
	return keepAdminRemovals(tx, old, r)
}

// endPartnersMadeSince ends what the copy does not know: a partner connected,
// asked or asking since it was made is told the connection ended, and its
// keys are kept, so a request it sends is answered that there is none. The
// keys kept in the replaced database stay kept.
func endPartnersMadeSince(tx *bolt.Tx, old *replaced, now int64, r *Restored) error {
	for _, d := range sortedKeys(old.conns) {
		if tx.Bucket(bucketConnections).Get([]byte(d)) != nil {
			continue
		}
		c := old.conns[d]
		if err := keepEnded(tx, c, now); err != nil {
			return err
		}
		if err := put(tx, bucketOwed, d, Owed{What: OweDisconnect, Conn: c, Since: now}); err != nil {
			return err
		}
		r.ConnectedSince = append(r.ConnectedSince, d)
	}
	for _, d := range sortedKeys(old.ended) {
		if e, err := get[endedKeys](tx, bucketEnded, d); err == nil && e.Until >= old.ended[d].Until {
			continue
		}
		if err := put(tx, bucketEnded, d, old.ended[d]); err != nil {
			return err
		}
	}
	return nil
}

// keepPartnerRemovals ends in tx every connection the replaced database no
// longer has, and makes no connection more trusted than either database
// shows it.
func keepPartnerRemovals(tx *bolt.Tx, old *replaced, now int64, r *Restored) error {
	conns, err := allConnections(tx)
	if err != nil {
		return err
	}
	trusted := func(c Connection) bool { return c.State == Connected || c.State == KeyChanged }
	for _, c := range conns {
		o, ok := old.conns[c.Domain]
		if !ok {
			// Disconnected since, or connected in a time a restore took out,
			// which ended it. The replaced database has the keys of every
			// connection that ended in it, and told the partner, or owes it
			// that; one it never knew is told now, also when an earlier one
			// with the same partner had ended.
			e := old.ended[c.Domain]
			if told := e.Until-int64(EndedKeep/time.Second) >= c.Created; !told && c.State != Incoming {
				if err := keepEnded(tx, c, now); err != nil {
					return err
				}
				if err := put(tx, bucketOwed, c.Domain, Owed{What: OweDisconnect, Conn: c, Since: now}); err != nil {
					return err
				}
			}
			_ = tx.Bucket(bucketDirectory).Delete([]byte(c.Domain))
			dropHeld(tx, c.Domain)
			if err := tx.Bucket(bucketConnections).Delete([]byte(c.Domain)); err != nil {
				return err
			}
			if never, _ := old.neverKnew(c.Created); never {
				r.EndedBefore = append(r.EndedBefore, c.Domain)
			} else {
				r.Disconnected = append(r.Disconnected, c.Domain)
			}
			continue
		}
		people := []string{}
		for _, u := range c.People {
			// Someone who comes back was never taken off the list.
			if o.Allows(u) || trusted(o) && slices.Contains(r.Back, u) {
				people = append(people, u)
			}
		}
		switch {
		case trusted(c) && o.State == Outgoing && o.Created == c.Created && o.Key != c.Key:
			// A newer key was accepted since, and the partner asked again
			// with it: the copy's older key is trusted no more, until the
			// admin accepts the newer again.
			c.State, c.NewKey, c.NewName, c.NewServer = KeyChanged, o.Key, o.Name, o.Server
			r.Paused = append(r.Paused, c.Domain)
		case trusted(c) && !trusted(o):
			// Ended since and asked for again: only the request stands.
			c = o
			_ = tx.Bucket(bucketDirectory).Delete([]byte(c.Domain))
			r.Disconnected = append(r.Disconnected, c.Domain)
		case trusted(c) && o.Key != c.Key:
			// A newer key was accepted since: the copy's older one is
			// trusted no more, until the admin accepts the newer again.
			c.State, c.NewKey, c.NewName, c.NewServer = KeyChanged, o.Key, o.Name, o.Server
			r.Paused = append(r.Paused, c.Domain)
		case trusted(c) && o.State == KeyChanged && c.State != KeyChanged:
			c.State, c.NewKey, c.NewName, c.NewServer = KeyChanged, o.NewKey, o.NewName, o.NewServer
			r.Paused = append(r.Paused, c.Domain)
		}
		c.People = people
		if err := put(tx, bucketConnections, c.Domain, c); err != nil {
			return err
		}
	}
	// Partners we still owed the end of a connection are still told: the
	// restore ended theirs too, as the replaced database had no record.
	for _, d := range sortedKeys(old.owed) {
		if o := old.owed[d]; o.What == OweDisconnect {
			if err := put(tx, bucketOwed, d, o); err != nil {
				return err
			}
		}
	}
	// Requests declined since stay refused, and as long.
	for _, owner := range sortedKeys(old.declined) {
		if until, err := get[int64](tx, bucketDeclined, owner); err == nil && until >= old.declined[owner] {
			continue
		}
		if err := put(tx, bucketDeclined, owner, old.declined[owner]); err != nil {
			return err
		}
	}
	return nil
}

// keepAdminRemovals keeps an admin's credentials only where the replaced
// database has the same password and authenticator, and then without the
// recovery codes spent since; otherwise the admin resets before signing in. Reset codes spent since stay spent.
func keepAdminRemovals(tx *bolt.Tx, old *replaced, r *Restored) error {
	admins, err := allAdmins(tx)
	if err != nil {
		return err
	}
	for _, a := range admins {
		o, ok := old.admins[a.Username]
		if ok && bytes.Equal(a.Salt, o.Salt) && bytes.Equal(a.Sum, o.Sum) && bytes.Equal(a.Seed, o.Seed) && !o.MustReset {
			a.Recovery = o.Recovery
			a.LastCounter = max(a.LastCounter, o.LastCounter)
		} else {
			a.MustReset = true
			r.AdminReset = true
		}
		if err := put(tx, bucketAdmins, a.Username, a); err != nil {
			return err
		}
	}
	sp, err := spentCodes(tx)
	if err != nil {
		return err
	}
	for k, until := range old.spent {
		sp[k] = max(sp[k], until)
	}
	return put(tx, bucketMeta, "reset-spent", sp)
}

// moveNumbersOn is for a copy put back with nothing to tell what happened
// since: every device number moves on by RestoreGap, for everyone in the copy
// and anyone new, and the admin resets before signing in.
func moveNumbersOn(tx *bolt.Tx, r *Restored) error {
	people, err := allPeople(tx)
	if err != nil {
		return err
	}
	on := func(n uint32) uint32 { return min(max(n, 1)+RestoreGap, proto.MaxDeviceID+1) }
	for _, p := range people {
		p.NextDevice = on(p.NextDevice)
		if err := put(tx, bucketPeople, p.Username, p); err != nil {
			return err
		}
		r.People++
		r.Devices += len(p.Devices)
	}
	floor, floors, err := deviceFloors(tx)
	if err != nil {
		return err
	}
	for u, f := range floors {
		floors[u] = on(f)
	}
	if err := putDeviceFloors(tx, min(on(floor), maxFloor), floors); err != nil {
		return err
	}
	conns, err := allConnections(tx)
	if err != nil {
		return err
	}
	for _, c := range conns {
		if c.State == Connected || c.State == KeyChanged {
			r.Partners = append(r.Partners, c.Domain)
		}
	}
	admins, err := allAdmins(tx)
	if err != nil {
		return err
	}
	for _, a := range admins {
		a.MustReset = true
		r.AdminReset = true
		if err := put(tx, bucketAdmins, a.Username, a); err != nil {
			return err
		}
	}
	return nil
}

// dropAllInvites stops every invite in the copy, spent or not: one used since
// would work again. People invited and not joined get a new invite.
func dropAllInvites(tx *bolt.Tx) error {
	if err := dropInvitesWhere(tx, func(invite) bool { return true }); err != nil {
		return err
	}
	people, err := allPeople(tx)
	if err != nil {
		return err
	}
	for _, p := range people {
		if p.InviteExpires == 0 {
			continue
		}
		p.InviteExpires = 0
		if err := put(tx, bucketPeople, p.Username, p); err != nil {
			return err
		}
	}
	return nil
}

func allPeople(tx *bolt.Tx) ([]Person, error) {
	var out []Person
	err := tx.Bucket(bucketPeople).ForEach(func(_, v []byte) error {
		var p Person
		err := jsonUnmarshal(v, &p)
		out = append(out, p)
		return err
	})
	return out, err
}

func allConnections(tx *bolt.Tx) ([]Connection, error) {
	var out []Connection
	err := tx.Bucket(bucketConnections).ForEach(func(_, v []byte) error {
		var c Connection
		err := jsonUnmarshal(v, &c)
		out = append(out, c)
		return err
	})
	return out, err
}

func allAdmins(tx *bolt.Tx) ([]Admin, error) {
	var out []Admin
	err := tx.Bucket(bucketAdmins).ForEach(func(_, v []byte) error {
		var a Admin
		err := jsonUnmarshal(v, &a)
		out = append(out, a)
		return err
	})
	return out, err
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// keepReplaced keeps the database a copy is about to replace in the folder of
// copies, so the restore can be undone, and what that database holds goes
// within seven days, as from any copy. One read as this organization's
// becomes a sealed copy made now, which restore takes back; any other is kept
// as it was. Either is named for now by linkReplaced, never a daily copy's
// name, which a copy made in the same second holds, and the backups service
// removes it seven days on. It returns where it is kept, and whether that is
// a copy.
func keepReplaced(root *os.Root, dir string, read bool, aead cipher.AEAD, sealing []byte, now time.Time) (string, bool, error) {
	folder, err := copiesFolder(root)
	if err != nil {
		return "", false, err
	}
	defer folder.Close()
	if !read {
		name, err := linkReplaced(func(name string) error { return root.Link("mohur.db", filepath.Join(CopiesFolder, name)) }, now)
		if err != nil {
			return "", false, err
		}
		syncDir(folder)
		return filepath.Join(dir, CopiesFolder, name), false, nil
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", false, err
	}
	// The database is read from a copy of the file, as readReplaced reads
	// it, and written as a copy is, through the folder.
	src := ".mohur-replaced-" + hex.EncodeToString(random[:16])
	defer func() { _ = root.Remove(src) }()
	if err := copyWithin(root, "mohur.db", src); err != nil {
		return "", false, err
	}
	partial := PartialPrefix + hex.EncodeToString(random[16:])
	defer func() { _ = folder.Remove(partial) }() // gone once linked; removed if anything failed
	err = guarded(func() error {
		db, err := bolt.Open(filepath.Join(dir, src), 0o600, &bolt.Options{Timeout: time.Second, ReadOnly: true})
		if err != nil {
			return err
		}
		defer db.Close()
		_, err = makeKept(db, sealing, folder, partial, now)
		return err
	})
	if err != nil {
		return "", false, err
	}
	if _, _, err := checkCopy(filepath.Join(dir, CopiesFolder, partial), aead, sealing); err != nil {
		return "", false, err
	}
	if err := ownLike(folder, partial); err != nil {
		return "", false, err
	}
	name, err := linkReplaced(func(name string) error { return folder.Link(partial, name) }, now)
	if err != nil {
		return "", false, err
	}
	syncDir(folder)
	return filepath.Join(dir, CopiesFolder, name), true, nil
}

// linkReplaced links the database a restore at now replaced to the first
// free name for it: ReplacedName(now), then with -2, -3 and on, so restores
// in one second each keep theirs. A link never replaces a file.
func linkReplaced(link func(name string) error, now time.Time) (string, error) {
	base := strings.TrimSuffix(ReplacedName(now), ".db")
	for i := 1; i <= maxReplaced; i++ {
		name := base + ".db"
		if i > 1 {
			name = fmt.Sprintf("%s-%d.db", base, i)
		}
		err := link(name)
		if !errors.Is(err, fs.ErrExist) {
			return name, err
		}
	}
	return "", fmt.Errorf("%s.db and the next %d names are taken", base, maxReplaced-1)
}

// maxReplaced is how many restores in one second keep what they replaced.
const maxReplaced = 99

// makeKept makes the copy of a replaced database. Tests only change it.
var makeKept = makeCopy

// copiesFolder opens the folder of copies in root, made as the backups
// service makes it when there is none: for the server's account only.
func copiesFolder(root *os.Root) (*os.Root, error) {
	switch info, err := root.Lstat(CopiesFolder); {
	case errors.Is(err, os.ErrNotExist):
		if err := root.Mkdir(CopiesFolder, 0o700); err != nil {
			return nil, err
		}
		if err := ownLike(root, CopiesFolder); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	case !info.IsDir():
		return nil, fmt.Errorf("%s is not a folder", CopiesFolder)
	}
	return root.OpenRoot(CopiesFolder)
}
