package store

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

// The keys of a connection that ended are kept for EndedKeep, so the partner
// can be told there is no connection when it writes after.

func endedCount(t *testing.T, s *Store) int {
	t.Helper()
	n := 0
	if err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketEnded).ForEach(func(_, _ []byte) error { n++; return nil })
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTheEndOfAConnectionKeepsItsKeysForAYear(t *testing.T) {
	s, wait := openForRequests(t)
	if _, err := s.Ask(requestDoc("beta.example.com")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Accepted("beta.example.com"); err != nil {
		t.Fatal(err)
	}
	if keys, err := s.EndedKeys("beta.example.com"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("kept while connected: %v, %v", keys, err)
	}
	if err := s.Disconnect("beta.example.com"); err != nil {
		t.Fatal(err)
	}
	if keys, err := s.EndedKeys("beta.example.com"); err != nil || !slices.Equal(keys, []string{"k"}) {
		t.Fatalf("after the end: %v, %v", keys, err)
	}
	wait(EndedKeep - time.Second)
	if keys, err := s.EndedKeys("beta.example.com"); err != nil || len(keys) != 1 {
		t.Fatalf("a second before a year: %v, %v", keys, err)
	}
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if n := endedCount(t, s); n != 1 {
		t.Fatalf("the sweep dropped keys still kept: %d", n)
	}
	wait(time.Second)
	if keys, err := s.EndedKeys("beta.example.com"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a year on: %v, %v", keys, err)
	}
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if n := endedCount(t, s); n != 0 {
		t.Fatalf("the sweep kept %d", n)
	}
}

func TestAPartnersNewKeyIsKeptWithItsOld(t *testing.T) {
	s, _ := openForRequests(t)
	if err := s.db.Update(func(tx *bolt.Tx) error {
		return put(tx, bucketConnections, "paused.example.com", Connection{Domain: "paused.example.com", State: KeyChanged, Key: "old", NewKey: "new"})
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Disconnect("paused.example.com"); err != nil {
		t.Fatal(err)
	}
	if keys, err := s.EndedKeys("paused.example.com"); err != nil || !slices.Equal(keys, []string{"old", "new"}) {
		t.Fatalf("keys: %v, %v", keys, err)
	}
}

func TestEndedKeysThatCannotBeReadAreSwept(t *testing.T) {
	s, _ := openForRequests(t)
	if err := s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketEnded).Put([]byte("bad.example.com"), []byte("{not json"))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EndedKeys("bad.example.com"); err == nil {
		t.Fatal("unreadable keys were taken")
	}
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if n := endedCount(t, s); n != 0 {
		t.Fatalf("the sweep kept %d", n)
	}
}

func TestADatabaseFromBeforeEndedKeysKeepsThem(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "instance.key")
	s, err := Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(requestDoc("beta.example.com")); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket(bucketEnded) }); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(dir, keyFile); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Disconnect("beta.example.com"); err != nil {
		t.Fatal(err)
	}
	if keys, err := s.EndedKeys("beta.example.com"); err != nil || len(keys) != 1 {
		t.Fatalf("keys: %v, %v", keys, err)
	}
}

// A restore of a copy from before a partner was connected ends it: the
// partner is told, and its keys are kept. Keys kept since the copy stay.
func TestARestoreEndsPartnersTheCopyDoesNotKnow(t *testing.T) {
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
	// Since the copy: gone.example.com ended, new.example.com connected and
	// asking.example.com asked us.
	if err := s.Disconnect("gone.example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(requestDoc("new.example.com")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Accepted("new.example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Asked(requestDoc("asking.example.com")); err != nil {
		t.Fatal(err)
	}

	r, back := restoreOver(t, s, keyFile, copyPath, time.Now())
	if !slices.Equal(r.ConnectedSince, []string{"asking.example.com", "new.example.com"}) || !slices.Equal(r.Disconnected, []string{"gone.example.com"}) {
		t.Fatalf("restored: since %v, disconnected %v", r.ConnectedSince, r.Disconnected)
	}
	owed := owedAt(t, back)
	for _, d := range []string{"asking.example.com", "new.example.com", "gone.example.com"} {
		if _, err := back.Connection(d); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s is here: %v", d, err)
		}
		if keys, err := back.EndedKeys(d); err != nil || len(keys) != 1 {
			t.Fatalf("%s keys: %v, %v", d, keys, err)
		}
	}
	for _, d := range []string{"asking.example.com", "new.example.com"} {
		if owed[d].What != OweDisconnect || owed[d].Conn.Server != "mohur."+d {
			t.Fatalf("%s owed: %+v", d, owed[d])
		}
	}
	if c, err := back.Connection("kept.example.com"); err != nil || c.State != Connected {
		t.Fatalf("kept: %+v, %v", c, err)
	}
	if _, err := back.EndedKeys("kept.example.com"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("kept has ended keys: %v", err)
	}
}
