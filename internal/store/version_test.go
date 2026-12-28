package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
)

// What a partner's Mohur is stays with its connection, through a restart,
// until an answer shows otherwise or another key makes it another server.
func TestAPartnersVersionIsKeptWithItsConnection(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "instance.key")
	s, err := Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s.SetClock(func() time.Time { return now })
	const d = "beta.example.com"
	if changed, err := s.SetVersion(d, VersionOlder); err != nil || changed {
		t.Fatalf("a domain with no connection: %v, %v", changed, err)
	}
	if _, err := s.Connection(d); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a mark made a connection: %v", err)
	}
	if _, err := s.Asked(keyDoc(d, "k")); err != nil {
		t.Fatal(err)
	}
	before := mustConnection(t, s, d)
	now = now.Add(time.Hour)
	if changed, err := s.SetVersion(d, VersionOlder); err != nil || !changed {
		t.Fatalf("marked older: %v, %v", changed, err)
	}
	if changed, err := s.SetVersion(d, VersionOlder); err != nil || changed {
		t.Fatalf("marked older again: %v, %v", changed, err)
	}
	if c := mustConnection(t, s, d); c.Version != VersionOlder || c.Updated != before.Updated || c.Checked != before.Checked || c.State != Incoming {
		t.Fatalf("marked older: %+v", c)
	}
	for _, bad := range []string{"old", "Older", " older", "newest"} {
		if changed, err := s.SetVersion(d, bad); !errors.Is(err, ErrRefused) || changed {
			t.Fatalf("%q was taken: %v", bad, err)
		}
	}
	if c := mustConnection(t, s, d); c.Version != VersionOlder {
		t.Fatalf("a refused mark changed it: %+v", c)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if c := mustConnection(t, s, d); c.Version != VersionOlder {
		t.Fatalf("after a restart: %+v", c)
	}
	if _, err := s.Accept(d); err != nil {
		t.Fatal(err)
	}
	if c := mustConnection(t, s, d); c.Version != VersionOlder || c.State != Connected {
		t.Fatalf("accepting dropped the mark: %+v", c)
	}
	if _, err := s.SetVersion(d, VersionNewer); err != nil {
		t.Fatal(err)
	}
	if c := mustConnection(t, s, d); c.Version != VersionNewer {
		t.Fatalf("marked newer: %+v", c)
	}
	if _, err := s.SetVersion(d, ""); err != nil {
		t.Fatal(err)
	}
	if c := mustConnection(t, s, d); c.Version != "" {
		t.Fatalf("cleared: %+v", c)
	}
}

// A new key is another server, so it starts without the old one's mark;
// the same key back is the same server, and keeps it.
func TestAnotherKeyStartsWithoutAVersion(t *testing.T) {
	s, _ := openWithAylin(t)
	const d = "beta.example.com"
	if _, err := s.Asked(keyDoc(d, "k")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Accept(d); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetVersion(d, VersionOlder); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Asked(keyDoc(d, "new")); err != nil {
		t.Fatal(err)
	}
	if c := mustConnection(t, s, d); c.State != KeyChanged || c.Version != VersionOlder {
		t.Fatalf("paused: %+v", c)
	}
	if _, err := s.KeyBack(keyDoc(d, "k")); err != nil {
		t.Fatal(err)
	}
	if c := mustConnection(t, s, d); c.State != Connected || c.Version != VersionOlder {
		t.Fatalf("the earlier key back: %+v", c)
	}
	if _, err := s.Asked(keyDoc(d, "new")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TrustNewKey(d, "new"); err != nil {
		t.Fatal(err)
	}
	if c := mustConnection(t, s, d); c.Key != "new" || c.Version != "" {
		t.Fatalf("the new key accepted: %+v", c)
	}

	const e = "gamma.example.com"
	if _, err := s.Asked(keyDoc(e, "k")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetVersion(e, VersionOlder); err != nil {
		t.Fatal(err)
	}
	if c, err := s.Asked(keyDoc(e, "rebuilt")); err != nil || c.Key != "rebuilt" || c.Version != "" {
		t.Fatalf("a rebuilt asker: %+v, %v", c, err)
	}
}

// The Partners page says since when mail waits for a partner: the oldest
// that has not run out.
func TestMailWaitsSinceTheOldestStillKept(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	now := time.Now()
	s.SetClock(func() time.Time { return now })
	const d = "beta.example.com"
	if _, ok := s.HeldSince(d); ok {
		t.Fatal("nothing held, yet a time")
	}
	env := func(body string, sent time.Time) proto.Envelope {
		return proto.Envelope{ID: proto.B64([]byte(body + " sixteen bytes!!")), From: "aylin@alpha.test", To: "kamran@beta.example.com",
			ToDevice: 1, Type: proto.TypeWhisper, Body: body, Time: sent.Unix()}
	}
	gone, first, second := now.Add(-proto.QueueLifetime-time.Minute), now.Add(-2*time.Hour), now.Add(-time.Hour)
	if err := s.Hold(d, []proto.Envelope{env("gone", gone), env("first", first), env("second", second)}); err != nil {
		t.Fatal(err)
	}
	if since, ok := s.HeldSince(d); !ok || since != first.Unix() {
		t.Fatalf("since %d, %v; want %d", since, ok, first.Unix())
	}
	if _, ok := s.HeldSince("gamma.example.com"); ok {
		t.Fatal("another partner's mail counted")
	}
	held, err := heldFor(s, d, MaxHeld)
	if err != nil || len(held) != 2 {
		t.Fatalf("held: %d, %v", len(held), err)
	}
	if err := s.Release(d, held[0]); err != nil {
		t.Fatal(err)
	}
	if since, ok := s.HeldSince(d); !ok || since != second.Unix() {
		t.Fatalf("after the first went: %d, %v", since, ok)
	}
	now = now.Add(proto.QueueLifetime)
	if _, ok := s.HeldSince(d); ok {
		t.Fatal("mail whose time is over still counted")
	}
}
