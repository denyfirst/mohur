package store

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A nonce is new only once it is kept: one this server failed to write, as
// on a full disk, would let the same signed request be taken again (S11).
func TestANonceTheServerCouldNotKeepIsNotNew(t *testing.T) {
	s, _ := openStore(t)
	nonce := blobID("a nonce")
	if !s.FreshNonce(nonce) {
		t.Fatal("a new nonce is not new")
	}
	if s.FreshNonce(nonce) {
		t.Fatal("a nonce seen before is new")
	}
	// bbolt refuses an empty key once the nonce was found unseen, as a full
	// disk refuses the write.
	if s.FreshNonce("") {
		t.Fatal("a nonce that could not be kept is new")
	}
}

// A file whose sender signed its hash is kept only if it is that file; any
// other is gone before it is recorded.
func TestAFileIsKeptOnlyIfItIsTheOneItsSenderSigned(t *testing.T) {
	s, dir := openStore(t)
	files := filepath.Join(dir, "blobs")
	const from, to = "kamran@beta.e2e.test", "aylin@alpha.e2e.test"
	sum := func(b string) []byte {
		h := sha256.Sum256([]byte(b))
		return h[:]
	}

	right := blobID("the signed file")
	if _, err := s.PutBlobSum(right, from, to, -1, strings.NewReader("sealed"), sum("sealed")); err != nil {
		t.Fatalf("the signed file: %v", err)
	}
	if got, _ := readBlob(s, right); got != "sealed" {
		t.Fatalf("file %q", got)
	}

	for name, c := range map[string]struct {
		body string
		sum  []byte
	}{
		"another file":     {"swapped", sum("sealed")},
		"one byte more":    {"sealed!", sum("sealed")},
		"a hash too short": {"sealed", sum("sealed")[:16]},
		"no hash":          {"sealed", nil},
	} {
		id := blobID(name)
		if _, err := s.PutBlobSum(id, from, to, -1, strings.NewReader(c.body), c.sum); !errors.Is(err, ErrHash) {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := s.Blob(id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s was recorded: %v", name, err)
		}
	}
	left, err := os.ReadDir(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 || left[0].Name() != right {
		var names []string
		for _, e := range left {
			names = append(names, e.Name())
		}
		t.Fatalf("on disk: %v", names)
	}
	// A file without a signed hash is kept as before.
	if _, err := s.PutBlob(blobID("unsigned"), from, to, -1, strings.NewReader("sealed")); err != nil {
		t.Fatal(err)
	}
}

// A file whose sender is known only from its hash: check is given the hash of
// the whole file, once, before anything is recorded, and is asked first also
// when there is no room for the file, which is then read and kept nowhere.
func TestAFileIsCheckedBeforeItIsRecordedOrRefusedForRoom(t *testing.T) {
	s, dir := openStore(t)
	const from, to = "aylin@alpha.example.com", "kamran@beta.example.com"
	data := []byte("sealed file")
	sum := sha256.Sum256(data)
	no := errors.New("not signed")
	free := func() (uint64, bool) { return 1 << 40, true }
	roomy := FileLimits{Sender: 1 << 30, Partner: 1 << 30, Free: free}
	for name, c := range map[string]struct {
		limits FileLimits
		body   string
		says   error
		want   error
		asked  int
	}{
		"room, taken":           {roomy, string(data), nil, nil, 1},
		"room, refused":         {roomy, string(data), no, no, 1},
		"the sender's bound":    {FileLimits{Sender: 5, Partner: 1 << 30, Free: free}, string(data), nil, ErrSenderFiles, 1},
		"the partner's bound":   {FileLimits{Sender: 1 << 30, Partner: 5, Free: free}, string(data), nil, ErrPartnerFiles, 1},
		"the disk":              {FileLimits{Sender: 1 << 30, Partner: 1 << 30, Reserve: 1 << 41, Free: free}, string(data), nil, ErrNoRoom, 1},
		"the bound, refused":    {FileLimits{Sender: 5, Partner: 1 << 30, Free: free}, string(data), no, no, 1},
		"empty":                 {roomy, "", nil, ErrRefused, 0},
		"empty, past the bound": {FileLimits{Sender: 5, Partner: 1 << 30, Free: free}, "", nil, ErrRefused, 0},
	} {
		s.SetFileLimits(c.limits)
		id, asked := blobID(strings.ReplaceAll(name, " ", "-")), 0
		_, err := s.PutBlobChecked(id, from, to, int64(len(data)), strings.NewReader(c.body), func(got []byte) error {
			asked++
			if !bytes.Equal(got, sum[:]) {
				t.Errorf("%s: check was given another hash", name)
			}
			if _, err := s.Blob(id); !errors.Is(err, ErrNotFound) {
				t.Errorf("%s: recorded before it was checked", name)
			}
			return c.says
		})
		if !errors.Is(err, c.want) || asked != c.asked {
			t.Errorf("%s: %v, asked %d times; want %v, %d", name, err, asked, c.want, c.asked)
		}
		if _, err := s.Blob(id); (err == nil) != (c.want == nil) {
			t.Errorf("%s: recorded: %v", name, err == nil)
		}
	}
	s.SetFileLimits(FileLimits{Sender: 5, Partner: 1 << 30, Free: free})
	if _, err := s.PutBlobChecked(blobID("cut"), from, to, 100, &cutOff{data: data}, func([]byte) error { t.Error("asked for a file cut off"); return nil }); !errors.Is(err, ErrRefused) {
		t.Errorf("cut off: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "blobs"))
	if err != nil || len(entries) != 1 {
		t.Errorf("%d files are kept, and one was taken: %v", len(entries), err)
	}
}

// cutOff is a sender that stops in the middle of a file.
type cutOff struct{ data []byte }

func (c *cutOff) Read(b []byte) (int, error) {
	if len(c.data) == 0 {
		return 0, io.ErrUnexpectedEOF
	}
	n := copy(b, c.data)
	c.data = c.data[n:]
	return n, nil
}
