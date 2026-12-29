package store

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

// Connection states.
const (
	Outgoing   = "outgoing"    // we asked; waiting for them
	Incoming   = "incoming"    // they asked; waiting for our admin
	Connected  = "connected"   // both accepted
	KeyChanged = "key-changed" // their key no longer matches; paused until our admin accepts it
)

// Connection is a partner organization.
type Connection struct {
	Domain  string `json:"domain"`
	Name    string `json:"name"`
	Server  string `json:"server"`
	Key     string `json:"key"`
	State   string `json:"state"`
	Created int64  `json:"created"`
	Updated int64  `json:"updated"`
	// Since is when the partner came to stand as it does: connected, or
	// asked by either side. A changed key pauses that and does not move it.
	// Records from before it was kept have none until the next step.
	Since int64 `json:"since,omitempty"`
	// NewKey, NewName and NewServer hold what the partner shows now when its
	// key no longer matches the pinned one.
	NewKey    string `json:"newKey,omitempty"`
	NewName   string `json:"newName,omitempty"`
	NewServer string `json:"newServer,omitempty"`
	// Paused is the state a key change paused: Connected, empty in records
	// from before, or Outgoing, our request.
	Paused  string `json:"paused,omitempty"`
	Checked int64  `json:"checked"`
	// Taken is when the partner took our request, which it keeps for
	// IncomingKeep; none while it has not, or in records from before.
	Taken int64 `json:"taken,omitempty"`
	// AddUs says that the partner cannot check us from a request, so it
	// keeps none of ours: its admin has to add us.
	AddUs bool `json:"addUs,omitempty"`
	// Version is what the partner's answers or requests showed of its
	// Mohur: empty when it takes our requests or nothing certain was seen,
	// VersionOlder or VersionNewer.
	Version string `json:"version,omitempty"`
	// People are the usernames here who may write with this partner. No one
	// may until an admin chooses them, so a new person is never shown to a
	// partner by surprise. Each side decides only for its own people; the
	// partner never sees this list, only its result.
	People []string `json:"people,omitempty"`
}

// become moves the connection to state. A pause for a changed key that ends in
// the state it had is no move (C122).
func (c *Connection) become(state string, now int64) {
	was := c.State
	if was == KeyChanged {
		if was = c.Paused; was == "" {
			was = Connected
		}
	}
	if was != state {
		c.Since = now
	}
	c.State = state
	if state != Outgoing {
		c.Taken, c.AddUs = 0, false
	}
}

// Unanswered reports whether c is a request of ours that its partner has not
// answered for as long as it keeps one, or could not be reached for as long as
// we try (OwedKeep): nothing waits there any more, and asking again sends a
// new one.
func (c Connection) Unanswered(now time.Time) bool {
	since := c.Taken
	if since == 0 {
		since = c.Since
	}
	if since == 0 {
		since = c.Created
	}
	return c.State == Outgoing && !c.AddUs && since+int64(IncomingKeep/time.Second) <= now.Unix()
}

// Allows reports whether the person here with this username may write with
// this partner and be written to by its people.
func (c Connection) Allows(username string) bool {
	return slices.Contains(c.People, username)
}

// MaxChosen bounds the people chosen for one partner.
const MaxChosen = 10000

// asSet returns the names in list once each, in order.
func asSet(list []string) []string {
	out := append([]string{}, list...)
	slices.Sort(out)
	return slices.Compact(out)
}

// replaces reports whether the list want takes the place of now. It does not
// when the two are the same, and is refused (ErrStale) when now is not the
// list was, on which want was decided.
func replaces(now, was, want []string) (bool, error) {
	now = asSet(now)
	if slices.Equal(now, asSet(want)) {
		return false, nil
	}
	if !slices.Equal(now, asSet(was)) {
		return false, ErrStale
	}
	return true, nil
}

// SetAccess sets who here may write with a partner: the chosen people, who
// must be people of this organization. An empty list means no one. was is
// the list the admin chose on; when another holds by now, nothing changes
// (ErrStale). It reports whether the list changed.
func (s *Store) SetAccess(domain string, was, people []string) (Connection, bool, error) {
	if len(people) > MaxChosen {
		return Connection{}, false, ErrRefused
	}
	var c Connection
	changed := false
	err := s.db.Update(func(tx *bolt.Tx) error {
		var err error
		if c, err = get[Connection](tx, bucketConnections, domain); err != nil {
			return err
		}
		if changed, err = replaces(c.People, was, people); err != nil || !changed {
			return err
		}
		c.People = asSet(people)
		for _, u := range c.People {
			if tx.Bucket(bucketPeople).Get([]byte(u)) == nil {
				return ErrRefused
			}
		}
		return put(tx, bucketConnections, domain, c)
	})
	return c, changed && err == nil, err
}

// SetPartners sets which partners one person here may write with: they are
// added to the chosen people of each partner named and taken off every other.
// It returns the domains whose lists changed. Unknown people or partners
// change nothing, and neither does a choice made on other partners (was)
// than the person has by now (ErrStale).
func (s *Store) SetPartners(username string, was, domains []string) ([]string, error) {
	var changed []string
	err := s.db.Update(func(tx *bolt.Tx) error {
		err := partnersStill(tx, username, was, domains)
		if err != nil {
			return err
		}
		changed, err = setPartners(tx, username, domains)
		return err
	})
	if err != nil {
		return nil, err
	}
	return changed, nil
}

// partnersStill refuses (ErrStale) a choice of partners for a person that
// was made on others than they have by now, unless it comes to the same.
func partnersStill(tx *bolt.Tx, username string, was, domains []string) error {
	var now []string
	err := tx.Bucket(bucketConnections).ForEach(func(_, v []byte) error {
		var c Connection
		if err := json.Unmarshal(v, &c); err != nil {
			return err
		}
		if c.Allows(username) {
			now = append(now, c.Domain)
		}
		return nil
	})
	if err != nil {
		return err
	}
	_, err = replaces(now, was, domains)
	return err
}

func setPartners(tx *bolt.Tx, username string, domains []string) ([]string, error) {
	if tx.Bucket(bucketPeople).Get([]byte(username)) == nil {
		return nil, ErrNotFound
	}
	b := tx.Bucket(bucketConnections)
	for _, d := range domains {
		if b.Get([]byte(d)) == nil {
			return nil, ErrRefused
		}
	}
	var updates []Connection
	err := b.ForEach(func(_, v []byte) error {
		var c Connection
		if err := json.Unmarshal(v, &c); err != nil {
			return err
		}
		want, has := slices.Contains(domains, c.Domain), slices.Contains(c.People, username)
		switch {
		case want && !has:
			if len(c.People) >= MaxChosen {
				return ErrRefused
			}
			c.People = append(c.People, username)
			slices.Sort(c.People)
		case !want && has:
			c.People = slices.DeleteFunc(c.People, func(u string) bool { return u == username })
		default:
			return nil
		}
		updates = append(updates, c)
		return nil
	})
	if err != nil {
		return nil, err
	}
	var changed []string
	for _, c := range updates {
		if err := put(tx, bucketConnections, c.Domain, c); err != nil {
			return nil, err
		}
		changed = append(changed, c.Domain)
	}
	return changed, nil
}

// forgetAccess takes a removed person off every partner's chosen list, so a
// new person who later gets the same username does not inherit it.
func forgetAccess(tx *bolt.Tx, username string) error {
	b := tx.Bucket(bucketConnections)
	var changed []Connection
	err := b.ForEach(func(_, v []byte) error {
		var c Connection
		if err := json.Unmarshal(v, &c); err != nil {
			return err
		}
		if i := slices.Index(c.People, username); i >= 0 {
			c.People = slices.Delete(c.People, i, i+1)
			changed = append(changed, c)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, c := range changed {
		if err := put(tx, bucketConnections, c.Domain, c); err != nil {
			return err
		}
	}
	return nil
}

// Connection returns one partner.
func (s *Store) Connection(domain string) (Connection, error) {
	var c Connection
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		c, err = get[Connection](tx, bucketConnections, domain)
		return err
	})
	return c, err
}

// Connections returns all partners.
func (s *Store) Connections() ([]Connection, error) {
	var out []Connection
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketConnections).ForEach(func(_, v []byte) error {
			var c Connection
			if err := json.Unmarshal(v, &c); err != nil {
				return err
			}
			out = append(out, c)
			return nil
		})
	})
	return out, err
}

// Ask records that our admin asked to connect to a verified organization. If
// that organization had already asked us with the same key, both sides have
// now agreed and the connection is made. If it asked with another key, it set
// up its server again since and may not know of that request, so ours replaces
// it. Asking again once a request went unanswered begins a new one.
func (s *Store) Ask(o proto.OrgDoc) (Connection, error) {
	now := s.now().Unix()
	var c Connection
	err := s.db.Update(func(tx *bolt.Tx) error {
		existing, err := get[Connection](tx, bucketConnections, o.Domain)
		switch {
		case err == ErrNotFound:
			c = Connection{Domain: o.Domain, Name: o.Name, Server: o.Server, Key: o.Key, State: Outgoing, Created: now, Since: now}
		case err != nil:
			return err
		case existing.State == Incoming && existing.Key == o.Key:
			c = existing
			c.become(Connected, now)
		case existing.State == Incoming:
			c = Connection{Domain: o.Domain, Name: o.Name, Server: o.Server, Key: o.Key, State: Outgoing, Created: now, Since: now, People: existing.People}
		case existing.State == Outgoing:
			c = existing
			if c.Key != o.Key || c.Unanswered(s.now()) {
				c.Since, c.Taken = now, 0
			}
			c.AddUs = false
			c.Name, c.Server, c.Key = o.Name, o.Server, o.Key
		default:
			return ErrRefused
		}
		// Our admin chose this organization: its owner may ask us again, and
		// what we owed it is moot.
		if err := tx.Bucket(bucketDeclined).Delete([]byte(Owner(o.Domain))); err != nil {
			return err
		}
		if err := forgetOwed(tx, o.Domain); err != nil {
			return err
		}
		c.Updated, c.Checked = now, now
		return put(tx, bucketConnections, c.Domain, c)
	})
	return c, err
}

// Asked records a verified organization's request. If our admin had already
// asked them with the same key, the connection is made. A new request is
// refused while its owner is declined (ErrRefused), and while another of
// the owner's requests or MaxIncoming in all wait (ErrTooMany); requests
// unanswered for IncomingKeep are dropped first.
func (s *Store) Asked(o proto.OrgDoc) (Connection, error) {
	now := s.now().Unix()
	var c Connection
	err := s.db.Update(func(tx *bolt.Tx) error {
		if err := dropOldRequests(tx, now); err != nil {
			return err
		}
		existing, err := get[Connection](tx, bucketConnections, o.Domain)
		switch {
		case err == ErrNotFound:
			if err := roomFor(tx, Owner(o.Domain), now); err != nil {
				return err
			}
			c = Connection{Domain: o.Domain, Name: o.Name, Server: o.Server, Key: o.Key, State: Incoming, Created: now, Since: now}
		case err != nil:
			return err
		case existing.Key != o.Key && (existing.State == Incoming || existing.State == Outgoing):
			// The asker set up its server again before an answer: the
			// earlier request came from, or went to, a server that is gone.
			// Nothing was trusted yet, so the new request replaces it.
			c = Connection{Domain: o.Domain, Name: o.Name, Server: o.Server, Key: o.Key, State: Incoming, Created: now, Since: now, People: existing.People}
		case existing.Key != o.Key:
			// A partner asks with another key: paused until our admin
			// accepts it.
			c = existing
			pause(&c, o)
		case existing.State == KeyChanged:
			// It asks with the key kept before the change: connected again.
			c = existing
			c.become(Connected, now)
			c.Name, c.Server = o.Name, o.Server
			c.NewKey, c.NewName, c.NewServer, c.Paused = "", "", "", ""
		case existing.State == Outgoing:
			c = existing
			c.become(Connected, now)
		case existing.State == Incoming, existing.State == Connected:
			c = existing
		default:
			return ErrRefused
		}
		// The partner asking now makes what we owed it moot.
		if err := forgetOwed(tx, o.Domain); err != nil {
			return err
		}
		c.Updated, c.Checked = now, now
		return put(tx, bucketConnections, c.Domain, c)
	})
	return c, err
}

// Accept makes an incoming request a connection.
func (s *Store) Accept(domain string) (Connection, error) {
	return s.change(domain, func(c *Connection) error {
		if c.State != Incoming {
			return ErrRefused
		}
		c.become(Connected, s.now().Unix())
		return nil
	})
}

// Accepted records the partner's acceptance of our request.
func (s *Store) Accepted(domain string) (Connection, error) {
	return s.change(domain, func(c *Connection) error {
		if c.State != Outgoing && c.State != Connected {
			return ErrRefused
		}
		c.become(Connected, s.now().Unix())
		return nil
	})
}

// RequestTaken records that the partner took our request c. One sent again
// while the partner keeps the first does not count anew.
func (s *Store) RequestTaken(c Connection) error {
	return s.request(c, func(now *Connection) {
		if now.Taken == 0 || now.Unanswered(s.now()) {
			now.Taken = s.now().Unix()
		}
		now.AddUs = false
	})
}

// RequestNeedsAdd records that the partner cannot check us from our request c,
// and its admin has to add us.
func (s *Store) RequestNeedsAdd(c Connection) error {
	return s.request(c, func(now *Connection) { now.Taken, now.AddUs = 0, true })
}

// request changes our request while it is still the one c was: to the same
// partner, with the same key. Nothing of the partner was verified, so when it
// was checked stays.
func (s *Store) request(c Connection, f func(*Connection)) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		now, err := get[Connection](tx, bucketConnections, c.Domain)
		if err != nil {
			return err
		}
		if now.State != Outgoing || now.Created != c.Created || now.Key != c.Key {
			return ErrStale
		}
		f(&now)
		return put(tx, bucketConnections, c.Domain, now)
	})
}

// RequestWithdrawn undoes a connection that Ask made from the partner's
// request, once the partner answers that it had withdrawn it: our own request
// waits for its admin instead.
func (s *Store) RequestWithdrawn(c Connection) (Connection, error) {
	return s.change(c.Domain, func(now *Connection) error {
		if now.State != Connected || now.Created != c.Created || now.Key != c.Key {
			return ErrStale
		}
		now.become(Outgoing, s.now().Unix())
		return nil
	})
}

// KeyMismatch pauses a connection, or our request, whose partner now shows
// another key, until our admin accepts it. A paused one shows the newest.
func (s *Store) KeyMismatch(o proto.OrgDoc) error {
	_, err := s.change(o.Domain, func(c *Connection) error {
		if c.Key == o.Key || (c.State != Connected && c.State != Outgoing && c.State != KeyChanged) {
			return ErrRefused
		}
		pause(c, o)
		return nil
	})
	return err
}

// pause holds connection c until our admin accepts the key o shows, and
// keeps the state it had.
func pause(c *Connection, o proto.OrgDoc) {
	if c.State != KeyChanged {
		c.Paused = c.State
	}
	c.State, c.NewKey, c.NewName, c.NewServer = KeyChanged, o.Key, o.Name, o.Server
}

// KeyBack ends the pause of a connection whose partner shows the key kept
// before the change again, and gives back the state it had.
func (s *Store) KeyBack(o proto.OrgDoc) (Connection, error) {
	return s.change(o.Domain, func(c *Connection) error {
		if c.State != KeyChanged || c.Key != o.Key {
			return ErrRefused
		}
		state := Connected
		if c.Paused == Outgoing {
			state = Outgoing
		}
		c.become(state, s.now().Unix())
		c.Name, c.Server = o.Name, o.Server
		c.NewKey, c.NewName, c.NewServer, c.Paused = "", "", "", ""
		return nil
	})
}

// TrustNewKey accepts the partner's new key after our admin reviewed it. A
// new key means the partner set up its server again and may not know us, so
// the connection is asked for anew and waits (Outgoing) for its answer. The
// people kept under the old key go, and a read begun before puts none back.
func (s *Store) TrustNewKey(domain, key string) (Connection, error) {
	var c Connection
	now := s.now().Unix()
	err := s.db.Update(func(tx *bolt.Tx) error {
		var err error
		c, err = get[Connection](tx, bucketConnections, domain)
		if err != nil {
			return err
		}
		if c.State != KeyChanged || c.NewKey != key {
			return ErrRefused
		}
		c.Key, c.Name, c.Server = c.NewKey, c.NewName, c.NewServer
		c.NewKey, c.NewName, c.NewServer, c.Paused, c.State, c.Since = "", "", "", "", Outgoing, now
		c.Taken, c.AddUs = 0, false
		// Another key is another server: what the old one showed of its
		// version says nothing of this one.
		c.Version = ""
		c.Updated, c.Checked = now, now
		if err := put(tx, bucketConnections, domain, c); err != nil {
			return err
		}
		d, _ := get[directoryEntry](tx, bucketDirectory, domain)
		return put(tx, bucketDirectory, domain, directoryEntry{Gen: d.Gen + 1})
	})
	return c, err
}

// What a partner's Mohur is, as far as this server can be sure.
const (
	// VersionOlder: it cannot check this server's requests; its admin must
	// update Mohur.
	VersionOlder = "older"
	// VersionNewer: it no longer takes this server's requests; this
	// server's admin must update Mohur.
	VersionNewer = "newer"
)

// SetVersion records what a partner's Mohur is, and reports whether that
// changed. It writes only then, and only for a partner that is still here.
func (s *Store) SetVersion(domain, version string) (bool, error) {
	if version != "" && version != VersionOlder && version != VersionNewer {
		return false, ErrRefused
	}
	if c, err := s.Connection(domain); err != nil || c.Version == version {
		return false, nil
	}
	changed := false
	err := s.db.Update(func(tx *bolt.Tx) error {
		c, err := get[Connection](tx, bucketConnections, domain)
		if changed = err == nil && c.Version != version; !changed {
			return nil
		}
		c.Version = version
		return put(tx, bucketConnections, domain, c)
	})
	return changed, err
}

// Checked records a successful re-check of a partner.
func (s *Store) Checked(o proto.OrgDoc) error {
	_, err := s.change(o.Domain, func(c *Connection) error {
		if c.Key != o.Key {
			return ErrRefused
		}
		c.Name, c.Server = o.Name, o.Server
		return nil
	})
	return err
}

func (s *Store) change(domain string, f func(*Connection) error) (Connection, error) {
	var c Connection
	err := s.db.Update(func(tx *bolt.Tx) error {
		var err error
		c, err = get[Connection](tx, bucketConnections, domain)
		if err != nil {
			return err
		}
		if err := f(&c); err != nil {
			return err
		}
		c.Updated, c.Checked = s.now().Unix(), s.now().Unix()
		return put(tx, bucketConnections, domain, c)
	})
	return c, err
}

// Disconnect removes a partner in any state, as when it ended the connection
// itself.
func (s *Store) Disconnect(domain string) error {
	_, err := s.DisconnectIf(domain, func(Connection) bool { return true })
	return err
}

// DisconnectIf removes a partner, its cached directory, any mail waiting for
// it with that mail's files, and what we owed it, and keeps its keys
// (EndedKeys). It does so only while the partner is still what the change was
// decided on, and otherwise changes nothing (ErrStale). It returns the
// partner as it was.
func (s *Store) DisconnectIf(domain string, still func(Connection) bool) (Connection, error) {
	var c Connection
	var freed []string
	now := s.now().Unix()
	err := s.db.Update(func(tx *bolt.Tx) error {
		var err error
		if c, err = get[Connection](tx, bucketConnections, domain); err != nil {
			return err
		}
		if !still(c) {
			return ErrStale
		}
		if err := keepEnded(tx, c, now); err != nil {
			return err
		}
		_ = tx.Bucket(bucketDirectory).Delete([]byte(domain))
		freed = dropHeld(tx, domain)
		if err := forgetOwed(tx, domain); err != nil {
			return err
		}
		return tx.Bucket(bucketConnections).Delete([]byte(domain))
	})
	if err == nil {
		s.removeBlobFiles(freed)
	}
	return c, err
}

type directoryEntry struct {
	Fetched int64          `json:"fetched"`
	People  []proto.Person `json:"people"`
	// Key is the partner's key that every signature in People was checked
	// with; none in a list from before it was kept.
	Key string `json:"key,omitempty"`
	// Gen changes whenever the list is marked old, so a read that began
	// before puts nothing back.
	Gen uint64 `json:"gen,omitempty"`
}

// SetDirectory caches a partner's people, read and checked with key by a
// read that began at generation gen (DirectoryGen). A list is kept only
// while the partner is still connected with that key and nothing marked the
// list old since the read began, so a read that ends after a disconnect, a
// new key or a change notice puts nothing back.
func (s *Store) SetDirectory(domain, key string, gen uint64, people []proto.Person) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		c, err := get[Connection](tx, bucketConnections, domain)
		if err != nil {
			return err
		}
		if c.State != Connected || c.Key != key {
			return ErrNotFound
		}
		old, err := get[directoryEntry](tx, bucketDirectory, domain)
		if err != nil && err != ErrNotFound {
			return err
		}
		if old.Gen != gen {
			return ErrNotFound
		}
		return put(tx, bucketDirectory, domain, directoryEntry{Fetched: s.now().Unix(), People: people, Key: key, Gen: gen})
	})
}

// DirectoryGen is the generation of a partner's cached people, which a read
// notes as it begins.
func (s *Store) DirectoryGen(domain string) uint64 {
	var d directoryEntry
	_ = s.db.View(func(tx *bolt.Tx) error {
		var err error
		d, err = get[directoryEntry](tx, bucketDirectory, domain)
		return err
	})
	return d.Gen
}

// StaleDirectory marks a partner's cached people as old, so they are read
// again, and keeps them for as long as the partner cannot be read. A read
// that began before puts nothing back.
func (s *Store) StaleDirectory(domain string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		if tx.Bucket(bucketConnections).Get([]byte(domain)) == nil {
			return ErrNotFound
		}
		d, err := get[directoryEntry](tx, bucketDirectory, domain)
		if err != nil && err != ErrNotFound {
			return err
		}
		d.Fetched = 0
		d.Gen++
		return put(tx, bucketDirectory, domain, d)
	})
}

// Directory returns a partner's cached people and when they were fetched.
func (s *Store) Directory(domain string) ([]proto.Person, time.Time, error) {
	var d directoryEntry
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		d, err = get[directoryEntry](tx, bucketDirectory, domain)
		return err
	})
	return d.People, time.Unix(d.Fetched, 0), err
}

// CheckedPeople returns a partner's cached people when their signatures were
// checked with key, so those that still stand need no second check.
func (s *Store) CheckedPeople(domain, key string) []proto.Person {
	var d directoryEntry
	_ = s.db.View(func(tx *bolt.Tx) error {
		var err error
		d, err = get[directoryEntry](tx, bucketDirectory, domain)
		return err
	})
	if key == "" || d.Key != key {
		return nil
	}
	return d.People
}

// DropDirectory forgets a partner's cached people, so they are read again.
func (s *Store) DropDirectory(domain string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketDirectory).Delete([]byte(domain))
	})
}
