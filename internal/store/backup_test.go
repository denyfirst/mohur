package store

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"hash/fnv"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// copyMade is when writeCopy says its copies were made.
var copyMade = time.Date(2026, 12, 3, 10, 15, 0, 0, time.UTC)

// writeCopy makes a copy of s's database in a new file and returns its path.
func writeCopy(t *testing.T, s *Store) string {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	path := filepath.Join(dir, "mohur-20261203T101500Z.db")
	n, err := s.MakeCopy(root, filepath.Base(path), copyMade)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != n {
		t.Fatalf("the copy is said to have %d bytes: %v, %v", n, info, err)
	}
	return path
}

// changeCopy returns a new file with the copy at path changed by change,
// through bbolt.
func changeCopy(t *testing.T, path string, change func(tx *bolt.Tx) error) string {
	t.Helper()
	b, err := os.ReadFile(path) // #nosec G304 -- a test's own file
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), filepath.Base(path))
	if err := os.WriteFile(out, b, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := bolt.Open(out, 0o600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	err = db.Update(change)
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// liveFile returns a new file with the bytes of s's own database: whole, but
// no copy.
func liveFile(t *testing.T, s *Store) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(s.dir, "mohur.db"))
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "mohur.db")
	if err := os.WriteFile(out, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return out
}

// joinWithPreKeys invites user and joins a device with n one-time prekeys.
func joinWithPreKeys(t *testing.T, s *Store, user string, n int) Person {
	t.Helper()
	code, _, err := s.Invite(user, strings.ToUpper(user[:1])+user[1:])
	if err != nil {
		t.Fatal(err)
	}
	var keys []proto.PreKey
	for i := range n {
		keys = append(keys, proto.PreKey{ID: uint32(i + 1), Pub: proto.B64([]byte{5, byte(i)})}) // #nosec G115 -- small
	}
	p, _, err := s.Redeem(Join{Code: code, Label: "laptop", PreKeys: keys}, func(*proto.DeviceCert) {})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func putBlob(t *testing.T, s *Store, id string) {
	t.Helper()
	if _, err := s.PutBlob(id, "kamran@beta.e2e.test", "aylin@alpha.e2e.test", strings.NewReader("sealed bytes of "+id)); err != nil {
		t.Fatal(err)
	}
}

func blobID(name string) string { return proto.B64([]byte(fmtID(name))) }

func fmtID(name string) string { return (name + "................")[:16] }

// A copy holds the whole database, made while it stays open, and it checks
// out with the instance key that made it and no other.
func TestACopyChecksOutOnlyWithItsInstanceKey(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	joinWithPreKeys(t, s, "aylin", 3)
	path := writeCopy(t, s)
	o, err := s.CheckCopy(path)
	want, _, _ := s.Org()
	if err != nil || o.Domain != "alpha.e2e.test" || !bytes.Equal(o.Pub, want.Pub) {
		t.Fatalf("the copy checks out as %+v, %v", o, err)
	}
	if _, _, err := s.Invite("murad", "Murad"); err != nil {
		t.Fatalf("the database is not writable after a copy: %v", err)
	}

	other, _, _ := setUpAdmin(t, "another admin password here")
	if _, err := other.CheckCopy(path); !errors.Is(err, ErrOtherKey) {
		t.Fatalf("another server's key opened the copy: %v", err)
	}
}

// Only a whole copy of a set-up Mohur database is a copy.
func TestOnlyAWholeCopyIsACopy(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	good, err := os.ReadFile(writeCopy(t, s))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file := func(name string, b []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	noise := make([]byte, 64<<10)
	_, _ = rand.Read(noise)
	damaged := bytes.Clone(good)
	copy(damaged[len(damaged)/2:], noise[:4096]) // pages in the middle overwritten
	// One page overwritten, found by its number in the meta page bbolt reads:
	// the root, read only once bbolt has the file open, and the freelist,
	// read while it opens the file.
	page := func(at int) []byte {
		size := int(binary.NativeEndian.Uint32(good[24:]))
		n := int(binary.NativeEndian.Uint64(good[activeMeta(good)+at:])) // #nosec G115 -- a page number in a small test file
		b := bytes.Clone(good)
		copy(b[n*size:(n+1)*size], noise)
		return b
	}
	fresh, err := Open(filepath.Join(dir, "fresh"), filepath.Join(dir, "fresh.key"))
	if err != nil {
		t.Fatal(err)
	}
	freshCopy := writeCopy(t, fresh)
	_ = fresh.Close()
	big := bigFreelist(t)
	cases := map[string]string{
		"empty":                                 file("empty", nil),
		"random bytes":                          file("noise", noise),
		"cut in half":                           file("half", good[:len(good)/2]),
		"damaged pages":                         file("damaged", damaged),
		"a damaged root page":                   file("root", page(16)),
		"a damaged freelist page":               file("freelist", page(32)),
		"a bucket past the file's end":          file("past", bucketPast(t, good, "people")),
		"a damaged meta page":                   file("meta", editCopy(good, func(b []byte, m [2]int, _ int) { b[m[1]+48] ^= 1 })),
		"meta pages without a page size":        file("pagesize", editCopy(good, func(b []byte, m [2]int, _ int) { setPageSize(b, m, 0) })),
		"a freelist that counts past its pages": file("count", editCopy(good, func(b []byte, m [2]int, ps int) { countPast(b, m, ps) })),
		"a freelist cut short":                  file("freelist-cut", big[:freelistAt(big)+pageSize(big)]),
		"a freelist page marked as a leaf":      file("leaf", editCopy(good, func(b []byte, m [2]int, ps int) { binary.NativeEndian.PutUint16(b[freelistAt(b)+8:], 0x02) })),
		"a freelist that frees a page in use":   file("in-use", freeRoot(big)),
		"a database before any setup":           freshCopy,
		"a folder":                              dir,
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(dir, "link")
		if err := os.Symlink(file("good", good), link); err != nil {
			t.Fatal(err)
		}
		cases["a link to a copy"] = link
	}
	// Nothing checked stays open: on Windows the folder could not be removed,
	// and on Linux the count of open files tells.
	open := openFiles()
	sealedAnyway := map[string]bool{"a database before any setup": true, "damaged pages": true,
		"a bucket past the file's end": true, "a freelist that frees a page in use": true}
	for name, path := range cases {
		if _, err := s.CheckCopy(path); !errors.Is(err, ErrNotACopy) {
			t.Errorf("%s: %v", name, err)
		} else {
			t.Logf("%s: %v", name, err)
		}
		// Sealed does not check the seal, nor the pages beside it.
		if !sealedAnyway[name] && Sealed(path) {
			t.Errorf("%s is said to be sealed", name)
		}
	}
	if _, err := s.CheckCopy(file("good-too", good)); err != nil {
		t.Fatalf("the whole copy: %v", err)
	}
	if now := openFiles(); now != open {
		t.Fatalf("%d files were open before the checks, %d after", open, now)
	}
}

// Restore puts the copy back, keeps the database it replaced, drops one-time
// prekeys apps may have used since, and keeps the files in transit in step
// with the records.
func TestRestorePutsTheCopyBackAndKeepsTheDatabaseItReplaced(t *testing.T) {
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	dir := filepath.Dir(keyFile)
	aylin := joinWithPreKeys(t, s, "aylin", 5)
	// A second device, with two prekeys of its own.
	if _, err := s.AddDevice("aylin", aylin.Devices[0].ID, joinOther(2), func(*proto.DeviceCert) {}); err != nil {
		t.Fatal(err)
	}
	putBlob(t, s, blobID("kept"))
	putBlob(t, s, blobID("fetched-later"))
	copyPath := writeCopy(t, s)
	copyBytes, err := os.ReadFile(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	org, _, _ := s.Org()

	// After the copy: someone joins, one file is fetched, another arrives.
	joinWithPreKeys(t, s, "murad", 2)
	if err := s.DeleteBlob(blobID("fetched-later")); err != nil {
		t.Fatal(err)
	}
	putBlob(t, s, blobID("arrived-later"))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	r, err := Restore(copyPath, dir, keyFile, now)
	if err != nil {
		t.Fatal(err)
	}
	if r.Org.Domain != "alpha.e2e.test" || r.PreKeys != 7 || r.Gone != 1 || r.Unknown != 1 {
		t.Fatalf("restored %+v", r)
	}
	if want := filepath.Join(dir, "mohur.db.before-restore-20261203T120000Z"); r.Before != want {
		t.Fatalf("the replaced database is kept as %q, want %q", r.Before, want)
	}
	if !r.Made.Equal(copyMade) {
		t.Fatalf("the copy says it was made %v, want %v", r.Made, copyMade)
	}
	if after, err := os.ReadFile(copyPath); err != nil || !bytes.Equal(after, copyBytes) {
		t.Fatalf("the copy put back changed: %v", err)
	}

	back, err := Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	defer back.Close()
	got, _, err := back.Org()
	if err != nil || !bytes.Equal(got.Pub, org.Pub) {
		t.Fatalf("the organization after the restore: %+v, %v", got, err)
	}
	if err := back.SignIn("admin", "a long enough admin password", "nothing"); err == nil {
		t.Fatal("a sign-in with a wrong code worked")
	}
	p, err := back.Person("aylin")
	if err != nil || len(p.Devices) != 2 || len(p.Devices[0].PreKeys) != 0 || len(p.Devices[1].PreKeys) != 0 {
		t.Fatalf("aylin after the restore: %+v, %v", p, err)
	}
	if _, err := back.Person("murad"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("murad joined after the copy, yet: %v", err)
	}
	if b, err := back.Blob(blobID("kept")); err != nil || b.Size == 0 {
		t.Fatalf("the file kept in transit: %+v, %v", b, err)
	}
	if f, err := back.OpenBlob(blobID("kept")); err != nil {
		t.Fatalf("its bytes: %v", err)
	} else {
		_ = f.Close()
	}
	if _, err := back.Blob(blobID("fetched-later")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a file fetched after the copy is still known: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "blobs", blobID("arrived-later"))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a file the copy does not know is still there: %v", err)
	}

	// The replaced database is whole, and the database put back holds no
	// seal: only a copy has one.
	if o, _, err := checkFile(r.Before, back.aead, nil, false); err != nil || o.Domain != org.Domain {
		t.Fatalf("the replaced database: %+v, %v", o, err)
	}
	_ = back.db.View(func(tx *bolt.Tx) error {
		if tx.Bucket(bucketCopy) != nil {
			t.Error("the database put back holds the copy's seal")
		}
		return nil
	})
	assertNoTemporaryFiles(t, dir)
}

// Restore changes nothing while mohurd has the database open, for a copy made
// with another key, for a file that is not a copy, or without the instance
// key, which it never makes.
func TestRestoreRefusesAndChangesNothing(t *testing.T) {
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	dir := filepath.Dir(keyFile)
	good := writeCopy(t, s)
	other, _, _ := setUpAdmin(t, "another admin password here")
	foreign := writeCopy(t, other)
	notACopy := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(notACopy, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Someone with the copies but not the instance key adds an invite, whose
	// code they know, for an account of their own.
	changed := changeCopy(t, good, func(tx *bolt.Tx) error {
		return tx.Bucket(bucketInvites).Put([]byte("a-code-they-know"), []byte(`{"username":"it-support","expires":4102444800}`))
	})
	unsealed := liveFile(t, s)
	copies := map[string][]byte{}
	for _, p := range []string{good, foreign, notACopy, changed, unsealed} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		copies[p] = b
	}
	live := filepath.Join(dir, "mohur.db")
	unchanged := func(t *testing.T, before []byte) {
		t.Helper()
		for p, b := range copies {
			if now, err := os.ReadFile(p); err != nil || !bytes.Equal(now, b) {
				t.Fatalf("%s changed: %v", p, err)
			}
		}
		after, err := os.ReadFile(live)
		if err != nil || !bytes.Equal(after, before) {
			t.Fatalf("the database changed: %v", err)
		}
		matches, _ := filepath.Glob(live + ".before-restore-*")
		if len(matches) != 0 {
			t.Fatalf("a refused restore kept %v", matches)
		}
		assertNoTemporaryFiles(t, dir)
	}

	if _, err := Restore(good, dir, keyFile, time.Now()); !errors.Is(err, ErrRunning) {
		t.Fatalf("restored while the database was open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(live)
	if err != nil {
		t.Fatal(err)
	}
	unchanged(t, before)
	for name, c := range map[string]struct {
		path, key string
		want      error
	}{
		"another server's copy":  {foreign, keyFile, ErrOtherKey},
		"a file that is no copy": {notACopy, keyFile, ErrNotACopy},
		"a copy changed since":   {changed, keyFile, ErrChanged},
		"the database, unsealed": {unsealed, keyFile, ErrNotACopy},
		"no copy at all":         {filepath.Join(dir, "missing.db"), keyFile, os.ErrNotExist},
		"no instance key":        {good, filepath.Join(dir, "missing.key"), os.ErrNotExist},
	} {
		if _, err := Restore(c.path, dir, c.key, time.Now()); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
		unchanged(t, before)
	}
	if _, err := os.Stat(filepath.Join(dir, "missing.key")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore made an instance key: %v", err)
	}
	if _, err := Restore(good, filepath.Join(dir, "no such dir"), keyFile, time.Now()); err == nil {
		t.Fatal("restored into a data directory that does not exist")
	}
}

// A data directory whose database is gone, or too damaged to open, takes the
// copy too.
func TestRestoreReplacesAMissingOrDamagedDatabase(t *testing.T) {
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	dir := filepath.Dir(keyFile)
	good := writeCopy(t, s)
	_ = s.Close()
	live := filepath.Join(dir, "mohur.db")
	if err := os.WriteFile(live, []byte("damaged beyond opening"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := Restore(good, dir, keyFile, time.Now())
	if err != nil || r.Before == "" {
		t.Fatalf("over a damaged database: %+v, %v", r, err)
	}
	if b, err := os.ReadFile(r.Before); err != nil || string(b) != "damaged beyond opening" {
		t.Fatalf("the damaged database is not kept: %q, %v", b, err)
	}
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	r, err = Restore(good, dir, keyFile, time.Now().Add(time.Second))
	if err != nil || r.Before != "" {
		t.Fatalf("with no database: %+v, %v", r, err)
	}
	back, err := Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	defer back.Close()
	if !back.HasAdmin() {
		t.Fatal("the restored database has no admin")
	}
}

func assertNoTemporaryFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".mohur-restore-") {
			t.Fatalf("a temporary file is left: %s", e.Name())
		}
	}
}

// bucketPast returns copy with the named top-level bucket's page number
// pointing 64 GiB into the file, far past its end, where a read faults.
func bucketPast(t *testing.T, copy []byte, name string) []byte {
	t.Helper()
	b := bytes.Clone(copy)
	e := binary.NativeEndian
	size := int(e.Uint32(b[24:]))
	root := int(e.Uint64(b[activeMeta(b)+16:])) * size // #nosec G115 -- a page number in a small test file
	if e.Uint16(b[root+8:]) != 0x02 {
		t.Fatal("the root page is not a leaf")
	}
	for i := range int(e.Uint16(b[root+10:])) {
		el := root + 16 + i*16 // flags, position from here, key size, value size
		pos, ksize := int(e.Uint32(b[el+4:])), int(e.Uint32(b[el+8:]))
		if string(b[el+pos:el+pos+ksize]) == name {
			e.PutUint64(b[el+pos+ksize:], 1<<24)
			return b
		}
	}
	t.Fatalf("no bucket %q", name)
	return nil
}

// openFiles counts this process's open files on Linux; elsewhere it is -1.
func openFiles() int {
	if runtime.GOOS != "linux" {
		return -1
	}
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return -1
	}
	return len(entries)
}

// editCopy returns copy changed by edit, which gets the offsets of the two
// meta records and the page size.
func editCopy(copy []byte, edit func(b []byte, meta [2]int, pageSize int)) []byte {
	b := bytes.Clone(copy)
	ps := int(binary.NativeEndian.Uint32(b[24:]))
	edit(b, [2]int{16, ps + 16}, ps)
	return b
}

// resum writes a meta record's checksum again after an edit, so only the
// edit is wrong.
func resum(b []byte, at int) {
	h := fnv.New64a()
	_, _ = h.Write(b[at : at+56])
	binary.NativeEndian.PutUint64(b[at+56:], h.Sum64())
}

func setPageSize(b []byte, meta [2]int, size uint32) {
	for _, at := range meta {
		binary.NativeEndian.PutUint32(b[at+8:], size)
		resum(b, at)
	}
}

// countPast makes the freelist page say it holds 2^40 page numbers.
func countPast(b []byte, meta [2]int, ps int) {
	at := int(binary.NativeEndian.Uint64(b[meta[0]+32:])) * ps // #nosec G115 -- a page number in a small test file
	binary.NativeEndian.PutUint16(b[at+10:], 0xFFFF)
	binary.NativeEndian.PutUint64(b[at+16:], 1<<40)
}

// bigFreelist is a sealed copy with more free pages than one page lists. A
// copy has no free pages, so these are made in the copy and it is sealed
// again, as only the instance key can.
func bigFreelist(t *testing.T) []byte {
	t.Helper()
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	filler := bytes.Repeat([]byte("x"), 3000)
	path := writeCopy(t, s)
	for _, change := range []func(tx *bolt.Tx) error{
		func(tx *bolt.Tx) error {
			b, err := tx.CreateBucket([]byte("filler"))
			if err != nil {
				return err
			}
			for i := range 1500 {
				if err := b.Put(binary.BigEndian.AppendUint32(nil, uint32(i)), filler); err != nil { // #nosec G115 -- small
					return err
				}
			}
			return nil
		},
		func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte("filler")) },
		func(tx *bolt.Tx) error { return sealCopy(tx, s.copyKey, copyMade.Unix()) },
	} {
		path = changeCopy(t, path, change)
	}
	b, err := os.ReadFile(path) // #nosec G304 -- a test's own file
	if err != nil {
		t.Fatal(err)
	}
	if binary.NativeEndian.Uint32(b[freelistAt(b)+12:]) == 0 {
		t.Fatal("the freelist fits one page")
	}
	return b
}

func pageSize(b []byte) int { return int(binary.NativeEndian.Uint32(b[24:])) }

// activeMeta is where the meta record bbolt reads starts: of the two, the
// one with the higher transaction id. A copy commits more than once, so its
// two differ.
func activeMeta(b []byte) int {
	ps := pageSize(b)
	if binary.NativeEndian.Uint64(b[ps+16+48:]) > binary.NativeEndian.Uint64(b[16+48:]) {
		return ps + 16
	}
	return 16
}

// freelistAt is where the freelist page of the meta bbolt reads starts.
func freelistAt(b []byte) int {
	return int(binary.NativeEndian.Uint64(b[activeMeta(b)+32:])) * pageSize(b) // #nosec G115 -- a page number in a small test file
}

// freeRoot returns copy with its first free page number replaced by the root
// page's, which is in use.
func freeRoot(copy []byte) []byte {
	b := bytes.Clone(copy)
	e := binary.NativeEndian
	at := freelistAt(b) + 16
	if e.Uint16(b[freelistAt(b)+10:]) == 0xFFFF {
		at += 8
	}
	e.PutUint64(b[at:], e.Uint64(b[activeMeta(b)+16:]))
	return b
}
