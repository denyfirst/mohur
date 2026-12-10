package store

import (
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// A copy of the database is the whole bbolt file as it was at one moment.
// Secrets in it stay sealed with the instance key, as in the database, so a
// copy is of use only together with that key. Files in transit live beside
// the database, not in it, and are not part of a copy.

var (
	// ErrNotACopy means the file is not a whole copy of a Mohur database.
	ErrNotACopy = errors.New("not a whole copy of a Mohur database")
	// ErrOtherKey means the copy was made with another instance key.
	ErrOtherKey = errors.New("the copy was made with another instance key")
	// ErrRunning means mohurd has the database open.
	ErrRunning = errors.New("mohurd is running")
)

// WriteCopy writes the whole database, as it is at one moment, to w. It is
// one read transaction, so the server keeps working while it runs.
func (s *Store) WriteCopy(w io.Writer) (int64, error) {
	var n int64
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		n, err = tx.WriteTo(w)
		return err
	})
	return n, err
}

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
// server's organization, and open with this server's instance key.
func (s *Store) CheckCopy(path string) (Org, error) { return checkCopy(path, s.aead) }

// checkCopy opens the copy at path, which must be a file of Mohur's own (it
// is opened for writing, as the server will open it), and reads every
// record in it.
func checkCopy(path string, aead cipher.AEAD) (Org, error) {
	if err := regularFile(path); err != nil {
		return Org{}, err
	}
	if err := wholeFile(path); err != nil {
		return Org{}, err
	}
	var o Org
	err := guarded(func() error {
		db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: time.Second})
		if err != nil {
			return fmt.Errorf("%w: %v", ErrNotACopy, err)
		}
		defer db.Close()
		return db.View(func(tx *bolt.Tx) error {
			// Every record first, in this goroutine, where a fault is an
			// error; then bbolt's own check of the pages.
			var sum uint32
			if err := tx.ForEach(func(_ []byte, b *bolt.Bucket) error { return walk(b, &sum) }); err != nil {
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
			var err error
			if o, err = get[Org](tx, bucketMeta, "org"); err != nil {
				return fmt.Errorf("%w: it holds no organization", ErrNotACopy)
			}
			return nil
		})
	})
	if err != nil {
		return Org{}, err
	}
	seed, err := unseal(aead, "org", o.Priv)
	if err != nil || len(seed) != ed25519.SeedSize {
		return Org{}, ErrOtherKey
	}
	ok := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey).Equal(ed25519.PublicKey(o.Pub))
	clear(seed)
	if !ok {
		return Org{}, ErrOtherKey
	}
	return o, nil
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

// walk reads every key and value in b and the buckets in it.
func walk(b *bolt.Bucket, sum *uint32) error {
	return b.ForEach(func(k, v []byte) error {
		*sum = crc32.Update(*sum, crc32.IEEETable, k)
		if v != nil {
			*sum = crc32.Update(*sum, crc32.IEEETable, v)
			return nil
		}
		child := b.Bucket(k)
		if child == nil {
			return fmt.Errorf("the bucket %q cannot be read", k)
		}
		return walk(child, sum)
	})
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
	// Before is where the database the copy replaced is kept; empty when
	// there was none.
	Before string
	// PreKeys is how many one-time prekeys were dropped.
	PreKeys int
	// Gone is how many files in transit the copy knew that are no longer
	// here; the copy forgets them.
	Gone int
	// Unknown is how many files in transit here the copy did not know; they
	// were removed.
	Unknown int
}

// Restore puts a copy back as the database in dir, while mohurd is stopped.
// keyFile is the instance key the server uses; the copy must open with it.
//
// The database it replaces is kept beside it, renamed. In the copy put back:
//   - One-time prekeys are dropped. Apps may have used some of them since
//     the copy was made, and a prekey must not be handed out twice. Apps
//     upload new ones when they next connect; until then, sessions start
//     without one, as the Signal protocol allows.
//   - Files in transit that are no longer here are forgotten, and files here
//     the copy does not know are removed.
//
// Messages waiting in the copy stay. Apps that fetched them already drop
// them as duplicates.
func Restore(copyPath, dir, keyFile string, now time.Time) (Restored, error) {
	var r Restored
	info, err := os.Stat(dir)
	if err != nil {
		return r, fmt.Errorf("the data directory %s: %w", dir, err)
	}
	if !info.IsDir() {
		return r, fmt.Errorf("the data directory %s is not a directory", dir)
	}
	key, err := readInstanceKey(keyFile)
	if err != nil {
		return r, err
	}
	aead, err := sealer(key)
	clear(key)
	if err != nil {
		return r, err
	}
	live := filepath.Join(dir, "mohur.db")
	// The lock mohurd takes on its database, held until the end: mohurd is
	// not running, and cannot start meanwhile.
	unlock, err := lockDatabase(live)
	if err != nil {
		return r, err
	}
	defer unlock()
	// The copy is read only as plain bytes. What is checked, changed and put
	// back is a file of our own.
	if err := regularFile(copyPath); err != nil {
		return r, err
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return r, err
	}
	tmp := filepath.Join(dir, ".mohur-restore-"+hex.EncodeToString(random))
	defer func() { _ = os.Remove(tmp) }() // gone once renamed; removed if anything failed
	if err := copyFile(copyPath, tmp); err != nil {
		return r, err
	}
	if r.Org, err = checkCopy(tmp, aead); err != nil {
		return r, err
	}
	known, err := prepare(tmp, filepath.Join(dir, "blobs"), &r)
	if err != nil {
		return r, err
	}
	if err := ownLike(tmp, dir); err != nil {
		return r, err
	}

	if _, err := os.Lstat(live); err == nil {
		r.Before = live + ".before-restore-" + now.UTC().Format("20060102T150405Z")
		// A second name for the database it replaces, so there is never a
		// moment without a mohur.db.
		if err := os.Link(live, r.Before); err != nil {
			return r, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return r, err
	}
	if err := os.Rename(tmp, live); err != nil {
		return r, err
	}
	syncDir(dir)
	r.Unknown = removeUnknown(filepath.Join(dir, "blobs"), known)
	return r, nil
}

// prepare drops one-time prekeys and forgets files that are gone, in the
// copy at path before it is put back. It returns the files in transit the
// copy keeps.
func prepare(path, blobDir string, r *Restored) (map[string]bool, error) {
	var known map[string]bool
	err := guarded(func() error {
		var err error
		known, err = prepareCopy(path, blobDir, r)
		return err
	})
	if err != nil && !errors.Is(err, ErrNotACopy) {
		err = fmt.Errorf("%w: %v", ErrNotACopy, err)
	}
	return known, err
}

func prepareCopy(path, blobDir string, r *Restored) (map[string]bool, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotACopy, err)
	}
	known := map[string]bool{}
	err = db.Update(func(tx *bolt.Tx) error {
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
		// Link codes are one-time too, and one may have been used since.
		if tx.Bucket(bucketLinks) != nil {
			if err := tx.DeleteBucket(bucketLinks); err != nil {
				return err
			}
		}
		blobs := tx.Bucket(bucketBlobs)
		if blobs == nil {
			return nil
		}
		var gone [][]byte
		err = blobs.ForEach(func(k, _ []byte) error {
			id := string(k)
			if !proto.ID(id) {
				gone = append(gone, k)
				return nil
			}
			if info, err := os.Lstat(filepath.Join(blobDir, id)); err == nil && info.Mode().IsRegular() {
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
			if err := blobs.Delete(k); err != nil {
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
func removeUnknown(blobDir string, known map[string]bool) int {
	entries, err := os.ReadDir(blobDir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if known[e.Name()] || !e.Type().IsRegular() {
			continue
		}
		if os.Remove(filepath.Join(blobDir, e.Name())) == nil {
			n++
		}
	}
	return n
}

// copyFile copies a regular file to a new file, readable by its owner only,
// and syncs it.
func copyFile(from, to string) error {
	in, err := os.Open(from) // #nosec G304 -- the operator names the copy
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- a new name in the data directory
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

// syncDir makes a rename in dir last through a power cut, where the system
// allows it.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil { // #nosec G304 -- the data directory
		_ = d.Sync()
		_ = d.Close()
	}
}
