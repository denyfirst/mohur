package store

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// The privacy page promises that a server keeps an encrypted message only
// until the recipient's app collects it, and mail and files at most 30 days.
func TestMailAndFilesGoAfterThirtyDays(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	now := time.Now()
	s.SetClock(func() time.Time { return now })
	code, _, err := s.Invite("aylin", "Aylin")
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := s.Redeem(Join{Code: code, Label: "laptop"}, func(*proto.DeviceCert) {})
	if err != nil {
		t.Fatal(err)
	}
	queued := func() int {
		t.Helper()
		n := 0
		_ = s.db.View(func(tx *bolt.Tx) error {
			if b := tx.Bucket(bucketQueue).Bucket([]byte("aylin")); b != nil {
				n = b.Stats().KeyN
			}
			return nil
		})
		return n
	}
	for _, id := range []string{"collected", "waiting"} {
		err := s.Enqueue(proto.Envelope{ID: id, From: "kamran@beta.e2e.test", To: "aylin@alpha.e2e.test",
			ToDevice: p.Devices[0].ID, Type: proto.TypeWhisper, Body: "c2VhbGVk"}, now)
		if err != nil {
			t.Fatal(err)
		}
	}
	file := proto.B64([]byte("sixteen byte id!"))
	if _, err := s.PutBlob(file, "kamran@beta.e2e.test", "aylin@alpha.e2e.test", -1, strings.NewReader("sealed bytes")); err != nil {
		t.Fatal(err)
	}

	// What the app collected goes at once.
	if err := s.Ack("aylin", p.Devices[0].ID, []string{"collected"}); err != nil {
		t.Fatal(err)
	}
	if n := queued(); n != 1 {
		t.Fatalf("after the app collected one of two: %d kept", n)
	}

	// A minute before 30 days the rest is still there.
	now = now.Add(proto.QueueLifetime - time.Minute)
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if n := queued(); n != 1 {
		t.Fatalf("uncollected mail went early: %d kept", n)
	}
	if _, err := s.Blob(file); err != nil {
		t.Fatalf("the file went early: %v", err)
	}

	// After 30 days the mail is deleted, not only hidden, and so is the file,
	// from the database and from the disk.
	now = now.Add(2 * time.Minute)
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if n := queued(); n != 0 {
		t.Fatalf("mail older than 30 days kept: %d", n)
	}
	if _, err := s.Blob(file); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a file older than 30 days kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "blobs", file)); !os.IsNotExist(err) {
		t.Fatalf("the file's bytes stayed on disk: %v", err)
	}
}

func openStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir, filepath.Join(dir, "instance.key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dir
}

func readBlob(s *Store, id string) (string, error) {
	f, err := s.OpenBlob(id)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(f)
	return string(b), err
}

// A file's name comes from the request, so the store takes only names the
// server made and never reaches past the files' folder with one.
func TestFileNamesAreOnlyServerMade(t *testing.T) {
	s, dir := openStore(t)
	id := blobID("kept")
	putBlob(t, s, id)
	if got, err := readBlob(s, id); err != nil || got != "sealed bytes of "+id {
		t.Fatalf("read back %q, %v", got, err)
	}

	for _, name := range []string{
		"", ".", "..", "../mohur.db", "../instance.key", "../blobs/" + id, "./" + id,
		filepath.Join(dir, "mohur.db"), filepath.Join(dir, "blobs", id),
		id + ".part", id + "/", id + "==", id[:21],
		proto.B64([]byte("fifteen bytes..")), proto.B64([]byte("seventeen bytes..")),
	} {
		if _, err := s.PutBlob(name, "kamran@beta.e2e.test", "aylin@alpha.e2e.test", -1, strings.NewReader("x")); !errors.Is(err, ErrRefused) {
			t.Errorf("stored a file named %q: %v", name, err)
		}
		if f, err := s.OpenBlob(name); !errors.Is(err, ErrRefused) {
			if f != nil {
				_ = f.Close()
			}
			t.Errorf("opened %q: %v", name, err)
		}
		if err := s.DeleteBlob(name); !errors.Is(err, ErrRefused) {
			t.Errorf("deleted %q: %v", name, err)
		}
	}
	for _, kept := range []string{"mohur.db", "instance.key"} {
		if _, err := os.Stat(filepath.Join(dir, kept)); err != nil {
			t.Fatalf("%s is gone: %v", kept, err)
		}
	}
	if got, err := readBlob(s, id); err != nil || got != "sealed bytes of "+id {
		t.Fatalf("the kept file changed: %q, %v", got, err)
	}

	if err := s.DeleteBlob(id); err != nil {
		t.Fatal(err)
	}
	if _, err := readBlob(s, id); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a deleted file still opens: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "blobs", id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a deleted file's bytes stayed on disk: %v", err)
	}
}

// Someone who can put a link in the files' folder must not turn a file's name
// into a way to read, replace or delete anything outside it.
func TestALinkCannotLeadOutOfTheFilesFolder(t *testing.T) {
	s, dir := openStore(t)
	outside := filepath.Join(dir, "outside.txt")
	if err := os.WriteFile(outside, []byte("outside the folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := func(name, target string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(dir, "blobs", name)); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("this account cannot make links: %v", err)
			}
			t.Fatal(err)
		}
	}
	unchanged := func() {
		t.Helper()
		if b, err := os.ReadFile(outside); err != nil || string(b) != "outside the folder" {
			t.Fatalf("the file outside changed: %q, %v", b, err)
		}
	}

	for name, target := range map[string]string{
		"absolute": outside,
		"relative": filepath.Join("..", "outside.txt"),
		"database": filepath.Join(dir, "mohur.db"),
	} {
		id := blobID(name)
		link(id, target)
		if got, err := readBlob(s, id); err == nil {
			t.Fatalf("read %s through a link: %d bytes", target, len(got))
		}
		if err := s.DeleteBlob(id); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(dir, "blobs", id)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the link to %s stayed: %v", target, err)
		}
	}
	unchanged()
	if _, err := os.Stat(filepath.Join(dir, "mohur.db")); err != nil {
		t.Fatalf("the database is gone: %v", err)
	}

	// A new file replaces a link in its place and never writes through it.
	replaced := blobID("replaced")
	link(replaced, outside)
	putBlob(t, s, replaced)
	if got, err := readBlob(s, replaced); err != nil || got != "sealed bytes of "+replaced {
		t.Fatalf("the new file reads %q, %v", got, err)
	}

	// An upload is written under a name of its own that no one can know
	// beforehand, so a link at the name servers up to 0.2.0 wrote to is
	// passed by, and the sweep of files no record names leaves links and
	// what they lead to alone.
	passed := blobID("passed")
	link(passed+partSuffix, outside)
	if _, err := s.PutBlob(passed, "kamran@beta.e2e.test", "aylin@alpha.e2e.test", -1, strings.NewReader("beside the link")); err != nil {
		t.Fatalf("an upload stopped at a link it does not use: %v", err)
	}
	if got, err := readBlob(s, passed); err != nil || got != "beside the link" {
		t.Fatalf("the uploaded file reads %q, %v", got, err)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error { s.removeStrays(tx, 0, 0); return nil }); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(filepath.Join(dir, "blobs", passed+partSuffix)); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link was followed or removed: %v", err)
	}
	unchanged()
}
