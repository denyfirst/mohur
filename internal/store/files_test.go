package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// roomUnknown is a disk whose free room cannot be read, as off Linux.
func roomUnknown() (uint64, bool) { return 0, false }

// putFile stores body as a file declared at its own length.
func putFile(s *Store, name, from, to, body string) error {
	_, err := s.PutBlob(blobID(name), from, to, int64(len(body)), strings.NewReader(body))
	return err
}

// blobFiles lists the files in the files' folder, so a refused file is seen
// to leave nothing behind.
func blobFiles(t *testing.T, s *Store) []string {
	t.Helper()
	entries, err := fs.ReadDir(s.blobs.FS(), ".")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	slices.Sort(out)
	return out
}

// coming starts storing a file of size bytes whose body comes through the
// returned writer, and returns once its room is held and its file is being
// written: the first byte was read. The result comes on the channel.
func coming(t *testing.T, s *Store, name, from, to string, size int64) (*io.PipeWriter, <-chan error) {
	t.Helper()
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		_, err := s.PutBlob(blobID(name), from, to, size, pr)
		_ = pr.CloseWithError(err)
		done <- err
	}()
	if _, err := pw.Write([]byte("x")); err != nil {
		t.Fatalf("the upload of %s did not begin: %v", name, err)
	}
	return pw, done
}

func noneComing(t *testing.T, s *Store) {
	t.Helper()
	s.files.Lock()
	defer s.files.Unlock()
	if len(s.coming) != 0 {
		t.Fatalf("room still held: %v", s.coming)
	}
}

// One sender may have only so many bytes waiting here. The bound counts the
// declared size, holds exactly, is each sender's own, and frees as files go.
func TestEachSenderHasABoundOnTheFilesWaitingHere(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	joinAs(t, s, "aylin", "Aylin")
	joinAs(t, s, "murad", "Murad")
	s.SetFileLimits(FileLimits{Sender: 10, Partner: 1 << 40, Free: roomUnknown})
	aylin, murad, kamran := "aylin@alpha.e2e.test", "murad@alpha.e2e.test", "kamran@beta.e2e.test"

	if err := putFile(s, "first", aylin, murad, "123456"); err != nil {
		t.Fatal(err)
	}
	if err := putFile(s, "second", aylin, murad, "1234"); err != nil {
		t.Fatalf("a file that fills the bound exactly: %v", err)
	}
	before := blobFiles(t, s)
	if err := putFile(s, "third", aylin, murad, "1"); !errors.Is(err, ErrSenderFiles) {
		t.Fatalf("a file past the bound: %v", err)
	}
	if got := blobFiles(t, s); !slices.Equal(got, before) {
		t.Fatalf("a refused file left %v", got)
	}
	// Each sender has their own, a partner's people too.
	if err := putFile(s, "murad", murad, aylin, "1234567890"); err != nil {
		t.Fatalf("another colleague: %v", err)
	}
	if err := putFile(s, "kamran", kamran, aylin, "1234567890"); err != nil {
		t.Fatalf("a partner's person: %v", err)
	}
	// A file that goes frees its room, however it goes.
	if err := s.DeleteBlob(blobID("first")); err != nil {
		t.Fatal(err)
	}
	if err := putFile(s, "again", aylin, murad, "12345"); err != nil {
		t.Fatalf("after a file went: %v", err)
	}
	if err := s.ReleaseBlob(blobID("second")); err != nil {
		t.Fatal(err)
	}
	if err := putFile(s, "and again", aylin, murad, "12345"); err != nil {
		t.Fatalf("after a file was released: %v", err)
	}
	// A file of no declared size counts as large as any, and is refused
	// before a byte of it is read.
	s.SetFileLimits(FileLimits{Sender: proto.MaxBlob, Partner: 1 << 40, Free: roomUnknown})
	if _, err := s.PutBlob(blobID("undeclared"), aylin, murad, -1, strings.NewReader("x")); !errors.Is(err, ErrSenderFiles) {
		t.Fatalf("an undeclared size: %v", err)
	}
	if _, err := s.PutBlob(blobID("murad big"), murad, aylin, -1, strings.NewReader("x")); !errors.Is(err, ErrSenderFiles) {
		t.Fatalf("an undeclared size past what is left: %v", err)
	}
	if _, err := s.PutBlob(blobID("nigar"), "nigar@beta.e2e.test", aylin, -1, strings.NewReader("x")); err != nil {
		t.Fatalf("an undeclared size with room for the largest file: %v", err)
	}
	noneComing(t, s)
}

// All of one partner's people together have one bound here; another
// partner has its own, and our own people none.
func TestAPartnersPeopleShareOneBoundHere(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	joinAs(t, s, "aylin", "Aylin")
	joinAs(t, s, "murad", "Murad")
	s.SetFileLimits(FileLimits{Sender: 1 << 40, Partner: 10, Free: roomUnknown})
	aylin, murad := "aylin@alpha.e2e.test", "murad@alpha.e2e.test"

	if err := putFile(s, "kamran", "kamran@beta.e2e.test", aylin, "123456"); err != nil {
		t.Fatal(err)
	}
	if err := putFile(s, "samir", "samir@beta.e2e.test", murad, "1234"); err != nil {
		t.Fatalf("a file that fills the partner's bound exactly: %v", err)
	}
	for _, from := range []string{"leyla@beta.e2e.test", "kamran@beta.e2e.test"} {
		if err := putFile(s, "past "+from, from, aylin, "1"); !errors.Is(err, ErrPartnerFiles) {
			t.Fatalf("%s past the partner's bound: %v", from, err)
		}
	}
	if err := putFile(s, "gamma", "nigar@gamma.e2e.test", aylin, "1234567890"); err != nil {
		t.Fatalf("another partner: %v", err)
	}
	// A file our people send, to a partner or here, is not the partner's.
	if err := putFile(s, "to beta", aylin, "kamran@beta.e2e.test", "123456789012"); err != nil {
		t.Fatalf("one of ours, to the partner: %v", err)
	}
	if err := putFile(s, "here", murad, aylin, "123456789012"); err != nil {
		t.Fatalf("one of ours, here: %v", err)
	}
	noneComing(t, s)
}

// A file still coming in holds its room: an upload that begins meanwhile
// cannot take it, and the room comes back when the file is recorded or
// refused.
func TestAFileComingInHoldsItsRoom(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	joinAs(t, s, "aylin", "Aylin")
	s.SetFileLimits(FileLimits{Sender: 10, Partner: 15, Free: roomUnknown})
	aylin, kamran, samir := "aylin@alpha.e2e.test", "kamran@beta.e2e.test", "samir@beta.e2e.test"

	pw, done := coming(t, s, "slow", kamran, aylin, 8)
	if err := putFile(s, "meanwhile", kamran, aylin, "123"); !errors.Is(err, ErrSenderFiles) {
		t.Fatalf("the sender's room held by a file coming in: %v", err)
	}
	if err := putFile(s, "samir", samir, aylin, "12345678"); !errors.Is(err, ErrPartnerFiles) {
		t.Fatalf("the partner's room held by a file coming in: %v", err)
	}
	if _, err := pw.Write([]byte("1234567")); err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()
	if err := <-done; err != nil {
		t.Fatalf("the slow file: %v", err)
	}
	if err := putFile(s, "fills", kamran, aylin, "12"); err != nil {
		t.Fatalf("the rest of the room, once recorded: %v", err)
	}
	if err := s.DeleteBlob(blobID("fills")); err != nil {
		t.Fatal(err)
	}

	// A sender that stops gives its room back.
	pw, done = coming(t, s, "stops", kamran, aylin, 2)
	_ = pw.CloseWithError(errors.New("the sender went away"))
	if err := <-done; !errors.Is(err, ErrRefused) {
		t.Fatalf("a sender that stopped: %v", err)
	}
	noneComing(t, s)
	if err := putFile(s, "after", kamran, aylin, "12"); err != nil {
		t.Fatalf("the room of a stopped upload: %v", err)
	}
	// So does a file longer than it said.
	pw, done = coming(t, s, "longer", samir, aylin, 2)
	go func() {
		_, _ = pw.Write([]byte("12345"))
		_ = pw.Close()
	}()
	if err := <-done; !errors.Is(err, ErrRefused) {
		t.Fatalf("a file longer than declared: %v", err)
	}
	noneComing(t, s)
	if _, err := s.Blob(blobID("longer")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a file longer than declared was kept: %v", err)
	}
	if err := putFile(s, "samir after", samir, aylin, "12345"); err != nil {
		t.Fatalf("the room of a file longer than declared: %v", err)
	}
	for _, name := range blobFiles(t, s) {
		if strings.HasSuffix(name, partSuffix) {
			t.Fatalf("a part was left: %s", name)
		}
	}
}

// A file must leave the reserve free on the disk, counting the files still
// coming in. Where the room cannot be read, it is not held to it.
func TestAFileMustLeaveRoomOnTheDisk(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	joinAs(t, s, "aylin", "Aylin")
	joinAs(t, s, "murad", "Murad")
	var room atomic.Uint64
	room.Store(100)
	free := func() (uint64, bool) { return room.Load(), true }
	s.SetFileLimits(FileLimits{Sender: 1 << 40, Partner: 1 << 40, Reserve: 60, Free: free})
	aylin, murad := "aylin@alpha.e2e.test", "murad@alpha.e2e.test"

	if err := putFile(s, "fits", aylin, murad, strings.Repeat("x", 40)); err != nil {
		t.Fatalf("a file that leaves the reserve exactly: %v", err)
	}
	for _, from := range []string{aylin, murad, "kamran@beta.e2e.test"} {
		if err := putFile(s, "past "+from, from, murad, strings.Repeat("x", 41)); !errors.Is(err, ErrNoRoom) {
			t.Fatalf("a file into the reserve from %s: %v", from, err)
		}
	}
	pw, done := coming(t, s, "slow", aylin, murad, 30)
	if err := putFile(s, "meanwhile", murad, aylin, strings.Repeat("x", 20)); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("the room held by a file coming in: %v", err)
	}
	if _, err := pw.Write([]byte(strings.Repeat("x", 29))); err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := putFile(s, "then", murad, aylin, strings.Repeat("x", 20)); err != nil {
		t.Fatalf("once the file coming in was recorded: %v", err)
	}
	room.Store(10)
	if err := putFile(s, "full", murad, aylin, "x"); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("a disk below the reserve: %v", err)
	}
	s.SetFileLimits(FileLimits{Sender: 1 << 40, Partner: 1 << 40, Reserve: 60, Free: roomUnknown})
	if err := putFile(s, "unknown", murad, aylin, strings.Repeat("x", 41)); err != nil {
		t.Fatalf("where the room is not known: %v", err)
	}
	noneComing(t, s)
}

// A file is kept only for, and from, someone here who is active when it is
// recorded: one who leaves while it comes has it dropped with the rest of
// their files (C176). People elsewhere are their own servers' to answer for.
func TestAFileIsKeptOnlyForAndFromSomeoneActiveHere(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	for _, u := range []string{"aylin", "murad", "samir"} {
		joinAs(t, s, u, u)
	}
	if _, _, err := s.Invite("nigar", "Nigar"); err != nil {
		t.Fatal(err)
	}
	aylin, murad, samir := "aylin@alpha.e2e.test", "murad@alpha.e2e.test", "samir@alpha.e2e.test"
	if err := putFile(s, "kept", murad, aylin, "sealed"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Remove("aylin", "admin", false); err != nil {
		t.Fatal(err)
	}
	before := blobFiles(t, s)
	for _, c := range []struct{ name, from, to string }{
		{"for one who left", murad, aylin},
		{"from one who left", aylin, murad},
		{"for one invited", murad, "nigar@alpha.e2e.test"},
		{"for no one", murad, "nobody@alpha.e2e.test"},
		{"from a partner for one who left", "kamran@beta.e2e.test", aylin},
	} {
		if err := putFile(s, c.name, c.from, c.to, "sealed"); !errors.Is(err, ErrNotHere) || errors.Is(err, ErrStorage) {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
	if got := blobFiles(t, s); !slices.Equal(got, before) {
		t.Fatalf("refused files left %v", got)
	}
	if err := putFile(s, "to a partner", murad, "aylin@beta.e2e.test", "sealed"); err != nil {
		t.Fatalf("a file for someone at a partner: %v", err)
	}

	// Samir leaves while a file for him comes in.
	pw, done := coming(t, s, "while leaving", murad, samir, 6)
	if _, _, err := s.Remove("samir", "admin", false); err != nil {
		t.Fatal(err)
	}
	if _, err := pw.Write([]byte("ealed")); err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()
	if err := <-done; !errors.Is(err, ErrNotHere) || errors.Is(err, ErrStorage) {
		t.Fatalf("a file for someone who left while it came: %v", err)
	}
	if _, err := s.Blob(blobID("while leaving")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("its record: %v", err)
	}
	for _, name := range blobFiles(t, s) {
		if strings.HasPrefix(name, blobID("while leaving")) {
			t.Fatalf("its file was left: %s", name)
		}
	}
	noneComing(t, s)
}

// What is declared is all that is read, and a file is never empty.
func TestAFileIsReadOnlyToItsDeclaredSize(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	joinAs(t, s, "aylin", "Aylin")
	from, to := "kamran@beta.e2e.test", "aylin@alpha.e2e.test"
	before := blobFiles(t, s)
	for _, c := range []struct {
		name string
		size int64
		body string
	}{{"longer", 4, "12345"}, {"empty", 0, ""}, {"declared empty", 0, "1"}} {
		if _, err := s.PutBlob(blobID(c.name), from, to, c.size, strings.NewReader(c.body)); !errors.Is(err, ErrRefused) {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
	if got := blobFiles(t, s); !slices.Equal(got, before) {
		t.Fatalf("refused files left %v", got)
	}
	if b, err := s.PutBlob(blobID("shorter"), from, to, 9, strings.NewReader("1234")); err != nil || b.Size != 4 {
		t.Fatalf("a body that ends before its declared size is the file it is: %+v, %v", b, err)
	}
	if _, err := s.PutBlob(blobID("bad from"), "not an address", to, 3, strings.NewReader("123")); !errors.Is(err, ErrRefused) {
		t.Fatalf("a sender that is no address: %v", err)
	}
	noneComing(t, s)
}

// Many uploads from one sender at once never pass the bound together: as
// many go as fit, exactly, and the rest are refused before they are read.
// A file counts once throughout, so none that fits is refused, and never
// twice or not at all, so none past the bound slips in.
func TestUploadsAtOnceNeverPassABoundTogether(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	joinAs(t, s, "aylin", "Aylin")
	const size, fit, tries = 1000, 10, 50
	s.SetFileLimits(FileLimits{Sender: size * fit, Partner: 1 << 40, Free: roomUnknown})
	body := strings.Repeat("s", size)
	// Meanwhile the sender keeps sending an empty file, which needs no room:
	// it is refused as empty, and never for the bound, as the files at the
	// bound count once each.
	empty := func(from string) (stop func()) {
		done, wrong := make(chan struct{}), make(chan error, 1)
		go func() {
			defer close(wrong)
			for i := 0; ; i++ {
				select {
				case <-done:
					return
				default:
				}
				if _, err := s.PutBlob(blobID(fmt.Sprintf("empty %d", i)), from, "aylin@alpha.e2e.test", 0, strings.NewReader("")); !errors.Is(err, ErrRefused) {
					wrong <- err
					return
				}
			}
		}()
		return func() {
			close(done)
			if err := <-wrong; err != nil {
				t.Fatalf("an empty file while the bound was full: %v", err)
			}
		}
	}
	stop := empty("kamran@beta.e2e.test")
	results := make(chan error, tries)
	start := make(chan struct{})
	for i := range tries {
		go func() {
			<-start
			_, err := s.PutBlob(blobID(fmt.Sprintf("at once %d", i)), "kamran@beta.e2e.test", "aylin@alpha.e2e.test", size, strings.NewReader(body))
			results <- err
		}()
	}
	close(start)
	taken := 0
	for range tries {
		switch err := <-results; {
		case err == nil:
			taken++
		case !errors.Is(err, ErrSenderFiles):
			t.Fatalf("an upload: %v", err)
		}
	}
	stop()
	if taken != fit {
		t.Fatalf("%d of %d uploads were taken, %d fit", taken, tries, fit)
	}
	kept := func(from string) (n int64) {
		_ = s.db.View(func(tx *bolt.Tx) error {
			return tx.Bucket(bucketBlobs).ForEach(func(_, v []byte) error {
				var b Blob
				if json.Unmarshal(v, &b) == nil && b.From == from {
					n += b.Size
				}
				return nil
			})
		})
		return n
	}
	if n := kept("kamran@beta.e2e.test"); n != size*fit {
		t.Fatalf("%d bytes kept, the bound is %d", n, size*fit)
	}

	// Senders that keep trying while the last files are recorded: a check
	// between one file's room going and its record coming would let one more
	// in.
	const senders, each = 8, 40
	stop = empty("samir@beta.e2e.test")
	var wg sync.WaitGroup
	for i := range senders {
		wg.Go(func() {
			for j := range each {
				_, err := s.PutBlob(blobID(fmt.Sprintf("again %d %d", i, j)), "samir@beta.e2e.test", "aylin@alpha.e2e.test", size, strings.NewReader(body))
				if err != nil && !errors.Is(err, ErrSenderFiles) {
					t.Errorf("an upload: %v", err)
				}
			}
		})
	}
	wg.Wait()
	stop()
	if n := kept("samir@beta.e2e.test"); n != size*fit {
		t.Fatalf("%d bytes kept from uploads that kept trying, the bound is %d", n, size*fit)
	}
	noneComing(t, s)
}
