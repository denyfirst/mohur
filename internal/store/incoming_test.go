package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/denyfirst/mohur/internal/proto"
)

// Requests from organizations no one here chose: one waiting request per
// owner of domains, MaxIncoming in all, none kept past IncomingKeep, and an
// owner declined is refused for DeclinedKeep unless we connect to it.

func requestDoc(d string) proto.OrgDoc {
	return proto.OrgDoc{Domain: d, Name: d, Server: "mohur." + d, Key: "k"}
}

func openForRequests(t *testing.T) (*Store, func(time.Duration)) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir, filepath.Join(dir, "instance.key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	now := time.Now()
	s.SetClock(func() time.Time { return now })
	return s, func(d time.Duration) { now = now.Add(d) }
}

func waiting(t *testing.T, s *Store) map[string]bool {
	t.Helper()
	conns, err := s.Connections()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, c := range conns {
		if c.State == Incoming {
			out[c.Domain] = true
		}
	}
	return out
}

func TestOwnerIsTheDomainANameIsRegisteredUnder(t *testing.T) {
	for in, want := range map[string]string{
		"a1.evil.com":        "evil.com",
		"evil.com":           "evil.com",
		"A.B.Evil.COM.":      "evil.com",
		"x.foo.co.uk":        "foo.co.uk",
		"a.b.c.kawasaki.jp":  "b.c.kawasaki.jp",
		"alpha.e2e.test":     "e2e.test",
		"e2e.test":           "e2e.test",
		"test":               "test",
		"com":                "com",
		"co.uk":              "co.uk",
		"x.s3.amazonaws.com": "amazonaws.com",
		// Free names with TXT records of their own are their provider's.
		"a.duckdns.org": "duckdns.org",
		"b.duckdns.org": "duckdns.org",
		"a.b.github.io": "github.io",
	} {
		if got := Owner(in); got != want {
			t.Errorf("Owner(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOneRequestWaitsPerOwner(t *testing.T) {
	s, _ := openForRequests(t)
	if _, err := s.Asked(requestDoc("a1.evil.com")); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"a2.evil.com", "evil.com", "A3.EVIL.COM"} {
		if _, err := s.Asked(requestDoc(d)); !errors.Is(err, ErrTooMany) {
			t.Fatalf("%s: %v", d, err)
		}
	}
	// The one waiting may ask again, and other owners may ask.
	if c, err := s.Asked(requestDoc("a1.evil.com")); err != nil || c.State != Incoming {
		t.Fatalf("asking again: %+v, %v", c, err)
	}
	if _, err := s.Asked(requestDoc("partner.com")); err != nil {
		t.Fatal(err)
	}
	// A partner of the same owner that is already connected is no request.
	s2, _ := openForRequests(t)
	connectedWith(t, s2, "sales.company.com", Connected)
	if _, err := s2.Asked(requestDoc("eu.company.com")); err != nil {
		t.Fatalf("a connected partner held the owner's place: %v", err)
	}
	if got := waiting(t, s2); len(got) != 1 || !got["eu.company.com"] {
		t.Fatalf("waiting: %v", got)
	}
}

func TestAtMostMaxIncomingRequestsWait(t *testing.T) {
	s, _ := openForRequests(t)
	for i := range MaxIncoming {
		if _, err := s.Asked(requestDoc(fmt.Sprintf("org%d.com", i))); err != nil {
			t.Fatalf("request %d: %v", i+1, err)
		}
	}
	if _, err := s.Asked(requestDoc("late.com")); !errors.Is(err, ErrTooMany) {
		t.Fatalf("over the cap: %v", err)
	}
	// One waiting may still ask again; one answered makes room.
	if _, err := s.Asked(requestDoc("org7.com")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Accept("org7.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Asked(requestDoc("late.com")); err != nil {
		t.Fatalf("after one was answered: %v", err)
	}
}

func TestARequestUnansweredForThirtyDaysGoes(t *testing.T) {
	s, wait := openForRequests(t)
	if _, err := s.Asked(requestDoc("a1.evil.com")); err != nil {
		t.Fatal(err)
	}
	// Asking again keeps the first time.
	wait(IncomingKeep - time.Hour)
	if _, err := s.Asked(requestDoc("a1.evil.com")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Asked(requestDoc("a2.evil.com")); !errors.Is(err, ErrTooMany) {
		t.Fatalf("before the end: %v", err)
	}
	wait(time.Hour)
	if _, err := s.Asked(requestDoc("a2.evil.com")); err != nil {
		t.Fatalf("after thirty days: %v", err)
	}
	if got := waiting(t, s); len(got) != 1 || !got["a2.evil.com"] {
		t.Fatalf("waiting: %v", got)
	}
	// The sweep drops one that no new request counted.
	wait(IncomingKeep)
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if got := waiting(t, s); len(got) != 0 {
		t.Fatalf("after the sweep: %v", got)
	}
}

func TestADeclinedOwnerIsRefusedUntilWeConnectOrThirtyDaysPass(t *testing.T) {
	s, wait := openForRequests(t)
	if _, err := s.Asked(requestDoc("a1.evil.com")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Decline("a1.evil.com"); err != nil {
		t.Fatal(err)
	}
	if got := waiting(t, s); len(got) != 0 {
		t.Fatalf("still waiting: %v", got)
	}
	for _, d := range []string{"a1.evil.com", "a2.evil.com"} {
		if _, err := s.Asked(requestDoc(d)); !errors.Is(err, ErrRefused) {
			t.Fatalf("%s after the decline: %v", d, err)
		}
	}
	if until := s.Declined("evil.com"); until != s.now().Add(DeclinedKeep).Unix() {
		t.Fatalf("declined until %d", until)
	}
	if _, err := s.Asked(requestDoc("partner.com")); err != nil {
		t.Fatalf("another owner: %v", err)
	}
	// Only a waiting request is declined.
	if _, err := s.Decline("nowhere.com"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no request: %v", err)
	}
	connectedWith(t, s, "friend.org", Connected)
	if _, err := s.Decline("friend.org"); !errors.Is(err, ErrStale) {
		t.Fatalf("a partner: %v", err)
	}
	if c, err := s.Connection("friend.org"); err != nil || c.State != Connected {
		t.Fatalf("the partner: %+v, %v", c, err)
	}

	wait(DeclinedKeep - time.Second)
	if _, err := s.Asked(requestDoc("a2.evil.com")); !errors.Is(err, ErrRefused) {
		t.Fatalf("before the end: %v", err)
	}
	wait(time.Second)
	if _, err := s.Asked(requestDoc("a2.evil.com")); err != nil {
		t.Fatalf("after thirty days: %v", err)
	}

	// Our admin connecting to any of the owner's domains lifts a decline.
	if _, err := s.Decline("a2.evil.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(requestDoc("a3.evil.com")); err != nil {
		t.Fatal(err)
	}
	if s.Declined("evil.com") != 0 {
		t.Fatal("connecting did not lift the decline")
	}
	if _, err := s.Asked(requestDoc("a2.evil.com")); err != nil {
		t.Fatalf("after we connected: %v", err)
	}
}

func TestTheSweepDropsDeclinesThatEnded(t *testing.T) {
	s, wait := openForRequests(t)
	for _, d := range []string{"a.one.com", "a.two.com"} {
		if _, err := s.Asked(requestDoc(d)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Decline("a.one.com"); err != nil {
		t.Fatal(err)
	}
	wait(time.Hour)
	if _, err := s.Decline("a.two.com"); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		n := 0
		_ = s.db.View(func(tx *bolt.Tx) error {
			return tx.Bucket(bucketDeclined).ForEach(func(_, _ []byte) error { n++; return nil })
		})
		return n
	}
	wait(DeclinedKeep - time.Hour)
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 1 || s.Declined("two.com") == 0 {
		t.Fatalf("%d declines kept", n)
	}
}

func TestADatabaseFromBeforeDeclinesCanDecline(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "instance.key")
	s, err := Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Asked(requestDoc("a1.evil.com")); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket(bucketDeclined) }); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err := s.Decline("a1.evil.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Asked(requestDoc("a2.evil.com")); !errors.Is(err, ErrRefused) {
		t.Fatalf("after the decline: %v", err)
	}
}

func TestARestoreKeepsDeclinesMadeSince(t *testing.T) {
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	for _, d := range []string{"a1.evil.com", "b.other.com"} {
		if _, err := s.Asked(requestDoc(d)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Decline("b.other.com"); err != nil {
		t.Fatal(err)
	}
	copyPath := writeCopy(t, s)
	// Since the copy: evil.com is declined, and connecting to other.com
	// lifted its decline.
	if _, err := s.Decline("a1.evil.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(requestDoc("other.com")); err != nil {
		t.Fatal(err)
	}

	_, back := restoreOver(t, s, keyFile, copyPath, time.Now())
	if back.Declined("evil.com") == 0 {
		t.Fatal("a decline made since the copy was lost")
	}
	if _, err := back.Asked(requestDoc("a2.evil.com")); !errors.Is(err, ErrRefused) {
		t.Fatalf("evil.com asked again: %v", err)
	}
	// No database is more trusting than either: the copy's decline stays.
	if back.Declined("other.com") == 0 {
		t.Fatal("the copy's decline was lifted")
	}
}
