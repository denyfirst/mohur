package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

const signInPassword = "a long enough admin password"

// adminWithSeed opens a store whose clock reads *now and finishes setup with
// admin "admin"; it returns the authenticator seed and the recovery codes.
func adminWithSeed(t *testing.T, now *time.Time) (*Store, string, []string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir, filepath.Join(dir, "instance.key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	s.SetClock(func() time.Time { return *now })
	code, err := s.NewSetupCode()
	if err != nil {
		t.Fatal(err)
	}
	seed := plainSeed(*now)
	recovery, err := s.FinishSetup(Setup{Code: code, OrgName: "Alpha LLC", Domain: "alpha.e2e.test", Server: "mohur.alpha.e2e.test",
		Username: "admin", Password: signInPassword, Seed: seed, TOTP: TOTP(seed, *now)})
	if err != nil {
		t.Fatal(err)
	}
	return s, seed, recovery
}

// plainSeed returns a seed that shows different digits at every step from half
// an hour before now to half an hour after. A new seed shows the same six at
// two of them now and then, and a test of which time a code is for would then
// fail by chance.
func plainSeed(now time.Time) string {
	for {
		seed, codes := NewSeed(), map[string]bool{}
		for d := -60; d <= 60; d++ {
			codes[TOTP(seed, now.Add(time.Duration(d)*30*time.Second))] = true
		}
		if len(codes) == 121 {
			return seed
		}
	}
}

// codeFar returns six digits the seed shows at no step within the clock
// window around now.
func codeFar(seed string, now time.Time) string {
	near := map[string]bool{}
	for d := -clockSteps - 1; d <= clockSteps+1; d++ {
		near[TOTP(seed, now.Add(time.Duration(d)*30*time.Second))] = true
	}
	for _, c := range []string{"000000", "111111", "222222", "333333", "444444", "555555"} {
		if !near[c] {
			return c
		}
	}
	return "666666"
}

// told reports whether a refusal says more than that something was wrong.
func told(err error) bool {
	var wait *CodeWaitError
	var off *ClockOffError
	return errors.Is(err, ErrWrongCode) || errors.Is(err, ErrCodeUsed) || errors.As(err, &wait) || errors.As(err, &off)
}

// A wrong password, however often, spends none of the account's code
// attempts, so nobody without the password can keep the admin out, and it
// is refused no differently from an unknown name (S18, C173).
func TestAWrongPasswordSpendsNoCodeAttempts(t *testing.T) {
	now := time.Now()
	s, seed, _ := adminWithSeed(t, &now)
	ctx := context.Background()
	now = now.Add(time.Minute)
	for i := range 8 {
		code := codeFar(seed, now)
		if i%2 == 1 {
			code = TOTP(seed, now) // even with the right code
		}
		if _, err := s.SignIn(ctx, "admin", "not the admin password at all", code); !errors.Is(err, ErrRefused) || told(err) {
			t.Fatalf("wrong password %d: %v", i, err)
		}
	}
	for _, name := range []string{"nobody", "", "ADMIN", strings.Repeat("a", 300)} {
		if _, err := s.SignIn(ctx, name, signInPassword, TOTP(seed, now)); !errors.Is(err, ErrRefused) || told(err) {
			t.Fatalf("name %q: %v", name, err)
		}
	}
	got, err := s.SignIn(ctx, "admin", signInPassword, TOTP(seed, now))
	if err != nil || got.CodeFails != 0 {
		t.Fatalf("the admin after wrong passwords: %+v, %v", got, err)
	}
}

func TestCodesWaitLongerEachTime(t *testing.T) {
	for fails, want := range map[int]time.Duration{0: 0, 1: 0, 4: 0, 5: time.Minute, 6: 2 * time.Minute, 7: 4 * time.Minute,
		10: 32 * time.Minute, 11: time.Hour, 12: time.Hour, 70: time.Hour, 1 << 30: time.Hour} {
		if got := codeWait(fails); got != want {
			t.Errorf("after %d wrong codes: %v, want %v", fails, got, want)
		}
	}
}

// Wrong codes in a row with the right password make codes wait, longer each
// time, and a wait takes neither the right code nor a recovery code, nor
// spends them (S20).
func TestWrongCodesWithTheRightPasswordWait(t *testing.T) {
	now := time.Now()
	s, seed, recovery := adminWithSeed(t, &now)
	ctx := context.Background()
	now = now.Add(time.Minute)
	bad := codeFar(seed, now)
	for i := 1; i <= 4; i++ {
		if _, err := s.SignIn(ctx, "admin", signInPassword, bad); !errors.Is(err, ErrWrongCode) {
			t.Fatalf("wrong code %d: %v", i, err)
		}
	}
	var wait *CodeWaitError
	if _, err := s.SignIn(ctx, "admin", signInPassword, bad); !errors.As(err, &wait) || !wait.Until.Equal(now.Add(time.Minute)) {
		t.Fatalf("the fifth wrong code: %v", err)
	}
	for _, c := range []string{TOTP(seed, now), recovery[0], "", "not a code at all"} {
		if _, err := s.SignIn(ctx, "admin", signInPassword, c); !errors.As(err, &wait) || !errors.Is(err, ErrRefused) {
			t.Fatalf("code %q while codes wait: %v", c, err)
		}
	}
	// Without the password, the wait is not told.
	if _, err := s.SignIn(ctx, "admin", "not the admin password at all", TOTP(seed, now)); !errors.Is(err, ErrRefused) || told(err) {
		t.Fatalf("a wrong password while codes wait: %v", err)
	}

	now = now.Add(time.Minute)
	if _, err := s.SignIn(ctx, "admin", signInPassword, codeFar(seed, now)); !errors.As(err, &wait) || !wait.Until.Equal(now.Add(2*time.Minute)) {
		t.Fatalf("the sixth wrong code: %v", err)
	}
	now = now.Add(2 * time.Minute)
	got, err := s.SignIn(ctx, "admin", signInPassword, recovery[0])
	if err != nil || got.CodeFails != 6 {
		t.Fatalf("the recovery code after the wait: %+v, %v", got, err)
	}
	// Signing in starts the count again.
	if _, err := s.SignIn(ctx, "admin", signInPassword, codeFar(seed, now)); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("a wrong code after signing in: %v", err)
	}
}

// A clock that goes back cannot make a wait outlast its own length (C95).
func TestTheClockGoingBackCutsTheWait(t *testing.T) {
	now := time.Now()
	s, seed, recovery := adminWithSeed(t, &now)
	ctx := context.Background()
	now = now.Add(time.Minute)
	for range 5 {
		_, _ = s.SignIn(ctx, "admin", signInPassword, codeFar(seed, now))
	}
	now = now.Add(-time.Hour)
	var wait *CodeWaitError
	if _, err := s.SignIn(ctx, "admin", signInPassword, recovery[0]); !errors.As(err, &wait) || wait.Until.After(now.Add(time.Minute)) {
		t.Fatalf("right after the clock went back: %v", err)
	}
	now = now.Add(time.Minute)
	if got, err := s.SignIn(ctx, "admin", signInPassword, recovery[0]); err != nil || got.CodeFails != 5 {
		t.Fatalf("a minute later: %+v, %v", got, err)
	}
}

// A code for another time says how far the clocks are apart; one that signed
// in already says so. Neither is told without the password (C125).
func TestACodeForAnotherTimeSaysTheClocksDiffer(t *testing.T) {
	now := time.Now()
	s, seed, _ := adminWithSeed(t, &now)
	ctx := context.Background()
	now = now.Add(time.Minute)
	for _, at := range []time.Duration{3 * time.Minute, -5 * time.Minute, time.Minute, -10 * time.Minute} {
		var off *ClockOffError
		_, err := s.SignIn(ctx, "admin", signInPassword, TOTP(seed, now.Add(at)))
		if !errors.As(err, &off) || off.Off != at || !errors.Is(err, ErrRefused) {
			t.Fatalf("the code of %v from now: %v", at, err)
		}
	}
	code := TOTP(seed, now)
	if _, err := s.SignIn(ctx, "admin", signInPassword, code); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SignIn(ctx, "admin", signInPassword, code); !errors.Is(err, ErrCodeUsed) {
		t.Fatalf("the same code again: %v", err)
	}
	// Four wrong codes at most, then a sign-in, so codes do not wait.
	for i, c := range []string{TOTP(seed, now.Add(11*time.Minute)), TOTP(seed, now.Add(-11*time.Minute)), "12345", "1234567", "12 456", "abcdef"} {
		if _, err := s.SignIn(ctx, "admin", signInPassword, c); !errors.Is(err, ErrWrongCode) {
			t.Fatalf("code %q: %v", c, err)
		}
		if i == 2 {
			now = now.Add(time.Minute)
			if _, err := s.SignIn(ctx, "admin", signInPassword, TOTP(seed, now)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := s.SignIn(ctx, "admin", "not the admin password at all", TOTP(seed, now.Add(3*time.Minute))); !errors.Is(err, ErrRefused) || told(err) {
		t.Fatalf("a code for another time with a wrong password: %v", err)
	}
}

// A sign-in waits for its password check outside the database, so writes go
// on meanwhile, and gives up when its caller does (C172).
func TestPasswordChecksWaitOutsideTheDatabase(t *testing.T) {
	now := time.Now()
	s, seed, _ := adminWithSeed(t, &now)
	now = now.Add(time.Minute)
	s.hashing <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := s.SignIn(ctx, "admin", signInPassword, TOTP(seed, now)); !errors.Is(err, ErrBusy) {
		t.Fatalf("the slot taken: %v", err)
	}

	code := TOTP(seed, now)
	done := make(chan error, 1)
	go func() {
		_, err := s.SignIn(context.Background(), "admin", signInPassword, code)
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	wrote := make(chan error, 1)
	go func() { wrote <- s.SetAdminLook("admin", "dark") }()
	select {
	case err := <-wrote:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a write waited for a sign-in's password check")
	}
	<-s.hashing
	if err := <-done; err != nil {
		t.Fatalf("the sign-in once the slot was free: %v", err)
	}
}

// One place for a password check is kept for those who proved something first:
// a browser the admin signed in from, a session, a setup or a reset code. The
// tries of others leave it free, and it is one place only, as each check takes
// 64 MiB (C172, F11).
func TestAPlaceIsKeptForThoseWhoProvedSomething(t *testing.T) {
	now := time.Now()
	s, seed, _ := adminWithSeed(t, &now)
	soon := func() context.Context {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		t.Cleanup(cancel)
		return ctx
	}
	s.hashing <- struct{}{}
	now = now.Add(time.Minute)
	if _, err := s.SignInKnown(soon(), "admin", signInPassword, TOTP(seed, now)); err != nil {
		t.Fatalf("a known browser, with the place for everyone taken: %v", err)
	}
	if err := s.SetPassword(soon(), "admin", "another long enough password"); err != nil {
		t.Fatalf("a new password in a session: %v", err)
	}
	if _, err := s.SignInKnown(soon(), "admin", signInPassword, TOTP(seed, now.Add(30*time.Second))); !errors.Is(err, ErrRefused) || told(err) {
		t.Fatalf("a wrong password from a known browser: %v", err)
	}
	s.hashingKept <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := s.SignInKnown(ctx, "admin", signInPassword, "000000"); !errors.Is(err, ErrBusy) {
		t.Fatalf("both places taken: %v", err)
	}
	<-s.hashing
	if _, err := s.SignIn(soon(), "admin", signInPassword, "000000"); !errors.Is(err, ErrRefused) {
		t.Fatalf("anyone, with their place free again: %v", err)
	}
	<-s.hashingKept
	if len(s.hashing)+len(s.hashingKept) != 0 {
		t.Fatal("a check kept its place")
	}
}

// A browser the admin signed in from is known by a token that this server
// made for that name and that password, until it ends (S17).
func TestABrowserIsKnownByItsToken(t *testing.T) {
	now := time.Now()
	s, _, _ := adminWithSeed(t, &now)
	token, other := s.KnownBrowser("admin"), s.KnownBrowser("admin")
	name := s.BrowserName("admin", token)
	if name == "" || strings.Contains(name, "admin") || s.BrowserName("admin", other) == name || token == other {
		t.Fatalf("two browsers: %q and %q", name, s.BrowserName("admin", other))
	}
	if s.KnownBrowser("nobody") != "" || s.BrowserName("nobody", token) != "" || s.BrowserName("", token) != "" {
		t.Fatal("a browser is known for someone who is no admin")
	}
	raw, err := proto.UnB64(token)
	if err != nil {
		t.Fatal(err)
	}
	for i := range raw {
		b := bytes.Clone(raw)
		b[i] ^= 1
		if s.BrowserName("admin", proto.B64(b)) != "" {
			t.Fatalf("byte %d changed, and it is known", i)
		}
	}
	for _, bad := range []string{"", "x", token + "A", token[:len(token)-4], proto.B64(raw[:24]), proto.B64(append(bytes.Clone(raw), 0)), token + "="} {
		if s.BrowserName("admin", bad) != "" {
			t.Fatalf("%q is known", bad)
		}
	}
	// One of another server, with the same name and password.
	x, _, _ := adminWithSeed(t, &now)
	if x.BrowserName("admin", token) != "" {
		t.Fatal("a token of another server is known")
	}
	// One of another admin, even if both records held the same password hash.
	if err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketAdmins)
		return b.Put([]byte("second"), bytes.Clone(b.Get([]byte("admin"))))
	}); err != nil {
		t.Fatal(err)
	}
	if s.BrowserName("second", token) != "" || s.BrowserName("second", s.KnownBrowser("second")) == "" {
		t.Fatal("a token of another admin is known, or none can be")
	}

	made := now
	now = made.Add(KnownLifetime)
	if s.BrowserName("admin", token) != name {
		t.Fatal("it ended before its time")
	}
	now = made.Add(KnownLifetime + time.Second)
	if s.BrowserName("admin", token) != "" {
		t.Fatal("it outlasted its time")
	}
	now = made
	if err := s.SetPassword(context.Background(), "admin", "another long enough password"); err != nil {
		t.Fatal(err)
	}
	if s.BrowserName("admin", token) != "" || s.BrowserName("admin", s.KnownBrowser("admin")) == "" {
		t.Fatal("a new password does not end the tokens before it, or no new one is made")
	}
}

// A password replaced while a sign-in checked the old one does not sign in.
func TestAPasswordReplacedMeanwhileIsRefused(t *testing.T) {
	now := time.Now()
	s, seed, _ := adminWithSeed(t, &now)
	now = now.Add(time.Minute)
	s.hashing <- struct{}{}
	done := make(chan error, 1)
	go func() {
		_, err := s.SignIn(context.Background(), "admin", signInPassword, TOTP(seed, now))
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	if err := s.db.Update(func(tx *bolt.Tx) error {
		a, err := get[Admin](tx, bucketAdmins, "admin")
		if err != nil {
			return err
		}
		a.Sum = make([]byte, len(a.Sum))
		return put(tx, bucketAdmins, a.Username, a)
	}); err != nil {
		t.Fatal(err)
	}
	<-s.hashing
	if err := <-done; !errors.Is(err, ErrRefused) || told(err) {
		t.Fatalf("the old password: %v", err)
	}
}

// A record from a release that counted every attempt for a minute signs in
// as one with no wrong codes, and is kept without the old count.
func TestAnOlderAdminRecordSignsIn(t *testing.T) {
	now := time.Now()
	s, seed, _ := adminWithSeed(t, &now)
	now = now.Add(time.Minute)
	if err := s.db.Update(func(tx *bolt.Tx) error {
		var old map[string]any
		if err := json.Unmarshal(tx.Bucket(bucketAdmins).Get([]byte("admin")), &old); err != nil {
			return err
		}
		old["factorWindow"], old["factorCount"] = now.Unix(), 5
		raw, err := json.Marshal(old)
		if err != nil {
			return err
		}
		return tx.Bucket(bucketAdmins).Put([]byte("admin"), raw)
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SignIn(context.Background(), "admin", signInPassword, TOTP(seed, now)); err != nil || got.CodeFails != 0 {
		t.Fatalf("an older record: %+v, %v", got, err)
	}
	_ = s.db.View(func(tx *bolt.Tx) error {
		if raw := string(tx.Bucket(bucketAdmins).Get([]byte("admin"))); strings.Contains(raw, "factor") {
			t.Errorf("the old count is still kept: %s", raw)
		}
		return nil
	})
}

// A reset gives the admin a new password, so codes no longer wait.
func TestAResetEndsTheWait(t *testing.T) {
	const newPassword = "a brand new admin password"
	s, keyFile, _ := setUpAdmin(t, signInPassword)
	now := time.Now().Add(time.Minute)
	s.SetClock(func() time.Time { return now })
	ctx := context.Background()
	for range 5 {
		_, _ = s.SignIn(ctx, "admin", signInPassword, "not a code")
	}
	var wait *CodeWaitError
	if _, err := s.SignIn(ctx, "admin", signInPassword, "not a code"); !errors.As(err, &wait) {
		t.Fatalf("after five wrong codes: %v", err)
	}
	code, err := ResetCode(keyFile, now)
	if err != nil {
		t.Fatal(err)
	}
	seed := NewSeed()
	if _, err := s.ResetAdmin(Reset{Code: code, Username: "admin", Password: newPassword, Seed: seed, TOTP: TOTP(seed, now)}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if got, err := s.SignIn(ctx, "admin", newPassword, TOTP(seed, now)); err != nil || got.CodeFails != 0 {
		t.Fatalf("after the reset: %+v, %v", got, err)
	}
}
