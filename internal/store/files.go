package store

import (
	"encoding/json"
	"errors"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// The files waiting here are bounded, so no one person, and no one partner,
// can fill this server's disk (S15, S51). One sender may have SenderFiles
// bytes waiting, and all of one partner's people together PartnerFiles; and
// a file must leave FileReserve free on the disk, so mail, backups and
// updates go on when files cannot. A file counts from its upload until it
// goes: once a partner's server took it, when its recipient leaves, or
// proto.QueueLifetime after it came.
const (
	SenderFiles  = 5 << 30
	PartnerFiles = 20 << 30
	FileReserve  = 2 << 30
)

// FileLimits are the bounds on the files waiting here, and how the room left
// on their disk is read: known is false where it cannot be.
type FileLimits struct {
	Sender  int64
	Partner int64
	Reserve uint64
	Free    func() (room uint64, known bool)
}

// Why a file was not taken.
var (
	// ErrSenderFiles is a file that would take its sender's files waiting
	// here past FileLimits.Sender.
	ErrSenderFiles = errors.New("the sender's files waiting here are at their limit")
	// ErrPartnerFiles is a file that would take the files of its sender's
	// organization past FileLimits.Partner.
	ErrPartnerFiles = errors.New("the partner's files waiting here are at their limit")
	// ErrNoRoom is a file that would leave less than FileLimits.Reserve on
	// the disk.
	ErrNoRoom = errors.New("the disk is short of room for files")
	// ErrNotHere is a file for, or from, someone here who is not active as it
	// is recorded.
	ErrNotHere = errors.New("the person here is not active")
)

// SetFileLimits replaces the bounds on files; tests only. Uploads that begin
// after it are held to it.
func (s *Store) SetFileLimits(l FileLimits) { s.fileLimits.Store(&l) }

// FileLimits returns the bounds on files.
func (s *Store) FileLimits() FileLimits { return *s.fileLimits.Load() }

// defaultFileLimits are the bounds on the files in dir.
func defaultFileLimits(dir string) FileLimits {
	return FileLimits{Sender: SenderFiles, Partner: PartnerFiles, Reserve: FileReserve,
		Free: func() (uint64, bool) { return FreeSpace(dir) }}
}

// room is what a file coming in holds of the bounds, until it is given back.
type room struct {
	s    *Store
	keys []string
	size int64
}

// giveLocked gives the room back, with s.files held; once given, it gives
// nothing more.
func (r *room) giveLocked() {
	for _, k := range r.keys {
		if r.s.coming[k] -= r.size; r.s.coming[k] == 0 {
			delete(r.s.coming, k)
		}
	}
	r.size = 0
}

// give gives the room back of a file refused.
func (r *room) give() {
	r.s.files.Lock()
	defer r.s.files.Unlock()
	r.giveLocked()
}

// recordFile runs the change that records a file and gives back the room
// it held, with s.files held throughout, so no check between the two sees
// its bytes twice or not at all.
func (s *Store) recordFile(r *room, record func(*bolt.Tx) error) error {
	s.files.Lock()
	defer s.files.Unlock()
	defer r.giveLocked()
	return s.db.Update(record)
}

// holdRoom checks that a file of size bytes from a sender fits within the
// bounds, counting the files recorded and those still coming in, and holds
// its room until it is given back: in the same step that records the file,
// with s.files held, so no check sees its bytes twice or not at all, or as
// soon as the file is refused. So two uploads that begin together cannot
// both take the last of a bound. A sender at a domain other than this
// organization's is a partner's person.
func (s *Store) holdRoom(from string, size int64) (*room, error) {
	_, domain, err := proto.Address(from)
	if err != nil || size < 0 {
		return nil, ErrRefused
	}
	l := s.FileLimits()
	s.files.Lock()
	defer s.files.Unlock()
	var mine, theirs int64
	partner := false
	err = s.db.View(func(tx *bolt.Tx) error {
		o, err := get[Org](tx, bucketMeta, "org")
		partner = err != nil || domain != o.Domain
		return tx.Bucket(bucketBlobs).ForEach(func(_, v []byte) error {
			var b Blob
			if json.Unmarshal(v, &b) != nil {
				return nil
			}
			if b.From == from {
				mine += b.Size
			}
			if partner {
				if _, d, err := proto.Address(b.From); err == nil && d == domain {
					theirs += b.Size
				}
			}
			return nil
		})
	})
	if err != nil {
		return nil, storageError(err)
	}
	group := "@" + domain
	switch {
	case mine+s.coming[from]+size > l.Sender:
		return nil, ErrSenderFiles
	case partner && theirs+s.coming[group]+size > l.Partner:
		return nil, ErrPartnerFiles
	}
	if room, known := l.Free(); known && room < l.Reserve+uint64(s.coming[""]+size) { // #nosec G115 -- sizes held are never negative
		return nil, ErrNoRoom
	}
	r := &room{s: s, keys: []string{from, group, ""}, size: size}
	for _, k := range r.keys {
		s.coming[k] += size
	}
	return r, nil
}

// activeHere reports whether an address names someone active here, or
// someone elsewhere, whom this server does not answer for.
func activeHere(tx *bolt.Tx, address string) bool {
	user, domain, err := proto.Address(address)
	if err != nil {
		return false
	}
	o, err := get[Org](tx, bucketMeta, "org")
	if err != nil || domain != o.Domain {
		return true
	}
	p, err := get[Person](tx, bucketPeople, user)
	return err == nil && p.State == Active
}
