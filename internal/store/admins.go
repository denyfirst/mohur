package store

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" // #nosec G505 -- RFC 6238 fixes HMAC-SHA1 for authenticator apps; HMAC does not rely on SHA-1 collision resistance.
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/crypto/argon2"
)

// Admin is a person who manages this server through its web pages.
type Admin struct {
	Username    string     `json:"username"`
	Salt        []byte     `json:"salt"`
	Sum         []byte     `json:"sum"`
	Seed        []byte     `json:"seed"` // sealed authenticator seed
	LastCounter int64      `json:"lastCounter"`
	Recovery    [][32]byte `json:"recovery"`
	// CodeFails counts the wrong codes in a row that came with the right
	// password, and CodeWait is when codes are taken again after them, in
	// Unix seconds. A wrong password counts nothing here (S18).
	CodeFails int   `json:"codeFails,omitempty"`
	CodeWait  int64 `json:"codeWait,omitempty"`
	Created   int64 `json:"created"`
	// Look is the colour scheme the admin picked: "light", "dark", or ""
	// to follow the system.
	Look string `json:"look,omitempty"`
	// MustReset means a copy of the database was put back, and the admin's
	// credentials in it may be ones replaced or spent since: the admin signs
	// in again only after a reset.
	MustReset bool `json:"mustReset,omitempty"`
}

// ErrMustReset means the database was restored from a copy, and the admin
// signs in again only with a reset code from whoever runs the server.
var ErrMustReset = errors.New("the admin signs in again after a reset")

// LookOK reports whether look is a colour scheme an admin can pick.
func LookOK(look string) bool { return look == "" || look == "light" || look == "dark" }

// AdminLook returns the colour scheme the admin picked, or "" to follow the
// system. An unknown word in the record counts as no choice.
func (s *Store) AdminLook(username string) string {
	look := ""
	_ = s.db.View(func(tx *bolt.Tx) error {
		if a, err := get[Admin](tx, bucketAdmins, username); err == nil && LookOK(a.Look) {
			look = a.Look
		}
		return nil
	})
	return look
}

// SetAdminLook keeps the colour scheme the admin picked with the account.
func (s *Store) SetAdminLook(username, look string) error {
	if !LookOK(look) {
		return ErrRefused
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		a, err := get[Admin](tx, bucketAdmins, username)
		if err != nil {
			return err
		}
		a.Look = look
		return put(tx, bucketAdmins, a.Username, a)
	})
}

// MinPassword is the shortest admin password accepted.
const MinPassword = 15

// PasswordOK reports whether a new password is acceptable.
func PasswordOK(p string) bool {
	return utf8.ValidString(p) && len(p) <= 1024 && utf8.RuneCountInString(p) >= MinPassword
}

// Two password checks run at once, as each takes 64 MiB, and sign-ins from
// anywhere must not take the server's memory (C172). One place is for
// whoever asks. The other is kept for those who already proved something,
// such as a reset code or a browser the admin signed in from before, so that
// tries from many addresses cannot keep the admin out (F11).

// hashWait is the longest a password check waits for a slot.
const hashWait = 10 * time.Second

// passwordKey is the key a password is kept as, made in a hashing slot;
// proved opens the one kept for those who proved something. Argon2id: 64 MiB,
// three passes, four lanes, 128-bit salt, 256-bit output, the parameters
// Keybash uses.
func (s *Store) passwordKey(ctx context.Context, password string, salt []byte, proved bool) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, hashWait)
	defer cancel()
	kept := s.hashingKept
	if !proved {
		kept = nil // never ready
	}
	select {
	case s.hashing <- struct{}{}:
		defer func() { <-s.hashing }()
	case kept <- struct{}{}:
		defer func() { <-kept }()
	case <-ctx.Done():
		return nil, ErrBusy
	}
	return argon2.IDKey([]byte(password), salt, 3, 64*1024, 4, 32), nil
}

// RandomCode returns n random bytes as unpadded base32 capitals.
func RandomCode(n int) string {
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		panic("mohur: random source failed")
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
}

// NewSeed returns a fresh authenticator seed.
func NewSeed() string { return RandomCode(20) }

// qrBytes is the most a QR code of the largest version drawn (10, level M)
// holds.
const qrBytes = 213

// SeedURI is the authenticator key URI for a seed: its entry is Mohur and
// account, the server's name. A server has one admin, so the name tells
// one server's entry from another's (C124). The name is cut to what a QR
// code holds, whatever it is (C112).
func SeedURI(account, seed string) string {
	head, tail := "otpauth://totp/Mohur:", "?secret="+seed+"&issuer=Mohur"
	room := qrBytes - len(head) - len(tail)
	var label strings.Builder
	// Whole letters only: never half of one, or of its escape.
	for _, r := range account {
		e := pathEscape(string(r))
		if label.Len()+len(e) > room {
			break
		}
		label.WriteString(e)
	}
	return head + label.String() + tail
}

func pathEscape(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '.' || c == '_' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func hotp(key []byte, counter uint64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac := hmac.New(sha1.New, key) // #nosec G401 -- RFC 4226 HMAC-SHA1, as authenticator apps compute it.
	_, _ = mac.Write(msg[:])
	sum := mac.Sum(nil)
	at := sum[len(sum)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[at:at+4])&0x7fffffff)%1000000)
}

// TOTP returns the current code for a seed; tests and the lab use it.
func TOTP(seed string, now time.Time) string {
	key, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(seed)
	return hotp(key, uint64(now.Unix()/30)) // #nosec G115 -- time after 1970
}

// totpKey checks that code is six digits and returns the seed's key.
func totpKey(seed, code string) ([]byte, bool) {
	if len(code) != 6 {
		return nil, false
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return nil, false
		}
	}
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(seed)
	if err != nil || len(key) != 20 {
		return nil, false
	}
	return key, true
}

// totpCounter checks a six-digit code against the previous, current and next
// 30-second step, and returns the greatest matching step after last.
func totpCounter(seed, code string, now time.Time, last int64) (int64, bool) {
	key, ok := totpKey(seed, code)
	if !ok {
		return 0, false
	}
	defer clear(key)
	cur := now.Unix() / 30
	matched := int64(-1)
	for _, c := range []int64{cur - 1, cur, cur + 1} {
		if c > last && subtle.ConstantTimeCompare([]byte(hotp(key, uint64(c))), []byte(code)) == 1 { // #nosec G115 -- c > last >= -1
			matched = max(matched, c)
		}
	}
	return matched, matched >= 0
}

// clockSteps is how far, in 30-second steps, a code is looked for when it is
// not the code of now: ten minutes either way.
const clockSteps = 20

// totpOff returns how many steps from now's a code is the seed's, looking
// up to clockSteps away beyond the three steps totpCounter takes.
func totpOff(seed, code string, now time.Time) (int64, bool) {
	key, ok := totpKey(seed, code)
	if !ok {
		return 0, false
	}
	defer clear(key)
	cur := now.Unix() / 30
	for d := int64(2); d <= clockSteps; d++ {
		for _, c := range []int64{cur - d, cur + d} {
			if c >= 0 && subtle.ConstantTimeCompare([]byte(hotp(key, uint64(c))), []byte(code)) == 1 { // #nosec G115 -- c >= 0
				return c - cur, true
			}
		}
	}
	return 0, false
}

// CheckSetupCode reports whether code is the current setup code.
func (s *Store) CheckSetupCode(code string) bool {
	ok := false
	_ = s.db.View(func(tx *bolt.Tx) error {
		sc, err := get[SetupCode](tx, bucketMeta, "setup")
		if err != nil {
			return nil
		}
		h := sha256.Sum256([]byte(code))
		ok = sc.Expires > s.now().Unix() && subtle.ConstantTimeCompare(h[:], sc.Hash[:]) == 1
		return nil
	})
	return ok
}

// Setup is everything the first admin enters.
type Setup struct {
	Code, OrgName, Domain, Server, Username, Password, Seed, TOTP string
}

// FinishSetup creates the organization and the first admin in one
// transaction, after checking the setup code and the first authenticator code,
// and spends the setup code. It returns the admin's ten recovery codes, or
// ErrNotFound when the setup code is spent, expired or replaced and
// ErrRefused when the password or the authenticator code is not accepted.
func (s *Store) FinishSetup(in Setup) ([]string, error) {
	if !PasswordOK(in.Password) {
		return nil, ErrRefused
	}
	now := s.now()
	counter, ok := totpCounter(in.Seed, in.TOTP, now, -1)
	if !ok {
		return nil, ErrRefused
	}
	pub, priv, err := ed25519GenerateKey()
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	sum, err := s.passwordKey(context.Background(), in.Password, salt, true)
	if err != nil {
		return nil, err
	}
	codes, hashes := s.newRecovery(in.Username)
	a := Admin{Username: in.Username, Salt: salt, Sum: sum, Seed: s.seal("admin/"+in.Username, []byte(in.Seed)), LastCounter: counter, Recovery: hashes, Created: now.Unix()}
	o := Org{Name: in.OrgName, Domain: in.Domain, Server: in.Server, Pub: pub, Priv: s.seal("org", priv.Seed()), Created: now.Unix()}
	err = s.db.Update(func(tx *bolt.Tx) error {
		if k, _ := tx.Bucket(bucketAdmins).Cursor().First(); k != nil {
			return ErrNotFound
		}
		sc, err := get[SetupCode](tx, bucketMeta, "setup")
		h := sha256.Sum256([]byte(in.Code))
		if err != nil || sc.Expires <= now.Unix() || subtle.ConstantTimeCompare(h[:], sc.Hash[:]) != 1 {
			return ErrNotFound
		}
		if err := tx.Bucket(bucketMeta).Delete([]byte("setup")); err != nil {
			return err
		}
		if tx.Bucket(bucketMeta).Get([]byte("org")) == nil {
			if err := put(tx, bucketMeta, "org", o); err != nil {
				return err
			}
		}
		return put(tx, bucketAdmins, a.Username, a)
	})
	if err != nil {
		return nil, err
	}
	// The code is spent; if this fails, the next start removes the file.
	_ = os.Remove(s.SetupCodePath())
	return codes, nil
}

// recoveryDigest keys recovery code verifiers with a key derived from the
// instance key, so they cannot be checked offline from the database alone.
func (s *Store) recoveryDigest(owner, code string) [32]byte {
	h := hmac.New(sha256.New, s.macKey)
	_, _ = h.Write([]byte("mohur/recovery/v1/" + owner + "/" + code))
	var d [32]byte
	copy(d[:], h.Sum(nil))
	return d
}

func (s *Store) newRecovery(owner string) ([]string, [][32]byte) {
	codes := make([]string, 10)
	hashes := make([][32]byte, 10)
	for i := range codes {
		codes[i] = RandomCode(10)
		hashes[i] = s.recoveryDigest(owner, codes[i])
	}
	return codes, hashes
}

// Each refusal of a code is also ErrRefused, for callers that need not know
// why.
var (
	// ErrWrongCode means the password was right and the code was not. The
	// admin is told no more than for a wrong password.
	ErrWrongCode = fmt.Errorf("%w: wrong code", ErrRefused)
	// ErrCodeUsed means the code was right but has signed in already.
	ErrCodeUsed = fmt.Errorf("%w: the code was used already", ErrRefused)
)

// CodeWaitError means codes are refused until Until, after wrong ones in a
// row that came with the right password.
type CodeWaitError struct{ Until time.Time }

func (e *CodeWaitError) Error() string {
	return "codes are refused until " + e.Until.UTC().Format(time.RFC3339)
}

func (e *CodeWaitError) Unwrap() error { return ErrRefused }

// ClockOffError means the code is the authenticator's for a time Off from
// the server's clock: one of the two clocks is wrong (C125).
type ClockOffError struct{ Off time.Duration }

func (e *ClockOffError) Error() string {
	return "the code is " + e.Off.String() + " from the server's clock"
}

func (e *ClockOffError) Unwrap() error { return ErrRefused }

// codeWait is how long codes wait after fails wrong ones in a row: not at
// all for the first four, then a minute, twice as long each time after, up
// to an hour. Guessing six digits then takes years (S20).
func codeWait(fails int) time.Duration {
	if fails < 5 {
		return 0
	}
	return min(time.Minute<<min(fails-5, 6), time.Hour)
}

// codesWait returns how long codes still wait. A wait longer than its own
// step is cut to the step, as the clock went back since it began (C95).
func (a *Admin) codesWait(now time.Time) time.Duration {
	step := codeWait(a.CodeFails)
	left := time.Unix(a.CodeWait, 0).Sub(now)
	if left > step {
		a.CodeWait = now.Add(step).Unix()
		return step
	}
	return max(left, 0)
}

// SignedIn is what an accepted sign-in has to tell the admin.
type SignedIn struct {
	// CodeFails is how many wrong codes came with the right password since
	// the admin last signed in.
	CodeFails int
	// Recovery means a recovery code was taken, not the authenticator's: the
	// admin's phone may be lost (C114).
	Recovery bool
}

// SignIn checks an admin's name, password and authenticator or recovery
// code. The password is checked outside any transaction, in a hashing slot
// (C172). A wrong password changes nothing kept with the account, so only
// someone who knows the password can spend its code attempts (S18); after
// four wrong codes in a row with it, codes wait (codeWait). Only an answer
// to the right password says more than ErrRefused: ErrWrongCode,
// ErrCodeUsed, *CodeWaitError or *ClockOffError.
func (s *Store) SignIn(ctx context.Context, username, password, code string) (SignedIn, error) {
	return s.signIn(ctx, username, password, code, false)
}

// SignInKnown is SignIn for someone who is signed in already, or in a browser
// the admin signed in from before (BrowserName). It takes the same password
// and code, and waits behind nobody else's tries.
func (s *Store) SignInKnown(ctx context.Context, username, password, code string) (SignedIn, error) {
	return s.signIn(ctx, username, password, code, true)
}

func (s *Store) signIn(ctx context.Context, username, password, code string, known bool) (SignedIn, error) {
	var a Admin
	mustReset, found := false, false
	err := s.db.View(func(tx *bolt.Tx) error {
		// After a restore, no credential is checked until a reset, whatever
		// the name: the copy's may be ones replaced or spent since.
		admins, err := allAdmins(tx)
		if err != nil {
			return err
		}
		for _, x := range admins {
			mustReset = mustReset || x.MustReset
		}
		a, err = get[Admin](tx, bucketAdmins, username)
		found = err == nil
		return nil
	})
	if err != nil {
		return SignedIn{}, err
	}
	salt := a.Salt
	if mustReset || !found {
		// The same work as a real check, so the time taken tells no names.
		salt = make([]byte, 16)
	}
	sum, err := s.passwordKey(ctx, password, salt, known)
	if err != nil {
		return SignedIn{}, err
	}
	if mustReset {
		return SignedIn{}, ErrMustReset
	}
	if !found || subtle.ConstantTimeCompare(sum, a.Sum) != 1 {
		return SignedIn{}, ErrRefused
	}

	now := s.now()
	var out SignedIn
	var refusal error
	err = s.db.Update(func(tx *bolt.Tx) error {
		a, err := get[Admin](tx, bucketAdmins, username)
		switch {
		case err != nil || subtle.ConstantTimeCompare(sum, a.Sum) != 1:
			// Reset since the password was checked.
			refusal = ErrRefused
			return nil
		case a.MustReset:
			refusal = ErrMustReset
			return nil
		}
		if wait := a.codesWait(now); wait > 0 {
			refusal = &CodeWaitError{Until: now.Add(wait)}
			return put(tx, bucketAdmins, a.Username, a)
		}
		seed, err := s.open("admin/"+a.Username, a.Seed)
		if err != nil {
			return err
		}
		accepted := false
		if c, ok := totpCounter(string(seed), code, now, a.LastCounter); ok {
			a.LastCounter, accepted = c, true
		} else {
			d := s.recoveryDigest(a.Username, strings.ToUpper(strings.ReplaceAll(code, "-", "")))
			for i, h := range a.Recovery {
				if subtle.ConstantTimeCompare(h[:], d[:]) == 1 {
					a.Recovery = append(a.Recovery[:i], a.Recovery[i+1:]...)
					accepted, out.Recovery = true, true
					break
				}
			}
		}
		if accepted {
			out.CodeFails = a.CodeFails
			a.CodeFails, a.CodeWait = 0, 0
			return put(tx, bucketAdmins, a.Username, a)
		}
		// Every wrong code counts, the ones explained below too.
		a.CodeFails++
		_, used := totpCounter(string(seed), code, now, -1)
		off, near := totpOff(string(seed), code, now)
		switch wait := codeWait(a.CodeFails); {
		case wait > 0:
			a.CodeWait = now.Add(wait).Unix()
			refusal = &CodeWaitError{Until: now.Add(wait)}
		case used:
			refusal = ErrCodeUsed
		case near:
			refusal = &ClockOffError{Off: time.Duration(off) * 30 * time.Second}
		default:
			refusal = ErrWrongCode
		}
		return put(tx, bucketAdmins, a.Username, a)
	})
	if err != nil {
		return SignedIn{}, err
	}
	if refusal != nil {
		return SignedIn{}, refusal
	}
	return out, nil
}

// IsAdmin reports whether name is an admin's.
func (s *Store) IsAdmin(name string) bool {
	found := false
	_ = s.db.View(func(tx *bolt.Tx) error {
		found = name != "" && tx.Bucket(bucketAdmins).Get([]byte(name)) != nil
		return nil
	})
	return found
}

// RecoveryLeft returns how many recovery codes an admin has left.
func (s *Store) RecoveryLeft(username string) int {
	n := 0
	_ = s.db.View(func(tx *bolt.Tx) error {
		a, err := get[Admin](tx, bucketAdmins, username)
		if err == nil {
			n = len(a.Recovery)
		}
		return nil
	})
	return n
}
