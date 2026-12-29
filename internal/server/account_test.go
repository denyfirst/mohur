package server

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/store"
)

const adminPassword = "correct horse battery staple"

// accountState is what the pages learn about the admin's own sign-in.
type accountState struct {
	Admin        string `json:"admin"`
	CodeFails    int    `json:"codeFails"`
	RecoveryLeft int    `json:"recoveryLeft"`
	RecoveryUsed bool   `json:"recoveryUsed"`
}

func (o *org) accountState() accountState {
	o.lab.t.Helper()
	var st accountState
	o.adminCall("state", nil, &st, 200)
	return st
}

// accountLab is an organization whose clock a test moves, with the admin
// signed in from setup.
func accountLab(t *testing.T) (*org, *testClock) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	clock := &testClock{t: time.Now()}
	alpha.srv.SetClock(clock.Now)
	alpha.st.SetClock(clock.Now)
	return alpha, clock
}

// nextCode moves the clock to the authenticator's next step and returns
// its code there, as a code is taken once.
func nextCode(o *org, clock *testClock) string {
	return store.TOTP(o.seed, clock.Add(30*time.Second))
}

func (o *org) signIn(code string) {
	o.lab.t.Helper()
	o.adminCall("signin", map[string]any{"username": "admin", "password": adminPassword, "code": code}, nil, 200)
}

// Changing one's own sign-in needs the password and a code proved in the
// last ten minutes: signing in counts, and a confirm renews it. A change
// ends the admin's other sessions (C114).
func TestAccountChangesNeedAFreshProof(t *testing.T) {
	alpha, clock := accountLab(t)
	other := alpha.browser()
	other.signIn(nextCode(alpha, clock))

	// Setup signed this browser in, and counts as the proof.
	var made struct {
		Recovery []string `json:"recovery"`
		Ended    int      `json:"ended"`
	}
	alpha.adminCall("account/recovery", map[string]any{}, &made, 200)
	if len(made.Recovery) != 10 || made.Ended != 1 {
		t.Fatalf("new codes: %+v", made)
	}
	if st := other.accountState(); st.Admin != "" {
		t.Fatalf("the other session goes on: %+v", st)
	}

	clock.Add(freshProof)
	var f failAnswer
	for _, path := range []string{"account/password", "account/authenticator", "account/authenticator/finish", "account/recovery"} {
		body := map[string]any{}
		if path == "account/password" {
			body["password"] = "a new password long enough"
		}
		if path == "account/authenticator/finish" {
			body["totp"] = "123456"
		}
		alpha.adminCall(path, body, &f, 428)
		if f.Error != "Confirm it is you first." {
			t.Fatalf("%s without a fresh proof: %q", path, f.Error)
		}
	}
	if _, err := alpha.st.SignIn(context.Background(), "admin", "a new password long enough", nextCode(alpha, clock)); err == nil {
		t.Fatal("the password changed without a proof")
	}

	confirm := func(password, code string, want int) string {
		t.Helper()
		var f failAnswer
		alpha.adminCall("account/confirm", map[string]any{"password": password, "code": code}, &f, want)
		return f.Error
	}
	if got := confirm("not the admin password at all", nextCode(alpha, clock), 403); got != "That password is not right." {
		t.Fatalf("a wrong password: %q", got)
	}
	if got := confirm(adminPassword, codeNowhere(alpha.seed, clock.Now()), 403); got != "That code was not accepted." {
		t.Fatalf("a wrong code: %q", got)
	}
	code := nextCode(alpha, clock)
	confirm(adminPassword, code, 200)
	if got := confirm(adminPassword, code, 403); !strings.Contains(got, "used already") {
		t.Fatalf("the same code again: %q", got)
	}

	other = alpha.browser()
	other.signIn(nextCode(alpha, clock))
	for _, p := range []string{"", "too short", strings.Repeat("x", 1025)} {
		alpha.adminCall("account/password", map[string]any{"password": p}, &f, 400)
		if f.Error != "Use a password of at least 15 characters." {
			t.Fatalf("password %q: %q", p, f.Error)
		}
	}
	alpha.adminCall("account/password", map[string]any{"password": "a new password long enough"}, &made, 200)
	if made.Ended != 1 || other.accountState().Admin != "" {
		t.Fatalf("the other session after a new password: %+v", made)
	}
	if st := alpha.accountState(); st.Admin != "admin" {
		t.Fatalf("this session ends too: %+v", st)
	}
	if _, err := alpha.st.SignIn(context.Background(), "admin", adminPassword, nextCode(alpha, clock)); err == nil {
		t.Fatal("the old password still signs in")
	}
	if _, err := alpha.st.SignIn(context.Background(), "admin", "a new password long enough", nextCode(alpha, clock)); err != nil {
		t.Fatalf("the new password: %v", err)
	}

	logs := alpha.logs.String()
	for _, want := range []string{
		`msg="admin made new recovery codes" admin=admin from=127.0.0.1 otherSessionsEnded=1`,
		`msg="admin confirm refused" admin=admin from=127.0.0.1 why="a wrong password"`,
		`msg="admin confirm refused" admin=admin from=127.0.0.1 why="a wrong code with the right password"`,
		`msg="admin confirm refused" admin=admin from=127.0.0.1 why="a code that was used already"`,
		`msg="admin confirmed it is them" admin=admin from=127.0.0.1`,
		`msg="admin changed the password" admin=admin from=127.0.0.1 otherSessionsEnded=1`,
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("the log lacks %s", want)
		}
	}
	if strings.Contains(logs, "a new password long enough") || strings.Contains(logs, adminPassword) {
		t.Error("a password went into the log")
	}
}

// Someone at an unattended or stolen session gets five wrong confirms in a
// row, then signs in again; wrong codes also count as at the sign-in page.
func TestWrongConfirmsEndTheSession(t *testing.T) {
	alpha, clock := accountLab(t)
	clock.Add(freshProof)
	var f failAnswer
	for range confirmMisses - 1 {
		alpha.adminCall("account/confirm", map[string]any{"password": "not the admin password at all", "code": "123456"}, &f, 403)
	}
	alpha.adminCall("account/confirm", map[string]any{"password": adminPassword, "code": nextCode(alpha, clock)}, nil, 200)
	for range confirmMisses - 1 {
		alpha.adminCall("account/confirm", map[string]any{"password": "not the admin password at all", "code": "123456"}, &f, 403)
	}
	if st := alpha.accountState(); st.Admin != "admin" {
		t.Fatalf("a confirm starts the count again: %+v", st)
	}
	bad := codeNowhere(alpha.seed, clock.Now())
	alpha.adminCall("account/confirm", map[string]any{"password": adminPassword, "code": bad}, &f, 401)
	if f.Error != "5 wrong tries in a row ended this session. Sign in again." {
		t.Fatalf("the fifth wrong try: %q", f.Error)
	}
	if st := alpha.accountState(); st.Admin != "" {
		t.Fatalf("the session goes on: %+v", st)
	}
	alpha.adminCall("account/recovery", map[string]any{}, &f, 401)

	// Five wrong codes with the right password make codes wait, here as at
	// the sign-in page.
	away := alpha.browser()
	away.signIn(nextCode(alpha, clock))
	clock.Add(freshProof)
	for range 4 {
		away.adminCall("account/confirm", map[string]any{"password": adminPassword, "code": bad}, &f, 403)
	}
	away.adminCall("account/confirm", map[string]any{"password": adminPassword, "code": bad}, &f, 401)
	var wait failAnswer
	alpha.browser().adminCall("signin", map[string]any{"username": "admin", "password": adminPassword, "code": nextCode(alpha, clock)}, &wait, 429)
	if !strings.Contains(wait.Error, "codes are refused for") || !strings.Contains(wait.Error, "change it on the Account page") {
		t.Fatalf("the sign-in page after wrong codes at a confirm: %q", wait.Error)
	}
	if !strings.Contains(alpha.logs.String(), `msg="admin session ended after wrong confirms" admin=admin from=127.0.0.1`) {
		t.Error("the log does not say a session ended")
	}
}

// A session opened with a recovery code says so and how many are left, and
// sign-in counts as the proof for a new authenticator: an admin whose
// sign-in took the last recovery code is not stuck (C114).
func TestASignInWithTheLastRecoveryCodeCanSetUpANewAuthenticator(t *testing.T) {
	alpha, clock := accountLab(t)
	codes, err := alpha.st.NewRecoveryCodes("admin")
	if err != nil {
		t.Fatal(err)
	}
	if st := alpha.accountState(); st.RecoveryLeft != 10 || st.RecoveryUsed {
		t.Fatalf("after setup: %+v", st)
	}
	for _, c := range codes[:9] {
		if _, err := alpha.st.SignIn(context.Background(), "admin", adminPassword, c); err != nil {
			t.Fatal(err)
		}
	}
	phone := alpha.browser()
	phone.signIn(nextCode(alpha, clock))
	if st := phone.accountState(); st.RecoveryLeft != 1 || st.RecoveryUsed {
		t.Fatalf("with the app's code: %+v", st)
	}
	lost := alpha.browser()
	lost.signIn(codes[9])
	if st := lost.accountState(); st.RecoveryLeft != 0 || !st.RecoveryUsed {
		t.Fatalf("with the last recovery code: %+v", st)
	}

	clock.Add(freshProof - time.Second)
	var start resetStartAnswer
	lost.adminCall("account/authenticator", map[string]any{}, &start, 200)
	if len(start.Seed) != 32 || len(start.QR) == 0 {
		t.Fatalf("the new key: %+v", start)
	}
	for _, c := range []string{"", codeNowhere(start.Seed, clock.Now()), store.TOTP(alpha.seed, clock.Now()), "12345a"} {
		var f againAnswer
		lost.adminCall("account/authenticator/finish", map[string]any{"totp": c}, &f, 403)
		if f.Error != "The code from the new entry was not accepted. Wait for a new code and try again." || f.Again {
			t.Fatalf("code %q: %+v", c, f)
		}
	}
	// The key is this session's: another's finish has none.
	var again againAnswer
	phone.adminCall("account/authenticator/finish", map[string]any{"totp": store.TOTP(start.Seed, clock.Now())}, &again, 403)
	if !again.Again {
		t.Fatalf("another session's key: %+v", again)
	}

	var made struct {
		Recovery []string `json:"recovery"`
		Ended    int      `json:"ended"`
	}
	lost.adminCall("account/authenticator/finish", map[string]any{"totp": store.TOTP(start.Seed, clock.Now())}, &made, 200)
	if len(made.Recovery) != 10 || made.Ended != 2 {
		t.Fatalf("the new authenticator: %d codes, %d ended", len(made.Recovery), made.Ended)
	}
	if st := lost.accountState(); st.RecoveryLeft != 10 || st.RecoveryUsed {
		t.Fatalf("after the new authenticator: %+v", st)
	}
	// A key is taken once.
	again = againAnswer{}
	lost.adminCall("account/authenticator/finish", map[string]any{"totp": store.TOTP(start.Seed, clock.Now())}, &again, 403)
	if !again.Again {
		t.Fatalf("the same key again: %+v", again)
	}
	for _, b := range []*org{alpha, phone} {
		if st := b.accountState(); st.Admin != "" {
			t.Fatalf("another session goes on: %+v", st)
		}
	}
	old := alpha.seed
	alpha.seed = start.Seed
	if _, err := alpha.st.SignIn(context.Background(), "admin", adminPassword, store.TOTP(old, clock.Add(30*time.Second))); err == nil {
		t.Fatal("the old authenticator still signs in")
	}
	if _, err := alpha.st.SignIn(context.Background(), "admin", adminPassword, made.Recovery[0]); err != nil {
		t.Fatalf("a new recovery code: %v", err)
	}
	if !strings.Contains(alpha.logs.String(), `msg="admin set up a new authenticator and recovery codes" admin=admin from=127.0.0.1 otherSessionsEnded=2`) {
		t.Error("the log does not say so")
	}
}

// A confirm with a recovery code marks the session as a sign-in with one
// does, and wrong codes that came with the password at the sign-in page
// meanwhile join the alert, which a new password ends.
func TestAConfirmTellsWhatCameMeanwhile(t *testing.T) {
	alpha, clock := accountLab(t)
	codes, err := alpha.st.NewRecoveryCodes("admin")
	if err != nil {
		t.Fatal(err)
	}
	away := alpha.browser()
	bad := codeNowhere(alpha.seed, clock.Now())
	for range 2 {
		away.adminCall("signin", map[string]any{"username": "admin", "password": adminPassword, "code": bad}, nil, 401)
	}
	if st := alpha.accountState(); st.CodeFails != 0 {
		t.Fatalf("before a confirm: %+v", st)
	}
	clock.Add(freshProof)
	alpha.adminCall("account/confirm", map[string]any{"password": adminPassword, "code": codes[0]}, nil, 200)
	if st := alpha.accountState(); st.CodeFails != 2 || !st.RecoveryUsed || st.RecoveryLeft != 9 {
		t.Fatalf("after the confirm: %+v", st)
	}
	alpha.adminCall("account/password", map[string]any{"password": "a new password long enough"}, nil, 200)
	if st := alpha.accountState(); st.CodeFails != 0 || !st.RecoveryUsed {
		t.Fatalf("after a new password: %+v", st)
	}
}

// An offered key lasts an hour, as setup's does (C120).
func TestAnAccountKeyExpires(t *testing.T) {
	alpha, clock := accountLab(t)
	var start resetStartAnswer
	alpha.adminCall("account/authenticator", map[string]any{}, &start, 200)
	clock.Add(seedLifetime + time.Second)
	alpha.adminCall("account/confirm", map[string]any{"password": adminPassword, "code": nextCode(alpha, clock)}, nil, 200)
	var again againAnswer
	alpha.adminCall("account/authenticator/finish", map[string]any{"totp": store.TOTP(start.Seed, clock.Now())}, &again, 403)
	if !again.Again || !strings.HasPrefix(again.Error, "An hour passed since that key was shown") {
		t.Fatalf("an expired key: %+v", again)
	}
}

// The Account calls take only this site's pages with a session, and only
// bodies of their own shape.
func TestAccountCallsRefuseWhatIsNotThePage(t *testing.T) {
	alpha, clock := accountLab(t)
	away := alpha.browser()
	for _, path := range []string{"account/confirm", "account/password", "account/authenticator", "account/authenticator/finish", "account/recovery"} {
		away.adminCall(path, map[string]any{}, nil, 401)
		for _, h := range []map[string]string{
			{"Origin": "https://evil.e2e.test"},
			{"X-Mohur": ""},
			{"Sec-Fetch-Site": "cross-site"},
		} {
			req, _ := http.NewRequest("POST", alpha.url("/admin/api/"+path), bytes.NewReader([]byte(`{}`)))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Mohur", "1")
			for k, v := range h {
				req.Header.Set(k, v)
			}
			alpha.do(req, nil, 403)
		}
	}
	for path, body := range map[string]string{
		"account/password":             `{"password":"a new password long enough","extra":1}`,
		"account/authenticator":        `{"seed":"AAAA"}`,
		"account/authenticator/finish": `{"totp":"123456"}{}`,
		"account/recovery":             `[]`,
	} {
		req, _ := http.NewRequest("POST", alpha.url("/admin/api/"+path), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Mohur", "1")
		alpha.do(req, nil, 400)
	}
	req, _ := http.NewRequest("POST", alpha.url("/admin/api/account/confirm"), strings.NewReader(`{"password":"`+adminPassword+`","code":"`+nextCode(alpha, clock)+`"}`))
	req.Header.Set("X-Mohur", "1")
	alpha.do(req, nil, 403) // not JSON
	var page bytes.Buffer
	resp, err := alpha.admin.Get(alpha.url("/account"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = page.ReadFrom(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(page.String(), `id="page-account"`) {
		t.Fatalf("the Account page: %d", resp.StatusCode)
	}
}

// The Account page's changes are limited by source. Confirms are limited by
// session, so the wrong sign-ins of others at the admin's address do not keep
// the admin from one (S17).
func TestAccountCallsAreLimitedBySource(t *testing.T) {
	alpha, clock := accountLab(t)
	var f failAnswer
	for range 20 {
		alpha.adminCall("account/recovery", map[string]any{}, nil, 200)
	}
	alpha.adminCall("account/recovery", map[string]any{}, &f, 403)
	if f.Error != "Refused. Wait a minute and try again." {
		t.Fatalf("the 21st change in a minute: %q", f.Error)
	}
	clock.Add(time.Minute)
	alpha.adminCall("account/recovery", map[string]any{}, nil, 200)

	away := alpha.browser()
	for range 20 {
		away.adminCall("signin", map[string]any{"username": "admin", "password": "not the admin password at all", "code": "123456"}, nil, 401)
	}
	away.adminCall("signin", map[string]any{"username": "admin", "password": adminPassword, "code": nextCode(alpha, clock)}, nil, 403)
	alpha.adminCall("account/confirm", map[string]any{"password": adminPassword, "code": nextCode(alpha, clock)}, nil, 200)

	clock.Add(time.Minute)
	other := alpha.browser()
	other.signIn(nextCode(alpha, clock))
	clock.Add(time.Minute)
	// Ones the server could not save are no wrong tries, but count here.
	alpha.st.SetDiskFull(true)
	code := nextCode(alpha, clock)
	for range 20 {
		alpha.adminCall("account/confirm", map[string]any{"password": adminPassword, "code": code}, &f, 503)
	}
	alpha.adminCall("account/confirm", map[string]any{"password": adminPassword, "code": code}, &f, 403)
	if f.Error != tooMany {
		t.Fatalf("the 21st confirm in a minute: %q", f.Error)
	}
	alpha.st.SetDiskFull(false)
	other.adminCall("account/confirm", map[string]any{"password": adminPassword, "code": code}, nil, 200)
	alpha.adminCall("state", nil, nil, 200)
}

// A disk with no room is no wrong password: the admin hears that the server
// could not save the sign-in, the log says why, and no confirm counts as a
// wrong one. What is wrong is still refused for what it is, and the same
// code signs in once there is room (F10).
func TestAFullDiskIsNoWrongPassword(t *testing.T) {
	alpha, clock := accountLab(t)
	away := alpha.browser()
	signIn := func(password, code string, want int) string {
		t.Helper()
		var f failAnswer
		away.adminCall("signin", map[string]any{"username": "admin", "password": password, "code": code}, &f, want)
		return f.Error
	}
	confirm := func(password, code string, want int) string {
		t.Helper()
		var f failAnswer
		alpha.adminCall("account/confirm", map[string]any{"password": password, "code": code}, &f, want)
		return f.Error
	}
	alpha.st.SetDiskFull(true)
	code := nextCode(alpha, clock)
	for range confirmMisses + 1 {
		if got := signIn(adminPassword, code, 503); got != notChecked {
			t.Fatalf("a sign-in: %q", got)
		}
		if got := confirm(adminPassword, code, 503); got != notChecked {
			t.Fatalf("a confirm: %q", got)
		}
	}
	if got := signIn("not the admin password at all", code, 401); got != notAccepted {
		t.Fatalf("a wrong password on a full disk: %q", got)
	}
	if got := confirm("not the admin password at all", code, 403); got != "That password is not right." {
		t.Fatalf("a wrong password in a confirm on a full disk: %q", got)
	}
	logs := alpha.logs.String()
	for msg, n := range map[string]int{`msg="admin sign-in could not be checked" admin=admin from=127.0.0.1 err=`: confirmMisses + 1,
		`msg="admin confirm could not be checked" admin=admin from=127.0.0.1 err=`: confirmMisses + 1,
		`msg="admin sign-in refused"`: 1, `msg="admin confirm refused"`: 1} {
		if got := strings.Count(logs, msg); got != n {
			t.Errorf("%d of %s in the log, want %d", got, msg, n)
		}
	}
	if strings.Contains(logs, adminPassword) || strings.Contains(logs, code) {
		t.Error("the log keeps what was typed")
	}
	alpha.st.SetDiskFull(false)
	confirm(adminPassword, code, 200)
	signIn(adminPassword, nextCode(alpha, clock), 200)
}
