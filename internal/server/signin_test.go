package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/store"
)

// codeNowhere returns six digits the seed shows at no step within ten
// minutes and a half of now.
func codeNowhere(seed string, now time.Time) string {
	near := map[string]bool{}
	for d := -21; d <= 21; d++ {
		near[store.TOTP(seed, now.Add(time.Duration(d)*30*time.Second))] = true
	}
	for _, c := range []string{"000000", "111111", "222222", "333333", "444444"} {
		if !near[c] {
			return c
		}
	}
	return "555555"
}

// Sign-in answers say what the admin can do about them, only to someone
// with the right password, and every sign-in goes into the log with where
// it came from, without names that are not an admin's (S18, S20, C125).
func TestSignInSaysWhatHappenedAndLogsIt(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	clock := &testClock{t: time.Now()}
	alpha.srv.SetClock(clock.Now)
	alpha.st.SetClock(clock.Now)
	now := clock.Add(time.Minute)
	away := alpha.browser()
	const password = "correct horse battery staple"
	signIn := func(b *org, password, code string, want int) string {
		t.Helper()
		var f failAnswer
		b.adminCall("signin", map[string]any{"username": "admin", "password": password, "code": code}, &f, want)
		return f.Error
	}

	for range 6 {
		if got := signIn(away, "not the admin password at all", store.TOTP(alpha.seed, now), 401); got != notAccepted {
			t.Fatalf("a wrong password: %q", got)
		}
	}
	var f failAnswer
	away.adminCall("signin", map[string]any{"username": "a-secret-typed-as-a-name", "password": password, "code": "123456"}, &f, 401)
	if f.Error != notAccepted {
		t.Fatalf("an unknown name: %q", f.Error)
	}
	if got := signIn(away, password, store.TOTP(alpha.seed, now.Add(3*time.Minute)), 401); !strings.Contains(got, "about 3 minutes from now by this server's clock") || !strings.Contains(got, "timedatectl") {
		t.Fatalf("a code for later: %q", got)
	}
	bad := codeNowhere(alpha.seed, now)
	for range 3 {
		if got := signIn(away, password, bad, 401); got != notAccepted {
			t.Fatalf("a wrong code: %q", got)
		}
	}
	if got := signIn(away, password, bad, 429); !strings.Contains(got, "codes are refused for 1 more minute") || !strings.Contains(got, "sudo mohurd reset-admin") {
		t.Fatalf("the fifth wrong code: %q", got)
	}
	if got := signIn(away, password, store.TOTP(alpha.seed, now), 429); !strings.Contains(got, "1 more minute") {
		t.Fatalf("the right code while codes wait: %q", got)
	}
	if got := signIn(away, "not the admin password at all", store.TOTP(alpha.seed, now), 401); got != notAccepted {
		t.Fatalf("a wrong password while codes wait: %q", got)
	}

	now = clock.Add(time.Minute)
	code := store.TOTP(alpha.seed, now)
	signIn(away, password, code, 200)
	var state struct {
		Admin     string `json:"admin"`
		CodeFails int    `json:"codeFails"`
	}
	away.adminCall("state", nil, &state, 200)
	if state.Admin != "admin" || state.CodeFails != 5 {
		t.Fatalf("the session after wrong codes: %+v", state)
	}
	other := alpha.browser()
	if got := signIn(other, password, code, 401); !strings.Contains(got, "has signed in already") {
		t.Fatalf("the same code again: %q", got)
	}
	now = clock.Add(time.Minute)
	signIn(other, password, store.TOTP(alpha.seed, now), 200)
	state.CodeFails = 0
	other.adminCall("state", nil, &state, 200)
	if state.CodeFails != 1 {
		t.Fatalf("the next session: %+v", state)
	}
	away.adminCall("state", nil, &state, 200)
	if state.CodeFails != 5 {
		t.Fatalf("the first session later: %+v", state)
	}
	now = clock.Add(time.Minute)
	third := alpha.browser()
	signIn(third, password, store.TOTP(alpha.seed, now), 200)
	var plain map[string]any
	third.adminCall("state", nil, &plain, 200)
	if _, ok := plain["codeFails"]; ok {
		t.Fatalf("a sign-in after none: %v", plain)
	}

	logs := alpha.logs.String()
	for _, want := range []string{
		`msg="admin sign-in refused" admin=admin from=127.0.0.1 why="a wrong name or password"`,
		`msg="admin sign-in refused" admin="(not an admin)" from=127.0.0.1 why="a wrong name or password"`,
		`msg="admin sign-in refused" admin=admin from=127.0.0.1 why="a code for another time: a clock is off"`,
		`msg="admin sign-in refused" admin=admin from=127.0.0.1 why="a wrong code with the right password"`,
		`msg="admin sign-in refused" admin=admin from=127.0.0.1 why="codes wait after wrong ones with the right password"`,
		`msg="admin sign-in refused" admin=admin from=127.0.0.1 why="a code that signed in already"`,
		`msg="admin signed in after wrong codes with the right password" admin=admin from=127.0.0.1 wrongCodes=5`,
		`msg="admin signed in after wrong codes with the right password" admin=admin from=127.0.0.1 wrongCodes=1`,
		`msg="admin signed in" admin=admin from=127.0.0.1`,
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("the log lacks %s", want)
		}
	}
	if strings.Contains(logs, "a-secret-typed-as-a-name") || strings.Contains(logs, password) {
		t.Errorf("the log keeps what was typed: %s", logs)
	}
	if n := strings.Count(logs, `why="a wrong name or password"`); n != 8 {
		t.Errorf("%d wrong names or passwords logged, want 8", n)
	}
}

// A browser the admin signed in from before has tries of its own, and a place
// for its password check: neither others at the same address nor any number of
// sign-ins elsewhere keep the admin out of it. It opens nothing by itself, and
// ends with the password it was marked under (S17, F11).
func TestABrowserTheAdminUsedKeepsItsTries(t *testing.T) {
	alpha, clock := accountLab(t)
	away, third := alpha.browser(), alpha.browser()
	const wrong, next = "not the admin password at all", "a brand new admin password"
	signIn := func(b *org, user, password, code string, want int) string {
		t.Helper()
		var f failAnswer
		b.adminCall("signin", map[string]any{"username": user, "password": password, "code": code}, &f, want)
		return f.Error
	}
	alpha.adminCall("signout", map[string]any{}, nil, 200)
	alpha.adminCall("people", nil, nil, 401)

	for range 20 {
		signIn(away, "admin", wrong, "000000", 401)
	}
	if got := signIn(away, "admin", adminPassword, nextCode(alpha, clock), 403); got != tooMany {
		t.Fatalf("a browser nobody knows: %q", got)
	}
	// Another name in the known browser is counted as anyone's.
	signIn(alpha, "nobody", wrong, "000000", 403)
	free := alpha.st.HoldPasswordCheck()
	signIn(alpha, "admin", adminPassword, nextCode(alpha, clock), 200)
	clock.Add(time.Minute)
	free()

	for i := range 21 {
		want := 401
		if i == 20 {
			want = 403
		}
		signIn(alpha, "admin", wrong, "000000", want)
	}
	signIn(away, "admin", adminPassword, nextCode(alpha, clock), 200)
	clock.Add(time.Minute)
	signIn(alpha, "admin", adminPassword, nextCode(alpha, clock), 200)

	// away sets a new password: it stays known, and alpha is not any more.
	away.adminCall("account/password", map[string]any{"password": next}, nil, 200)
	clock.Add(time.Minute)
	for range 20 {
		signIn(third, "admin", wrong, "000000", 401)
	}
	// Its code is not looked at. The clock stays in the minute of these tries.
	signIn(alpha, "admin", next, "000000", 403)
	away.adminCall("signout", map[string]any{}, nil, 200)
	signIn(away, "admin", next, nextCode(alpha, clock), 200)
}

// The mark on a browser goes to this server alone, over TLS, unread by any
// script, and for as long as the server goes by it.
func TestTheMarkOnABrowserIsKeptFromOthers(t *testing.T) {
	alpha, clock := accountLab(t)
	in, _ := json.Marshal(map[string]string{"username": "admin", "password": adminPassword, "code": nextCode(alpha, clock)})
	r := httptest.NewRequest("POST", alpha.url("/admin/api/signin"), bytes.NewReader(in))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://"+alpha.server)
	r.Header.Set("X-Mohur", "1")
	w := httptest.NewRecorder()
	alpha.srv.Handler().ServeHTTP(w, r)
	seen := map[string]bool{}
	for _, c := range w.Result().Cookies() {
		seen[c.Name] = true
		if !strings.HasPrefix(c.Name, "__Host-") || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" {
			t.Errorf("a cookie is open to others: %+v", c)
		}
		want := AdminLifetime
		if c.Name == knownCookie {
			want = store.KnownLifetime
		}
		if c.MaxAge != int(want.Seconds()) {
			t.Errorf("%s lasts %d seconds", c.Name, c.MaxAge)
		}
		// Neither works as the other.
		for _, name := range []string{adminCookie, knownCookie} {
			r := httptest.NewRequest("GET", alpha.url("/admin/api/people"), nil)
			r.Header.Set("X-Mohur", "1")
			r.AddCookie(&http.Cookie{Name: name, Value: c.Value})
			w := httptest.NewRecorder()
			alpha.srv.Handler().ServeHTTP(w, r)
			if (w.Code == http.StatusOK) != (name == adminCookie && c.Name == adminCookie) {
				t.Errorf("the value of %s sent as %s: %d", c.Name, name, w.Code)
			}
		}
	}
	if len(seen) != 2 || !seen[adminCookie] || !seen[knownCookie] {
		t.Fatalf("cookies: %v", seen)
	}
}

// Someone who keeps trying names and passwords at the admin's sign-in is
// stopped at their own address, and stops nobody else: the admin signs in
// from another at the same time.
func TestWrongTriesFromOneAddressDoNotKeepTheAdminOut(t *testing.T) {
	alpha, clock := accountLab(t)
	h := alpha.srv.Handler()
	try := func(remote, password, code string) int {
		t.Helper()
		in, _ := json.Marshal(map[string]string{"username": "admin", "password": password, "code": code})
		r := httptest.NewRequest("POST", alpha.url("/admin/api/signin"), bytes.NewReader(in))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://"+alpha.server)
		r.Header.Set("X-Mohur", "1")
		r.RemoteAddr = remote
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	const theirs, ours = "203.0.113.7:443", "198.51.100.9:443"
	for i := range 21 {
		want := http.StatusUnauthorized
		if i == 20 {
			want = http.StatusForbidden
		}
		if got := try(theirs, "a wrong password", "000000"); got != want {
			t.Fatalf("wrong try %d: %d, want %d", i+1, got, want)
		}
	}
	code := nextCode(alpha, clock)
	if got := try(theirs, adminPassword, code); got != http.StatusForbidden {
		t.Fatalf("the stopped address with the right password: %d", got)
	}
	if got := try(ours, adminPassword, code); got != http.StatusOK {
		t.Fatalf("the admin from another address: %d", got)
	}
}
