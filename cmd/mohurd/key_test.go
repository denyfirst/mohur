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

// mohurd does not start with an instance key that is missing or opens
// nothing in its data, and says which key to put back; restore says the same
// of a missing key.
func TestMohurdSaysWhenTheInstanceKeyDoesNotFit(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(t.TempDir(), "instance.key")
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
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	missing := filepath.Join(t.TempDir(), "instance.key")
	if _, err := openStore(dir, missing); err == nil || !strings.Contains(err.Error(), "the instance key "+missing+" is missing, and "+dir+" holds this server's data, so nothing was changed. Only the key the data was made with opens it: put that key back at "+missing) {
		t.Fatalf("with no key: %v", err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("mohurd made a key for data made with another: %v", err)
	}
	other := filepath.Join(t.TempDir(), "other.key")
	if err := os.WriteFile(other, bytes.Repeat([]byte{7}, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openStore(dir, other); err == nil || !strings.Contains(err.Error(), "the instance key "+other+" does not open this server's data in "+dir+", so nothing was changed. Put back the key the data was made with") {
		t.Fatalf("with another key: %v", err)
	}
	if st, err = openStore(dir, keyFile); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	if runtime.GOOS == "linux" && os.Geteuid() != 0 {
		return
	}
	var out bytes.Buffer
	err = restore([]string{"-data", dir, "-instance-key", missing, filepath.Join(dir, "backups", "mohur-20261210T101500Z.db")}, &out)
	if err == nil || err.Error() != "the instance key "+missing+" is missing, so nothing was changed. Put the instance key kept with the copy there (owner root, group mohur, mode 0640), then run this again" {
		t.Fatalf("restore with no key: %v", err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("restore made a key: %v", err)
	}
}
