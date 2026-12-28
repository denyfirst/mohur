package store

import (
	"path/filepath"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

// What a server owes a partner it could not reach: one notice per partner,
// replaced by the next, forgotten when something newer between them makes it
// moot, and kept through a restore when it is the end of a connection.

func owedAt(t *testing.T, s *Store) map[string]Owed {
	t.Helper()
	all, err := s.OwedAll()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Owed{}
	for _, o := range all {
		out[o.Conn.Domain] = o
	}
	return out
}

func owe(t *testing.T, s *Store, c Connection, what string) Owed {
	t.Helper()
	if err := s.Owe(c, what); err != nil {
		t.Fatal(err)
	}
	return owedAt(t, s)[c.Domain]
}

func TestAPartnerIsOwedOneNoticeAtATime(t *testing.T) {
	s, later := openForRequests(t)
	c, err := s.Ask(requestDoc("beta.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	first := owe(t, s, c, OweConnect)
	if first.What != OweConnect || first.Conn.Server != "mohur.beta.example.com" || first.Since != s.now().Unix() {
		t.Fatalf("owed: %+v", first)
	}
	later(time.Second)
	second := owe(t, s, c, OweAccept)
	if got := owedAt(t, s); len(got) != 1 || got[c.Domain].What != OweAccept {
		t.Fatalf("after owing another: %+v", got)
	}
	// Settling the notice that was replaced leaves the newer one.
	if err := s.Paid(first); err != nil {
		t.Fatal(err)
	}
	if got := owedAt(t, s); !sameOwed(got[c.Domain], second) {
		t.Fatalf("settling an older notice dropped the newer: %+v", got)
	}
	// The same notice owed again since is not the one settled.
	later(time.Second)
	third := owe(t, s, c, OweAccept)
	if err := s.Paid(second); err != nil {
		t.Fatal(err)
	}
	if got := owedAt(t, s); !sameOwed(got[c.Domain], third) {
		t.Fatalf("settling dropped a notice owed since: %+v", got)
	}
	if err := s.Paid(third); err != nil {
		t.Fatal(err)
	}
	if got := owedAt(t, s); len(got) != 0 {
		t.Fatalf("after settling: %+v", got)
	}
	if err := s.Paid(third); err != nil {
		t.Fatalf("settling twice: %v", err)
	}
}

func TestNewerStepsForgetWhatIsOwed(t *testing.T) {
	s, _ := openForRequests(t)
	asked, err := s.Ask(requestDoc("asked.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	gone, err := s.Ask(requestDoc("gone.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	again := Connection{Domain: "again.example.com", Server: "mohur.again.example.com", Key: "k"}
	other := Connection{Domain: "other.example.com", Server: "mohur.other.example.com", Key: "k"}
	for _, c := range []Connection{asked, gone, again, other} {
		owe(t, s, c, OweDisconnect)
	}
	// The partner asks; our admin connects; the connection ends.
	if _, err := s.Asked(requestDoc("asked.example.com")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(requestDoc("again.example.com")); err != nil {
		t.Fatal(err)
	}
	if err := s.Disconnect("gone.example.com"); err != nil {
		t.Fatal(err)
	}
	if got := owedAt(t, s); len(got) != 1 || got["other.example.com"].What != OweDisconnect {
		t.Fatalf("still owed: %+v", got)
	}
}

func TestOwedNoticesThatCannotBeReadAreSkipped(t *testing.T) {
	s, _ := openForRequests(t)
	owe(t, s, Connection{Domain: "good.example.com"}, OweDisconnect)
	if err := s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketOwed).Put([]byte("bad.example.com"), []byte("{not json"))
	}); err != nil {
		t.Fatal(err)
	}
	if got := owedAt(t, s); len(got) != 1 || got["good.example.com"].What != OweDisconnect {
		t.Fatalf("owed: %+v", got)
	}
	// Owing that partner anew replaces what could not be read.
	owe(t, s, Connection{Domain: "bad.example.com"}, OweConnect)
	if got := owedAt(t, s); len(got) != 2 || got["bad.example.com"].What != OweConnect {
		t.Fatalf("owed: %+v", got)
	}
}

// handshakeStates makes one connection in each state a database can hold.
func handshakeStates(t *testing.T, s *Store) {
	t.Helper()
	for _, d := range []string{"asking.example.com", "joined.example.com"} {
		if _, err := s.Ask(requestDoc(d)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Accepted("joined.example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Asked(requestDoc("asked.example.com")); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error {
		return put(tx, bucketConnections, "paused.example.com", Connection{Domain: "paused.example.com", State: KeyChanged, Key: "k"})
	}); err != nil {
		t.Fatal(err)
	}
}

func wantHandshakesOwed(t *testing.T, s *Store) {
	t.Helper()
	got := owedAt(t, s)
	if len(got) != 2 || got["asking.example.com"].What != OweConnect || got["joined.example.com"].What != OweAccept {
		t.Fatalf("owed: %+v", got)
	}
	if got["joined.example.com"].Conn.Server != "mohur.joined.example.com" || got["joined.example.com"].Since == 0 {
		t.Fatalf("owed: %+v", got["joined.example.com"])
	}
}

// Whether the partners of a database from before owed notices received our
// requests and acceptances is not known: each is owed once, so a partner
// that missed one agrees with us after the upgrade.
func TestAnUpgradeSendsOurSideOfEveryHandshakeAgain(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "instance.key")
	s, err := Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := owedAt(t, s); len(got) != 0 {
		t.Fatalf("a new database owes %+v", got)
	}
	handshakeStates(t, s)
	if err := s.db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket(bucketOwed) }); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(dir, keyFile); err != nil {
		t.Fatal(err)
	}
	wantHandshakesOwed(t, s)
	// Once only: what was settled since is not owed again.
	for _, o := range owedAt(t, s) {
		if err := s.Paid(o); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(dir, keyFile); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if got := owedAt(t, s); len(got) != 0 {
		t.Fatalf("owed again: %+v", got)
	}
}

func TestARestoredCopyFromBeforeOwedNoticesSendsOurSideAgain(t *testing.T) {
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	handshakeStates(t, s)
	if err := s.db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket(bucketOwed) }); err != nil {
		t.Fatal(err)
	}
	copyPath := writeCopy(t, s)
	if err := s.db.Update(func(tx *bolt.Tx) error {
		_, err := tx.CreateBucket(bucketOwed)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, back := restoreOver(t, s, keyFile, copyPath, time.Now())
	wantHandshakesOwed(t, back)
}

func TestARestoreKeepsTheEndsOfConnectionsOwedSince(t *testing.T) {
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	for _, d := range []string{"gone.example.com", "kept.example.com"} {
		if _, err := s.Ask(requestDoc(d)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Accepted(d); err != nil {
			t.Fatal(err)
		}
	}
	copyPath := writeCopy(t, s)
	// Since the copy: gone.example.com was removed and not yet told, and
	// kept.example.com is owed an acceptance.
	gone, err := s.Connection("gone.example.com")
	if err != nil {
		t.Fatal(err)
	}
	kept, err := s.Connection("kept.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Disconnect(gone.Domain); err != nil {
		t.Fatal(err)
	}
	owed := owe(t, s, gone, OweDisconnect)
	owe(t, s, kept, OweAccept)

	_, back := restoreOver(t, s, keyFile, copyPath, time.Now())
	if _, err := back.Connection(gone.Domain); err != ErrNotFound {
		t.Fatalf("the removed partner is back: %v", err)
	}
	got := owedAt(t, back)
	if len(got) != 2 || !sameOwed(got[gone.Domain], owed) || got[kept.Domain].What != OweAccept {
		t.Fatalf("owed after the restore: %+v", got)
	}
	if got[gone.Domain].Conn.Server != "mohur.gone.example.com" || got[gone.Domain].Conn.Key != "k" {
		t.Fatalf("the owed notice lost where it goes: %+v", got[gone.Domain])
	}
}

func sameOwed(a, b Owed) bool {
	return a.What == b.What && a.Since == b.Since && a.Conn.Domain == b.Conn.Domain && a.Conn.Server == b.Conn.Server && a.Conn.Key == b.Conn.Key
}
