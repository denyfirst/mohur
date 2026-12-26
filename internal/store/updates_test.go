package store

import (
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestTheDailyUpdateCheckIsOffUntilChosen(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "instance.key")
	s, err := Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if s.UpdatesDaily() {
		t.Fatal("a new server checks daily")
	}
	if err := s.SetUpdatesDaily(true); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if s, err = Open(dir, keyFile); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if !s.UpdatesDaily() {
		t.Fatal("the choice did not survive a restart")
	}
	// Anything but "on" is off.
	for _, v := range []string{"", "On", "true", "1", "on "} {
		_ = s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bucketMeta).Put(updatesDailyKey, []byte(v)) })
		if s.UpdatesDaily() {
			t.Fatalf("%q reads as on", v)
		}
	}
	if err := s.SetUpdatesDaily(false); err != nil || s.UpdatesDaily() {
		t.Fatal("turning it off did not hold")
	}
}

func TestTheNewestReleaseIsKeptOverARestart(t *testing.T) {
	const key, other = "AAAAkey+/=", "AAAAother"
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "instance.key")
	s, err := Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if v := s.NewestRelease(key); v != "" {
		t.Fatalf("a new server knows %q", v)
	}
	if err := s.SetNewestRelease(key, "v0.2.1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(dir, keyFile); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if v := s.NewestRelease(key); v != "v0.2.1" {
		t.Fatalf("after a restart it knows %q", v)
	}
	// Only for the key that vouched for it, and the last one alone is kept.
	for _, k := range []string{other, "", "AAAA"} {
		if v := s.NewestRelease(k); v != "" {
			t.Fatalf("for the key %q it knows %q", k, v)
		}
	}
	if err := s.SetNewestRelease(other, "v0.1.6"); err != nil {
		t.Fatal(err)
	}
	if v, w := s.NewestRelease(other), s.NewestRelease(key); v != "v0.1.6" || w != "" {
		t.Fatalf("after a list signed with another key: %q for it, %q for the first", v, w)
	}
}
