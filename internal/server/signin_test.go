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
