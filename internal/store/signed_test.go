package store

import (
	"crypto/sha256"
	"errors"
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
