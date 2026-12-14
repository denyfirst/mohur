package store

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

// A copy changed outside the server is refused, however it was changed, and
// one with no seal, or a seal that is not one, is no copy. Only the instance
// key could seal it again.
func TestACopyChangedOutsideTheServerIsRefused(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	joinWithPreKeys(t, s, "aylin", 1)
	joinWithPreKeys(t, s, "murad", 1)
	good := writeCopy(t, s)
	if o, err := s.CheckCopy(good); err != nil || o.Domain != "alpha.e2e.test" {
		t.Fatalf("the copy: %+v, %v", o, err)
	}
	readSealOf := func(tx *bolt.Tx) seal {
		var sl seal
		if err := json.Unmarshal(tx.Bucket(bucketCopy).Get([]byte(sealName)), &sl); err != nil {
			t.Fatal(err)
		}
		return sl
	}
	putSeal := func(tx *bolt.Tx, v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return tx.Bucket(bucketCopy).Put([]byte(sealName), raw)
	}
	otherKey := make([]byte, 32)
	_, _ = rand.Read(otherKey)
	for name, c := range map[string]struct {
		change func(tx *bolt.Tx) error
		want   error
	}{
		"an invite added": {func(tx *bolt.Tx) error {
			return tx.Bucket(bucketInvites).Put([]byte("a-code-they-know"), []byte(`{"username":"it-support","expires":4102444800}`))
		}, ErrChanged},
		"a person changed": {func(tx *bolt.Tx) error {
			b := tx.Bucket(bucketPeople)
			return b.Put([]byte("aylin"), bytes.Replace(b.Get([]byte("aylin")), []byte("Aylin"), []byte("Murad"), 1))
		}, ErrChanged},
		"a person removed": {func(tx *bolt.Tx) error { return tx.Bucket(bucketPeople).Delete([]byte("murad")) }, ErrChanged},
		"a sequence moved": {func(tx *bolt.Tx) error { return tx.Bucket(bucketPeople).SetSequence(7) }, ErrChanged},
		"a bucket added":   {func(tx *bolt.Tx) error { _, err := tx.CreateBucket([]byte("extra")); return err }, ErrChanged},
		"a bucket inside":  {func(tx *bolt.Tx) error { _, err := tx.Bucket(bucketPeople).CreateBucket([]byte("inner")); return err }, ErrChanged},
		"an empty seal":    {func(tx *bolt.Tx) error { return tx.Bucket(bucketCopy).Put([]byte(sealName), nil) }, ErrNotACopy},
		"a record moved": {func(tx *bolt.Tx) error {
			people := tx.Bucket(bucketPeople)
			v := bytes.Clone(people.Get([]byte("murad")))
			if err := people.Delete([]byte("murad")); err != nil {
				return err
			}
			return tx.Bucket(bucketInvites).Put([]byte("murad"), v)
		}, ErrChanged},
		"an older time": {func(tx *bolt.Tx) error {
			sl := readSealOf(tx)
			sl.Made -= 86400
			return putSeal(tx, sl)
		}, ErrChanged},
		"sealed with another key": {func(tx *bolt.Tx) error { return sealCopy(tx, otherKey, copyMade.Unix()) }, ErrChanged},
		"no seal":                 {func(tx *bolt.Tx) error { return tx.DeleteBucket(bucketCopy) }, errUnsealed},
		"a seal cut short": {func(tx *bolt.Tx) error {
			sl := readSealOf(tx)
			sl.MAC = sl.MAC[:16]
			return putSeal(tx, sl)
		}, ErrNotACopy},
		"a seal with no time": {func(tx *bolt.Tx) error {
			sl := readSealOf(tx)
			sl.Made = 0
			return putSeal(tx, sl)
		}, ErrNotACopy},
		"a seal that is not one": {func(tx *bolt.Tx) error { return tx.Bucket(bucketCopy).Put([]byte(sealName), []byte("{")) }, ErrNotACopy},
		"more beside the seal":   {func(tx *bolt.Tx) error { return tx.Bucket(bucketCopy).Put([]byte("note"), []byte("x")) }, ErrNotACopy},
		"no seal in its place":   {func(tx *bolt.Tx) error { return tx.Bucket(bucketCopy).Delete([]byte(sealName)) }, ErrNotACopy},
		"a seal by another name": {func(tx *bolt.Tx) error {
			b := tx.Bucket(bucketCopy)
			raw := bytes.Clone(b.Get([]byte(sealName)))
			if err := b.Delete([]byte(sealName)); err != nil {
				return err
			}
			return b.Put([]byte("other"), raw)
		}, ErrNotACopy},
		"a seal with a sequence": {func(tx *bolt.Tx) error { return tx.Bucket(bucketCopy).SetSequence(1) }, ErrNotACopy},
		"a seal that is a bucket": {func(tx *bolt.Tx) error {
			b := tx.Bucket(bucketCopy)
			if err := b.Delete([]byte(sealName)); err != nil {
				return err
			}
			_, err := b.CreateBucket([]byte(sealName))
			return err
		}, ErrNotACopy},
	} {
		_, err := s.CheckCopy(changeCopy(t, good, c.change))
		if !errors.Is(err, c.want) || (c.want == ErrChanged && errors.Is(err, ErrNotACopy)) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		} else {
			t.Logf("%s: %v", name, err)
		}
	}
	if _, err := s.CheckCopy(liveFile(t, s)); !errors.Is(err, errUnsealed) {
		t.Errorf("the database itself: %v", err)
	}
	if _, err := s.CheckCopy(good); err != nil {
		t.Fatalf("the copy after all that: %v", err)
	}
}

// Restore says when the copy was made, by its seal, whatever its file is
// called: an older copy under a newer name shows. A copy is made only as a
// new file in its folder.
func TestRestoreSaysWhenTheCopyWasMade(t *testing.T) {
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	dir := filepath.Dir(keyFile)
	copies := t.TempDir()
	root, err := os.OpenRoot(copies)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	old := filepath.Join(copies, "mohur-20261210T040000Z.db")
	if _, err := s.MakeCopy(root, filepath.Base(old), copyMade); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MakeCopy(root, filepath.Base(old), copyMade); !errors.Is(err, os.ErrExist) {
		t.Fatalf("a copy was written over another: %v", err)
	}
	if _, err := s.MakeCopy(root, "../outside.db", copyMade); err == nil {
		t.Fatal("a copy was made outside its folder")
	}
	if _, err := os.Stat(filepath.Join(copies, "..", "outside.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a copy outside its folder: %v", err)
	}
	_ = s.Close()
	r, err := Restore(old, dir, keyFile, time.Now())
	if err != nil || !r.Made.Equal(copyMade) {
		t.Fatalf("restored a copy made %v: %v", r.Made, err)
	}
}

// A copy holds records only, so what was deleted before it was made is in
// none of its pages, though the database's own file may still hold it. The
// record spans many pages, so a few reused by a later write cannot hide it.
func TestACopyHoldsNothingDeleted(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	random := make([]byte, 16)
	_, _ = rand.Read(random)
	gone := []byte("a record deleted before the copy " + hex.EncodeToString(random))
	if err := s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bucketMeta).Put([]byte("gone"), bytes.Repeat(gone, 4096)) }); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bucketMeta).Delete([]byte("gone")) }); err != nil {
		t.Fatal(err)
	}
	live, err := os.ReadFile(liveFile(t, s))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(live, gone) {
		t.Fatal("the database's file no longer holds the deleted record, so this test shows nothing")
	}
	copied, err := os.ReadFile(writeCopy(t, s)) // #nosec G304 -- a test's own file
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(copied, gone) {
		t.Fatal("the copy holds a record deleted before it was made")
	}
}

// A write never waits for a copy, which is one long read, to end.
func TestAWriteDoesNotWaitForACopy(t *testing.T) {
	if mmapAhead == 0 {
		t.Skip("the database is mapped ahead only on 64-bit Linux, where the server runs")
	}
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	reading, done := make(chan struct{}), make(chan struct{})
	go func() {
		_ = s.db.View(func(*bolt.Tx) error {
			close(reading)
			<-done
			return nil
		})
	}()
	<-reading
	wrote := make(chan error, 1)
	go func() {
		filler := bytes.Repeat([]byte("x"), 4096)
		wrote <- s.db.Update(func(tx *bolt.Tx) error {
			b, err := tx.CreateBucket([]byte("filler"))
			if err != nil {
				return err
			}
			for i := range 2048 {
				if err := b.Put([]byte(hex.EncodeToString([]byte{byte(i >> 8), byte(i)})), filler); err != nil {
					return err
				}
			}
			return nil
		})
	}()
	select {
	case err := <-wrote:
		close(done)
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		close(done)
		<-wrote
		t.Fatal("a write of 8 MiB waited for a read to end")
	}
}

// Sealed tells a copy from the database and from anything else, without
// checking the seal.
func TestSealedTellsACopy(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	if !Sealed(writeCopy(t, s)) {
		t.Fatal("a copy is not sealed")
	}
	noise := filepath.Join(t.TempDir(), "noise.db")
	random := make([]byte, 64<<10)
	_, _ = rand.Read(random)
	if err := os.WriteFile(noise, random, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"the database": liveFile(t, s),
		"random bytes": noise,
		"no file":      filepath.Join(t.TempDir(), "missing.db"),
		"a folder":     t.TempDir(),
	} {
		if Sealed(path) {
			t.Errorf("%s is sealed", name)
		}
	}
}

// shapeMAC is the seal's MAC over a database built by build, with a fixed key.
func shapeMAC(t *testing.T, made int64, build func(tx *bolt.Tx) error) string {
	t.Helper()
	db, err := bolt.Open(filepath.Join(t.TempDir(), "shape.db"), 0o600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Update(build); err != nil {
		t.Fatal(err)
	}
	key, err := copyKey(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	var mac []byte
	if err := db.View(func(tx *bolt.Tx) error { mac, err = copyMAC(tx, key, made); return err }); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(mac)
}

// shape builds a bucket "zz" from a description: a string is a record, a map
// a bucket inside, and the key "#" the bucket's sequence.
func shape(top map[string]any) func(tx *bolt.Tx) error {
	var fill func(b *bolt.Bucket, m map[string]any) error
	fill = func(b *bolt.Bucket, m map[string]any) error {
		for k, v := range m {
			switch v := v.(type) {
			case string:
				if err := b.Put([]byte(k), []byte(v)); err != nil {
					return err
				}
			case uint64:
				if err := b.SetSequence(v); err != nil {
					return err
				}
			case map[string]any:
				inner, err := b.CreateBucket([]byte(k))
				if err != nil {
					return err
				}
				if err := fill(inner, v); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return func(tx *bolt.Tx) error {
		b, err := tx.CreateBucket([]byte("zz"))
		if err != nil {
			return err
		}
		return fill(b, top)
	}
}

// No two databases get the same seal, however their parts line up: every
// part is length-prefixed and every bucket, record and bucket's end tagged.
func TestNoTwoShapesSealAlike(t *testing.T) {
	type m = map[string]any
	for name, pair := range map[string][2]m{
		"a record moved into the bucket before it": {{"a": m{"c": "v"}, "z": "w"}, {"a": m{"c": "v", "z": "w"}}},
		"a record moved in, its parts lined up":    {{"a": m{"c": "v"}, "z": "end"}, {"a": m{"c": "v", "end": "z"}}},
		"a bucket that looks like a record":        {{"record": m{"#": uint64(5)}}, {"5": "end"}},
		"a bucket renamed":                         {{"a": m{"c": "v"}}, {"b": m{"c": "v"}}},
		"a key renamed":                            {{"k": "v"}, {"j": "v"}},
		"a value changed":                          {{"k": "v"}, {"k": "w"}},
		"a key and value split elsewhere":          {{"ab": "c"}, {"a": "bc"}},
		"a sequence changed":                       {{"#": uint64(1)}, {"#": uint64(2)}},
		"a record and an empty bucket":             {{"k": "v"}, {"k": "v", "e": m{}}},
	} {
		if a, b := shapeMAC(t, 1, shape(pair[0])), shapeMAC(t, 1, shape(pair[1])); a == b {
			t.Errorf("%s: both seal as %s", name, a)
		}
	}
	one := shape(m{"k": "v"})
	if shapeMAC(t, 1, one) == shapeMAC(t, 2, one) {
		t.Error("a copy made at another time seals alike")
	}
	withSeal := func(tx *bolt.Tx) error {
		if err := one(tx); err != nil {
			return err
		}
		return sealCopy(tx, bytes.Repeat([]byte{9}, 32), 1)
	}
	if shapeMAC(t, 1, one) != shapeMAC(t, 1, withSeal) {
		t.Error("the seal seals itself")
	}
}

// The seal is format v1 on every server and every release: a known answer,
// computed apart from this code, from the format as ARCHITECTURE.md says it.
func TestTheSealHasOneFormat(t *testing.T) {
	type m = map[string]any
	got := shapeMAC(t, 1765000000, shape(m{"#": uint64(3), "a": m{"c": "v"}, "k": "v"}))
	if want := "b3c330ba630805019f1749a31595ac452918c6c487319e65e692ef8471811c79"; got != want {
		t.Fatalf("the seal is %s, want %s", got, want)
	}
}
