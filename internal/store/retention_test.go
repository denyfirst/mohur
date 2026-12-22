package store

import (
	"errors"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestRetentionKeepsEverythingUntilChosen(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "instance.key")
	s, err := Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if r := s.Retention(); r != (Retention{}) {
		t.Fatalf("a new server keeps %+v", r)
	}
	want := Retention{Days: 30, EraseOnRemoval: true}
	if changed, err := s.SetRetention(Retention{}, want); err != nil || !changed {
		t.Fatal(err)
	}
	_ = s.Close()
	if s, err = Open(dir, keyFile); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if r := s.Retention(); r != want {
		t.Fatalf("after a restart: %+v", r)
	}

	// Only the offered choices are taken, and a refused one changes nothing.
	for _, days := range []int{-1, 1, 3, 14, 29, 31, 366, 3650, 1 << 40} {
		if _, err := s.SetRetention(want, Retention{Days: days}); !errors.Is(err, ErrRefused) {
			t.Fatalf("%d days: %v", days, err)
		}
	}
	if r := s.Retention(); r != want {
		t.Fatalf("a refused choice changed it: %+v", r)
	}
	for _, days := range RetentionDays {
		if _, err := s.SetRetention(s.Retention(), Retention{Days: days}); err != nil || s.Retention().Days != days {
			t.Fatalf("%d days: %v", days, err)
		}
	}

	// Anything unreadable or odd keeps everything.
	for _, v := range []string{"", "30", "{", `{"days":3,"eraseOnRemoval":true}`, `{"days":-30}`, `{"days":"30"}`, `{"days":30.5}`, `{"eraseOnRemoval":"yes","days":30}`} {
		_ = s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bucketMeta).Put(retentionKey, []byte(v)) })
		if r := s.Retention(); r != (Retention{}) {
			t.Fatalf("%q reads as %+v", v, r)
		}
	}
}
