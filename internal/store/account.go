package store

import (
	"context"
	"crypto/rand"

	bolt "go.etcd.io/bbolt"
)

// The admin's own sign-in changes, made from the Account page while signed
// in (C114). The pages make each only for a session that proved the
// password and a code in the last few minutes; these check the rest.

// SetPassword gives an admin a new password. The wrong codes counted so far
// came with the old one, so their count and any wait end with it. It returns
// ErrRefused for a password too short or too long and ErrBusy when no
// hashing slot came free.
func (s *Store) SetPassword(ctx context.Context, username, password string) error {
	if !PasswordOK(password) {
		return ErrRefused
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	sum, err := s.passwordKey(ctx, password, salt, true)
	if err != nil {
		return err
	}
	return s.changeAdmin(username, func(a *Admin) {
		a.Salt, a.Sum = salt, sum
		a.CodeFails, a.CodeWait = 0, 0
	})
}

// SetAuthenticator gives an admin a new authenticator seed, once totp shows
// that an app holds it, and new recovery codes, which it returns: a lost
// phone may have held the old ones too. It returns ErrRefused when totp is
// not the seed's code.
func (s *Store) SetAuthenticator(username, seed, totp string) ([]string, error) {
	counter, ok := totpCounter(seed, totp, s.now(), -1)
	if !ok {
		return nil, ErrRefused
	}
	codes, hashes := s.newRecovery(username)
	err := s.changeAdmin(username, func(a *Admin) {
		a.Seed = s.seal("admin/"+a.Username, []byte(seed))
		a.LastCounter, a.Recovery = counter, hashes
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

// NewRecoveryCodes replaces an admin's recovery codes and returns the new
// ones; the old ones stop working.
func (s *Store) NewRecoveryCodes(username string) ([]string, error) {
	codes, hashes := s.newRecovery(username)
	if err := s.changeAdmin(username, func(a *Admin) { a.Recovery = hashes }); err != nil {
		return nil, err
	}
	return codes, nil
}

// changeAdmin applies change to an admin's record in one transaction. It
// returns ErrNotFound for an unknown name and ErrMustReset after a restore,
// when only a reset changes sign-in.
func (s *Store) changeAdmin(username string, change func(*Admin)) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		a, err := get[Admin](tx, bucketAdmins, username)
		if err != nil {
			return err
		}
		if a.MustReset {
			return ErrMustReset
		}
		change(&a)
		return put(tx, bucketAdmins, a.Username, a)
	})
}
