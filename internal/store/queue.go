package store

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

type queued struct {
	Env     proto.Envelope `json:"env"`
	Expires int64          `json:"expires"`
}

// Mail is an envelope for one of this server's people, and when its sender's
// server took it.
type Mail struct {
	Env  proto.Envelope
	Sent time.Time
}

// errDeviceFull is a device that has too much waiting to take one more from
// this sender: in all, from the sender or from the sender's organization.
var errDeviceFull = errors.New("the device has too much waiting")

// enqueue stores one envelope in tx until its recipient's device fetches it,
// and at most QueueLifetime from when its sender's server took it: mail that
// first waited there for this server to be reachable waits here only for what
// is left of its time. counts keeps how much waits for each device in tx.
func (s *Store) enqueue(tx *bolt.Tx, m Mail, counts map[string]*waits) (string, error) {
	e := m.Env
	user, _, err := proto.Address(e.To)
	if err != nil {
		return "", ErrRefused
	}
	now := s.now()
	sent := m.Sent
	if sent.After(now) {
		sent = now
	}
	expires := sent.Add(proto.QueueLifetime)
	if !expires.After(now) {
		return user, ErrExpired
	}
	p, err := get[Person](tx, bucketPeople, user)
	if err != nil || p.State != Active {
		return user, ErrNotFound
	}
	if p.Device(e.ToDevice) == nil {
		return user, ErrNoDevice
	}
	b, err := tx.Bucket(bucketQueue).CreateBucketIfNotExists([]byte(user))
	if err != nil {
		return user, err
	}
	raw, err := json.Marshal(queued{Env: e, Expires: expires.Unix()})
	if err != nil {
		return user, err
	}
	at := fmt.Sprintf("%s/%d", user, e.ToDevice)
	w := counts[at]
	if w == nil {
		w = waitingFor(b, e.ToDevice)
		counts[at] = w
	}
	if !w.take(e, len(raw)) {
		return user, errDeviceFull
	}
	seq, err := b.NextSequence()
	if err != nil {
		return user, err
	}
	return user, b.Put(queueKey(e, seq, len(raw)), raw)
}

// Enqueue stores one envelope for a local recipient. ErrExpired means nothing
// was left of its time, ErrNoDevice that its device is gone and ErrFull that
// its device has too much waiting, in all or from this sender (MaxQueued).
func (s *Store) Enqueue(e proto.Envelope, sent time.Time) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		_, err := s.enqueue(tx, Mail{Env: e, Sent: sent}, map[string]*waits{})
		if errors.Is(err, errDeviceFull) {
			return ErrFull
		}
		return err
	})
}

// Every names one of this server's people whose devices must all be among
// those mail is for, but for the ones in But.
type Every struct {
	Address string
	But     []uint32
}

// MissedError is mail that leaves out devices its recipients have, by
// address. Nothing of it was stored.
type MissedError struct{ Devices map[string][]uint32 }

func (e *MissedError) Error() string { return "the mail leaves out devices its recipients have" }

// EnqueueAll stores envelopes for this server's people in one change: all of
// them, less those left out, or none. Left out are an envelope whose time is
// over, one for a device its recipient no longer has, and one for a device
// that has too much waiting, in all or from its sender (MaxQueued). It
// returns the people who got mail, and the addresses that got none from one
// of the senders because every device it was sent to was too full for it.
//
// fromApp is for mail from this server's own people, whose app keeps what is
// not taken and tries again: a recipient who has no device now is
// ErrNotFound, so the app reads the directory again, and one whose devices
// are all too full for it is ErrFull, so the app waits; a copy for the
// sender's own devices is only left out. For mail from a partner, a person
// between devices has none, and their mail is left out like mail for a
// removed one.
//
// every names the people whose devices must all be among those the mail is
// for. A device one of them has and it leaves out is a *MissedError. It is
// looked at in the same change, so a device added just before this misses
// nothing.
func (s *Store) EnqueueAll(mail []Mail, fromApp bool, every ...Every) (got, full []string, err error) {
	err = s.db.Update(func(tx *bolt.Tx) error {
		got, full = nil, nil
		if err := missed(tx, mail, every); err != nil {
			return err
		}
		counts := map[string]*waits{}
		// By sender and recipient: a partner's request may carry mail from
		// several people, and one of them may be at their bound alone.
		type pair struct{ from, to string }
		stored, refused := map[pair]bool{}, map[pair]bool{}
		people := map[string]bool{}
		for _, m := range mail {
			user, err := s.enqueue(tx, m, counts)
			switch {
			case err == nil:
				stored[pair{m.Env.From, m.Env.To}] = true
				if !people[user] {
					people[user] = true
					got = append(got, user)
				}
			case errors.Is(err, errDeviceFull):
				refused[pair{m.Env.From, m.Env.To}] = true
			case errors.Is(err, ErrExpired), errors.Is(err, ErrNoDevice):
			case errors.Is(err, ErrNotFound) && !fromApp:
			default:
				return err
			}
		}
		for _, m := range mail {
			p := pair{m.Env.From, m.Env.To}
			if !refused[p] || stored[p] || p.to == p.from {
				continue
			}
			if fromApp {
				return ErrFull
			}
			if !slices.Contains(full, p.to) {
				full = append(full, p.to)
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return got, full, nil
}

// missed is a *MissedError when mail leaves out devices of the people in
// every. Someone who is not here now is left to enqueue.
func missed(tx *bolt.Tx, mail []Mail, every []Every) error {
	envs := make([]proto.Envelope, len(mail))
	for i, m := range mail {
		envs[i] = m.Env
	}
	devices := map[string][]uint32{}
	for _, want := range every {
		user, _, err := proto.Address(want.Address)
		if err != nil {
			return ErrRefused
		}
		p, err := get[Person](tx, bucketPeople, user)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if out := proto.LeftOut(envs, want.Address, p.DeviceIDs(), want.But); len(out) > 0 {
			devices[want.Address] = out
		}
	}
	if len(devices) > 0 {
		return &MissedError{Devices: devices}
	}
	return nil
}

// Waiting is how many bytes of mail are kept for a person's device.
func (s *Store) Waiting(user string, device uint32) (n int64, err error) {
	err = s.db.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket(bucketQueue).Bucket([]byte(user)); b != nil {
			n = waitingFor(b, device).all.bytes
		}
		return nil
	})
	return n, err
}

// Inbox returns up to limit waiting envelopes for a person's device, oldest
// first, and no more than most bytes of them, but always the first.
func (s *Store) Inbox(user string, device uint32, limit, most int) ([]proto.Envelope, error) {
	var out []proto.Envelope
	size := 0
	now := s.now().Unix()
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketQueue).Bucket([]byte(user))
		if b == nil {
			return nil
		}
		p := devicePrefix(device)
		c := b.Cursor()
		for k, v := c.Seek(p); k != nil && bytes.HasPrefix(k, p) && len(out) < limit; k, v = c.Next() {
			var q queued
			if err := json.Unmarshal(v, &q); err != nil {
				return err
			}
			if q.Expires > now && q.Env.ToDevice == device {
				if size += len(v); size > most && len(out) > 0 {
					return nil
				}
				out = append(out, q.Env)
			}
		}
		return nil
	})
	return out, err
}

// Ack deletes delivered envelopes by id. A device acknowledges only its own:
// an id of an envelope for another of the person's devices is ignored.
func (s *Store) Ack(user string, device uint32, ids []string) error {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketQueue).Bucket([]byte(user))
		if b == nil {
			return nil
		}
		var drop [][]byte
		p := devicePrefix(device)
		c := b.Cursor()
		for k, v := c.Seek(p); k != nil && bytes.HasPrefix(k, p); k, v = c.Next() {
			var q queued
			if json.Unmarshal(v, &q) == nil && want[q.Env.ID] && q.Env.ToDevice == device {
				drop = append(drop, append([]byte(nil), k...))
			}
		}
		for _, k := range drop {
			if err := b.Delete(k); err != nil {
				return err
			}
		}
		return nil
	})
}

// dropQueued deletes the envelopes waiting for a person that match.
func dropQueued(tx *bolt.Tx, user string, match func(proto.Envelope) bool) error {
	b := tx.Bucket(bucketQueue).Bucket([]byte(user))
	if b == nil {
		return nil
	}
	var drop [][]byte
	err := b.ForEach(func(k, v []byte) error {
		var q queued
		if json.Unmarshal(v, &q) != nil || match(q.Env) {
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

// Blob is an encrypted file waiting for its recipient.
type Blob struct {
	ID      string `json:"id"`
	To      string `json:"to"`
	From    string `json:"from"`
	Size    int64  `json:"size"`
	Created int64  `json:"created"`
	// Own means the sender's other devices were sent this file too, so it
	// stays here after it reached its recipient, until the sweep takes it
	// QueueLifetime after it came.
	Own bool `json:"own,omitempty"`
	// Held counts the envelopes waiting here for a partner that name this
	// file. It stays until the last of them has gone or was dropped.
	Held int `json:"held,omitempty"`
}

// ErrStorage is this server failing to store something, such as a full disk.
// It passes, so whoever sent it may try again later.
var ErrStorage = errors.New("this server could not store it")

func storageError(err error) error { return fmt.Errorf("%w: %w", ErrStorage, err) }

// errReader keeps the error of the reader it wraps, so a sender that stops or
// sends too much is told apart from a disk that fails.
type errReader struct {
	r   io.Reader
	err error
}

func (e *errReader) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil && err != io.EOF {
		e.err = err
	}
	return n, err
}

// partSuffix ends the name of a file still being received. Each upload has a
// name of its own, so two uploads of one file, or one cut off when the server
// stopped, never stand in each other's way.
const partSuffix = ".part"

// PutBlob stores a file from r as a blob for a recipient. size is the length
// its sender declared, or -1 when it declared none, which counts as
// proto.MaxBlob; no more than that is read. ErrRefused is a bad id, an empty
// or too large file or a sender that stopped; ErrExists is a file stored
// meanwhile under the same id; ErrSenderFiles, ErrPartnerFiles and ErrNoRoom
// are a file past the bounds on files (FileLimits), refused before a byte is
// read; ErrNotHere is a file for, or from, someone here who is not active
// as it is recorded; ErrStorage is this server failing to keep it.
func (s *Store) PutBlob(id, from, to string, size int64, r io.Reader) (Blob, error) {
	return s.putBlob(id, from, to, size, r, nil)
}

// PutBlobSum is PutBlob for a file whose SHA-256 its sender signed: a file
// that hashes otherwise is removed before it is recorded, as ErrHash.
func (s *Store) PutBlobSum(id, from, to string, size int64, r io.Reader, sum []byte) (Blob, error) {
	if len(sum) != sha256.Size {
		return Blob{}, ErrHash
	}
	return s.putBlob(id, from, to, size, r, func(got []byte) error {
		if !bytes.Equal(got, sum) {
			return ErrHash
		}
		return nil
	})
}

// PutBlobChecked is PutBlob for a file whose sender is known only from its
// hash: check is given the SHA-256 of the whole file, and a file it refuses is
// removed before it is recorded, with its error. A file past the bounds is
// read to its end all the same, and kept nowhere, so check is asked first and
// a sender it refuses never learns that there was no room.
func (s *Store) PutBlobChecked(id, from, to string, size int64, r io.Reader, check func(sum []byte) error) (Blob, error) {
	b, err := s.putBlob(id, from, to, size, r, check)
	if !errors.Is(err, ErrSenderFiles) && !errors.Is(err, ErrPartnerFiles) && !errors.Is(err, ErrNoRoom) {
		return b, err
	}
	h := sha256.New()
	if n, rerr := io.Copy(h, io.LimitReader(r, proto.MaxBlob+1)); rerr != nil || n == 0 || n > proto.MaxBlob {
		return Blob{}, ErrRefused
	}
	if cerr := check(h.Sum(nil)); cerr != nil {
		return Blob{}, cerr
	}
	return Blob{}, err
}

// putBlob is PutBlob; check, when set, is given the file's SHA-256 before the
// file is recorded, and its error refuses the file.
func (s *Store) putBlob(id, from, to string, size int64, r io.Reader, check func(sum []byte) error) (Blob, error) {
	if !proto.ID(id) {
		return Blob{}, ErrRefused
	}
	if size < 0 || size > proto.MaxBlob {
		size = proto.MaxBlob
	}
	held, err := s.holdRoom(from, size)
	if err != nil {
		return Blob{}, err
	}
	defer held.give()
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return Blob{}, storageError(err)
	}
	tmp := id + "." + hex.EncodeToString(random[:]) + partSuffix
	f, err := s.blobs.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return Blob{}, storageError(err)
	}
	src := &errReader{r: io.LimitReader(r, size+1)}
	h := sha256.New()
	var dst io.Writer = f
	if check != nil {
		dst = io.MultiWriter(f, h)
	}
	n, err := io.Copy(dst, src)
	var refused error
	if err == nil && check != nil && n > 0 && n <= size {
		refused = check(h.Sum(nil))
	}
	if err == nil && refused == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	switch {
	case src.err != nil || n > size || (err == nil && n == 0):
		_ = s.blobs.Remove(tmp)
		return Blob{}, ErrRefused
	case refused != nil:
		_ = s.blobs.Remove(tmp)
		return Blob{}, refused
	case err != nil:
		_ = s.blobs.Remove(tmp)
		return Blob{}, storageError(err)
	}
	b := Blob{ID: id, To: to, From: from, Size: n, Created: s.now().Unix()}
	// The file takes its name in the same change that records it, so no other
	// upload can replace it or have it removed.
	renamed := false
	// The room held goes back in the step that records the file, so its
	// bytes count once throughout: as coming in, then as recorded.
	err = s.recordFile(held, func(tx *bolt.Tx) error {
		if tx.Bucket(bucketBlobs).Get([]byte(id)) != nil {
			return ErrExists
		}
		// Someone here it is for, or from, is still active as it is recorded:
		// one who left meanwhile had their files dropped (C176).
		if !activeHere(tx, to) || !activeHere(tx, from) {
			return ErrNotHere
		}
		if err := s.blobs.Rename(tmp, id); err != nil {
			return storageError(err)
		}
		renamed = true
		return put(tx, bucketBlobs, id, b)
	})
	switch {
	case err == nil:
		return b, nil
	case !renamed:
		_ = s.blobs.Remove(tmp)
	}
	// A file renamed in a change that did not last has no record; the sweep
	// removes it.
	if errors.Is(err, ErrExists) || errors.Is(err, ErrNotHere) {
		return Blob{}, err
	}
	if !errors.Is(err, ErrStorage) {
		err = storageError(err)
	}
	return Blob{}, err
}

// Blob returns a blob's record.
func (s *Store) Blob(id string) (Blob, error) {
	var b Blob
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		b, err = get[Blob](tx, bucketBlobs, id)
		return err
	})
	return b, err
}

// OpenBlob opens a blob's bytes. A link in the files' folder that leads out of
// it is refused.
func (s *Store) OpenBlob(id string) (*os.File, error) {
	if !proto.ID(id) {
		return nil, ErrRefused
	}
	return s.blobs.Open(id)
}

// KeepForSender marks a blob as sent to its sender's other devices too, so it
// is not deleted once its recipient has it.
func (s *Store) KeepForSender(id string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b, err := get[Blob](tx, bucketBlobs, id)
		if err != nil || b.Own {
			return err
		}
		b.Own = true
		return put(tx, bucketBlobs, id, b)
	})
}

// ReleaseBlob deletes a blob its recipient no longer needs, unless the
// sender's other devices still may fetch it or held mail still names it.
// Like DeleteBlob, it is not an error when the blob is already gone.
func (s *Store) ReleaseBlob(id string) error {
	if !proto.ID(id) {
		return ErrRefused
	}
	gone := false
	err := s.db.Update(func(tx *bolt.Tx) error {
		b, err := get[Blob](tx, bucketBlobs, id)
		if errors.Is(err, ErrNotFound) {
			gone = true
			return nil
		}
		if err != nil || b.Own || b.Held > 0 {
			return err
		}
		gone = true
		return tx.Bucket(bucketBlobs).Delete([]byte(id))
	})
	if err == nil && gone {
		if rerr := s.blobs.Remove(id); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			err = rerr
		}
	}
	return err
}

// removeBlobFiles removes the files of blobs whose records are gone. A file
// that cannot be removed now is left to the sweep.
func (s *Store) removeBlobFiles(ids []string) {
	for _, id := range ids {
		if proto.ID(id) {
			_ = s.blobs.Remove(id)
		}
	}
}

// DeleteBlob removes a blob.
func (s *Store) DeleteBlob(id string) error {
	if !proto.ID(id) {
		return ErrRefused
	}
	err := s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bucketBlobs).Delete([]byte(id)) })
	if rerr := s.blobs.Remove(id); rerr != nil && !errors.Is(rerr, os.ErrNotExist) && err == nil {
		err = rerr
	}
	return err
}

// Files no record names are removed: one being received when the server
// stopped, one whose record went while the file could not be removed, and
// one renamed in a change that did not last. While the server runs, only
// those old enough that no upload can still be writing them.
const (
	strayPart = 24 * time.Hour
	strayBlob = time.Hour
)

// removeStrays removes the files in the blobs folder that no record names
// and that are older than the given ages; names it does not know are left
// alone. It runs inside a change, so no upload renames a file meanwhile.
func (s *Store) removeStrays(tx *bolt.Tx, part, blob time.Duration) int {
	entries, err := fs.ReadDir(s.blobs.FS(), ".")
	if err != nil {
		return 0
	}
	now := s.now()
	known := tx.Bucket(bucketBlobs)
	n := 0
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() {
			continue
		}
		age := part
		switch {
		case strings.HasSuffix(name, partSuffix):
		case proto.ID(name) && known.Get([]byte(name)) == nil:
			age = blob
		default:
			continue
		}
		if age > 0 {
			info, err := e.Info()
			if err != nil || now.Sub(info.ModTime()) < age {
				continue
			}
		}
		if s.blobs.Remove(name) == nil {
			n++
		}
	}
	return n
}

// FreshNonce records a federation request nonce and reports whether it was
// new. A nonce this server failed to keep, such as on a full disk, is not
// new: the same request sent again would be taken again (S11).
func (s *Store) FreshNonce(nonce string) bool {
	fresh := false
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketNonces)
		if b.Get([]byte(nonce)) != nil {
			return nil
		}
		var exp [8]byte
		binary.BigEndian.PutUint64(exp[:], uint64(s.now().Add(2*proto.FedClockSkew).Unix())) // #nosec G115 -- time after 1970
		fresh = true
		return b.Put([]byte(nonce), exp[:])
	})
	return err == nil && fresh
}

// Sweep deletes expired envelopes, held mail, blobs and nonces, files no
// record names, and reports handled more than ReportKeep ago.
func (s *Store) Sweep() error {
	now := s.now().Unix()
	var oldBlobs, freed []string
	err := s.db.Update(func(tx *bolt.Tx) error {
		n := tx.Bucket(bucketNonces)
		var drop [][]byte
		_ = n.ForEach(func(k, v []byte) error {
			if len(v) != 8 || int64(binary.BigEndian.Uint64(v)) < now { // #nosec G115 -- stored from Unix time
				drop = append(drop, append([]byte(nil), k...))
			}
			return nil
		})
		for _, k := range drop {
			if err := n.Delete(k); err != nil {
				return err
			}
		}
		if err := s.dropHandledReports(tx); err != nil {
			return err
		}
		var err error
		if freed, err = sweepHeld(tx, now); err != nil {
			return err
		}
		if err := dropOldRequests(tx, now); err != nil {
			return err
		}
		if err := dropEndedDeclines(tx, now); err != nil {
			return err
		}
		if err := dropEndedKeys(tx, now); err != nil {
			return err
		}
		if err := dropLinks(tx, func(l Link) bool { return l.over(now) }); err != nil {
			return err
		}
		if err := dropInvitesWhere(tx, func(in invite) bool { return in.Expires <= now }); err != nil {
			return err
		}
		q := tx.Bucket(bucketQueue)
		err = q.ForEachBucket(func(user []byte) error {
			b := q.Bucket(user)
			var old [][]byte
			_ = b.ForEach(func(k, v []byte) error {
				var x queued
				if json.Unmarshal(v, &x) != nil || x.Expires <= now {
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
		})
		if err != nil {
			return err
		}
		return tx.Bucket(bucketBlobs).ForEach(func(k, v []byte) error {
			var b Blob
			if json.Unmarshal(v, &b) != nil || b.Created+int64(proto.QueueLifetime.Seconds()) <= now {
				oldBlobs = append(oldBlobs, string(k))
			}
			return nil
		})
	})
	s.removeBlobFiles(freed)
	for _, id := range oldBlobs {
		_ = s.DeleteBlob(id)
	}
	if serr := s.db.Update(func(tx *bolt.Tx) error {
		s.removeStrays(tx, strayPart, strayBlob)
		return nil
	}); err == nil {
		err = serr
	}
	return err
}
