package store

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/denyfirst/mohur/internal/proto"
)

// KnownLifetime is how long a browser counts as known after the admin last
// signed in from it.
const KnownLifetime = 180 * 24 * time.Hour

// KnownBrowser returns a token that marks the browser an admin just signed in
// from, or "" when there is no such admin. It signs no one in and tells
// nothing: what it does is that the tries of others, at the same address or
// anywhere, do not use up those of this browser (S17, F11). It is 16 random
// bytes, when it ends, and an HMAC over both with the name and the password's
// verifier, so a new password ends every token made before.
func (s *Store) KnownBrowser(username string) string {
	sum, ok := s.passwordSum(username)
	if !ok {
		return ""
	}
	b := make([]byte, 24, 24+sha256.Size)
	if _, err := rand.Read(b[:16]); err != nil {
		panic("mohur: random source failed")
	}
	binary.BigEndian.PutUint64(b[16:], uint64(s.now().Add(KnownLifetime).Unix())) // #nosec G115 -- a Unix time, read back the same way
	return proto.B64(append(b, s.knownMAC(b, username, sum)...))
}

// BrowserName returns the random part of a token, as text, when it marks a
// browser that username, an admin, signed in from in the last KnownLifetime
// with the password that holds now. For anything else it returns "".
func (s *Store) BrowserName(username, token string) string {
	b, err := proto.UnB64(token)
	if err != nil || len(b) != 24+sha256.Size {
		return ""
	}
	sum, ok := s.passwordSum(username)
	if !ok || subtle.ConstantTimeCompare(b[24:], s.knownMAC(b[:24], username, sum)) != 1 ||
		s.now().Unix() > int64(binary.BigEndian.Uint64(b[16:])) { // #nosec G115 -- written by KnownBrowser
		return ""
	}
	return proto.B64(b[:16])
}

func (s *Store) knownMAC(head []byte, username string, sum []byte) []byte {
	m := hmac.New(sha256.New, s.knownKey)
	m.Write(head)
	m.Write(sum) // 32 bytes, so the name after it begins at one place only
	m.Write([]byte(username))
	return m.Sum(nil)
}

// passwordSum returns the verifier of an admin's password.
func (s *Store) passwordSum(username string) ([]byte, bool) {
	var a Admin
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		a, err = get[Admin](tx, bucketAdmins, username)
		return err
	})
	return a.Sum, err == nil && len(a.Sum) == sha256.Size
}
