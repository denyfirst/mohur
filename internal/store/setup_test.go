package store

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// readSetupCode reads the setup code file as an operator would, or "" if
// there is none.
func readSetupCode(t *testing.T, s *Store) string {
	t.Helper()
	b, err := os.ReadFile(s.SetupCodePath())
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTheSetupCodeIsKeptInAPrivateFileUntilSetupIsDone(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "instance.key")
	s, err := Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := readSetupCode(t, s); got != "" {
		t.Fatalf("a setup code file before any code: %q", got)
	}

	code, err := s.NewSetupCode()
	if err != nil {
		t.Fatal(err)
	}
	if s.SetupCodePath() != filepath.Join(dir, SetupCodeFile) {
		t.Fatalf("the code is at %s, not in the data directory", s.SetupCodePath())
	}
	got := readSetupCode(t, s)
	if got != GroupCode(code)+"\n" || !strings.Contains(got, "-") {
		t.Fatalf("the file holds %q, want the code grouped for typing", got)
	}
	if !s.CheckSetupCode(NormalizeCode(strings.TrimSpace(got))) {
		t.Fatal("the code in the file is not accepted")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(s.SetupCodePath())
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("the setup code file is %v, want readable by its owner only", info.Mode().Perm())
		}
	}

	// A new code replaces the file, and the old code stops working.
	second, err := s.NewSetupCode()
	if err != nil {
		t.Fatal(err)
	}
	if got := readSetupCode(t, s); got != GroupCode(second)+"\n" {
		t.Fatalf("after a new code the file holds %q", got)
	}
	if s.CheckSetupCode(code) {
		t.Fatal("the replaced code still works")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "."+SetupCodeFile) {
			t.Fatalf("a part-written file was left behind: %s", e.Name())
		}
	}

	// Setup spends the code and removes the file.
	seed := NewSeed()
	if _, err := s.FinishSetup(Setup{Code: second, OrgName: "Alpha LLC", Domain: "alpha.e2e.test", Server: "mohur.alpha.e2e.test",
		Username: "admin", Password: "a long enough password", Seed: seed, TOTP: TOTP(seed, time.Now().Add(-30*time.Second))}); err != nil {
		t.Fatal(err)
	}
	if got := readSetupCode(t, s); got != "" {
		t.Fatalf("the setup code file is still there after setup: %q", got)
	}
	if _, err := s.NewSetupCode(); !errors.Is(err, ErrRefused) {
		t.Fatalf("a new setup code once an admin exists: %v", err)
	}
	if got := readSetupCode(t, s); got != "" {
		t.Fatalf("a refused setup code was written: %q", got)
	}

	// A file left behind, as when the server stopped between setup and
	// removing it, goes at the next start.
	if err := os.WriteFile(s.SetupCodePath(), []byte("AAAA-BBBB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if got := readSetupCode(t, s); got != "" {
		t.Fatalf("a leftover setup code file survived a start with an admin: %q", got)
	}
}

func TestAStartWithoutAnAdminKeepsTheFile(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "instance.key")
	s, err := Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	code, err := s.NewSetupCode()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if got := readSetupCode(t, s); got != GroupCode(code)+"\n" {
		t.Fatalf("opening without an admin changed the file: %q", got)
	}
}

func TestCodesAreGroupedInFours(t *testing.T) {
	for in, want := range map[string]string{
		"":          "",
		"ABC":       "ABC",
		"ABCD":      "ABCD",
		"ABCDE":     "ABCD-E",
		"ABCDEFGHI": "ABCD-EFGH-I",
	} {
		if got := GroupCode(in); got != want {
			t.Errorf("GroupCode(%q) = %q, want %q", in, got, want)
		}
	}
}

// An expired setup code is replaced, so the file always holds one that works
// until setup is done, without a restart (C84). Setup tells a code that no
// longer works from a wrong authenticator code, so the page knows which to
// ask for again (C121).
func TestAnExpiredSetupCodeIsReplacedUntilSetupIsDone(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, filepath.Join(dir, "instance.key"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now()
	s.SetClock(func() time.Time { return now })
	fromFile := func() string { return NormalizeCode(strings.TrimSpace(readSetupCode(t, s))) }

	// None yet: one is made.
	if renewed, err := s.RenewSetupCode(); !renewed || err != nil {
		t.Fatalf("no code: %v %v", renewed, err)
	}
	first := fromFile()
	if !s.CheckSetupCode(first) {
		t.Fatal("the code made does not work")
	}
	// Until it expires, it stays.
	now = now.Add(SetupCodeLifetime - time.Second)
	if renewed, err := s.RenewSetupCode(); renewed || err != nil || fromFile() != first {
		t.Fatalf("a code that works was replaced: %v %v", renewed, err)
	}
	now = now.Add(time.Second)
	if renewed, err := s.RenewSetupCode(); !renewed || err != nil {
		t.Fatalf("an expired code: %v %v", renewed, err)
	}
	second := fromFile()
	if second == first || s.CheckSetupCode(first) || !s.CheckSetupCode(second) {
		t.Fatal("the expired code was not replaced by one that works")
	}

	seed := NewSeed()
	in := Setup{Code: first, OrgName: "Alpha LLC", Domain: "alpha.e2e.test", Server: "mohur.alpha.e2e.test",
		Username: "admin", Password: "a long enough password", Seed: seed, TOTP: TOTP(seed, now)}
	if _, err := s.FinishSetup(in); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the expired code: %v", err)
	}
	in.Code = "AAAA-BBBB-CCCC-DDDD"
	if _, err := s.FinishSetup(in); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a wrong code: %v", err)
	}
	in.Code, in.TOTP = second, TOTP(seed, now.Add(-10*time.Minute))
	if _, err := s.FinishSetup(in); !errors.Is(err, ErrRefused) || errors.Is(err, ErrNotFound) {
		t.Fatalf("a wrong authenticator code: %v", err)
	}
	if !s.CheckSetupCode(second) {
		t.Fatal("a wrong authenticator code spent the setup code")
	}
	in.TOTP = TOTP(seed, now)
	if _, err := s.FinishSetup(in); err != nil {
		t.Fatal(err)
	}

	// Set up: nothing is made again, however long it waits.
	now = now.Add(2 * SetupCodeLifetime)
	if renewed, err := s.RenewSetupCode(); renewed || err != nil || readSetupCode(t, s) != "" {
		t.Fatalf("a code after setup: %v %v", renewed, err)
	}
	in.TOTP = TOTP(seed, now)
	if _, err := s.FinishSetup(in); !errors.Is(err, ErrNotFound) {
		t.Fatalf("setup again: %v", err)
	}
}
