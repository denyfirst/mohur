package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/store"
)

// mohurd opens its data, and restore puts a copy back, as the release it is:
// an older release than the newest that opened them refuses.
func TestMohurdNeverGoesBack(t *testing.T) {
	was := version
	t.Cleanup(func() { version = was })
	dir := t.TempDir()
	keyFile := filepath.Join(t.TempDir(), "instance.key")

	version = "v0.2.0"
	st, err := openStore(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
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
	copyPath := filepath.Join(copies, "mohur-20261214T101500Z.db")
	if _, err := st.MakeCopy(root, filepath.Base(copyPath), time.Date(2026, 12, 14, 10, 15, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	version = "v0.1.9"
	const refusal = "Mohur v0.2.0, and this is v0.1.9, an older release, so nothing was changed. Mohur does not go back to an older release: install v0.2.0 or newer"
	if st, err := openStore(dir, keyFile); err == nil || !strings.Contains(err.Error(), "this server's data was last opened by "+refusal) {
		if st != nil {
			_ = st.Close()
		}
		t.Fatalf("an older release opened the data: %v", err)
	}
	if runtime.GOOS == "linux" && os.Geteuid() != 0 {
		return
	}
	var out bytes.Buffer
	if err := restore([]string{"-data", dir, "-instance-key", keyFile, copyPath}, &out); err == nil || !strings.Contains(err.Error(), "the copy holds data last opened by "+refusal) {
		t.Fatalf("an older release put the copy back: %v\n%s", err, out.String())
	}
}
