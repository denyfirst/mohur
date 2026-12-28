package main

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/store"
	bolt "go.etcd.io/bbolt"
)

// restore puts a copy back and says what to do next. It refuses without
// sudo, and when it refuses it says nothing was changed and what to do.
func TestRestoreSaysWhatItDidAndWhatToDoNext(t *testing.T) {
	var out bytes.Buffer
	for _, args := range [][]string{nil, {"one.db", "two.db"}} {
		if err := restore(args, &out); err == nil || !strings.Contains(err.Error(), "give the copy to put back") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if runtime.GOOS == "linux" && os.Geteuid() != 0 {
		if err := restore([]string{"mohur-20261203T101500Z.db"}, &out); err == nil || !strings.Contains(err.Error(), "run it with sudo") {
			t.Fatalf("without sudo: %v", err)
		}
		return
	}

	dir := t.TempDir()
	keyFile := filepath.Join(t.TempDir(), "instance.key")
	st, err := store.Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	code, err := st.NewSetupCode()
	if err != nil {
		t.Fatal(err)
	}
	seed := store.NewSeed()
	if _, err := st.FinishSetup(store.Setup{Code: code, OrgName: "Alpha LLC", Domain: "alpha.e2e.test", Server: "mohur.alpha.e2e.test",
		Username: "admin", Password: "a long enough admin password", Seed: seed, TOTP: store.TOTP(seed, time.Now().Add(-30*time.Second))}); err != nil {
		t.Fatal(err)
	}
	copies := t.TempDir()
	root, err := os.OpenRoot(copies)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	copyPath := filepath.Join(copies, "mohur-20261210T101500Z.db")
	if _, err := st.MakeCopy(root, filepath.Base(copyPath), time.Date(2026, 12, 3, 10, 15, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	// The same copy with an invite added outside the server.
	changed := filepath.Join(t.TempDir(), "mohur-20261203T101500Z.db")
	if b, err := os.ReadFile(copyPath); err != nil || os.WriteFile(changed, b, 0o600) != nil {
		t.Fatal(err)
	}
	db, err := bolt.Open(changed, 0o600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("invites")).Put([]byte("a-code-they-know"), []byte(`{"username":"it-support","expires":4102444800}`))
	})
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	run := func(copyPath, keyFile string) error {
		out.Reset()
		return restore([]string{"-data", dir, "-instance-key", keyFile, copyPath}, &out)
	}

	if err := run(copyPath, keyFile); err == nil || !strings.Contains(err.Error(), "Stop it first: sudo systemctl stop mohurd") {
		t.Fatalf("while running: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(notes, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(notes, keyFile); err == nil || !strings.Contains(err.Error(), "so nothing was changed") {
		t.Fatalf("not a copy: %v", err)
	}
	if err := run(changed, keyFile); err == nil || !strings.Contains(err.Error(), "the copy was changed after the server made it, so nothing was changed. Only this server") {
		t.Fatalf("a changed copy: %v", err)
	}
	otherKey := filepath.Join(t.TempDir(), "instance.key")
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	if err := os.WriteFile(otherKey, key, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(copyPath, otherKey); err == nil || !strings.Contains(err.Error(), "Put the instance key kept with the copy at "+otherKey) {
		t.Fatalf("another key: %v", err)
	}

	if err := run(copyPath, keyFile); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"The copy of Alpha LLC (alpha.e2e.test), made 3 December 2026 at 10:15 UTC, is back in place.", "The database it replaced is kept as a copy, " + filepath.Join(dir, "backups", "replaced-"),
		"which restore takes like any other, until seven days from now.",
		"sudo systemctl start mohurd", "The database it replaced was read, so what was taken away since the copy stays away",
		"Device numbers go on from where they were", "Reset codes made before now do not work."} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("the output lacks %q:\n%s", want, out.String())
		}
	}

	// A database that cannot be read is kept as it was.
	if err := os.WriteFile(filepath.Join(dir, "mohur.db"), []byte("damaged beyond opening"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(copyPath, keyFile); err != nil {
		t.Fatal(err)
	}
	if want := "The database it replaced could not be read as this organization's, so it is kept as it was, as " + filepath.Join(dir, "backups", "replaced-"); !strings.Contains(out.String(), want) {
		t.Fatalf("the output lacks %q:\n%s", want, out.String())
	}
}

// What restore prints of each thing it did: a line for it, with the names,
// and no line when there was none.
func TestTheRestoreReportSaysEachThing(t *testing.T) {
	org := store.Org{Name: "Alpha LLC", Domain: "alpha.e2e.test"}
	plain := restoreReport(store.Restored{Org: org, Kept: true})
	unread := restoreReport(store.Restored{Org: org, Unread: "there was none"})
	for _, c := range []struct {
		name string
		r    store.Restored
		want string
	}{
		{"back", store.Restored{Kept: true, Back: []string{"murad", "nigar"}}, "  - People added in a time an earlier restore took out are back: murad, nigar.\n"},
		{"devices back", store.Restored{Kept: true, DevicesBack: 2}, "  - 2 computers added in such a time are back.\n"},
		{"blind", store.Restored{Kept: true, Blind: true}, "whatever was removed after this copy was made is back too: remove it again on the People page.\n"},
		{"ended before", store.Restored{Kept: true, EndedBefore: []string{"beta.e2e.test"}}, "were told the connection ended. Connect again on the Partners page: beta.e2e.test.\n"},
		{"asked", store.Restored{Kept: true, Asked: []string{"gamma.e2e.test"}}, "are sent again, since the partner may have accepted since: gamma.e2e.test.\n"},
		{"asked on a new server", store.Restored{Unread: "there was none", Asked: []string{"gamma.e2e.test"}}, "are sent again, since the partner may have accepted since: gamma.e2e.test.\n"},
	} {
		c.r.Org = org
		if out := restoreReport(c.r); strings.Count(out, c.want) != 1 {
			t.Errorf("%s: the report lacks %q:\n%s", c.name, c.want, out)
		}
		if strings.Contains(plain, c.want) || strings.Contains(unread, c.want) {
			t.Errorf("%s: said when there was none", c.name)
		}
	}
	if want := "Partners connected since the copy are not in it, and nothing here names them: connect again on the Partners page.\n"; !strings.Contains(unread, want) || strings.Contains(plain, want) {
		t.Errorf("a new server is not told to connect again the partners added since:\n%s", unread)
	}
}
