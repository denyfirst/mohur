package store

import (
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/release"
	bolt "go.etcd.io/bbolt"
)

// A copy of the database holds every record as it was at one moment, and is
// sealed (see seal.go). Secrets in it stay sealed with the instance key, as
// in the database, so a copy is of use only together with that key. Files in
// transit live beside the database, not in it, and are not part of a copy.

var (
	// ErrNotACopy means the file is not a whole copy of a Mohur database.
	ErrNotACopy = errors.New("not a whole copy of a Mohur database")
	// ErrOtherKey means the copy was made with another instance key.
	ErrOtherKey = errors.New("the copy was made with another instance key")
	// ErrChanged means the copy was changed after the server made it.
	ErrChanged = errors.New("the copy was changed after the server made it")
	// ErrRunning means mohurd has the database open.
	ErrRunning = errors.New("mohurd is running")
)

// Size is the size of the database now, which is the size of a copy.
func (s *Store) Size() int64 {
	var n int64
	_ = s.db.View(func(tx *bolt.Tx) error {
		n = tx.Size()
		return nil
	})
	return n
}

// CheckCopy checks a copy as Restore will: it must be whole, hold this
// server's organization, open with this server's instance key, and be
// sealed with it.
func (s *Store) CheckCopy(path string) (Org, error) {
	o, _, err := checkCopy(path, s.aead, s.copyKey)
	return o, err
}

// checkCopy checks the copy at path and returns its organization and when
// it was made.
func checkCopy(path string, aead cipher.AEAD, key []byte) (Org, time.Time, error) {
	return checkFile(path, aead, key, true)
}

// checkFile opens the database at path, which must be a file of Mohur's own
// (it is opened for writing, as the server will open it), and reads every
// record in it. With sealed, it must be a copy sealed with key.
func checkFile(path string, aead cipher.AEAD, key []byte, sealed bool) (Org, time.Time, error) {
	if err := regularFile(path); err != nil {
		return Org{}, time.Time{}, err
	}
	if err := wholeFile(path); err != nil {
		return Org{}, time.Time{}, err
	}
	var o Org
	var sl seal
	match := false
	err := guarded(func() error {
		db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: time.Second})
		if err != nil {
			return fmt.Errorf("%w: %v", ErrNotACopy, err)
		}
		defer db.Close()
		return db.View(func(tx *bolt.Tx) error {
			// Every record first, in this goroutine, where a fault is an
			// error; then bbolt's own check of the pages.
			got, unsealed := readSeal(tx)
			mac, err := copyMAC(tx, key, got.Made)
			if err != nil {
				return fmt.Errorf("%w: damaged: %v", ErrNotACopy, err)
			}
			var damage error
			for err := range tx.Check() { // read to the end: the checker waits for each send
				if damage == nil {
					damage = err
				}
			}
			if damage != nil {
				return fmt.Errorf("%w: damaged: %v", ErrNotACopy, damage)
			}
			if tx.Bucket(bucketMeta) == nil || tx.Bucket(bucketAdmins) == nil || tx.Bucket(bucketPeople) == nil {
				return fmt.Errorf("%w: it holds no Mohur records", ErrNotACopy)
			}
			if o, err = get[Org](tx, bucketMeta, "org"); err != nil {
				return errNoOrg
			}
			if !sealed {
				return nil
			}
			if unsealed != nil {
				return unsealed
			}
			sl, match = got, hmac.Equal(mac, got.MAC)
			return nil
		})
	})
	if err != nil {
		return Org{}, time.Time{}, err
	}
	seed, err := unseal(aead, "org", o.Priv)
	if err != nil || len(seed) != ed25519.SeedSize {
		return Org{}, time.Time{}, ErrOtherKey
	}
	ok := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey).Equal(ed25519.PublicKey(o.Pub))
	clear(seed)
	if !ok {
		return Org{}, time.Time{}, ErrOtherKey
	}
	if sealed && !match {
		return Org{}, time.Time{}, ErrChanged
	}
	return o, time.Unix(sl.Made, 0).UTC(), nil
}

// bbolt's file format, as far as wholeFile reads it. bbolt writes its pages
// in the machine's byte order.
const (
	boltMagic        = 0xED0CDAED
	boltVersion      = 2
	boltPageHeader   = 16 // page id, flags, count, overflow
	boltMetaSize     = 64
	boltMetaSummed   = 56 // the meta bytes before its checksum
	boltFreelistPage = 0x10
)

type boltMeta struct{ pageSize, freelist uint64 }

func readBoltMeta(f *os.File, at int64) (boltMeta, bool) {
	b := make([]byte, boltMetaSize)
	if _, err := f.ReadAt(b, at); err != nil {
		return boltMeta{}, false
	}
	e := binary.NativeEndian
	h := fnv.New64a()
	_, _ = h.Write(b[:boltMetaSummed])
	if e.Uint32(b[0:]) != boltMagic || e.Uint32(b[4:]) != boltVersion || e.Uint64(b[boltMetaSummed:]) != h.Sum64() {
		return boltMeta{}, false
	}
	return boltMeta{pageSize: uint64(e.Uint32(b[8:])), freelist: e.Uint64(b[32:])}, true
}

// wholeFile checks with plain reads what bbolt reads while it opens a file,
// where a fault in mapped memory could be turned into an error only by
// leaving the file open: both meta pages are valid, as a copy writes them,
// and the freelist they name lies wholly in the file and fits its pages. Any
// other page is read only once bbolt has the file open, in guarded.
func wholeFile(path string) error {
	f, err := os.Open(path) // #nosec G304 -- a copy the operator names, or one of ours
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	cut := fmt.Errorf("%w: it is cut short or damaged", ErrNotACopy)
	m0, ok := readBoltMeta(f, boltPageHeader)
	ps := m0.pageSize
	if !ok || ps < 1024 || ps > 64<<10 || ps&(ps-1) != 0 {
		return cut
	}
	m1, ok := readBoltMeta(f, int64(ps)+boltPageHeader) // #nosec G115 -- at most 64 KiB
	if !ok || m1.pageSize != ps {
		return cut
	}
	e := binary.NativeEndian
	last := uint64(info.Size()) / ps // #nosec G115 -- a file's size is never negative
	for _, m := range []boltMeta{m0, m1} {
		if m.freelist < 2 || m.freelist >= last {
			return cut
		}
		var h [boltPageHeader + 8]byte
		if _, err := f.ReadAt(h[:], int64(m.freelist*ps)); err != nil { // #nosec G115 -- inside the file, checked above
			return cut
		}
		flags, count, overflow := e.Uint16(h[8:]), uint64(e.Uint16(h[10:])), uint64(e.Uint32(h[12:]))
		first := uint64(0)
		if count == 0xFFFF { // the count is the first element
			count, first = e.Uint64(h[boltPageHeader:]), 1
		}
		if flags != boltFreelistPage || overflow >= last-m.freelist || count > ((overflow+1)*ps-boltPageHeader)/8-first {
			return cut
		}
	}
	return nil
}

// guarded runs f with a fault in mapped memory turned into an error. bbolt
// reads the file through memory, so a damaged file can fault where an
// ordinary read would fail, and a fault must not end the server. wholeFile
// runs first, so a fault comes only while f reads records, and the
// database f opened is closed as the fault unwinds.
func guarded(f func() error) (err error) {
	defer debug.SetPanicOnFault(debug.SetPanicOnFault(true))
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%w: damaged: %v", ErrNotACopy, r)
		}
	}()
	return f()
}

func regularFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is not a regular file", ErrNotACopy, path)
	}
	return nil
}

// readInstanceKey reads the instance key; unlike Open it never makes one.
func readInstanceKey(path string) ([]byte, error) {
	key, err := os.ReadFile(path) // #nosec G304 -- the operator names the key file
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		clear(key)
		return nil, fmt.Errorf("instance key %s: want 32 bytes, found %d", path, len(key))
	}
	return key, nil
}

// Restored is what Restore did.
type Restored struct {
	Org Org
	// Made is when the copy was made, as its seal says.
	Made time.Time
	// Before is where the database the copy replaced is kept, in the folder
	// of copies; empty when there was none. BeforeCopy is whether it is kept
	// as a sealed copy, which restore takes back: it is when it was read as
	// this organization's.
	Before     string
	BeforeCopy bool
	// PreKeys is how many one-time prekeys were dropped.
	PreKeys int
	// Gone is how many files in transit the copy knew that are no longer
	// here; the copy forgets them.
	Gone int
	// Unknown is how many files in transit here the copy did not know; they
	// were removed.
	Unknown int

	// Kept is whether the database the copy replaced was read, so that what
	// was taken away since the copy stays away. Unread says why it was not.
	Kept   bool
	Unread string
	// Back are the people, and DevicesBack how many devices of others, that
	// joined in a time an earlier restore took out: the database replaced
	// never knew them, and they are back. Blind is whether that restore had
	// nothing to compare, so one removed after the copy was made may be among
	// them. EndedBefore are the partners such a restore ended.
	Back        []string
	DevicesBack int
	Blind       bool
	EndedBefore []string
	// LeftSince are the people who left since the copy; they stay gone.
	LeftSince []string
	// Withdrawn are the people whose invites were withdrawn since.
	Withdrawn []string
	// DevicesRemoved is how many devices in the copy were removed since.
	DevicesRemoved int
	// Disconnected are the partners disconnected since; Paused are those
	// whose new key the admin accepts again. ConnectedSince are those the
	// copy does not know, connected or asked since: each is told the
	// connection ended, and the admin connects again.
	Disconnected   []string
	Paused         []string
	ConnectedSince []string

	// People and Devices count what the copy holds, and Partners are the
	// partners it trusts, when the database it replaced was not read: then
	// anything removed since is back.
	People   int
	Devices  int
	Partners []string

	// Asked are the partners our request to connect is sent again to: one may
	// have accepted it since the copy was made.
	Asked []string

	// Invited are the people with no invite now, who need a new one: every
	// invite in the copy is stopped.
	Invited []string
	// AdminReset is whether the admin signs in again only after a reset.
	AdminReset bool
}

// Restore puts a copy back as the database in dir, while mohurd is stopped.
// keyFile is the instance key the server uses; the copy must open with it.
//
// The database it replaces is kept with the copies, as a copy when it is
// read as this organization's, for seven days (see keepReplaced), and what
// was taken away since the copy stays away (see restore.go). In the copy put
// back:
//   - One-time prekeys are dropped. Apps may have used some of them since
//     the copy was made, and a prekey must not be handed out twice. Apps
//     upload new ones when they next connect; until then, sessions start
//     without one, as the Signal protocol allows.
//   - Invites and link codes are dropped: one used since would work again.
//   - Reset codes made before now no longer work.
//   - Requests to connect, and acceptances, are sent to partners again: one
//     answered since would wait for good.
//   - Files in transit that are no longer here are forgotten, and files here
//     the copy does not know are removed.
//
// Messages waiting in the copy stay. Apps that fetched them already drop
// them as duplicates.
//
// Every name in dir is reached through an os.Root, and a link where the
// database, the files' folder or the copies' folder should be is refused:
// dir belongs to the server's user, and Restore runs as root.
//
// Restore is RestoreRelease as a development build.
func Restore(copyPath, dir, keyFile string, now time.Time) (Restored, error) {
	return RestoreRelease(copyPath, dir, keyFile, now, "")
}

// RestoreRelease is Restore as the release running. A release older than the
// newest that opened the copy, or the database it would replace, is refused
// with an *OlderError, and the copy put back keeps the newest of the three.
func RestoreRelease(copyPath, dir, keyFile string, now time.Time, running string) (Restored, error) {
	var r Restored
	info, err := os.Stat(dir)
	if err != nil {
		return r, fmt.Errorf("the data directory %s: %w", dir, err)
	}
	if !info.IsDir() {
		return r, fmt.Errorf("the data directory %s is not a directory", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return r, err
	}
	defer root.Close()
	key, err := readInstanceKey(keyFile)
	if errors.Is(err, os.ErrNotExist) {
		return r, &KeyError{Key: keyFile, Missing: true, err: err}
	}
	if err != nil {
		return r, err
	}
	aead, err := sealer(key)
	if err != nil {
		clear(key)
		return r, err
	}
	sealing, err := copyKey(key)
	clear(key)
	if err != nil {
		return r, err
	}
	for _, name := range []string{"mohur.db", "blobs", CopiesFolder} {
		info, err := root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return r, err
		}
		if info.Mode()&os.ModeSymlink != 0 || (name == "mohur.db") != info.Mode().IsRegular() || (name != "mohur.db") != info.IsDir() {
			return r, fmt.Errorf("%s in %s is a link or not what it should be, so nothing was changed. Find out what made it, move it away, and run this again", name, dir)
		}
	}
	// The lock mohurd takes on its database, held until the end: mohurd is
	// not running, and cannot start meanwhile.
	unlock, err := lockDatabase(root, "mohur.db")
	if err != nil {
		return r, err
	}
	defer unlock()
	var blobs *os.Root
	if _, err := root.Lstat("blobs"); err == nil {
		if blobs, err = root.OpenRoot("blobs"); err != nil {
			return r, err
		}
		defer blobs.Close()
	}
	// The copy is read only as plain bytes. What is checked, changed and put
	// back is a file of our own.
	if err := regularFile(copyPath); err != nil {
		return r, err
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return r, err
	}
	tmpName := ".mohur-restore-" + hex.EncodeToString(random)
	tmp := filepath.Join(dir, tmpName)
	defer func() { _ = root.Remove(tmpName) }() // gone once renamed; removed if anything failed
	if err := copyFile(copyPath, root, tmpName); err != nil {
		return r, err
	}
	if r.Org, r.Made, err = checkCopy(tmp, aead, sealing); err != nil {
		return r, err
	}
	copyRelease := releaseIn(tmp)
	if release.Newer(running, copyRelease) {
		return r, &OlderError{What: "the copy holds data last opened by", Newest: copyRelease, Running: running}
	}
	old, why, replacedRelease, err := readReplaced(root, dir, aead, r.Org)
	if err != nil {
		return r, fmt.Errorf("the database it would replace could not be read, so nothing was changed: %w", err)
	}
	if release.Newer(running, replacedRelease) {
		return r, &OlderError{What: "the database it would replace was last opened by", Newest: replacedRelease, Running: running}
	}
	r.Kept, r.Unread = old != nil, why
	known, err := prepare(tmp, blobs, old, now, newest(copyRelease, replacedRelease, running), &r)
	if err != nil {
		return r, err
	}
	if err := ownLike(root, tmpName); err != nil {
		return r, err
	}

	if _, err := root.Lstat("mohur.db"); err == nil {
		// Kept before it is replaced; the rename below leaves no moment
		// without a mohur.db.
		if r.Before, r.BeforeCopy, err = keepReplaced(root, dir, old != nil, aead, sealing, now); err != nil {
			return r, fmt.Errorf("the database it would replace could not be kept, so nothing was changed: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return r, err
	}
	if err := root.Rename(tmpName, "mohur.db"); err != nil {
		return r, err
	}
	syncDir(root)
	r.Unknown = removeUnknown(blobs, known)
	return r, nil
}

// prepare makes the copy at path ready to put back (see Restore), with what
// the replaced database old shows was taken away since, or with numbers moved
// on when old is nil. It returns the files in transit the copy keeps.
func prepare(path string, blobs *os.Root, old *replaced, now time.Time, last string, r *Restored) (map[string]bool, error) {
	var known map[string]bool
	err := guarded(func() error {
		var err error
		known, err = prepareCopy(path, blobs, old, now, last, r)
		return err
	})
	if err != nil && !errors.Is(err, ErrNotACopy) {
		err = fmt.Errorf("%w: %v", ErrNotACopy, err)
	}
	return known, err
}

func prepareCopy(path string, blobs *os.Root, old *replaced, now time.Time, last string, r *Restored) (map[string]bool, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotACopy, err)
	}
	known := map[string]bool{}
	err = db.Update(func(tx *bolt.Tx) error {
		for _, b := range allBuckets {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}
		if err := migrateQueue(tx); err != nil {
			return err
		}
		people := tx.Bucket(bucketPeople)
		var changed []Person
		err := people.ForEach(func(_, v []byte) error {
			var p Person
			if err := json.Unmarshal(v, &p); err != nil {
				return err
			}
			n := 0
			for i := range p.Devices {
				n += len(p.Devices[i].PreKeys)
				p.Devices[i].PreKeys = nil
			}
			if n > 0 {
				r.PreKeys += n
				changed = append(changed, p)
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, p := range changed {
			if err := put(tx, bucketPeople, p.Username, p); err != nil {
				return err
			}
		}
		// The seal is the copy's, not the database's.
		if err := tx.DeleteBucket(bucketCopy); err != nil {
			return err
		}
		// Link codes and invites are one-time, and one may have been used
		// since.
		if err := tx.DeleteBucket(bucketLinks); err != nil {
			return err
		}
		if _, err := tx.CreateBucket(bucketLinks); err != nil {
			return err
		}
		if err := dropAllInvites(tx); err != nil {
			return err
		}
		if old != nil {
			err = keepRemovals(tx, old, now.Unix(), r)
		} else {
			err = moveNumbersOn(tx, r)
		}
		if err != nil {
			return err
		}
		if err := addLostSpan(tx, old, r.Made.Unix(), now.Unix()); err != nil {
			return err
		}
		// Whatever the copy says of them, partners may have answered since.
		if r.Asked, err = oweHandshakes(tx, now.Unix()); err != nil {
			return err
		}
		// Reset codes made before now no longer work: one spent since would.
		if err := put(tx, bucketMeta, "restored", now.Unix()); err != nil {
			return err
		}
		// The newest release that opened the copy, the database it replaces
		// or ran this: no older one may open what is put back.
		if last != "" {
			if err := put(tx, bucketMeta, releaseKey, last); err != nil {
				return err
			}
		}
		all, err := allPeople(tx)
		if err != nil {
			return err
		}
		for _, p := range all {
			if p.State == Invited {
				r.Invited = append(r.Invited, p.Username)
			}
		}

		files := tx.Bucket(bucketBlobs)
		var gone [][]byte
		err = files.ForEach(func(k, _ []byte) error {
			id := string(k)
			if !proto.ID(id) || blobs == nil {
				gone = append(gone, k)
				return nil
			}
			if info, err := blobs.Lstat(id); err == nil && info.Mode().IsRegular() {
				known[id] = true
			} else {
				gone = append(gone, k)
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, k := range gone {
			if err := files.Delete(k); err != nil {
				return err
			}
		}
		r.Gone = len(gone)
		return nil
	})
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	return known, err
}

// removeUnknown removes the files in transit the restored database does not
// know, and returns how many.
func removeUnknown(blobs *os.Root, known map[string]bool) int {
	if blobs == nil {
		return 0
	}
	d, err := blobs.Open(".")
	if err != nil {
		return 0
	}
	entries, err := d.ReadDir(-1)
	_ = d.Close()
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if known[e.Name()] || !e.Type().IsRegular() {
			continue
		}
		if blobs.Remove(e.Name()) == nil {
			n++
		}
	}
	return n
}

// copyFile copies a regular file to a new file named in root, readable by its
// owner only, and syncs it.
func copyFile(from string, root *os.Root, to string) error {
	in, err := os.Open(from) // #nosec G304 -- the operator names the copy
	if err != nil {
		return err
	}
	defer in.Close()
	return copyInto(root, to, in)
}

func copyInto(root *os.Root, to string, in io.Reader) error {
	out, err := root.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// syncDir makes a rename in root last through a power cut, where the system
// allows it.
func syncDir(root *os.Root) {
	if d, err := root.Open("."); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
