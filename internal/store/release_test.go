package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

// The database keeps the newest release that opened it, by number, and an
// older release is refused before anything is written. Development builds
// neither check it nor move it on.
func TestAnOlderReleaseRefusesTheData(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "instance.key")
	db := filepath.Join(dir, "mohur.db")
	open := func(running string) error {
		s, err := OpenRelease(dir, keyFile, running)
		if err == nil {
			err = s.Close()
		}
		return err
	}
	for _, dev := range []string{"", "dev"} {
		if err := open(dev); err != nil {
			t.Fatal(err)
		}
		if got, ok := rawRelease(t, db); ok {
			t.Fatalf("the development build %q recorded %q", dev, got)
		}
	}
	for _, step := range []struct{ running, want string }{
		{"v0.2.0", "v0.2.0"},
		{"v0.3.0", "v0.3.0"},
		{"v0.3.0", "v0.3.0"},
		{"v0.10.0", "v0.10.0"},
		{"", "v0.10.0"},
		{"dev", "v0.10.0"},
	} {
		if err := open(step.running); err != nil {
			t.Fatalf("%q: %v", step.running, err)
		}
		if got := releaseIn(db); got != step.want {
			t.Fatalf("after %q the newest is %q, want %q", step.running, got, step.want)
		}
	}
	before, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, older := range []string{"v0.9.9", "v0.3.0", "v0.0.1"} {
		err := open(older)
		var o *OlderError
		if !errors.As(err, &o) || o.Newest != "v0.10.0" || o.Running != older {
			t.Fatalf("%s opened what v0.10.0 opened: %v", older, err)
		}
		if want := "this server's data was last opened by Mohur v0.10.0, and this is " + older + ", an older release, so nothing was changed. Mohur does not go back to an older release: install v0.10.0 or newer"; err.Error() != want {
			t.Fatalf("the refusal says %q", err)
		}
		if after, err := os.ReadFile(db); err != nil || !bytes.Equal(after, before) {
			t.Fatalf("%s changed the database: %v", older, err)
		}
	}
}

// A value that is not a release name is no release: it holds no release
// back, and a development build leaves it as it is.
func TestOnlyAReleaseNameIsKeptAsTheNewest(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "instance.key")
	path := filepath.Join(dir, "mohur.db")
	s, err := Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	set := func(raw string) {
		t.Helper()
		db, err := bolt.Open(path, 0o600, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bucketMeta).Put([]byte(releaseKey), []byte(raw)) }); err != nil {
			t.Fatal(err)
		}
	}
	for _, junk := range []string{`"latest"`, `"v99"`, `"v1.2.3 "`, `7`, `"v1.2`} {
		set(junk)
		if s, err = Open(dir, keyFile); err != nil {
			t.Fatalf("%s: %v", junk, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if got, _ := rawRelease(t, path); got != junk {
			t.Fatalf("a development build changed %s to %s", junk, got)
		}
		if s, err = OpenRelease(dir, keyFile, "v0.0.1"); err != nil {
			t.Fatalf("%s held a release back: %v", junk, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if got := releaseIn(path); got != "v0.0.1" {
			t.Fatalf("over %s the newest is %q", junk, got)
		}
	}
}

// rawRelease is the newest release as the database at path holds it, and
// whether it holds one at all.
func rawRelease(t *testing.T, path string) (string, bool) {
	t.Helper()
	db, err := bolt.Open(path, 0o600, &bolt.Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var v []byte
	_ = db.View(func(tx *bolt.Tx) error { v = tx.Bucket(bucketMeta).Get([]byte(releaseKey)); return nil })
	return string(v), v != nil
}

// Restore never goes back either: a release older than the newest that
// opened the copy, or the database it would replace, is refused and changes
// nothing; what is put back keeps the newest of the copy, the database it
// replaces and the release that put it back.
func TestARestoreNeverGoesBack(t *testing.T) {
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	dir := filepath.Dir(keyFile)
	live := filepath.Join(dir, "mohur.db")
	reopen := func(running string) {
		t.Helper()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		var err error
		if s, err = OpenRelease(dir, keyFile, running); err != nil {
			t.Fatal(err)
		}
	}
	reopen("v0.2.0")
	copy2 := writeCopy(t, s)
	reopen("v0.3.0")
	copy3 := writeCopy(t, s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

	refused := func(dir, copyPath, running, what, newest string) {
		t.Helper()
		live := filepath.Join(dir, "mohur.db")
		before, err := os.ReadFile(live)
		if err != nil {
			t.Fatal(err)
		}
		_, err = RestoreRelease(copyPath, dir, filepath.Join(dir, "instance.key"), at, running)
		var o *OlderError
		if !errors.As(err, &o) || o.Newest != newest || o.Running != running || !strings.Contains(err.Error(), what+" Mohur "+newest+", and this is "+running+", an older release, so nothing was changed") {
			t.Fatalf("%s put back %s: %v", running, filepath.Base(copyPath), err)
		}
		if after, err := os.ReadFile(live); err != nil || !bytes.Equal(after, before) {
			t.Fatalf("the refused restore changed the database: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, CopiesFolder)); !os.IsNotExist(err) {
			t.Fatalf("the refused restore kept something: %v", err)
		}
		assertNoTemporaryFiles(t, dir)
	}
	refused(dir, copy3, "v0.2.0", "the copy holds data last opened by", "v0.3.0")
	refused(dir, copy2, "v0.2.0", "the database it would replace was last opened by", "v0.3.0")

	for i, step := range []struct{ running, want string }{
		{"v0.3.0", "v0.3.0"}, // the database it replaced
		{"", "v0.3.0"},       // the same, by a development build
		{"v0.4.0", "v0.4.0"}, // the release that put it back
	} {
		if _, err := RestoreRelease(copy2, dir, keyFile, at.Add(time.Duration(i)*time.Minute), step.running); err != nil {
			t.Fatalf("%q: %v", step.running, err)
		}
		if got := releaseIn(live); got != step.want {
			t.Fatalf("restored by %q, the newest is %q, want %q", step.running, got, step.want)
		}
	}

	// On a new server: the database it replaces holds no organization, yet
	// what opened it counts, and so does what opened the copy.
	fresh := func(running string) string {
		t.Helper()
		d := t.TempDir()
		key, err := os.ReadFile(keyFile)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "instance.key"), key, 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := OpenRelease(d, filepath.Join(d, "instance.key"), running)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		return d
	}
	refused(fresh("v0.5.0"), copy3, "v0.3.0", "the database it would replace was last opened by", "v0.5.0")
	for _, before := range []string{"", "v0.2.0"} {
		d := fresh(before)
		if _, err := RestoreRelease(copy3, d, filepath.Join(d, "instance.key"), at, ""); err != nil {
			t.Fatal(err)
		}
		if got := releaseIn(filepath.Join(d, "mohur.db")); got != "v0.3.0" {
			t.Fatalf("restored on a new server opened by %q, the newest is %q, want the copy's v0.3.0", before, got)
		}
	}
}
