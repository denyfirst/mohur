package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
)

// A per-source limit counts an IPv4 address, or an IPv6 /64, which one host
// can fill with addresses (S19).
func TestALimitCountsAnAddressOrASlash64(t *testing.T) {
	for _, c := range []struct{ remote, want string }{
		{"203.0.113.5:443", "203.0.113.5"},
		{"[2001:db8:1:2:3:4:5:6]:443", "2001:db8:1:2::/64"},
		{"[2001:db8:1:2:ffff::9]:1", "2001:db8:1:2::/64"},
		{"[::ffff:203.0.113.5]:1", "203.0.113.5"},
		{"[fe80::1%eth0]:1", "fe80::/64"},
		{"not an address", "not an address"},
	} {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = c.remote
		if got := limitSource(r); got != c.want {
			t.Errorf("%s: %q, want %q", c.remote, got, c.want)
		}
	}
	// A stranger's lookup counts a /48, as only a few places are shared by
	// everyone (F23).
	for _, c := range []struct{ remote, want string }{
		{"203.0.113.5:443", "203.0.113.5"},
		{"[2001:db8:1:2:3:4:5:6]:443", "2001:db8:1::/48"},
		{"[2001:db8:1:ffff::9]:1", "2001:db8:1::/48"},
		{"[2001:db8:2::9]:1", "2001:db8:2::/48"},
		{"[::ffff:203.0.113.5]:1", "203.0.113.5"},
		{"not an address", "not an address"},
	} {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = c.remote
		if got := lookupSource(r); got != c.want {
			t.Errorf("a lookup from %s: %q, want %q", c.remote, got, c.want)
		}
	}
	s := New(nil, nil, slog.New(slog.DiscardHandler))
	from := func(remote string) bool {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = remote
		return s.allow(r, "test", 3)
	}
	for i := range 3 {
		if !from(fmt.Sprintf("[2001:db8:1:2::%x]:443", i+1)) {
			t.Fatalf("try %d from the /64 was refused", i+1)
		}
	}
	if from("[2001:db8:1:2::ffff]:443") {
		t.Fatal("a fourth address in the same /64 had a budget of its own")
	}
	if !from("[2001:db8:1:3::1]:443") || !from("203.0.113.5:1") || !from("203.0.113.6:1") {
		t.Fatal("another /64 or another IPv4 address shared the budget")
	}
}

// The limit table has a bound: past it a new source is refused, never let
// through unlimited, and the log says so once a minute. Windows that ended
// leave at the next call, without waiting for the sweep (S19, C140).
func TestTheLimitTableHasABound(t *testing.T) {
	was := limitWindows
	limitWindows = 3
	t.Cleanup(func() { limitWindows = was })
	logs := &logBuffer{}
	s := New(nil, nil, slog.New(slog.NewTextHandler(logs, nil)))
	clock := &testClock{t: time.Now()}
	s.SetClock(clock.Now)
	from := func(remote string) bool {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = remote + ":1"
		return s.allow(r, "test", 5)
	}
	for _, a := range []string{"203.0.113.1", "203.0.113.2", "203.0.113.3"} {
		if !from(a) {
			t.Fatalf("%s was refused", a)
		}
	}
	clock.Add(10 * time.Second)
	if from("203.0.113.4") || from("203.0.113.5") {
		t.Fatal("a new source got a window past the bound")
	}
	if !from("203.0.113.1") {
		t.Fatal("a source with a window was refused while the table was full")
	}
	if n := strings.Count(logs.String(), "the per-source limit table is full"); n != 1 {
		t.Fatalf("the log said the table was full %d times:\n%s", n, logs)
	}
	// The first three windows end a minute after they started; the next
	// call lets them go.
	clock.Add(51 * time.Second)
	if !from("203.0.113.4") {
		t.Fatal("a new source was refused after the windows ended")
	}
	s.mu.Lock()
	n, queued := len(s.limits.windows), len(s.limits.order)-s.limits.head
	s.mu.Unlock()
	if n != 1 || queued != 1 {
		t.Fatalf("%d windows and %d queued after the others ended", n, queued)
	}
	// Full again a minute later: said again.
	from("203.0.113.5")
	from("203.0.113.6")
	clock.Add(time.Minute - time.Second)
	from("203.0.113.7")
	if n := strings.Count(logs.String(), "the per-source limit table is full"); n != 2 {
		t.Fatalf("the log said the table was full %d times:\n%s", n, logs)
	}
	// The sweep lets ended windows go when no request comes.
	clock.Add(2 * time.Minute)
	s.expireSessions()
	s.mu.Lock()
	n = len(s.limits.windows)
	s.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d windows after the sweep", n)
	}
}

// A window that ended behind one that started later, as when the clock went
// back, starts again instead of counting on.
func TestAWindowStartsAgainBehindALaterOne(t *testing.T) {
	s := New(nil, nil, slog.New(slog.DiscardHandler))
	clock := &testClock{t: time.Now()}
	s.SetClock(clock.Now)
	from := func(remote string) bool {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = remote + ":1"
		return s.allow(r, "test", 1)
	}
	start := clock.Now()
	clock.Add(10 * time.Minute)
	from("203.0.113.2")
	clock.Set(start)
	from("203.0.113.1")
	clock.Set(start.Add(time.Minute))
	if !from("203.0.113.1") {
		t.Fatal("a window that ended counted on")
	}
	if from("203.0.113.1") {
		t.Fatal("the window that started again let a second try through")
	}
}

// An app sign-in challenge keeps nothing on the server, and only answers
// the device it was made for, within its minute, once (S48, C140).
func TestAnAppSignInChallengeKeepsNothing(t *testing.T) {
	alpha, clock := accountLab(t)
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	rauf := alpha.join(alpha.invite("rauf", "Rauf"), 200)
	challenge := func(d *device) string {
		var ch struct {
			Nonce string `json:"nonce"`
		}
		d.call("POST", "/api/v1/session/challenge", map[string]any{"address": d.address, "device": d.id}, &ch, 200)
		return ch.Nonce
	}
	session := func(d *device, nonce string) int {
		sig := proto.Sign(d.auth, proto.ContextSession, d.org.domain, d.address, strconv.Itoa(int(d.id)), nonce)
		code, _ := d.answer("POST", "/api/v1/session", map[string]any{"address": d.address, "device": d.id, "nonce": nonce, "sig": sig})
		return code
	}
	alpha.srv.mu.Lock()
	before := len(alpha.srv.signedNow) + len(alpha.srv.signedBefore)
	alpha.srv.mu.Unlock()
	for range 50 {
		challenge(aylin)
	}
	alpha.srv.mu.Lock()
	after := len(alpha.srv.signedNow) + len(alpha.srv.signedBefore)
	alpha.srv.mu.Unlock()
	if after != before {
		t.Fatalf("50 challenges kept %d entries", after-before)
	}

	if one, two := challenge(aylin), challenge(aylin); one == two {
		t.Fatal("two challenges in the same second were the same")
	}
	n := challenge(aylin)
	if session(rauf, n) != 401 {
		t.Fatal("aylin's challenge signed rauf in")
	}
	other := *aylin
	other.id = 2
	if code, _ := other.answer("POST", "/api/v1/session", map[string]any{"address": aylin.address, "device": 2, "nonce": n,
		"sig": proto.Sign(aylin.auth, proto.ContextSession, alpha.domain, aylin.address, "2", n)}); code != 401 {
		t.Fatal("a challenge for device 1 answered for device 2")
	}
	if !alpha.srv.challenged(n, "aylin", aylin.id) || alpha.srv.challenged(n, "aylin", aylin.id+1) || alpha.srv.challenged(n, "rauf", aylin.id) {
		t.Fatal("a challenge does not name exactly its person and device")
	}
	b, _ := proto.UnB64(n)
	b[20] ^= 1
	if session(aylin, proto.B64(b)) != 401 {
		t.Fatal("an altered challenge signed in")
	}
	b[20] ^= 1
	b[0] ^= 1
	if session(aylin, proto.B64(b)) != 401 {
		t.Fatal("a challenge with another expiry signed in")
	}
	for _, bad := range []string{"", "short", n + "A", strings.Repeat("A", 43)} {
		if session(aylin, bad) != 401 {
			t.Fatalf("challenge %q signed in", bad)
		}
	}
	// Once, and within its minute.
	if session(aylin, n) != 200 {
		t.Fatal("the challenge did not sign aylin in")
	}
	if session(aylin, n) != 401 {
		t.Fatal("a challenge signed in twice")
	}
	clock.Add(90 * time.Second)
	if session(aylin, n) != 401 {
		t.Fatal("a challenge signed in twice a minute later")
	}
	late := challenge(aylin)
	clock.Add(challengeLife + time.Second)
	if session(aylin, late) != 401 {
		t.Fatal("a challenge signed in after its minute")
	}
	// The used ones go once their minute is long past.
	clock.Add(3 * time.Minute)
	if session(aylin, challenge(aylin)) != 200 {
		t.Fatal("a fresh challenge did not sign in")
	}
	alpha.srv.mu.Lock()
	kept := len(alpha.srv.signedNow) + len(alpha.srv.signedBefore)
	alpha.srv.mu.Unlock()
	if kept != 1 {
		t.Fatalf("%d sign-ins kept, want only the last", kept)
	}
	// One that signed in stays used when the minute turns, while it lasts.
	clock.Add(50 * time.Second)
	turn := challenge(aylin)
	if session(aylin, turn) != 200 {
		t.Fatal("a fresh challenge did not sign in")
	}
	clock.Add(11 * time.Second)
	if session(aylin, turn) != 401 {
		t.Fatal("a challenge signed in again once the minute turned")
	}
	// A challenge made with another key, as before a restart, signs nothing
	// in.
	foreign := New(nil, nil, slog.New(slog.DiscardHandler)).challenge("aylin", aylin.id, clock.Now().Add(challengeLife).Unix())
	if session(aylin, foreign) != 401 {
		t.Fatal("a challenge made with another key signed in")
	}
}

// Many failed app sign-ins from one address leave the real ones from the
// same address working: an office signs in from one address (S17).
func TestAnOfficeAddressIsNotLockedOutOfAppSignIn(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	stranger := *aylin
	stranger.address = "nobody@alpha.e2e.test"
	stranger.token = ""
	for range 100 {
		if code, _ := sessionAnswer(t, &stranger); code != 401 {
			t.Fatalf("a stranger's sign-in answered %d", code)
		}
	}
	aylin.token = ""
	aylin.signIn(200)
	// The budget still ends.
	for range appSignInPerMinute {
		code, _ := stranger.answer("POST", "/api/v1/session/challenge", map[string]any{"address": stranger.address, "device": 1})
		if code == 400 {
			return
		}
	}
	t.Fatal("app sign-in has no budget per source")
}

// Every app sign-in that proves no key hears the same, whether the person,
// the device or the key is unknown, or the device was taken: nobody learns
// who has Mohur, or with how many devices (S13). A taken device still hears
// that it was taken, once it signs with the key it had.
func TestEverySignInThatProvesNoKeyHearsTheSame(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	rauf := alpha.join(alpha.invite("rauf", "Rauf"), 200)
	leyla := alpha.join(alpha.invite("leyla", "Leyla"), 200)
	alpha.adminCall("people/reset", map[string]any{"username": "rauf"}, nil, 200)
	alpha.adminCall("people/remove", map[string]any{"username": "leyla", "erase": false}, nil, 200)

	stranger := func(d *device) *device {
		c := *d
		_, c.auth, _ = ed25519.GenerateKey(rand.Reader)
		c.token = ""
		return &c
	}
	nobody := stranger(aylin)
	nobody.address = "murad@alpha.e2e.test"
	number := stranger(aylin)
	number.id = 9
	cases := map[string]*device{
		"a person never here":                       nobody,
		"a device number never given":               number,
		"a known device with another key":           stranger(aylin),
		"a device taken, with another key":          stranger(rauf),
		"a device of someone who left, another key": stranger(leyla),
	}
	var first map[string]any
	for name, d := range cases {
		status, out := sessionAnswer(t, d)
		if status != 401 || out["code"] != "unknown" {
			t.Fatalf("%s: %d %v", name, status, out)
		}
		if first == nil {
			first = out
		} else if !reflect.DeepEqual(out, first) {
			t.Fatalf("%s heard %v, another heard %v", name, out, first)
		}
	}
	// With the key they had, the taken ones hear it.
	if status, out := sessionAnswer(t, rauf); status != 410 || out["erase"] != true {
		t.Fatalf("a taken device with its key: %d %v", status, out)
	}
	if status, out := sessionAnswer(t, leyla); status != 410 || !strings.Contains(out["error"].(string), "removed you") {
		t.Fatalf("a device of someone who left, with its key: %d %v", status, out)
	}
	if status, _ := sessionAnswer(t, aylin); status != 200 {
		t.Fatalf("a known device with its key: %d", status)
	}
}
