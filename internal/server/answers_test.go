package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
	bolt "go.etcd.io/bbolt"
)

// toldWith signs d in once with an app of this version ("" gives none) and
// returns what it heard.
func (d *device) toldWith(app string, forged bool) (int, answer) {
	d.org.lab.t.Helper()
	var apps []string
	if app != "" {
		apps = []string{app}
	}
	status, body := d.sessionWith(apps, forged)
	var a answer
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		d.org.lab.t.Fatalf("%d %s: %v", status, body, err)
	}
	return status, a
}

// A device that was removed hears it once it proves its key, also with an app
// too old for the server: a lost or left computer may never update, and it
// deletes what it holds only once it is told (C42, C67). Everyone else with
// such an app is asked to update, and learns nothing else.
func TestARemovedDeviceHearsItWithAnOldApp(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	lost, spare := aylin.addDevice(), aylin.addDevice()
	rauf := alpha.join(alpha.invite("rauf", "Rauf"), 200)
	leyla := alpha.join(alpha.invite("leyla", "Leyla"), 200)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	aylin.remove(lost.id, 200)
	alpha.adminCall("people/devices/remove", map[string]any{"username": "aylin", "device": spare.id}, nil, 200)
	alpha.adminCall("people/reset", map[string]any{"username": "rauf"}, nil, 200)
	alpha.adminCall("people/remove", map[string]any{"username": "leyla", "erase": false}, nil, 200)
	alpha.adminCall("retention", chosen(0, true, 0, false), nil, 200)
	alpha.adminCall("people/remove", map[string]any{"username": "murad", "erase": true}, nil, 200)
	alpha.srv.setOldestApp("3.15.0")

	for _, app := range []string{"0.1.4", "0.1.6", "0.2.0", "3.14.16", "3.15.0"} {
		for name, c := range map[string]struct {
			d           *device
			erase, held bool
			says        string
		}{
			"removed by another of theirs":        {lost, true, true, "was removed from your Mohur account"},
			"removed by the admin":                {spare, true, false, "was removed from your Mohur account"},
			"taken with New device":               {rauf, true, false, "was removed from your Mohur account"},
			"of someone who left":                 {leyla, false, false, "Your conversations stay on this computer."},
			"of someone who left, told to delete": {murad, true, false, "it deleted your conversations"},
		} {
			status, a := c.d.toldWith(app, false)
			if status != http.StatusGone || a.Erase != c.erase || (a.Held != nil) != c.held || !strings.Contains(a.Error, c.says) {
				t.Fatalf("a device %s, app %s: %d %+v", name, app, status, a)
			}
		}
	}

	// An app from before that answer would only ask again and again. It is
	// asked to update, and hears the rest then.
	for _, app := range []string{"0.1.3", "0.1.0", "0.0.1", ""} {
		if status, a := spare.toldWith(app, false); status != http.StatusUpgradeRequired || a.Erase || !strings.Contains(a.Error, "Update Mohur to 3.15.0 or newer") {
			t.Fatalf("a removed device, app %q: %d %+v", app, status, a)
		}
	}
	// A server that still works with such an app tells it, as before.
	alpha.srv.setOldestApp("0.1.0")
	if status, a := spare.toldWith("0.1.3", false); status != http.StatusGone || !a.Erase {
		t.Fatalf("a removed device, an app this server works with: %d %+v", status, a)
	}
	alpha.srv.setOldestApp("3.15.0")

	// A malformed version says nothing, and neither does a second one.
	for _, apps := range [][]string{{"v0.1.6"}, {""}, {"0.1.6", "0.1.6"}, {"0.1.6", "x"}} {
		if status, body := spare.sessionWith(apps, false); status != 400 || !strings.Contains(body, "Refused.") {
			t.Fatalf("version %q: %d %s", apps, status, body)
		}
	}
}

// With an old app, every sign-in that does not prove the key of a removed
// device hears the same, so no one learns who has Mohur or who left (S13).
func TestAnOldAppLearnsOnlyOfItsOwnRemoval(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	rauf := alpha.join(alpha.invite("rauf", "Rauf"), 200)
	leyla := alpha.join(alpha.invite("leyla", "Leyla"), 200)
	alpha.adminCall("people/reset", map[string]any{"username": "rauf"}, nil, 200)
	alpha.adminCall("people/remove", map[string]any{"username": "leyla", "erase": false}, nil, 200)
	alpha.srv.setOldestApp("3.15.0")
	nobody, number := *aylin, *aylin
	nobody.address = "murad@alpha.e2e.test"
	number.id = 9

	first := ""
	for name, c := range map[string]struct {
		d      *device
		forged bool
	}{
		"a device still here":                       {aylin, false},
		"a device still here, another key":          {aylin, true},
		"a device taken, another key":               {rauf, true},
		"a device of someone who left, another key": {leyla, true},
		"a person never here":                       {&nobody, false},
		"a device number never given":               {&number, false},
	} {
		status, body := c.d.sessionWith([]string{"3.14.16"}, c.forged)
		if first == "" {
			first = body
		}
		if status != http.StatusUpgradeRequired || body != first {
			t.Fatalf("%s: %d %s; another heard %s", name, status, body, first)
		}
	}
	if got := alpha.app("aylin"); got != testApp {
		t.Fatalf("an app asked to update was recorded: %q", got)
	}

	// A challenge made for another device, or none of this server's, proves
	// nothing, also with the right key.
	var ch struct {
		Nonce string `json:"nonce"`
	}
	aylin.call("POST", "/api/v1/session/challenge", map[string]any{"address": aylin.address, "device": aylin.id}, &ch, 200)
	for _, nonce := range []string{ch.Nonce, "", proto.B64(make([]byte, 32))} {
		sig := proto.Sign(rauf.auth, proto.ContextSession, alpha.domain, rauf.address, strconv.Itoa(int(rauf.id)), nonce)
		in := map[string]any{"address": rauf.address, "device": rauf.id, "nonce": nonce, "sig": sig}
		for app, want := range map[string]int{"3.14.16": http.StatusUpgradeRequired, "3.15.0": http.StatusUnauthorized} {
			d := *rauf
			d.app = app
			d.call("POST", "/api/v1/session", in, nil, want)
		}
	}
}

// When the server cannot write, as on a full disk, people hear that, and not
// that their code ran out, that they have too many devices or that a device
// is not theirs. Nothing changes, and it goes through once there is room
// (C46).
func TestAFullDiskIsNotBlamedOnTheDevice(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	laptop := aylin.addDevice()
	post := func(d *device, path string, in any) func() (int, string) {
		return func() (int, string) { return d.raw("POST", path, in) }
	}
	adminRemoves := func(username string, id uint32, want int) string {
		t.Helper()
		var p Problem
		alpha.adminCall("people/devices/remove", map[string]any{"username": username, "device": id}, &p, want)
		return p.Error
	}
	full := func(what string, want int, f func() (int, string)) {
		t.Helper()
		alpha.st.SetDiskFull(true)
		defer alpha.st.SetDiskFull(false)
		status, why := f()
		if status != want || !strings.HasPrefix(why, "The server could not ") {
			t.Fatalf("%s on a full disk: %d %q", what, status, why)
		}
	}

	full("a code", 500, post(aylin, "/api/v1/devices/link", map[string]any{}))
	full("removing a device", 500, func() (int, string) { return aylin.removeWith(laptop.id, aylin.removal(laptop.id)) })
	full("the admin removing a device", 500, func() (int, string) { return 500, adminRemoves("aylin", laptop.id, 500) })
	if got := aylin.devices(); len(got.Devices) != 2 {
		t.Fatalf("a device went though nothing was written: %+v", got)
	}

	// Adding a computer, step by step: what failed can be done again.
	code, link := aylin.showCode(200)
	pc := newComputer(alpha, "Desk")
	ask := map[string]any{"code": code}
	for k, v := range pc.keys {
		ask[k] = v
	}
	full("the code in a new computer", 500, post(pc.app, "/api/v1/devices/link/ask", ask))
	pc.ask(code, 200)
	full("Add", 500, post(aylin, "/api/v1/devices/link/approve", map[string]any{"link": link, "sig": aylin.approval(link, pc)}))
	if state, _ := pc.result(code, 200); state != "waiting" {
		t.Fatalf("the new computer is %q though nothing was written", state)
	}
	full("cancelling a code", 500, post(aylin, "/api/v1/devices/link/cancel", map[string]any{}))
	aylin.approve(link, aylin.approval(link, pc), 200)
	if state, cert := pc.result(code, 200); state != "added" {
		t.Fatalf("the new computer is %q", state)
	} else {
		pc.signedIn(cert)
	}

	// Joining: the same invite works once there is room.
	invite := alpha.invite("murad", "Murad")
	join := map[string]any{"invite": invite}
	for k, v := range newComputer(alpha, "Murad's").keys {
		join[k] = v
	}
	full("joining", 500, post(pc.app, "/api/v1/join", join))
	alpha.join(invite, 200)

	// A sign-in that must be recorded says the server could not check the
	// device, not that it is no longer part of the organization.
	full("a sign-in", 503, func() (int, string) {
		status, a := laptop.toldWith("3.15.0", false)
		return status, a.Error
	})
	if got := alpha.app("aylin"); got != testApp {
		t.Fatalf("the version recorded on a full disk is %q", got)
	}
	if status, _ := laptop.toldWith("3.15.0", false); status != 200 {
		t.Fatalf("a sign-in once there is room: %d", status)
	}

	// What is refused is still refused for what it is.
	alpha.st.SetDiskFull(true)
	defer alpha.st.SetDiskFull(false)
	nigar := newComputer(alpha, "Nigar's")
	nigar.ask(code, 403)
	if _, why := nigar.app.raw("POST", "/api/v1/join", join); !strings.Contains(why, "expired or was already used") {
		t.Fatalf("a spent invite on a full disk: %q", why)
	}
	if status, why := aylin.removeWith(99, aylin.removal(99)); status != 404 || !strings.Contains(why, "not on your account") {
		t.Fatalf("a device never there, on a full disk: %d %s", status, why)
	}
	if why := adminRemoves("aylin", 99, 404); !strings.Contains(why, "not on their account") {
		t.Fatalf("the admin removing a device never there: %s", why)
	}
	alpha.st.SetDiskFull(false)
	aylin.addDevice()
	aylin.addDevice()
	alpha.st.SetDiskFull(true)
	if status, why := aylin.raw("POST", "/api/v1/devices/link", map[string]any{}); status != 409 || !strings.Contains(why, "You have 5 devices") {
		t.Fatalf("a sixth device on a full disk: %d %s", status, why)
	}
}

// jsonPost is a request with this body, for a handler called directly.
func jsonPost(body string) *http.Request {
	r := httptest.NewRequest("POST", "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	return r
}

// A code asked by a device removed at that moment is refused as any session
// that ended, not with a count of devices.
func TestADeviceRemovedMeanwhileShowsNoCode(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	laptop := aylin.addDevice()
	aylin.remove(laptop.id, 200)
	w := httptest.NewRecorder()
	alpha.srv.linkStart(w, jsonPost("{}"), clientSession{user: "aylin", device: laptop.id})
	if w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "devices") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// A server that cannot read its records says so, to a session it gave and to
// a sign-in, and says nothing of the device.
func TestAServerThatCannotReadSaysSo(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	_, link := aylin.showCode(200)
	var ch struct {
		Nonce string `json:"nonce"`
	}
	aylin.call("POST", "/api/v1/session/challenge", map[string]any{"address": aylin.address, "device": aylin.id}, &ch, 200)
	if err := alpha.st.Close(); err != nil {
		t.Fatal(err)
	}
	sig := proto.Sign(aylin.auth, proto.ContextSession, alpha.domain, aylin.address, strconv.Itoa(int(aylin.id)), ch.Nonce)
	for name, f := range map[string]func() (int, string){
		"a list": func() (int, string) { return aylin.raw("GET", "/api/v1/devices", nil) },
		"a sign-in": func() (int, string) {
			return aylin.raw("POST", "/api/v1/session", map[string]any{"address": aylin.address, "device": aylin.id, "nonce": ch.Nonce, "sig": sig})
		},
	} {
		if status, why := f(); status != http.StatusServiceUnavailable || why != cannotCheck {
			t.Fatalf("%s: %d %s", name, status, why)
		}
	}
	// Past that first look, each call says it too: none takes a failed read
	// for a code that ran out.
	c := clientSession{user: "aylin", device: aylin.id}
	for name, f := range map[string]func(http.ResponseWriter){
		"the waiting code": func(w http.ResponseWriter) { alpha.srv.linkWaiting(w, nil, c) },
		"Add": func(w http.ResponseWriter) {
			alpha.srv.linkApprove(w, jsonPost(`{"link":"`+link+`","sig":"x"}`), c)
		},
	} {
		w := httptest.NewRecorder()
		if f(w); w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "The server could not ") {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

// A record that does not read says nothing of whose device it is: not that
// the server does not know it, that it was removed, or that it was not added.
func TestABrokenRecordIsNotAnAnswerAboutTheDevice(t *testing.T) {
	const domain = "alpha.e2e.test"
	dir := t.TempDir()
	open := func() *store.Store {
		t.Helper()
		st, err := store.Open(dir, filepath.Join(dir, "instance.key"))
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	st := open()
	code, err := st.NewSetupCode()
	if err != nil {
		t.Fatal(err)
	}
	seed := store.NewSeed()
	if _, err := st.FinishSetup(store.Setup{Code: code, OrgName: "Alpha LLC", Domain: domain, Server: "mohur." + domain,
		Username: "admin", Password: "correct horse battery staple", Seed: seed, TOTP: store.TOTP(seed, time.Now())}); err != nil {
		t.Fatal(err)
	}
	keys := map[string]ed25519.PrivateKey{}
	for _, user := range []string{"aylin", "leyla"} {
		pub, key, _ := ed25519.GenerateKey(rand.Reader)
		invite, _, err := st.Invite(user, user)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Redeem(store.Join{Code: invite, Label: "Laptop", IdentityKey: randomB64(33, 5), AuthKey: proto.B64(pub)}, func(*proto.DeviceCert) {}); err != nil {
			t.Fatal(err)
		}
		keys[user] = key
	}
	added, link, err := st.NewLink("aylin", 1)
	if err != nil {
		t.Fatal(err)
	}
	newPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := st.AskLink(added, store.Join{Label: "Desk", IdentityKey: randomB64(33, 5), AuthKey: proto.B64(newPub)}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApproveLink("aylin", 1, link.ID, func(c *proto.DeviceCert) { c.Sig = "signed" }); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Remove("leyla", "admin", false); err != nil {
		t.Fatal(err)
	}
	var h http.Handler
	post := func(path string, in any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(in)
		r := jsonPost(string(b))
		r.URL.Path = path
		r.Header.Set(AppHeader, testApp)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	result := func() (int, string) {
		w := post("/api/v1/devices/link/result", map[string]any{"code": domain + "/" + added, "authKey": proto.B64(newPub)})
		return w.Code, w.Body.String()
	}
	signIn := func(user string) (int, string) {
		t.Helper()
		var ch struct {
			Nonce string `json:"nonce"`
		}
		address := user + "@" + domain
		_ = json.Unmarshal(post("/api/v1/session/challenge", map[string]any{"address": address, "device": 1}).Body.Bytes(), &ch)
		w := post("/api/v1/session", map[string]any{"address": address, "device": 1, "nonce": ch.Nonce, "sig": proto.Sign(keys[user], proto.ContextSession, domain, address, "1", ch.Nonce)})
		return w.Code, w.Body.String()
	}
	h = New(st, nil, slog.New(slog.DiscardHandler)).Handler()
	if status, body := result(); status != 200 || !strings.Contains(body, "added") {
		t.Fatalf("the new computer before: %d %s", status, body)
	}
	for user, want := range map[string]int{"aylin": 200, "leyla": 410} {
		if status, body := signIn(user); status != want {
			t.Fatalf("%s before: %d %s", user, status, body)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := bolt.Open(filepath.Join(dir, "mohur.db"), 0o600, &bolt.Options{Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		return errors.Join(tx.Bucket([]byte("people")).Put([]byte("aylin"), []byte("{not json")), tx.Bucket([]byte("left")).Put([]byte("leyla"), []byte("{not json")))
	})
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	st = open()
	defer func() { _ = st.Close() }()
	h = New(st, nil, slog.New(slog.DiscardHandler)).Handler()
	if status, body := result(); status != http.StatusServiceUnavailable || !strings.Contains(body, cannotCheck) {
		t.Fatalf("the new computer with a broken record: %d %s", status, body)
	}
	for _, user := range []string{"aylin", "leyla"} {
		if status, body := signIn(user); status != http.StatusServiceUnavailable || !strings.Contains(body, cannotCheck) {
			t.Fatalf("%s with a broken record: %d %s", user, status, body)
		}
	}
}
