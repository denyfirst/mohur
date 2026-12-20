package store

import (
	"bytes"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash"
	"os"
	"strconv"
	"time"

	bolt "go.etcd.io/bbolt"
)

// A copy is sealed inside itself: its bucket "copy" holds one record, the
// time the copy was made and a MAC, with a key from the instance key, over
// that time and every other bucket, sequence, key and value in it. Someone
// who can change the copies, off the server, but has not the instance key,
// cannot add an invite or a device that the server would then trust, and an
// older copy under a newer name still says when it was made.

var bucketCopy = []byte("copy")

// The folder of copies, as the backups service and restore name it.
const (
	// CopiesFolder is the folder in the data directory that holds the copies.
	CopiesFolder = "backups"
	// PartialPrefix begins the name of a copy being written. The backups
	// service removes one a stop left.
	PartialPrefix = ".mohur-partial-"
	nameStamp     = "20060102T150405Z"
)

// CopyName is the name of a copy made at t.
func CopyName(t time.Time) string { return "mohur-" + t.UTC().Format(nameStamp) + ".db" }

// ReplacedName is the name a restore at t gives the database it replaced: a
// sealed copy when it is read as this organization's, else the database as
// it was. It is never a daily copy's name; restores in one second add -2, -3
// and on.
func ReplacedName(t time.Time) string { return "replaced-" + t.UTC().Format(nameStamp) + ".db" }

const (
	sealLabel = "mohur/copy/v1"
	sealName  = "seal"
	// compactTx is how much a copy writes in one transaction of its own.
	compactTx = 64 << 20
)

// errUnsealed is a file with no seal: the server's own database, or a copy
// made before copies were sealed.
var errUnsealed = fmt.Errorf("%w: it has no seal, so it is not a copy a Mohur server made, or was made before copies were sealed", ErrNotACopy)

// seal is the one record in a copy's bucket "copy".
type seal struct {
	Made int64  `json:"made"`
	MAC  []byte `json:"mac"`
}

// copyKey is the MAC key for copies, from the instance key.
func copyKey(instanceKey []byte) ([]byte, error) {
	return hkdf.Key(sha256.New, instanceKey, nil, sealLabel, 32)
}

// MakeCopy writes the database, as it is at one moment, to a new file name
// in the folder dir, and seals it as made at made. The file is made and
// written only through dir, so no link takes the copy out of the folder.
// Only records are written, not the pages they were deleted from, so what is
// deleted is in no later copy. It reads in one transaction, so the server
// keeps working meanwhile. It returns the copy's size.
func (s *Store) MakeCopy(dir *os.Root, name string, made time.Time) (int64, error) {
	return makeCopy(s.db.DB, s.copyKey, dir, name, made)
}

// makeCopy writes src as MakeCopy does, sealed with key.
func makeCopy(src *bolt.DB, key []byte, dir *os.Root, name string, made time.Time) (int64, error) {
	f, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	if err := f.Close(); err != nil {
		return 0, err
	}
	inFolder := func(_ string, flag int, perm os.FileMode) (*os.File, error) { return dir.OpenFile(name, flag, perm) }
	dst, err := bolt.Open(name, 0o600, &bolt.Options{Timeout: time.Second, OpenFile: inFolder})
	if err != nil {
		return 0, err
	}
	err = bolt.Compact(dst, src, compactTx)
	if err == nil {
		err = dst.Update(func(tx *bolt.Tx) error { return sealCopy(tx, key, made.Unix()) })
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, err
	}
	info, err := dir.Stat(name)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// sealCopy seals the records in tx as a copy made at made.
func sealCopy(tx *bolt.Tx, key []byte, made int64) error {
	if tx.Bucket(bucketCopy) != nil {
		if err := tx.DeleteBucket(bucketCopy); err != nil {
			return err
		}
	}
	mac, err := copyMAC(tx, key, made)
	if err != nil {
		return err
	}
	b, err := tx.CreateBucket(bucketCopy)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(seal{Made: made, MAC: mac})
	if err != nil {
		return err
	}
	return b.Put([]byte(sealName), raw)
}

// copyMAC is the seal's MAC over made and every bucket in tx but "copy", in
// bbolt's order. Every part is length-prefixed and every record tagged, so no
// two sets of records give the same bytes. Reading every record is also how
// a check finds damage a fault would show.
func copyMAC(tx *bolt.Tx, key []byte, made int64) ([]byte, error) {
	m := hmac.New(sha256.New, key)
	field(m, []byte(sealLabel))
	field(m, []byte(strconv.FormatInt(made, 10)))
	err := tx.ForEach(func(name []byte, b *bolt.Bucket) error {
		if bytes.Equal(name, bucketCopy) {
			return nil
		}
		return macBucket(m, name, b)
	})
	if err != nil {
		return nil, err
	}
	return m.Sum(nil), nil
}

func macBucket(m hash.Hash, name []byte, b *bolt.Bucket) error {
	field(m, []byte("bucket"))
	field(m, name)
	field(m, []byte(strconv.FormatUint(b.Sequence(), 10)))
	err := b.ForEach(func(k, v []byte) error {
		if v != nil {
			field(m, []byte("record"))
			field(m, k)
			field(m, v)
			return nil
		}
		child := b.Bucket(k)
		if child == nil {
			return fmt.Errorf("the bucket %q cannot be read", k)
		}
		return macBucket(m, k, child)
	})
	if err != nil {
		return err
	}
	field(m, []byte("end"))
	return nil
}

func field(m hash.Hash, b []byte) {
	_, _ = m.Write(binary.BigEndian.AppendUint32(nil, uint32(len(b)))) // #nosec G115 -- bbolt keeps keys and values far below 4 GiB
	_, _ = m.Write(b)
}

// readSeal reads a copy's seal, which is all its bucket "copy" holds.
func readSeal(tx *bolt.Tx) (seal, error) {
	b := tx.Bucket(bucketCopy)
	if b == nil {
		return seal{}, errUnsealed
	}
	bad := fmt.Errorf("%w: its seal cannot be read", ErrNotACopy)
	var sl seal
	n := 0
	err := b.ForEach(func(k, v []byte) error {
		n++
		if string(k) != sealName {
			return bad
		}
		if err := json.Unmarshal(v, &sl); err != nil || len(sl.MAC) != sha256.Size || sl.Made <= 0 {
			return bad
		}
		return nil
	})
	if err != nil {
		return seal{}, err
	}
	if n != 1 || b.Sequence() != 0 {
		return seal{}, bad
	}
	return sl, nil
}

// Sealed reports whether the file at path has a seal, without checking it:
// whether it is a copy made since copies were sealed. A link is not, and as
// for a check, the file is read before bbolt opens it, so a fault cannot
// leave it open.
func Sealed(path string) bool {
	if regularFile(path) != nil || wholeFile(path) != nil {
		return false
	}
	ok := false
	_ = guarded(func() error {
		db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: time.Second, ReadOnly: true})
		if err != nil {
			return err
		}
		defer db.Close()
		return db.View(func(tx *bolt.Tx) error {
			_, err := readSeal(tx)
			ok = err == nil
			return nil
		})
	})
	return ok
}
