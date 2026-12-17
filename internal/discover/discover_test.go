package discover

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"

	"github.com/denyfirst/mohur/internal/labdns"
	"github.com/denyfirst/mohur/internal/proto"
)

// Each way a domain's record can be wrong, and DNS not answering, is told
// apart, as each asks something else of the domain's admin (C60, C113).
func TestEachWayARecordCanBeWrongIsToldApart(t *testing.T) {
	dns, err := labdns.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer dns.Close()
	v, err := New(Config{Resolver: dns.Addr(), AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	const domain = "alpha.test"
	const name = "_mohur." + domain
	key, _, _ := ed25519.GenerateKey(rand.Reader)
	old, _, _ := ed25519.GenerateKey(rand.Reader)
	right := proto.TXTValue("mohur.alpha.test", key)
	other := "google-site-verification=abc123"
	for _, c := range []struct {
		name    string
		records []string
		fail    bool
		want    error
	}{
		{"the record", []string{right}, false, nil},
		{"the record among others", []string{other, right}, false, nil},
		{"the record and a copy pasted with quotes", []string{right, `"` + right + `"`}, false, nil},
		{"no name at all", nil, false, ErrNoRecord},
		{"only other records", []string{other}, false, ErrNoRecord},
		{"a record of a later version", []string{"v=mohur2 server=mohur.alpha.test"}, false, ErrNoRecord},
		{"the old record left beside the new", []string{right, proto.TXTValue("mohur.alpha.test", old)}, false, ErrRecords},
		{"the same server named twice", []string{right, "v=mohur1 server=mohur.alpha.test"}, false, ErrRecords},
		{"the record pasted with quotes", []string{`"` + right + `"`}, false, ErrBadRecord},
		{"the record pasted after a space", []string{" " + right}, false, ErrBadRecord},
		{"v=mohur1 alone", []string{"v=mohur1"}, false, ErrBadRecord},
		{"a server outside the domain", []string{proto.TXTValue("mohur.other.test", key)}, false, ErrBadRecord},
		{"a key cut short", []string{strings.TrimSuffix(right, right[len(right)-4:])}, false, ErrBadRecord},
		{"a field without a value", []string{right + " oops"}, false, ErrBadRecord},
		{"DNS failing", []string{right}, true, ErrLookup},
		{"DNS failing for a name with no record", nil, true, ErrLookup},
	} {
		dns.SetTXT(name, c.records...)
		dns.SetFail(name, c.fail)
		got, err := v.TXT(context.Background(), domain)
		if !errors.Is(err, c.want) || c.want == nil && (err != nil || got.Server != "mohur.alpha.test" || !got.Key.Equal(key)) {
			t.Errorf("%s: %+v, %v; want %v", c.name, got, err, c.want)
		}
		// Only the error is told; never a record that was not right.
		if c.want != nil && (got.Server != "" || got.Key != nil) {
			t.Errorf("%s gave a record: %+v", c.name, got)
		}
	}

	// A lookup that cannot finish, as when the resolver does not answer in
	// time, says nothing of the record either.
	dns.SetFail(name, false)
	dns.SetTXT(name)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := v.TXT(ctx, domain); !errors.Is(err, ErrLookup) {
		t.Fatalf("a lookup that did not finish: %v", err)
	}

	// A partner looking the domain up hears the same.
	dns.SetTXT(name, right, proto.TXTValue("mohur.alpha.test", old))
	if _, err := v.Lookup(context.Background(), domain); !errors.Is(err, ErrRecords) {
		t.Fatalf("a lookup with two records: %v", err)
	}
}
