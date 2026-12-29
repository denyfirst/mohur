package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// computer is a new computer being added to someone's account: the keys its
// app makes, and nothing else yet.
type computer struct {
	t    testing.TB
	auth ed25519.PrivateKey
	keys map[string]any
	app  *device // asks as an app with no session
}

func newComputer(o *org, label string) *computer {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	return &computer{t: o.lab.t, auth: priv, app: &device{org: o, http: o.lab.client(nil), app: testApp},
		keys: map[string]any{"label": label, "identityKey": randomB64(33, 5), "authKey": proto.B64(pub), "registrationId": 1240,
			"signedPreKey": map[string]any{"id": 1, "pub": randomB64(33, 5), "sig": randomB64(64, 0)},
			"kyberPreKey":  map[string]any{"id": 1, "pub": randomB64(1569, 8), "sig": randomB64(64, 0)},
			"preKeys":      []map[string]any{{"id": 1, "pub": randomB64(33, 5)}}}}
}

// ask sends the computer's keys with a code, changed by change first.
func (c *computer) ask(code string, want int, change ...func(map[string]any)) {
	c.t.Helper()
	in := map[string]any{"code": code}
	for k, v := range c.keys {
		in[k] = v
	}
	for _, f := range change {
		f(in)
	}
	c.app.call("POST", "/api/v1/devices/link/ask", in, nil, want)
}

func (c *computer) result(code string, want int) (string, proto.DeviceCert) {
	c.t.Helper()
	var res struct {
		State string           `json:"state"`
		Cert  proto.DeviceCert `json:"cert"`
	}
	c.app.call("POST", "/api/v1/devices/link/result", map[string]any{"code": code, "authKey": c.keys["authKey"]}, &res, want)
	return res.State, res.Cert
}

// signedIn is the computer as a device of the person, once it has its
// certificate, signed in.
func (c *computer) signedIn(cert proto.DeviceCert) *device {
	c.t.Helper()
	d := &device{org: c.app.org, address: cert.Address, id: cert.Device, auth: c.auth, http: c.app.http, cert: cert, app: testApp}
	d.signIn(200)
	return d
}

type waitingLink struct {
	Link    string `json:"link"`
	Expires int64  `json:"expires"`
	Asked   *struct {
		Label       string `json:"label"`
		IdentityKey string `json:"identityKey"`
		AuthKey     string `json:"authKey"`
	} `json:"asked"`
}

func (d *device) showCode(want int) (code, link string) {
	d.org.lab.t.Helper()
	var res struct {
		Code string `json:"code"`
		Link string `json:"link"`
	}
	d.call("POST", "/api/v1/devices/link", map[string]any{}, &res, want)
	return res.Code, res.Link
}

func (d *device) waiting(want int) waitingLink {
	d.org.lab.t.Helper()
	var w waitingLink
	d.call("GET", "/api/v1/devices/link", nil, &w, want)
	return w
}

// approval is what an app signs to approve c: by default with d's own key,
// over what c sent.
func (d *device) approval(link string, c *computer) string {
	return proto.Sign(d.auth, proto.ContextLink, link, d.address, c.keys["label"].(string), c.keys["identityKey"].(string), c.keys["authKey"].(string))
}

func (d *device) approve(link, sig string, want int) uint32 {
	d.org.lab.t.Helper()
	var res struct {
		Device uint32 `json:"device"`
	}
	d.call("POST", "/api/v1/devices/link/approve", map[string]any{"link": link, "sig": sig}, &res, want)
	return res.Device
}

type ownDevices struct {
	Devices []struct {
		ID      uint32 `json:"id"`
		Label   string `json:"label"`
		AddedBy uint32 `json:"addedBy"`
		This    bool   `json:"this"`
	} `json:"devices"`
}

func (d *device) devices() ownDevices {
	d.org.lab.t.Helper()
	var out ownDevices
	d.call("GET", "/api/v1/devices", nil, &out, 200)
	return out
}

// freshContact is d's view of address after its server read every partner's
// list again.
func (d *device) freshContact(address string) proto.Person {
	d.org.lab.t.Helper()
	var res struct {
		People []proto.Person `json:"people"`
	}
	d.call("GET", "/api/v1/contacts?fresh=1", nil, &res, 200)
	for _, p := range res.People {
		if p.Address == address {
			return p
		}
	}
	return proto.Person{}
}

// directoryNow is the directory version d's server gives with its mail.
func (d *device) directoryNow() int64 {
	d.org.lab.t.Helper()
	var res inboxAnswer
	d.call("GET", "/api/v1/inbox", nil, &res, 200)
	return res.Directory
}

// waitForChange waits until d's server says its directory changed since was,
// as it does when a partner tells it.
func (d *device) waitForChange(was int64, what string) {
	t := d.org.lab.t
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for d.directoryNow() <= was {
		if time.Now().After(deadline) {
			t.Fatal(d.address + " was not told " + what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func deviceIDs(p proto.Person) []uint32 {
	var out []uint32
	for _, c := range p.Devices {
		out = append(out, c.Device)
	}
	return out
}

func sameIDs(a []uint32, b ...uint32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A person adds a computer with a code from a device they use: the new
// computer sends its keys with the code, the device that showed it approves
// with a signature, and the new computer takes a certificate, signs in and
// gets mail. Colleagues and partners see it.
func TestAddingAComputerWithACode(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	nigar := alpha.join(alpha.invite("nigar", "Nigar"), 200)
	kamran := beta.join(beta.invite("kamran", "Kamran"), 200)
	connect(t, alpha, beta)
	alpha.access("beta.e2e.test", []string{"aylin"}, 200)
	beta.access("alpha.e2e.test", []string{"kamran"}, 200)
	quiet(t, alpha, beta)

	code, link := aylin.showCode(200)
	if !strings.HasPrefix(code, "alpha.e2e.test/") || link == "" {
		t.Fatalf("code %q, link %q", code, link)
	}
	if w := aylin.waiting(200); w.Link != link || w.Asked != nil || w.Expires == 0 {
		t.Fatalf("before anyone asked: %+v", w)
	}
	aylin.approve(link, "", 404)

	pc := newComputer(alpha, "DESKTOP-7Q2")
	pc.ask(strings.ToLower(code), 200)
	if state, _ := pc.result(code, 200); state != "waiting" {
		t.Fatalf("before the approval: %q", state)
	}
	// The code is spent: a second computer is refused, and hears nothing of
	// the first one's.
	other := newComputer(alpha, "Other")
	other.ask(code, 403)
	other.result(code, 403)
	w := aylin.waiting(200)
	if w.Asked == nil || w.Asked.Label != "DESKTOP-7Q2" || w.Asked.IdentityKey != pc.keys["identityKey"] || w.Asked.AuthKey != pc.keys["authKey"] {
		t.Fatalf("what aylin is asked: %+v", w.Asked)
	}
	// Only aylin's own signature over exactly what the computer sent counts,
	// for this link, from the device that showed the code.
	aylin.approve(link, proto.Sign(nigar.auth, proto.ContextLink, link, aylin.address, "DESKTOP-7Q2", pc.keys["identityKey"].(string), pc.keys["authKey"].(string)), 403)
	aylin.approve(link, proto.Sign(aylin.auth, proto.ContextLink, link, aylin.address, "Other", pc.keys["identityKey"].(string), pc.keys["authKey"].(string)), 403)
	aylin.approve(link, proto.Sign(aylin.auth, proto.ContextSession, link, aylin.address, "DESKTOP-7Q2", pc.keys["identityKey"].(string), pc.keys["authKey"].(string)), 403)
	aylin.approve(link, "not a signature", 403)
	aylin.approve("another", aylin.approval("another", pc), 404)
	nigar.approve(link, nigar.approval(link, pc), 404)
	nigar.waiting(404)
	if p, _ := alpha.st.Person("aylin"); len(p.Devices) != 1 {
		t.Fatalf("a refused approval added a device: %+v", p.Devices)
	}

	kamran.freshContact(aylin.address)
	local, partner := nigar.directoryNow(), kamran.directoryNow()
	id := aylin.approve(link, aylin.approval(link, pc), 200)
	state, cert := pc.result(code, 200)
	if state != "added" || cert.Device != id || id <= aylin.id || cert.Address != aylin.address || cert.AuthKey != pc.keys["authKey"] || cert.Check(alpha.key, alpha.domain) != nil {
		t.Fatalf("the new computer got %q %+v", state, cert)
	}
	laptop := pc.signedIn(cert)
	aylin.approve(link, aylin.approval(link, pc), 404)
	pc.ask(code, 403)
	aylin.waiting(404)

	// The person's own list says who approved whom.
	list := aylin.devices()
	if len(list.Devices) != 2 || !list.Devices[0].This || list.Devices[1].This ||
		list.Devices[1].ID != id || list.Devices[1].Label != "DESKTOP-7Q2" || list.Devices[1].AddedBy != aylin.id || list.Devices[0].AddedBy != 0 {
		t.Fatalf("aylin's devices %+v", list)
	}
	if l := laptop.devices(); l.Devices[0].This || !l.Devices[1].This {
		t.Fatalf("the laptop's view %+v", l)
	}
	// Colleagues and partners hear of it at once, see it and write to it.
	if nigar.directoryNow() <= local {
		t.Fatal("apps here were not told of the new computer")
	}
	if got := deviceIDs(nigar.contact(aylin.address)); !sameIDs(got, aylin.id, id) {
		t.Fatalf("nigar sees %v", got)
	}
	kamran.waitForChange(partner, "of aylin's new computer")
	if got := deviceIDs(kamran.contact(aylin.address)); !sameIDs(got, aylin.id, id) {
		t.Fatalf("kamran sees %v", got)
	}
	body := randomB64(64, 0)
	kamran.sendAll(200, envTo(aylin, body), envTo(laptop, body))
	if got := laptop.inbox(); len(got) != 1 || got[0].Body != body || got[0].ToDevice != id {
		t.Fatalf("the laptop got %+v", got)
	}
}

// What a new computer sends, and the calls around a code, are refused when
// out of shape, for another organization or for a code nobody made.
func TestLinkCodesRefuseBadInput(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	// Asks are limited to ten a minute from one place; the clock moves on
	// so that every refusal here is the one under test.
	clock := &testClock{t: time.Now()}
	alpha.srv.SetClock(clock.Now)
	alpha.st.SetClock(clock.Now)
	defer alpha.srv.SetClock(time.Now)
	defer alpha.st.SetClock(time.Now)
	step := func() { clock.Add(7 * time.Second) }
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	code, link := aylin.showCode(200)
	pc := newComputer(alpha, "DESKTOP-7Q2")

	for name, change := range map[string]func(map[string]any){
		"no domain":            func(in map[string]any) { in["code"] = strings.TrimPrefix(code, "alpha.e2e.test/") },
		"another domain":       func(in map[string]any) { in["code"] = strings.Replace(code, "alpha.", "beta.", 1) },
		"no name":              func(in map[string]any) { in["label"] = " " },
		"a control in a name":  func(in map[string]any) { in["label"] = "DESKTOP\u202e" },
		"a bad identity key":   func(in map[string]any) { in["identityKey"] = randomB64(32, 5) },
		"a bad sign-in key":    func(in map[string]any) { in["authKey"] = randomB64(31, 0) },
		"no registration id":   func(in map[string]any) { in["registrationId"] = 0 },
		"an unsigned prekey":   func(in map[string]any) { in["signedPreKey"] = map[string]any{"id": 1, "pub": randomB64(33, 5)} },
		"too many prekeys":     func(in map[string]any) { in["preKeys"] = make([]map[string]any, store.MaxPreKeys+1) },
		"an unknown field":     func(in map[string]any) { in["admin"] = true },
		"an invite's spelling": func(in map[string]any) { in["invite"] = in["code"]; delete(in, "code") },
	} {
		t.Run(name, func(t *testing.T) { step(); pc.ask(code, 400, change) })
	}
	step()
	pc.ask("alpha.e2e.test/"+store.RandomCode(15), 403)
	// None of that spent the code.
	if w := aylin.waiting(200); w.Asked != nil {
		t.Fatalf("a refused ask was kept: %+v", w.Asked)
	}

	// The other calls take only their own fields.
	aylin.call("POST", "/api/v1/devices/link", map[string]any{"by": 9}, nil, 400)
	aylin.call("POST", "/api/v1/devices/link/approve", map[string]any{"link": link, "sig": "x", "device": 9}, nil, 400)
	aylin.call("POST", "/api/v1/devices/link/cancel", map[string]any{"link": link}, nil, 400)
	pc.app.call("POST", "/api/v1/devices/link/result", map[string]any{"code": strings.Replace(code, "alpha.", "beta.", 1), "authKey": pc.keys["authKey"]}, nil, 400)
	pc.app.call("POST", "/api/v1/devices/link/result", map[string]any{"code": code}, nil, 403)
	step()
	req, _ := http.NewRequest("POST", alpha.url("/api/v1/devices/link/ask"), strings.NewReader(`{"code":"`+code+`"}`))
	if resp, err := pc.app.http.Do(req); err != nil || resp.StatusCode != 400 {
		t.Fatalf("an ask without a JSON type: %v %v", resp, err)
	} else {
		resp.Body.Close()
	}

	// Without a session, nothing of the person's.
	signedOut := &device{org: alpha, http: l.client(nil), app: testApp}
	signedOut.call("POST", "/api/v1/devices/link", map[string]any{}, nil, 401)
	signedOut.call("GET", "/api/v1/devices/link", nil, nil, 401)
	signedOut.call("GET", "/api/v1/devices", nil, nil, 401)
	signedOut.call("POST", "/api/v1/devices/link/approve", map[string]any{"link": link, "sig": "x"}, nil, 401)
	signedOut.call("POST", "/api/v1/devices/remove", map[string]any{"device": aylin.id}, nil, 401)

	// An app too old for the server is asked to update before its keys are
	// taken.
	old := newComputer(alpha, "Old")
	old.app.app = "0.0.1"
	step()
	old.ask(code, 426)
	if w := aylin.waiting(200); w.Asked != nil {
		t.Fatal("an old app spent the code")
	}

	// Five devices are the most; then no code is made, and one made before
	// adds no sixth.
	for range proto.MaxDevices - 1 {
		aylin.addDevice()
	}
	aylin.showCode(409)
	step()
	newComputer(alpha, "Sixth").ask(code, 403)
}

// C11: a code entered on the other screen was said to have expired, though it
// worked. Now both screens say what it is and where it goes, and it still
// works there.
func TestACodeEnteredOnTheOtherScreenSaysWhereItGoes(t *testing.T) {
	alpha := newLab(t).start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	invite := alpha.invite("murad", "Murad")
	code, _ := aylin.showCode(200)
	pc := newComputer(alpha, "PC")
	join := func(with string) (int, string) {
		in := map[string]any{"invite": with}
		for k, v := range pc.keys {
			in[k] = v
		}
		return pc.app.raw("POST", "/api/v1/join", in)
	}
	ask := func(with string) (int, string) {
		in := map[string]any{"code": with}
		for k, v := range pc.keys {
			in[k] = v
		}
		return pc.app.raw("POST", "/api/v1/devices/link/ask", in)
	}
	const (
		isLink   = `That is a code from another of your computers, not an invite. Choose "I use Mohur on another computer" and enter it there.`
		isInvite = `That is an invite, not a code from another computer. Choose "I have an invite instead" and enter it there.`
	)
	if status, msg := join(code); status != http.StatusForbidden || msg != isLink {
		t.Fatalf("a device code as an invite: %d %q", status, msg)
	}
	if status, msg := ask(invite); status != http.StatusForbidden || msg != isInvite {
		t.Fatalf("an invite as a device code: %d %q", status, msg)
	}

	// Neither was spent. Once used, each is only that on both screens.
	pc.ask(code, 200)
	alpha.join(invite, 200)
	if status, msg := join(code); status != http.StatusForbidden || !strings.Contains(msg, "expired or was already used") {
		t.Fatalf("a used device code as an invite: %d %q", status, msg)
	}
	if status, msg := ask(invite); status != http.StatusForbidden || !strings.Contains(msg, "expired or was already used") {
		t.Fatalf("a used invite as a device code: %d %q", status, msg)
	}
}

// A code works for ten minutes, until a newer one replaces it or the device
// that showed it cancels it; a computer that asked with it then hears no.
func TestALinkCodeRunsOutOrIsCancelled(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	clock := &testClock{t: time.Now()}
	alpha.srv.SetClock(clock.Now)
	alpha.st.SetClock(clock.Now)
	defer alpha.srv.SetClock(time.Now)
	defer alpha.st.SetClock(time.Now)
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)

	// The device that showed a code hears at once that a computer asked, if
	// it waits for mail. Nothing else here could wake it.
	code, _ := aylin.showCode(200)
	woke := make(chan struct{}, 1)
	go func() {
		aylin.call("GET", "/api/v1/inbox?wait=1", nil, nil, 200)
		woke <- struct{}{}
	}()
	time.Sleep(300 * time.Millisecond)
	select {
	case <-woke:
		t.Fatal("woken before anyone asked")
	default:
	}
	newComputer(alpha, "Prompt").ask(code, 200)
	select {
	case <-woke:
	case <-time.After(10 * time.Second):
		t.Fatal("the device that showed the code was not woken")
	}

	code, _ = aylin.showCode(200)
	clock.Add(store.LinkLifetime)
	aylin.signIn(200)
	newComputer(alpha, "Late").ask(code, 403)
	aylin.waiting(404)

	code, link := aylin.showCode(200)
	pc := newComputer(alpha, "Slow")
	pc.ask(code, 200)
	clock.Add(store.LinkLifetime)
	aylin.signIn(200)
	aylin.approve(link, aylin.approval(link, pc), 404)
	pc.result(code, 403)

	code, link = aylin.showCode(200)
	pc = newComputer(alpha, "Cancelled")
	pc.ask(code, 200)
	aylin.call("POST", "/api/v1/devices/link/cancel", map[string]any{}, nil, 200)
	pc.result(code, 403)
	aylin.waiting(404)
	aylin.approve(link, aylin.approval(link, pc), 404)

	older, _ := aylin.showCode(200)
	newer, _ := aylin.showCode(200)
	newComputer(alpha, "Older").ask(older, 403)
	newComputer(alpha, "Newer").ask(newer, 200)
	if p, _ := alpha.st.Person("aylin"); len(p.Devices) != 1 {
		t.Fatalf("aylin has %d devices", len(p.Devices))
	}
}

// An invite has tries of its own, so nobody at the same address keeps the one
// it was made for from joining (S17).
func TestAnInviteHasTriesOfItsOwn(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	clock := &testClock{t: time.Now()}
	alpha.srv.SetClock(clock.Now)
	alpha.st.SetClock(clock.Now)
	invite := alpha.invite("aylin", "Aylin")
	for range 10 {
		alpha.join("alpha.e2e.test/"+store.RandomCode(15), 403)
	}
	alpha.join("alpha.e2e.test/"+store.RandomCode(15), 400)
	alpha.join(invite, 200)
	// Used, it is still known, and has nine more.
	for range 9 {
		alpha.join(invite, 403)
	}
	alpha.join(invite, 400)
}

// Making codes, spending them and reading what became of them are each
// limited, so no one can try codes or make the server hold many. A code this
// server made has tries of its own, so nobody at the same address keeps a new
// computer from being added (S17).
func TestLinkCodesAreLimited(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	clock := &testClock{t: time.Now()}
	alpha.srv.SetClock(clock.Now)
	alpha.st.SetClock(clock.Now)
	defer alpha.srv.SetClock(time.Now)
	defer alpha.st.SetClock(time.Now)
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)

	for range linksPerMinute {
		aylin.showCode(200)
	}
	aylin.showCode(400)
	clock.Add(time.Minute)
	code, _ := aylin.showCode(200)

	pc := newComputer(alpha, "DESKTOP-7Q2")
	for range 10 {
		pc.ask("alpha.e2e.test/"+store.RandomCode(15), 403)
	}
	wrong := "alpha.e2e.test/" + store.RandomCode(15)
	pc.ask(wrong, 400)
	for range 10 {
		pc.ask(code, 200)
	}
	pc.ask(code, 400)
	for range 60 {
		pc.result(wrong, 403)
	}
	pc.result(wrong, 400)
	for range 60 {
		if state, _ := pc.result(code, 200); state != "waiting" {
			t.Fatalf("the code's own computer hears %q", state)
		}
	}
	pc.result(code, 400)
	clock.Add(time.Minute)
	aylin.signIn(200)
	pc.ask(code, 200)
	pc.ask(wrong, 403)
	if state, _ := pc.result(code, 200); state != "waiting" {
		t.Fatalf("after a minute: %q", state)
	}
}

// Someone who cannot add another computer hears so before a code is made, and
// why: they used every number, or added as many as one can in a day (F31, F32).
func TestNoCodeForSomeoneWhoCanAddNone(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	clock := &testClock{t: time.Now()}
	alpha.srv.SetClock(clock.Now)
	alpha.st.SetClock(clock.Now)
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	add := func(after time.Duration) {
		t.Helper()
		clock.Add(after)
		aylin.signIn(200)
		aylin.remove(aylin.addDevice().id, 200)
	}
	refused := func(path string, in map[string]any, words string) {
		t.Helper()
		if status, why := aylin.raw("POST", path, in); status != 409 || !strings.Contains(why, words) {
			t.Fatalf("%s: %d %q", path, status, why)
		}
	}
	const tomorrow = "You added 10 computers in the last day, the most one person can. Add the next one tomorrow."
	for range store.AddsPerDay - 1 {
		add(time.Second)
	}
	// One that waits to be approved when the day's last is added.
	code, link := aylin.showCode(200)
	pc := newComputer(alpha, "DESKTOP-7Q2")
	pc.ask(code, 200)
	add(time.Second)
	refused("/api/v1/devices/link/approve", map[string]any{"link": link, "sig": aylin.approval(link, pc)}, tomorrow)
	refused("/api/v1/devices/link", map[string]any{}, tomorrow)
	if got := aylin.devices(); len(got.Devices) != 1 {
		t.Fatalf("%d devices", len(got.Devices))
	}
	if n := strings.Count(alpha.logs.String(), `msg="a computer was not added: this person added as many as one can in a day" person=aylin`); n != 2 {
		t.Fatalf("logged %d times", n)
	}
	clock.Add(24 * time.Hour)
	aylin.signIn(200)
	aylin.showCode(200)

	for {
		p, err := alpha.st.Person("aylin")
		if err != nil {
			t.Fatal(err)
		}
		if p.NextDevice > proto.MaxDeviceID {
			break
		}
		add(3 * time.Hour)
	}
	refused("/api/v1/devices/link", map[string]any{}, "Every device number for you is used, so no more computers can be added.")
}

// A person removes a device from any of theirs, that one too, and the admin
// may remove one; the last stays. A removed device is signed out at once,
// its mail is dropped, colleagues and partners stop seeing it, and when it
// signs in it hears it was removed and deletes what it holds, also after its
// person left.
func TestRemovingADevice(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	laptop, desk := aylin.addDevice(), aylin.addDevice()
	nigar := alpha.join(alpha.invite("nigar", "Nigar"), 200)
	kamran := beta.join(beta.invite("kamran", "Kamran"), 200)
	connect(t, alpha, beta)
	alpha.access("beta.e2e.test", []string{"aylin"}, 200)
	beta.access("alpha.e2e.test", []string{"kamran"}, 200)
	quiet(t, alpha, beta)
	body := randomB64(64, 0)
	nigar.sendAll(200, envTo(aylin, body), envTo(laptop, body), envTo(desk, body))
	if got := deviceIDs(kamran.freshContact(aylin.address)); !sameIDs(got, aylin.id, laptop.id, desk.id) {
		t.Fatalf("kamran sees %v", got)
	}

	local, partner := nigar.directoryNow(), kamran.directoryNow()

	// Only one's own devices, in shape.
	nigar.remove(laptop.id, 404)
	aylin.remove(desk.id+7, 404)
	aylin.call("POST", "/api/v1/devices/remove", map[string]any{"device": "two"}, nil, 400)
	aylin.call("POST", "/api/v1/devices/remove", map[string]any{"device": laptop.id, "user": "nigar"}, nil, 400)

	aylin.remove(laptop.id, 200)
	laptop.call("GET", "/api/v1/contacts", nil, nil, 401)
	status, a := laptop.signInAnswer()
	if status != 410 || !a.Erase || !strings.HasPrefix(a.Error, "This computer was removed from your Mohur account on ") {
		t.Fatalf("the removed laptop signing in: %d %+v", status, a)
	}
	(&device{org: alpha, address: aylin.address, id: laptop.id, auth: desk.auth, http: l.client(nil), app: testApp}).signIn(401)
	if got, _ := alpha.st.Inbox("aylin", laptop.id, 10, store.MaxQueuedBytes); len(got) != 0 {
		t.Fatalf("the removed laptop's mail stayed: %d", len(got))
	}
	if len(aylin.inbox()) != 1 || len(desk.inbox()) != 1 {
		t.Fatal("the other devices' mail went with it")
	}
	if nigar.directoryNow() <= local {
		t.Fatal("apps here were not told of the removal")
	}
	if got := deviceIDs(nigar.contact(aylin.address)); !sameIDs(got, aylin.id, desk.id) {
		t.Fatalf("nigar sees %v", got)
	}
	kamran.waitForChange(partner, "of the removal")
	if got := deviceIDs(kamran.contact(aylin.address)); !sameIDs(got, aylin.id, desk.id) {
		t.Fatalf("kamran sees %v", got)
	}
	// Mail sent to it from here is refused as a change; a partner's for it
	// is taken and dropped.
	nigar.sendAll(409, envTo(aylin, body), envTo(laptop, body))
	kamran.sendAll(200, envTo(aylin, body), envTo(laptop, body))
	if got, _ := alpha.st.Inbox("aylin", laptop.id, 10, store.MaxQueuedBytes); len(got) != 0 {
		t.Fatal("a partner's mail for the removed laptop waits")
	}

	// "Remove this computer".
	desk.remove(desk.id, 200)
	desk.call("GET", "/api/v1/inbox", nil, nil, 401)
	if status, a := desk.signInAnswer(); status != 410 || !a.Erase {
		t.Fatalf("the desk signing in: %d %+v", status, a)
	}
	// The last one stays.
	aylin.remove(aylin.id, 409)

	// The admin removes one, never the last.
	spare := aylin.addDevice()
	alpha.adminCall("people/devices/remove", map[string]any{"username": "aylin", "device": spare.id, "why": "x"}, nil, 400)
	alpha.adminCall("people/devices/remove", map[string]any{"username": "nobody", "device": 1}, nil, 404)
	alpha.adminCall("people/devices/remove", map[string]any{"username": "nigar", "device": spare.id}, nil, 404)
	alpha.adminCall("people/devices/remove", map[string]any{"username": "aylin", "device": spare.id}, nil, 200)
	if status, a := spare.signInAnswer(); status != 410 || !a.Erase {
		t.Fatalf("the spare signing in: %d %+v", status, a)
	}
	alpha.adminCall("people/devices/remove", map[string]any{"username": "aylin", "device": aylin.id}, nil, 409)
	var people []personView
	alpha.adminCall("people", nil, &people, 200)
	for _, p := range people {
		if p.Username == "aylin" && (len(p.Devices) != 1 || p.Devices[0].ID != aylin.id) {
			t.Fatalf("the People page shows %+v", p.Devices)
		}
	}
	// Signed out, the admin removes nothing.
	signedOut := &org{lab: l, domain: alpha.domain, server: alpha.server, admin: l.client(nil)}
	signedOut.adminCall("people/devices/remove", map[string]any{"username": "aylin", "device": aylin.id}, nil, 401)

	// After aylin leaves, each removed device still hears its own words and
	// deletes what it holds; the device she left with hears that she left,
	// and keeps her conversations, as the organization chose.
	alpha.adminCall("people/remove", map[string]any{"username": "aylin", "erase": false}, nil, 200)
	for _, d := range []*device{laptop, desk, spare} {
		if status, a := d.signInAnswer(); status != 410 || !a.Erase || !strings.HasPrefix(a.Error, "This computer was removed") {
			t.Fatalf("device %d after aylin left: %d %+v", d.id, status, a)
		}
	}
	if status, a := aylin.signInAnswer(); status != 410 || a.Erase || !strings.Contains(a.Error, "removed you from Mohur") {
		t.Fatalf("the device she left with: %d %+v", status, a)
	}
}
