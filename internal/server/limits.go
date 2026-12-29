package server

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
)

// limitWindows is how many per-source windows the limit table holds. A new
// source past it is refused, never let through unlimited (S19, C140).
var limitWindows = 1 << 16

// appSignInPerMinute is the app sign-in budget of one source. Offices sign
// in from one address, so it is large enough that nobody there can lock the
// others out by asking (S17). Each try costs an HMAC, a record read and one
// signature check.
const appSignInPerMinute = 600

type window struct {
	start time.Time
	n     int
}

type windowStart struct {
	key   string
	start time.Time
}

// limiter is the per-source limits: windows of a minute, kept in the order
// they started, so ended ones leave from the front at every call and none
// waits for the ten-minute sweep.
type limiter struct {
	// span is how long a window lasts: a minute when it is zero.
	span time.Duration
	// fullLog is what the log says when the table is full, when it is not
	// the per-source limits.
	fullLog string
	windows map[string]*window
	order   []windowStart
	head    int
	// full is when a full table was last logged.
	full time.Time
}

// length is how long a window lasts.
func (l *limiter) length() time.Duration {
	if l.span == 0 {
		return time.Minute
	}
	return l.span
}

// drop lets the windows that ended go.
func (l *limiter) drop(now time.Time) {
	for l.head < len(l.order) {
		e := l.order[l.head]
		if now.Sub(e.start) < l.length() {
			break
		}
		if w := l.windows[e.key]; w != nil && w.start.Equal(e.start) {
			delete(l.windows, e.key)
		}
		l.order[l.head] = windowStart{}
		l.head++
	}
	if l.head > 1024 && l.head*2 > len(l.order) {
		l.order = append([]windowStart(nil), l.order[l.head:]...)
		l.head = 0
	}
}

// take counts one request against key's window and reports whether it is
// within perWindow. When the table is full, a source that has no window is
// refused.
func (l *limiter) take(key string, now time.Time, perWindow int, log *slog.Logger) bool {
	l.drop(now)
	w := l.windows[key]
	switch {
	case w == nil:
		if len(l.windows) >= limitWindows {
			if now.Sub(l.full) >= time.Minute {
				l.full = now
				msg := l.fullLog
				if msg == "" {
					msg = "the per-source limit table is full: new sources are refused until windows end"
				}
				log.Warn(msg, "windows", len(l.windows))
			}
			return false
		}
		w = &window{start: now}
		l.windows[key] = w
		l.order = append(l.order, windowStart{key, now})
	case now.Sub(w.start) >= l.length():
		// Ended, but behind a window that started later (the clock went
		// back), so drop did not reach it.
		w.start, w.n = now, 0
		l.order = append(l.order, windowStart{key, now})
	}
	w.n++
	return w.n <= perWindow
}

// sourceHost is the address a request came from, as the log names it.
func sourceHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// limitSource is who a per-source limit counts: the address for IPv4, and
// the /64 for IPv6, which one host can fill with addresses (S19).
func limitSource(r *http.Request) string {
	return sourceKey(sourceHost(r))
}

// lookupSource is who a stranger's lookup counts for: the address for IPv4,
// and the /48 for IPv6, the most one customer is commonly given. It is wider
// than limitSource, as only a few places are shared by everyone.
func lookupSource(r *http.Request) string {
	return networkOf(sourceHost(r), 48)
}

// sourceKey is limitSource for an address as text.
func sourceKey(host string) string { return networkOf(host, 64) }

// networkOf is the address host for IPv4, and its network of bits for IPv6.
func networkOf(host string, bits int) string {
	a, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	a = a.Unmap().WithZone("")
	if a.Is4() {
		return a.String()
	}
	p, err := a.Prefix(bits)
	if err != nil {
		return host
	}
	return p.String()
}

// allow is a small per-source limit for unauthenticated requests.
func (s *Server) allow(r *http.Request, bucket string, perMinute int) bool {
	key := bucket + "|" + limitSource(r)
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.limits.take(key, now, perMinute, s.log)
}

// challengeLife is how long an app sign-in challenge may be answered.
const challengeLife = time.Minute

// challenge makes an app sign-in challenge that keeps nothing here: its
// expiry, random bytes, and an HMAC over them, the person and the device
// with a key made at start (S48, C140).
func (s *Server) challenge(user string, device uint32, expires int64) string {
	b := make([]byte, 16, 32)
	binary.BigEndian.PutUint64(b, uint64(expires)) // #nosec G115 -- a Unix time, read back the same way
	if _, err := rand.Read(b[8:]); err != nil {
		panic("mohur: random source failed")
	}
	return proto.B64(append(b, s.challengeMAC(b, user, device)...))
}

func (s *Server) challengeMAC(head []byte, user string, device uint32) []byte {
	m := hmac.New(sha256.New, s.challengeKey[:])
	m.Write([]byte("mohur app sign-in\x00"))
	m.Write(head)
	m.Write([]byte(user + "\x00" + strconv.FormatUint(uint64(device), 10)))
	return m.Sum(nil)[:16]
}

// challenged reports whether nonce is a challenge this server made for user
// and device, still within its minute.
func (s *Server) challenged(nonce, user string, device uint32) bool {
	b, err := proto.UnB64(nonce)
	if err != nil || len(b) != 32 {
		return false
	}
	if subtle.ConstantTimeCompare(b[16:], s.challengeMAC(b[:16], user, device)) != 1 {
		return false
	}
	return s.now().Unix() <= int64(binary.BigEndian.Uint64(b)) // #nosec G115 -- written by challenge
}

// signedIn takes a challenge that signed in: each signs in once. Those taken
// are kept this minute and the next, longer than any challenge lasts, so the
// set holds only real sign-ins.
func (s *Server) signedIn(nonce string) bool {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	switch since := now.Sub(s.signedSince); {
	case since >= 2*time.Minute:
		s.signedBefore, s.signedNow = map[string]bool{}, map[string]bool{}
		s.signedSince = now
	case since >= time.Minute:
		s.signedBefore, s.signedNow = s.signedNow, map[string]bool{}
		s.signedSince = now
	case since < 0:
		// The clock went back: both stay, longer than they need to.
		s.signedSince = now
	}
	if s.signedNow[nonce] || s.signedBefore[nonce] {
		return false
	}
	s.signedNow[nonce] = true
	return true
}

// nobodysKey is a key whose private half was thrown away. A sign-in for a
// device the server does not know is checked against it, so it takes as
// long as one for a device it knows (S13).
var nobodysKey = func() string {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic("mohur: random source failed")
	}
	return proto.B64(pub)
}()

// sessionSigned reports whether sig answers the sign-in challenge with key.
func sessionSigned(key, domain, address string, device uint32, nonce, sig string) bool {
	auth, err := proto.PublicKey(key)
	return err == nil && proto.Verify(auth, sig, proto.ContextSession, domain, address, strconv.FormatUint(uint64(device), 10), nonce)
}
