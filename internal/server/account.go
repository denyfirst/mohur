package server

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// The Account page: the admin changes their own password, authenticator and
// recovery codes while signed in (C114).

// freshProof is how long proving the password and a code lets the admin
// change their own sign-in. Signing in counts, and a confirm renews it, as
// in Keybash. An admin whose sign-in took the last recovery code can still
// set up a new authenticator straight away.
const freshProof = 10 * time.Minute

// confirmMisses wrong confirms in a row end the session: someone at an
// unattended or stolen session gets this many guesses, then has to sign in.
const confirmMisses = 5

// own wraps a call of the Account page: this site only, and a live session,
// whose key it passes on.
func (s *Server) own(h func(http.ResponseWriter, *http.Request, [32]byte, adminSession)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !sameOrigin(r) {
			fail(w, http.StatusForbidden, "Refused.")
			return
		}
		key, a, ok := s.sessionKey(r)
		if !ok {
			fail(w, http.StatusUnauthorized, "Sign in again.")
			return
		}
		h(w, r, key, a)
	}
}

// fresh wraps a change to the admin's own sign-in. Without a proof in the
// last freshProof it answers 428, and the page asks for one and repeats it.
func (s *Server) fresh(h func(http.ResponseWriter, *http.Request, [32]byte, adminSession)) http.HandlerFunc {
	return s.own(func(w http.ResponseWriter, r *http.Request, key [32]byte, a adminSession) {
		if !s.allow(r, "account", 20) {
			fail(w, http.StatusForbidden, tooMany)
			return
		}
		if !s.now().Before(a.fresh) {
			fail(w, http.StatusPreconditionRequired, "Confirm it is you first.")
			return
		}
		h(w, r, key, a)
	})
}

// accountConfirm checks the admin's password and a code, from the app or a
// recovery one, the way a sign-in does: wrong codes count and wait the same.
// The session may then change its own sign-in for freshProof.
func (s *Server) accountConfirm(w http.ResponseWriter, r *http.Request, key [32]byte, a adminSession) {
	var in struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	// Counted for this session, which confirmMisses wrong ones end, so nobody
	// else at the admin's address can use its tries up (S17).
	if readJSON(r, 4<<10, &in) != nil || !s.allowFor(r, "confirm", proto.B64(key[:]), 20) {
		fail(w, http.StatusForbidden, tooMany)
		return
	}
	got, err := s.st.SignInKnown(r.Context(), a.username, in.Password, strings.TrimSpace(in.Code))
	if errors.Is(err, store.ErrBusy) {
		fail(w, http.StatusServiceUnavailable, "The server is busy with other sign-ins. Try again in a minute.")
		return
	}
	if err != nil && !errors.Is(err, store.ErrRefused) && !errors.Is(err, store.ErrMustReset) {
		s.log.Warn("admin confirm could not be checked", "admin", a.username, "from", sourceHost(r), "err", err)
		fail(w, http.StatusServiceUnavailable, notChecked)
		return
	}
	if err != nil {
		var wait *store.CodeWaitError
		var off *store.ClockOffError
		why, msg, status := "a wrong password", "That password is not right.", http.StatusForbidden
		switch {
		case errors.As(err, &wait):
			why, msg, status = "codes wait after wrong ones with the right password", "Too many wrong codes in a row came with your password, so codes are refused for "+minutesMore(wait.Until.Sub(s.now()))+".", http.StatusTooManyRequests
		case errors.As(err, &off):
			why, msg = "a code for another time: a clock is off", clockOffWords(off.Off)
		case errors.Is(err, store.ErrCodeUsed):
			why, msg = "a code that was used already", "That code was used already. Wait for the next one, then enter it."
		case errors.Is(err, store.ErrWrongCode):
			why, msg = "a wrong code with the right password", "That code was not accepted."
		case errors.Is(err, store.ErrMustReset):
			why, msg = "put back from a copy; a reset comes first", "This server was put back from a copy. Sign out, then sign in with a reset code: whoever runs the server makes one with sudo mohurd reset-admin."
		}
		s.log.Warn("admin confirm refused", "admin", a.username, "from", sourceHost(r), "why", why)
		if s.missConfirm(key) {
			s.log.Warn("admin session ended after wrong confirms", "admin", a.username, "from", sourceHost(r))
			http.SetCookie(w, &http.Cookie{Name: adminCookie, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
			fail(w, http.StatusUnauthorized, fmt.Sprintf("%d wrong tries in a row ended this session. Sign in again.", confirmMisses))
			return
		}
		fail(w, status, msg)
		return
	}
	s.mu.Lock()
	cur, ok := s.admins[key]
	if ok {
		cur.fresh, cur.misses = s.now().Add(freshProof), 0
		// Wrong codes that came with the password since the last accepted
		// one, here or at the sign-in page, join the alert.
		cur.codeFails += got.CodeFails
		cur.recovery = cur.recovery || got.Recovery
		s.admins[key] = cur
	}
	s.mu.Unlock()
	if !ok {
		fail(w, http.StatusUnauthorized, "Sign in again.")
		return
	}
	s.log.Info("admin confirmed it is them", "admin", a.username, "from", sourceHost(r), "wrongCodes", got.CodeFails, "recoveryCode", got.Recovery)
	writeJSON(w, http.StatusOK, map[string]any{})
}

// missConfirm counts a wrong confirm and ends the session at confirmMisses,
// reporting whether it did.
func (s *Server) missConfirm(key [32]byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.admins[key]
	if !ok {
		return false
	}
	if a.misses++; a.misses >= confirmMisses {
		delete(s.admins, key)
		return true
	}
	s.admins[key] = a
	return false
}

// minutesMore says how long a wait still is, in whole minutes.
func minutesMore(left time.Duration) string {
	n := max(int((left+time.Minute-1)/time.Minute), 1)
	if n == 1 {
		return "1 more minute"
	}
	return fmt.Sprintf("%d more minutes", n)
}

// endOtherSessions signs the admin out everywhere but the session under
// keep, which tidy then updates, and returns how many ended.
func (s *Server) endOtherSessions(user string, keep [32]byte, tidy func(*adminSession)) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for h, a := range s.admins {
		if a.username == user && h != keep {
			delete(s.admins, h)
			n++
		}
	}
	if a, ok := s.admins[keep]; ok && tidy != nil {
		tidy(&a)
		s.admins[keep] = a
	}
	return n
}

// accountPassword sets a new password. Whoever made wrong codes come with
// the old one can no longer, so the alert about them ends.
func (s *Server) accountPassword(w http.ResponseWriter, r *http.Request, key [32]byte, a adminSession) {
	var in struct {
		Password string `json:"password"`
	}
	if readJSON(r, 4<<10, &in) != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	if !store.PasswordOK(in.Password) {
		fail(w, http.StatusBadRequest, "Use a password of at least 15 characters.")
		return
	}
	switch err := s.st.SetPassword(r.Context(), a.username, in.Password); {
	case errors.Is(err, store.ErrBusy):
		fail(w, http.StatusServiceUnavailable, "The server is busy with other sign-ins. Try again in a minute.")
		return
	case err != nil:
		s.log.Warn("the new password could not be saved", "admin", a.username, "err", err)
		fail(w, http.StatusInternalServerError, "The password could not be saved. Try again.")
		return
	}
	n := s.endOtherSessions(a.username, key, func(x *adminSession) { x.codeFails = 0 })
	// The mark this browser had ended with the old password.
	s.markBrowser(w, a.username)
	s.log.Info("admin changed the password", "admin", a.username, "from", sourceHost(r), "otherSessionsEnded", n)
	writeJSON(w, http.StatusOK, map[string]any{"ended": n})
}

// accountSlot keys the new authenticator seed a session was offered, apart
// from setup's and a reset's.
func accountSlot(key [32]byte) [32]byte {
	return sha256.Sum256(append([]byte("account/"), key[:]...))
}

// accountAuthenticator offers a new authenticator seed. Nothing changes
// until accountAuthenticatorFinish has a code from it.
func (s *Server) accountAuthenticator(w http.ResponseWriter, r *http.Request, key [32]byte, _ adminSession) {
	if readJSON(r, 1<<10, &struct{}{}) != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	name := r.Host
	if o, _, ok := s.org(); ok {
		name = o.Server
	}
	seed := store.NewSeed()
	s.keepSeed(accountSlot(key), seed)
	writeJSON(w, http.StatusOK, map[string]any{"seed": seed, "qr": qrRows(store.SeedURI(strings.ToLower(name), seed))})
}

// accountAuthenticatorFinish takes the new seed once its code shows an app
// holds it, with new recovery codes, and ends the admin's other sessions:
// whoever has the lost phone may have signed in with it.
func (s *Server) accountAuthenticatorFinish(w http.ResponseWriter, r *http.Request, key [32]byte, a adminSession) {
	var in struct {
		TOTP string `json:"totp"`
	}
	if readJSON(r, 1<<10, &in) != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	slot := accountSlot(key)
	seed := s.seedFor(slot)
	if seed == "" {
		failAgain(w, "An hour passed since that key was shown, so it no longer works. The key shown now is new: add it to your authenticator app in place of the one before.")
		return
	}
	codes, err := s.st.SetAuthenticator(a.username, seed, strings.TrimSpace(in.TOTP))
	switch {
	case errors.Is(err, store.ErrRefused):
		fail(w, http.StatusForbidden, "The code from the new entry was not accepted. Wait for a new code and try again.")
		return
	case err != nil:
		s.log.Warn("the new authenticator could not be saved", "admin", a.username, "err", err)
		fail(w, http.StatusInternalServerError, "The new authenticator could not be saved. Try again.")
		return
	}
	s.mu.Lock()
	delete(s.setupSeed, slot)
	s.mu.Unlock()
	n := s.endOtherSessions(a.username, key, func(x *adminSession) { x.recovery = false })
	s.log.Info("admin set up a new authenticator and recovery codes", "admin", a.username, "from", sourceHost(r), "otherSessionsEnded", n)
	writeJSON(w, http.StatusOK, map[string]any{"recovery": codes, "ended": n})
}

// accountRecovery makes new recovery codes; the old ones stop working.
func (s *Server) accountRecovery(w http.ResponseWriter, r *http.Request, key [32]byte, a adminSession) {
	if readJSON(r, 1<<10, &struct{}{}) != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	codes, err := s.st.NewRecoveryCodes(a.username)
	if err != nil {
		s.log.Warn("new recovery codes could not be saved", "admin", a.username, "err", err)
		fail(w, http.StatusInternalServerError, "The new codes could not be saved. Try again.")
		return
	}
	n := s.endOtherSessions(a.username, key, nil)
	s.log.Info("admin made new recovery codes", "admin", a.username, "from", sourceHost(r), "otherSessionsEnded", n)
	writeJSON(w, http.StatusOK, map[string]any{"recovery": codes, "ended": n})
}
