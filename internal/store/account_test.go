package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

const newPassword = "another long enough admin password"

// A sign-in says whether it took a recovery code, so the pages can say how
// many are left and offer a new authenticator (C114).
func TestASignInSaysItTookARecoveryCode(t *testing.T) {
	now := time.Now()
	s, seed, recovery := adminWithSeed(t, &now)
	ctx := context.Background()
	now = now.Add(time.Minute)
	got, err := s.SignIn(ctx, "admin", signInPassword, TOTP(seed, now))
	if err != nil || got.Recovery {
		t.Fatalf("with the app's code: %+v, %v", got, err)
	}
	// A recovery code as people copy it: grouped, in small letters.
	typed := strings.ToLower(recovery[3][:4] + "-" + recovery[3][4:8] + "-" + recovery[3][8:])
	got, err = s.SignIn(ctx, "admin", signInPassword, typed)
	if err != nil || !got.Recovery {
		t.Fatalf("with a recovery code: %+v, %v", got, err)
	}
	if n := s.RecoveryLeft("admin"); n != 9 {
		t.Fatalf("left after one: %d", n)
	}
	if _, err := s.SignIn(ctx, "admin", signInPassword, recovery[3]); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("the same recovery code again: %v", err)
	}
}

// A new password replaces the old one at once, and the wrong codes that came
// with the old one stop counting.
func TestANewPasswordReplacesTheOld(t *testing.T) {
	now := time.Now()
	s, seed, recovery := adminWithSeed(t, &now)
	ctx := context.Background()
	now = now.Add(time.Minute)
	for range 5 {
		_, _ = s.SignIn(ctx, "admin", signInPassword, codeFar(seed, now))
	}
	var wait *CodeWaitError
	if _, err := s.SignIn(ctx, "admin", signInPassword, TOTP(seed, now)); !errors.As(err, &wait) {
		t.Fatalf("codes should wait after five wrong ones: %v", err)
	}

	for _, p := range []string{"", "too short", strings.Repeat("x", 1025), "fourteen chars", "\xff" + strings.Repeat("a", 20)} {
		if err := s.SetPassword(ctx, "admin", p); !errors.Is(err, ErrRefused) {
			t.Fatalf("password %q: %v", p, err)
		}
	}
	if err := s.SetPassword(ctx, "nobody", newPassword); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown admin: %v", err)
	}
	if err := s.SetPassword(ctx, "admin", newPassword); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SignIn(ctx, "admin", signInPassword, TOTP(seed, now)); !errors.Is(err, ErrRefused) || told(err) {
		t.Fatalf("the old password: %v", err)
	}
	got, err := s.SignIn(ctx, "admin", newPassword, TOTP(seed, now))
	if err != nil || got.CodeFails != 0 {
		t.Fatalf("the new password, with no wait left: %+v, %v", got, err)
	}
	if _, err := s.SignIn(ctx, "admin", newPassword, recovery[0]); err != nil {
		t.Fatalf("recovery codes stay: %v", err)
	}
}

// A new authenticator takes only a code from its own seed. Then the old
// seed's codes and the old recovery codes stop working, and the new ones it
// returns work.
func TestANewAuthenticatorReplacesTheOldWithNewRecoveryCodes(t *testing.T) {
	now := time.Now()
	s, seed, recovery := adminWithSeed(t, &now)
	ctx := context.Background()
	now = now.Add(time.Minute)
	next := NewSeed()
	for _, c := range []string{"", codeFar(next, now), TOTP(seed, now), recovery[0], "12345", "1234567", "abcdef"} {
		if _, err := s.SetAuthenticator("admin", next, c); !errors.Is(err, ErrRefused) {
			t.Fatalf("code %q: %v", c, err)
		}
	}
	if _, err := s.SetAuthenticator("admin", "not a seed", TOTP(next, now)); !errors.Is(err, ErrRefused) {
		t.Fatalf("a broken seed: %v", err)
	}
	if _, err := s.SetAuthenticator("nobody", next, TOTP(next, now)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown admin: %v", err)
	}
	if n := s.RecoveryLeft("admin"); n != 10 {
		t.Fatalf("refusals changed the codes: %d left", n)
	}

	codes, err := s.SetAuthenticator("admin", next, TOTP(next, now))
	if err != nil || len(codes) != 10 {
		t.Fatalf("%d codes, %v", len(codes), err)
	}
	for i, c := range codes {
		if c == recovery[i] || len(c) != 16 {
			t.Fatalf("code %d: %q", i, c)
		}
	}
	// The code that set it up does not sign in: it was used.
	if _, err := s.SignIn(ctx, "admin", signInPassword, TOTP(next, now)); !errors.Is(err, ErrCodeUsed) {
		t.Fatalf("the code that set it up: %v", err)
	}
	now = now.Add(30 * time.Second)
	if _, err := s.SignIn(ctx, "admin", signInPassword, TOTP(seed, now)); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("the old authenticator: %v", err)
	}
	if _, err := s.SignIn(ctx, "admin", signInPassword, recovery[1]); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("an old recovery code: %v", err)
	}
	if _, err := s.SignIn(ctx, "admin", signInPassword, TOTP(next, now)); err != nil {
		t.Fatalf("the new authenticator: %v", err)
	}
	if got, err := s.SignIn(ctx, "admin", signInPassword, codes[0]); err != nil || !got.Recovery {
		t.Fatalf("a new recovery code: %+v, %v", got, err)
	}
}

func TestNewRecoveryCodesReplaceTheOld(t *testing.T) {
	now := time.Now()
	s, seed, recovery := adminWithSeed(t, &now)
	ctx := context.Background()
	now = now.Add(time.Minute)
	if _, err := s.SignIn(ctx, "admin", signInPassword, recovery[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NewRecoveryCodes("nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown admin: %v", err)
	}
	codes, err := s.NewRecoveryCodes("admin")
	if err != nil || len(codes) != 10 || s.RecoveryLeft("admin") != 10 {
		t.Fatalf("%d codes, %d left, %v", len(codes), s.RecoveryLeft("admin"), err)
	}
	if _, err := s.SignIn(ctx, "admin", signInPassword, recovery[1]); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("an old code: %v", err)
	}
	if _, err := s.SignIn(ctx, "admin", signInPassword, codes[9]); err != nil {
		t.Fatalf("a new code: %v", err)
	}
	// The authenticator stays.
	if _, err := s.SignIn(ctx, "admin", signInPassword, TOTP(seed, now)); err != nil {
		t.Fatalf("the authenticator: %v", err)
	}
}

// After a copy was put back, only a reset changes the admin's sign-in.
func TestNoAccountChangeBeforeAResetAfterARestore(t *testing.T) {
	now := time.Now()
	s, seed, _ := adminWithSeed(t, &now)
	ctx := context.Background()
	if err := s.db.Update(func(tx *bolt.Tx) error {
		a, err := get[Admin](tx, bucketAdmins, "admin")
		if err != nil {
			return err
		}
		a.MustReset = true
		return put(tx, bucketAdmins, a.Username, a)
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPassword(ctx, "admin", newPassword); !errors.Is(err, ErrMustReset) {
		t.Fatalf("password: %v", err)
	}
	next := NewSeed()
	if _, err := s.SetAuthenticator("admin", next, TOTP(next, now)); !errors.Is(err, ErrMustReset) {
		t.Fatalf("authenticator: %v", err)
	}
	if _, err := s.NewRecoveryCodes("admin"); !errors.Is(err, ErrMustReset) {
		t.Fatalf("recovery codes: %v", err)
	}
	now = now.Add(time.Minute)
	if _, err := s.SignIn(ctx, "admin", signInPassword, TOTP(seed, now)); !errors.Is(err, ErrMustReset) {
		t.Fatalf("the old password still has to reset: %v", err)
	}
}

// A new password waits for a hashing slot like any password check.
func TestANewPasswordWaitsForAHashingSlot(t *testing.T) {
	now := time.Now()
	s, _, _ := adminWithSeed(t, &now)
	for range cap(s.hashing) {
		s.hashing <- struct{}{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.SetPassword(ctx, "admin", newPassword); !errors.Is(err, ErrBusy) {
		t.Fatalf("with every slot taken: %v", err)
	}
	for range cap(s.hashing) {
		<-s.hashing
	}
	if err := s.SetPassword(context.Background(), "admin", newPassword); err != nil {
		t.Fatal(err)
	}
}
