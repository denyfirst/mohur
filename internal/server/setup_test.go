package server

import (
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/denyfirst/mohur/internal/store"
)

// againAnswer is a refusal that may send the page back to a code (C121).
type againAnswer struct {
	Error string `json:"error"`
	Again bool   `json:"again"`
}

// setupFileCode reads the setup code as sudo cat shows it.
func setupFileCode(t *testing.T, o *org) string {
	t.Helper()
	b, err := os.ReadFile(o.st.SetupCodePath())
	if err != nil {
		t.Fatal(err)
	}
	return store.NormalizeCode(strings.TrimSpace(string(b)))
}

// Tries with setup codes are limited by source. The right code has tries of its
// own at both steps, so nobody at the same address keeps setup from being done
// (S17).
func TestSetupAttemptsAreLimited(t *testing.T) {
	l := newLab(t)
	o := l.boot("alpha.e2e.test")
	clock := &testClock{t: time.Now()}
	o.srv.SetClock(clock.Now)
	o.st.SetClock(clock.Now)
	code, err := o.st.NewSetupCode()
	if err != nil {
		t.Fatal(err)
	}
	refused := func(path string, in map[string]any) string {
		t.Helper()
		var f failAnswer
		o.adminCall(path, in, &f, 403)
		return f.Error
	}
	for i := range 11 {
		if got := refused("setup/start", map[string]any{"code": store.RandomCode(15)}); (got == tooMany) != (i == 10) {
			t.Fatalf("wrong code %d in a minute: %q", i+1, got)
		}
	}
	var start resetStartAnswer
	o.adminCall("setup/start", map[string]any{"code": code}, &start, 200)
	finish := map[string]any{"code": store.RandomCode(15), "orgName": "Alpha LLC", "domain": "alpha.e2e.test", "server": o.server,
		"username": "admin", "password": "correct horse battery staple", "totp": store.TOTP(start.Seed, clock.Now())}
	if got := refused("setup/finish", finish); got != tooMany {
		t.Fatalf("the last step with a wrong code: %q", got)
	}
	finish["code"] = code
	o.adminCall("setup/finish", finish, nil, 200)
}

// Setup says what to do next at each step that cannot go on: a wrong code, a
// key offered too long ago (C120), a code replaced meanwhile (C121) or one
// that expired (C84); a wrong authenticator code is only that. An expired
// code is replaced by the sweep and by the page, and the log says where the
// new one is, never what it is.
func TestSetupSaysWhatToDoWhenItCannotGoOn(t *testing.T) {
	l := newLab(t)
	o := l.boot("alpha.e2e.test")
	clock := &testClock{}
	clock.Set(time.Now())
	o.srv.SetClock(clock.Now)
	o.st.SetClock(clock.Now)
	where := "sudo cat " + o.st.SetupCodePath()
	code, err := o.st.NewSetupCode()
	if err != nil {
		t.Fatal(err)
	}

	var bad againAnswer
	o.adminCall("setup/start", map[string]any{"code": store.RandomCode(15)}, &bad, 403)
	if !strings.HasPrefix(bad.Error, "That setup code is not right.") || !strings.Contains(bad.Error, where) || bad.Again {
		t.Fatalf("a wrong code: %+v", bad)
	}
	var start resetStartAnswer
	o.adminCall("setup/start", map[string]any{"code": code}, &start, 200)
	if len(start.Seed) != 32 || !slices.Equal(start.QR, qrRows(store.SeedURI(o.server, start.Seed))) {
		t.Fatalf("setup start: the entry does not name the server: %+v", start)
	}
	finish := map[string]any{"code": code, "orgName": "Alpha LLC", "domain": "alpha.e2e.test", "server": o.server,
		"username": "admin", "password": "correct horse battery staple", "totp": wrongTOTP(start.Seed)}
	bad = againAnswer{}
	o.adminCall("setup/finish", finish, &bad, 403)
	if bad.Error != "The authenticator code was not accepted. Wait for a new code and try again." || bad.Again {
		t.Fatalf("a wrong authenticator code: %+v", bad)
	}

	// The key offered waits an hour, then setup starts again from the code.
	clock.Set(clock.Now().Add(seedLifetime + time.Second))
	finish["totp"] = store.TOTP(start.Seed, clock.Now())
	bad = againAnswer{}
	o.adminCall("setup/finish", finish, &bad, 403)
	if bad.Error != "Enter the setup code again: the server restarted, or an hour passed since it was entered. What you typed is kept. The key shown next is new: add it to your authenticator app in place of the one before." || !bad.Again {
		t.Fatalf("a key offered too long ago: %+v", bad)
	}
	// The sweep lets go of keys offered too long ago.
	o.adminCall("setup/start", map[string]any{"code": code}, &start, 200)
	o.srv.tidy()
	if n := pendingSeeds(o); n != 1 {
		t.Fatalf("the sweep dropped a key still offered: %d", n)
	}
	clock.Set(clock.Now().Add(seedLifetime + time.Second))
	o.srv.tidy()
	if n := pendingSeeds(o); n != 0 {
		t.Fatalf("keys offered too long ago are kept: %d", n)
	}

	// A code replaced after it was entered, as at a restart.
	o.adminCall("setup/start", map[string]any{"code": code}, &start, 200)
	replaced, err := o.st.NewSetupCode()
	if err != nil {
		t.Fatal(err)
	}
	finish["totp"] = store.TOTP(start.Seed, clock.Now())
	bad = againAnswer{}
	o.adminCall("setup/finish", finish, &bad, 403)
	if bad.Error != "That setup code no longer works. On the server, "+where+" shows the one that does. Enter it to go on: what you typed is kept, and the key shown next is new." || !bad.Again {
		t.Fatalf("a replaced code: %+v", bad)
	}

	// A day on, the sweep replaces the expired code and says where it is.
	clock.Set(clock.Now().Add(store.SetupCodeLifetime))
	o.srv.tidy()
	renewed := setupFileCode(t, o)
	if renewed == replaced || !o.st.CheckSetupCode(renewed) || o.st.CheckSetupCode(replaced) {
		t.Fatal("the sweep did not replace the expired code")
	}
	logs := o.logs.String()
	if !strings.Contains(logs, "the setup code had expired, so a new one works for 24 hours") || !strings.Contains(logs, "show="+strconv.Quote(where)) {
		t.Fatalf("the log does not say where the new code is:\n%s", logs)
	}
	for _, c := range []string{code, replaced, renewed} {
		if strings.Contains(logs, c) || strings.Contains(logs, store.GroupCode(c)) {
			t.Fatalf("a setup code is in the log:\n%s", logs)
		}
	}

	// A day on again, the page finds it expired before the sweep does.
	clock.Set(clock.Now().Add(store.SetupCodeLifetime))
	bad = againAnswer{}
	o.adminCall("setup/start", map[string]any{"code": renewed}, &bad, 403)
	if bad.Error != "The setup code had expired, so the server made a new one, which works for 24 hours. On the server, "+where+" shows it." || bad.Again {
		t.Fatalf("an expired code: %+v", bad)
	}
	last := setupFileCode(t, o)
	if last == renewed || !o.st.CheckSetupCode(last) {
		t.Fatal("the page did not replace the expired code")
	}

	// The new code finishes setup; then every step says so.
	o.adminCall("setup/start", map[string]any{"code": last}, &start, 200)
	finish["code"], finish["totp"] = last, store.TOTP(start.Seed, clock.Now())
	o.adminCall("setup/finish", finish, nil, 200)
	if n := pendingSeeds(o); n != 0 {
		t.Fatalf("the key stayed after setup: %d", n)
	}
	for step, body := range map[string]any{"setup/start": map[string]any{"code": last}, "setup/finish": finish} {
		bad = againAnswer{}
		o.browser().adminCall(step, body, &bad, 403)
		if bad.Error != setupDone || bad.Again {
			t.Fatalf("%s after setup: %+v", step, bad)
		}
	}
	if renewed, err := o.st.RenewSetupCode(); renewed || err != nil {
		t.Fatalf("a setup code after setup: %v %v", renewed, err)
	}
}

func pendingSeeds(o *org) int {
	o.srv.mu.Lock()
	defer o.srv.mu.Unlock()
	return len(o.srv.setupSeed)
}

// A server name typed with letters beyond ASCII is kept as DNS and its
// certificate have it, as the domain already was (C163).
func TestSetupTakesANameWithLettersBeyondASCII(t *testing.T) {
	l := newLab(t)
	o := l.boot("xn--bcher-kva.e2e.test")
	code, err := o.st.NewSetupCode()
	if err != nil {
		t.Fatal(err)
	}
	var start resetStartAnswer
	o.adminCall("setup/start", map[string]any{"code": code}, &start, 200)
	port := o.server[strings.LastIndexByte(o.server, ':'):]
	o.adminCall("setup/finish", map[string]any{"code": code, "orgName": "Bücher GmbH", "domain": "Bücher.e2e.test",
		"server": " MOHUR.bücher.e2e.test" + port + " ", "username": "admin", "password": "correct horse battery staple",
		"totp": store.TOTP(start.Seed, time.Now())}, nil, 200)
	org, _, ok := o.srv.org()
	if !ok || org.Domain != "xn--bcher-kva.e2e.test" || org.Server != o.server {
		t.Fatalf("kept as %q on %q, want %q on %q", org.Server, org.Domain, o.server, "xn--bcher-kva.e2e.test")
	}
	// Names that are not names are still refused.
	for _, server := range []string{"mohur.bü cher.e2e.test", "mohur.other.e2e.test", "mohur.bücher.e2e.test:port", "mohur..bücher.e2e.test"} {
		o2 := l.boot("xn--bcher-kva.e2e.test")
		code, err := o2.st.NewSetupCode()
		if err != nil {
			t.Fatal(err)
		}
		o2.adminCall("setup/start", map[string]any{"code": code}, &start, 200)
		o2.adminCall("setup/finish", map[string]any{"code": code, "orgName": "Bücher GmbH", "domain": "bücher.e2e.test",
			"server": server, "username": "admin", "password": "correct horse battery staple",
			"totp": store.TOTP(start.Seed, time.Now())}, nil, 400)
	}
}

// A reset that cannot go on says what to do: a key offered too long ago or a
// code that no longer works sends the page back to the code (C121); a wrong
// authenticator code is only that.
func TestAResetSaysWhatToDoWhenItCannotGoOn(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	away := alpha.browser()
	clock := &testClock{}
	clock.Set(time.Now())
	alpha.srv.SetClock(clock.Now)
	code, err := store.ResetCode(alpha.keyFile, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var start resetStartAnswer
	away.adminCall("reset/start", map[string]any{"code": code}, &start, 200)
	if !slices.Equal(start.QR, qrRows(store.SeedURI(alpha.server, start.Seed))) {
		t.Fatal("reset start: the entry does not name the server")
	}
	clock.Set(clock.Now().Add(seedLifetime + time.Second))
	in := map[string]any{"code": code, "username": "admin", "password": "a brand new admin password", "totp": store.TOTP(start.Seed, time.Now())}
	var bad againAnswer
	away.adminCall("reset/finish", in, &bad, 403)
	if bad.Error != "Enter the reset code again: the server restarted, or an hour passed since it was entered. What you typed is kept. The key shown next is new: add it to your authenticator app in place of the one before." || !bad.Again {
		t.Fatalf("a key offered too long ago: %+v", bad)
	}

	clock.Set(time.Now())
	away.adminCall("reset/start", map[string]any{"code": code}, &start, 200)
	in["totp"] = wrongTOTP(start.Seed)
	bad = againAnswer{}
	away.adminCall("reset/finish", in, &bad, 403)
	if bad.Error != "The authenticator code was not accepted. Wait for a new code and try again." || bad.Again {
		t.Fatalf("a wrong authenticator code: %+v", bad)
	}
	in["totp"], in["username"] = store.TOTP(start.Seed, time.Now()), "nobody"
	bad = againAnswer{}
	away.adminCall("reset/finish", in, &bad, 403)
	if bad.Error != badResetCode || !bad.Again {
		t.Fatalf("a code that does not work: %+v", bad)
	}
	in["username"] = "admin"
	away.adminCall("reset/finish", in, nil, 200)
}

// The authenticator key always fits a QR code, whatever the server's name,
// and its entry names the server (C112, C124).
func TestTheAuthenticatorKeyAlwaysFitsAQRCode(t *testing.T) {
	seed := store.NewSeed()
	head, tail := "otpauth://totp/Mohur:", "?secret="+seed+"&issuer=Mohur"
	names := []string{
		"mohur.alpha.e2e.test:8443",
		"x",
		strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61),
		strings.Repeat("Шәкилли Тикинти Ширкәти ", 4), // a long name with no ASCII letter
		strings.Repeat("%", 90),
	}
	for i := range 6 { // every place an escape or a letter can be cut
		names = append(names, strings.Repeat("a", 130+i)+strings.Repeat("?", 20), strings.Repeat("a", 130+i)+strings.Repeat("ü", 20))
	}
	for _, name := range names {
		uri := store.SeedURI(name, seed)
		if len(uri) > 213 || qrRows(uri) == nil {
			t.Fatalf("%q: %d bytes, no QR code", name, len(uri))
		}
		label, ok := strings.CutPrefix(uri, head)
		if !ok || !strings.HasSuffix(label, tail) {
			t.Fatalf("%q: %s", name, uri)
		}
		label = strings.TrimSuffix(label, tail)
		got, err := url.PathUnescape(label)
		if err != nil || !utf8.ValidString(got) {
			t.Fatalf("%q: half a letter in %q", name, label)
		}
		if !strings.HasPrefix(name, got) {
			t.Fatalf("%q: the entry reads %q", name, got)
		}
		if len(name) < 40 && got != name {
			t.Fatalf("%q: a short name was cut to %q", name, got)
		}
	}
}
