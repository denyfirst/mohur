package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	bolt "go.etcd.io/bbolt"
)

// A key is made only with a new database. One that is missing where there is
// data, or the wrong size, stops the server before anything is written.
func TestTheInstanceKeyIsMadeOnlyWithANewDatabase(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(t.TempDir(), "instance.key")
	s, err := Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(keyFile)
	if err != nil || len(key) != 32 {
		t.Fatalf("the key made with the database: %d bytes, %v", len(key), err)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(keyFile); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("the key is kept as %v: %v", info.Mode(), err)
		}
	}

	// Gone before setup, with nothing sealed yet, it is still refused.
	if err := os.Remove(keyFile); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "mohur.db")
	before := readAll(t, db)
	_, err = Open(dir, keyFile)
	var ke *KeyError
	if !errors.As(err, &ke) || !ke.Missing || !errors.Is(err, os.ErrNotExist) ||
		!strings.Contains(err.Error(), "the instance key "+keyFile+" is missing, and "+dir+" holds this server's data, so nothing was changed") {
		t.Fatalf("with the key gone: %v", err)
	}
	if _, err := os.Stat(keyFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a key was made for data made with another: %v", err)
	}
	if !bytes.Equal(readAll(t, db), before) {
		t.Fatal("the database changed")
	}

	// A key of the wrong size is refused, and left as it is.
	if err := os.WriteFile(keyFile, key[:31], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, keyFile); err == nil || !strings.Contains(err.Error(), "want 32 bytes, found 31") {
		t.Fatalf("a short key: %v", err)
	}
	if got, err := os.ReadFile(keyFile); err != nil || !bytes.Equal(got, key[:31]) {
		t.Fatalf("the short key changed: %v", err)
	}

	// Put back, it opens the data again.
	if err := os.WriteFile(keyFile, key, 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(dir, keyFile); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
}

// A database whose name is a link to nothing is not new: no key is made for
// it.
func TestALinkInPlaceOfTheDatabaseIsNotANewOne(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("making a link needs more than a user's rights on Windows")
	}
	dir := t.TempDir()
	if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere.db"), filepath.Join(dir, "mohur.db")); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(t.TempDir(), "instance.key")
	var ke *KeyError
	if _, err := Open(dir, keyFile); !errors.As(err, &ke) || !ke.Missing {
		t.Fatalf("over a link to nothing: %v", err)
	}
	if _, err := os.Stat(keyFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a key was made: %v", err)
	}
}

// A key that opens nothing the data holds sealed stops the server before
// anything is written. One record that opens is enough, so damage to the
// others does not.
func TestAKeyThatOpensNothingIsRefused(t *testing.T) {
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	dir := filepath.Dir(keyFile)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "mohur.db")
	other := filepath.Join(t.TempDir(), "other.key")
	if err := os.WriteFile(other, bytes.Repeat([]byte{7}, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	refused := func(what string) {
		t.Helper()
		before := readAll(t, db)
		_, err := OpenRelease(dir, other, "v0.5.0")
		var ke *KeyError
		if !errors.As(err, &ke) || ke.Missing || err.Error() != "the instance key "+other+" does not open this server's data in "+dir+", so nothing was changed. Put back the key the data was made with" {
			t.Fatalf("%s, with another key: %v", what, err)
		}
		if !bytes.Equal(readAll(t, db), before) {
			t.Fatalf("%s: the database changed", what)
		}
	}
	opened := func(what string) {
		t.Helper()
		s, err := Open(dir, keyFile)
		if err != nil {
			t.Fatalf("%s, with its key: %v", what, err)
		}
		_ = s.Close()
	}
	refused("set up")
	opened("set up")

	// Each change flips one bit of a sealed record; again, it puts it back.
	flipOrg := func() {
		damage(t, db, bucketMeta, "org", func(raw []byte) []byte {
			var o Org
			mustJSON(t, raw, &o)
			o.Priv[len(o.Priv)-1] ^= 1
			return marshal(t, o)
		})
	}
	flipAdmin := func() {
		damage(t, db, bucketAdmins, "admin", func(raw []byte) []byte {
			var a Admin
			mustJSON(t, raw, &a)
			a.Seed[len(a.Seed)-1] ^= 1
			return marshal(t, a)
		})
	}
	flipOrg()
	refused("only the admin's seed opening")
	opened("only the admin's seed opening")
	flipOrg()
	flipAdmin()
	refused("only the organization's key opening")
	opened("only the organization's key opening")

	// Both damaged, nothing sealed opens, so even the right key is refused.
	flipOrg()
	var ke *KeyError
	if _, err := Open(dir, keyFile); !errors.As(err, &ke) {
		t.Fatalf("with nothing sealed that opens: %v", err)
	}
}

// Before setup, the certificate records are what the key seals; with none,
// any key opens the data.
func TestBeforeSetupTheCertificateRecordsTellTheKey(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(t.TempDir(), "instance.key")
	s, err := Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other.key")
	if err := os.WriteFile(other, bytes.Repeat([]byte{7}, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(dir, other); err != nil {
		t.Fatalf("with nothing sealed yet: %v", err)
	}
	_ = s.Close()

	if s, err = Open(dir, keyFile); err != nil {
		t.Fatal(err)
	}
	if err := s.ACMEPut("acme_account+key", []byte("account key")); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	var ke *KeyError
	if _, err := Open(dir, other); !errors.As(err, &ke) || ke.Missing {
		t.Fatalf("with a certificate record sealed: %v", err)
	}
	if s, err = Open(dir, keyFile); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
}

func readAll(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// damage changes the record key in bucket with change, outside the server.
func damage(t *testing.T, path string, bucket []byte, key string, change func([]byte) []byte) {
	t.Helper()
	db, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucket)
		raw := b.Get([]byte(key))
		if raw == nil {
			return errors.New("no record " + key)
		}
		return b.Put([]byte(key), change(append([]byte(nil), raw...)))
	}); err != nil {
		t.Fatal(err)
	}
}

func mustJSON(t *testing.T, raw []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatal(err)
	}
}

func marshal(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
