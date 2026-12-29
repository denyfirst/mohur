// Package store keeps a Mohur server's state in one bbolt file. Secrets the
// server must use (the organization signing key and admins' authenticator
// seeds) are sealed with an instance key kept in a separate file, so a copy of
// the database alone does not give them away. Message bodies and files are
// end-to-end ciphertext before they arrive and are stored as they are.
package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/denyfirst/mohur/internal/release"
)

var (
	// ErrNotFound means the record does not exist.
	ErrNotFound = errors.New("not found")
	// ErrRefused means the change is not allowed in the record's current state.
	ErrRefused = errors.New("refused")
	// ErrExpired means a message arrived after its time was over.
	ErrExpired = errors.New("expired")
	// ErrNoDevice means a message names a device its recipient does not
	// have, or no longer has.
	ErrNoDevice = errors.New("no such device")
	// ErrStale means the change was decided on something another change
	// replaced meanwhile, so nothing one admin chose is undone by another
	// who never saw it.
	ErrStale = errors.New("changed meanwhile")
	// ErrExists means a record with that id was stored meanwhile.
	ErrExists = errors.New("already exists")
	// ErrHash means a file is not the one its sender's signed hash names.
	ErrHash = errors.New("not the file its hash names")
	// ErrBusy means no password check could start in time.
	ErrBusy = errors.New("busy")
)

var (
	bucketMeta        = []byte("meta")
	bucketAdmins      = []byte("admins")
	bucketPeople      = []byte("people")
	bucketInvites     = []byte("invites")
	bucketConnections = []byte("connections")
	bucketQueue       = []byte("queue")
	bucketBlobs       = []byte("blobs")
	bucketNonces      = []byte("nonces")
	bucketDirectory   = []byte("directory")
	bucketReports     = []byte("reports")
	bucketLeft        = []byte("left")
	bucketHeld        = []byte("held")
	bucketLinks       = []byte("links")
	// bucketDeclined holds, per owner of domains, until when its connection
	// requests are refused.
	bucketDeclined = []byte("declined")
	// bucketOwed holds, per partner, the notice we still owe it.
	bucketOwed = []byte("owed")
	// bucketEnded holds the keys of partners whose connection ended here.
	bucketEnded = []byte("ended")

	allBuckets = [][]byte{bucketMeta, bucketAdmins, bucketPeople, bucketInvites, bucketConnections, bucketQueue, bucketBlobs, bucketNonces, bucketDirectory, bucketReports, bucketACME, bucketLeft, bucketHeld, bucketLinks, bucketDeclined, bucketOwed, bucketEnded}
)

// database is the bolt database, which tests can make act as on a full disk.
type database struct {
	*bolt.DB
	full atomic.Bool
}

// errDiskFull is what a change that could not be written returns in tests.
var errDiskFull = errors.New("no space left on device")

// Update runs a change. On a full disk the change runs, and fails as it is
// written: nothing of it stays, and what it refuses is still refused.
func (d *database) Update(change func(*bolt.Tx) error) error {
	return d.DB.Update(func(tx *bolt.Tx) error {
		if err := change(tx); err != nil {
			return err
		}
		if d.full.Load() {
			return errDiskFull
		}
		return nil
	})
}

// Store is the server's database.
type Store struct {
	db       *database
	aead     cipher.AEAD
	macKey   []byte
	knownKey []byte
	copyKey  []byte
	resetKey []byte
	dir      string
	// blobs holds the files' bytes. Every name is opened inside it, so no
	// name or link can reach anything outside the folder.
	blobs *os.Root
	clock atomic.Pointer[func() time.Time]
	// hashing and hashingKept hold the places of the password checks running
	// (passwordKey).
	hashing, hashingKept chan struct{}
	// files guards coming, the bytes of the uploads still being received:
	// by sender, by "@" and the sender's domain, and in all under "".
	files      sync.Mutex
	coming     map[string]int64
	fileLimits atomic.Pointer[FileLimits]
	// departed moves on each time a departure is recorded (DeparturesRecorded).
	departed atomic.Uint64
}

// Open opens or creates the database in dir, as a development build: it
// neither checks nor moves on the newest release that opened it.
func Open(dir, keyFile string) (*Store, error) { return OpenRelease(dir, keyFile, "") }

// OpenRelease opens or creates the database in dir as the release running.
// keyFile holds the 32-byte instance key. It is created with owner-only
// permissions only with the database, when there is none yet; a key that is
// missing, or that opens nothing the database holds sealed, is refused with
// a *KeyError. A release older than the newest that opened the database is
// refused with an *OlderError. Either is refused before anything is written;
// a newer release is kept as the newest.
func OpenRelease(dir, keyFile, running string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	blobDir := filepath.Join(dir, "blobs")
	if err := os.MkdirAll(blobDir, 0o700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, "mohur.db")
	_, err := os.Lstat(dbPath)
	isNew := errors.Is(err, os.ErrNotExist)
	if err != nil && !isNew {
		return nil, err
	}
	key, err := instanceKey(keyFile, isNew)
	if errors.Is(err, os.ErrNotExist) {
		return nil, &KeyError{Key: keyFile, Data: dir, Missing: true, err: err}
	}
	if err != nil {
		return nil, err
	}
	aead, err := sealer(key)
	if err != nil {
		clear(key)
		return nil, err
	}
	macKey, err := hkdf.Key(sha256.New, key, nil, "mohur/recovery/v1", 32)
	if err != nil {
		clear(key)
		return nil, err
	}
	knownKey, err := hkdf.Key(sha256.New, key, nil, "mohur/known/v1", 32)
	if err != nil {
		clear(key)
		return nil, err
	}
	sealing, err := copyKey(key)
	if err != nil {
		clear(key)
		return nil, err
	}
	resetKey, err := resetKeyFrom(key)
	clear(key)
	if err != nil {
		return nil, err
	}
	// A write that needs bbolt to map more of the file waits for every read
	// to end, and a daily copy is one long read. Mapped ahead, no write
	// waits for it (see mmap_linux.go).
	db, err := bolt.Open(dbPath, 0o600, &bolt.Options{Timeout: 2 * time.Second, InitialMmapSize: mmapAhead})
	if err != nil {
		return nil, err
	}
	err = db.Update(func(tx *bolt.Tx) error {
		last := newestRelease(tx)
		if release.Newer(running, last) {
			return &OlderError{What: "this server's data was last opened by", Newest: last, Running: running}
		}
		if !keyOpens(tx, aead) {
			return &KeyError{Key: keyFile, Data: dir}
		}
		beforeOwed := tx.Bucket(bucketOwed) == nil && tx.Bucket(bucketConnections) != nil
		for _, b := range allBuckets {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}
		if v := newest(last, running); v != last {
			if err := put(tx, bucketMeta, releaseKey, v); err != nil {
				return err
			}
		}
		if beforeOwed {
			if _, err := oweHandshakes(tx, time.Now().Unix()); err != nil {
				return err
			}
		}
		return migrateQueue(tx)
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	blobs, err := os.OpenRoot(blobDir)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	st := &Store{db: &database{DB: db}, aead: aead, macKey: macKey, knownKey: knownKey, copyKey: sealing, resetKey: resetKey, dir: dir, blobs: blobs, hashing: make(chan struct{}, 1), hashingKept: make(chan struct{}, 1), coming: map[string]int64{}}
	st.SetClock(time.Now)
	st.SetFileLimits(defaultFileLimits(blobDir))
	// Nothing is being received before the server starts, so every file no
	// record names goes.
	_ = db.Update(func(tx *bolt.Tx) error {
		st.removeStrays(tx, 0, 0)
		return nil
	})
	if st.HasAdmin() {
		// Left over if the server stopped between setup and removing it; the
		// code in it was spent with setup.
		_ = os.Remove(st.SetupCodePath())
	}
	return st, nil
}

// Close closes the database and the files' folder.
func (s *Store) Close() error { return errors.Join(s.db.Close(), s.blobs.Close()) }

// SetClock replaces the clock; tests only. It is safe while requests run.
func (s *Store) SetClock(now func() time.Time) { s.clock.Store(&now) }

// SetDiskFull makes every change fail as on a full disk, or lets them
// through again; tests only. It is safe while requests run.
func (s *Store) SetDiskFull(full bool) { s.db.full.Store(full) }

// HoldPasswordCheck takes the place for a password check that everyone shares,
// until free is called; tests only.
func (s *Store) HoldPasswordCheck() (free func()) {
	s.hashing <- struct{}{}
	return func() { <-s.hashing }
}

func (s *Store) now() time.Time { return (*s.clock.Load())() }

// instanceKey reads the instance key at path. A missing one is made only
// when create is set, for a new database; else the read's error is returned.
func instanceKey(path string, create bool) ([]byte, error) {
	b, err := os.ReadFile(path) // #nosec G304 -- the operator chooses the key path at start
	if err == nil {
		if len(b) != 32 {
			clear(b)
			return nil, fmt.Errorf("instance key %s: want 32 bytes, found %d", path, len(b))
		}
		return b, nil
	}
	if !errors.Is(err, os.ErrNotExist) || !create {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- operator-chosen path
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(key); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, err
	}
	return key, f.Close()
}

// seal encrypts plain for the record named label; the label is bound as
// associated data so a sealed value cannot be moved to another record.
func (s *Store) seal(label string, plain []byte) []byte {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic("mohur: random source failed")
	}
	return s.aead.Seal(nonce, nonce, plain, []byte("mohur/seal/v1/"+label))
}

func (s *Store) open(label string, sealed []byte) ([]byte, error) {
	return unseal(s.aead, label, sealed)
}

func unseal(aead cipher.AEAD, label string, sealed []byte) ([]byte, error) {
	n := aead.NonceSize()
	if len(sealed) < n {
		return nil, ErrRefused
	}
	return aead.Open(nil, sealed[:n], sealed[n:], []byte("mohur/seal/v1/"+label))
}

// sealer is the AEAD that seals records, from the instance key.
func sealer(instanceKey []byte) (cipher.AEAD, error) {
	sealKey, err := hkdf.Key(sha256.New, instanceKey, nil, "mohur/seal/v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(sealKey)
	clear(sealKey)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func get[T any](tx *bolt.Tx, bucket []byte, key string) (T, error) {
	var v T
	raw := tx.Bucket(bucket).Get([]byte(key))
	if raw == nil {
		return v, ErrNotFound
	}
	return v, json.Unmarshal(raw, &v)
}

// refusedIfMissing turns a record that is not there into a refusal. A read
// that failed stays what it is, so no one hears that they, or their code, are
// not known when the server could not look.
func refusedIfMissing(err error) error {
	if errors.Is(err, ErrNotFound) {
		return ErrRefused
	}
	return err
}

func put(tx *bolt.Tx, bucket []byte, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return tx.Bucket(bucket).Put([]byte(key), raw)
}

// Org is this server's organization.
type Org struct {
	Name    string `json:"name"`
	Domain  string `json:"domain"`
	Server  string `json:"server"`
	Pub     []byte `json:"pub"`
	Priv    []byte `json:"priv"` // sealed
	Created int64  `json:"created"`
	// DNSChecked is when the TXT record last matched; zero if never.
	DNSChecked int64 `json:"dnsChecked"`
}

// Key returns the organization's public key.
func (o Org) Key() ed25519.PublicKey { return ed25519.PublicKey(o.Pub) }

// Org returns the organization and its private key, or ErrNotFound before setup.
func (s *Store) Org() (Org, ed25519.PrivateKey, error) {
	var o Org
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		o, err = get[Org](tx, bucketMeta, "org")
		return err
	})
	if err != nil {
		return Org{}, nil, err
	}
	seed, err := s.open("org", o.Priv)
	if err != nil || len(seed) != ed25519.SeedSize {
		return Org{}, nil, fmt.Errorf("organization key cannot be unsealed: wrong instance key?")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	clear(seed)
	return o, priv, nil
}

func ed25519GenerateKey() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

// MarkDNS records the time the TXT record last matched, or zero.
func (s *Store) MarkDNS(at int64) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		o, err := get[Org](tx, bucketMeta, "org")
		if err != nil {
			return err
		}
		o.DNSChecked = at
		return put(tx, bucketMeta, "org", o)
	})
}

// SetupCode is the one-time code made at first start. Only its hash is kept
// in the database.
type SetupCode struct {
	Hash    [32]byte `json:"hash"`
	Expires int64    `json:"expires"`
}

// SetupCodeFile is the file in the data directory that holds the setup code,
// grouped for typing, until setup is done. Only the server's account and root
// can read it. The code is never logged: more people may read the log, and
// log lines get pasted.
const SetupCodeFile = "setup-code"

// SetupCodePath is where NewSetupCode writes the code.
func (s *Store) SetupCodePath() string { return filepath.Join(s.dir, SetupCodeFile) }

// SetupCodeLifetime is how long a setup code works.
const SetupCodeLifetime = 24 * time.Hour

// NewSetupCode replaces any setup code with a new one valid for a day and
// writes it to SetupCodePath. It is refused once an admin exists.
func (s *Store) NewSetupCode() (string, error) {
	code := RandomCode(15)
	err := s.db.Update(func(tx *bolt.Tx) error {
		if k, _ := tx.Bucket(bucketAdmins).Cursor().First(); k != nil {
			return ErrRefused
		}
		return put(tx, bucketMeta, "setup", SetupCode{Hash: sha256.Sum256([]byte(code)), Expires: s.now().Add(SetupCodeLifetime).Unix()})
	})
	if err != nil {
		return "", err
	}
	if err := writePrivate(s.SetupCodePath(), []byte(GroupCode(code)+"\n")); err != nil {
		return "", err
	}
	return code, nil
}

// RenewSetupCode replaces the setup code once it has expired, until setup is
// done, and reports whether it did: the file then always holds a code that
// works, without a restart (C84).
func (s *Store) RenewSetupCode() (bool, error) {
	stale := false
	_ = s.db.View(func(tx *bolt.Tx) error {
		if k, _ := tx.Bucket(bucketAdmins).Cursor().First(); k != nil {
			return nil
		}
		sc, err := get[SetupCode](tx, bucketMeta, "setup")
		stale = err != nil || sc.Expires <= s.now().Unix()
		return nil
	})
	if !stale {
		return false, nil
	}
	switch _, err := s.NewSetupCode(); {
	case errors.Is(err, ErrRefused):
		return false, nil // set up meanwhile
	case err != nil:
		return false, err
	}
	return true, nil
}

// GroupCode splits a code into groups of four for reading and typing.
func GroupCode(code string) string {
	var parts []string
	for i := 0; i < len(code); i += 4 {
		parts = append(parts, code[i:min(i+4, len(code))])
	}
	return strings.Join(parts, "-")
}

// writePrivate replaces path with data, readable by its owner only. A reader
// sees the old file or the new one, never part of one.
func writePrivate(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*") // created 0600
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }() // nothing left after the rename
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// HasAdmin reports whether setup has finished.
func (s *Store) HasAdmin() bool {
	found := false
	_ = s.db.View(func(tx *bolt.Tx) error {
		k, _ := tx.Bucket(bucketAdmins).Cursor().First()
		found = k != nil
		return nil
	})
	return found
}
