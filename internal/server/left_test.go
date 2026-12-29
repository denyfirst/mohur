package server

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// answer is what a refusal carries: its words, and whether a removed app
// must delete what it holds.
type answer struct {
	// Held is what an app removed by another of its person's devices is told.
	Held *struct {
		Days int    `json:"days"`
		Text string `json:"text"`
	} `json:"held"`
	Error string `json:"error"`
	Erase bool   `json:"erase"`
	// Waits says that the message is refused only for now, for that reason.
	Waits bool `json:"waits"`
}

// toldToWait makes a client call that is refused for now with 503 and words
// the app shows with the message that waits (C156), and returns them.
func (d *device) toldToWait(method, path string, in any) string {
	d.org.lab.t.Helper()
	code, a := d.answer(method, path, in)
	if code != http.StatusServiceUnavailable || !a.Waits || a.Error == "" {
		d.org.lab.t.Fatalf("%s %s: %d %+v, want to be told why the message waits", method, path, code, a)
	}
	return a.Error
}

// raw makes a client call and returns its status and error text, whatever
// they are.
func (d *device) raw(method, path string, in any) (int, string) {
	d.org.lab.t.Helper()
	code, a := d.answer(method, path, in)
	return code, a.Error
}

// answer makes a client call and returns its status and what it carried.
func (d *device) answer(method, path string, in any) (int, answer) {
	d.org.lab.t.Helper()
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, d.org.url(path), body)
	if d.token != "" {
		req.Header.Set("Authorization", "Bearer "+d.token)
	}
	req.Header.Set(AppHeader, testApp)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := d.http.Do(req)
	if err != nil {
		d.org.lab.t.Fatal(err)
	}
	defer resp.Body.Close()
	var a answer
	_ = json.NewDecoder(resp.Body).Decode(&a)
	return resp.StatusCode, a
}

// signInRaw signs in with the device's key and returns what the server said.
func (d *device) signInRaw() (int, string) {
	d.org.lab.t.Helper()
	code, a := d.signInAnswer()
	return code, a.Error
}

// signInAnswer signs in with the device's key and returns all it was told.
func (d *device) signInAnswer() (int, answer) {
	d.org.lab.t.Helper()
	var ch struct {
		Nonce string `json:"nonce"`
	}
	d.call("POST", "/api/v1/session/challenge", map[string]any{"address": d.address, "device": d.id}, &ch, 200)
	sig := proto.Sign(d.auth, proto.ContextSession, d.org.domain, d.address, strconv.Itoa(int(d.id)), ch.Nonce)
	return d.answer("POST", "/api/v1/session", map[string]any{"address": d.address, "device": d.id, "nonce": ch.Nonce, "sig": sig})
}

// leftSeen returns the departures a device's contacts carry.
func (d *device) leftSeen(fresh bool) []proto.Departure {
	d.org.lab.t.Helper()
	var res struct {
		People []proto.Person    `json:"people"`
		Left   []proto.Departure `json:"left"`
	}
	path := "/api/v1/contacts"
	if fresh {
		path += "?fresh=1"
	}
	d.call("GET", path, nil, &res, 200)
	for _, p := range res.People {
		if p.Left != nil || len(p.Devices) == 0 {
			d.org.lab.t.Fatalf("a person without a device among the people: %+v", p)
		}
	}
	return res.Left
}

func (d *device) sendFile(to *device, blob string, want int) {
	d.org.lab.t.Helper()
	d.call("POST", "/api/v1/send", map[string]any{"envelopes": []map[string]any{{"to": to.address, "toDevice": to.id, "type": 2, "body": randomB64(64, 0), "blobs": []string{blob}}}}, nil, want)
}

// When someone leaves, colleagues and the partners who could write with them
// are told, signed by the organization; no other partner hears of them. The
// person's device alone is told it was removed. Messages, keys and files for
// them are refused with the reason, and their user name is never given again.
func TestSomeoneWhoLeavesIsShownAsLeftOnlyToThoseWhoKnewThem(t *testing.T) {
	l := newLab(t)
	alpha, beta, gamma := l.start("alpha.e2e.test"), l.start("beta.e2e.test"), l.start("gamma.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	alpha.invite("nigar", "Nigar")
	kamran := beta.join(beta.invite("kamran", "Kamran"), 200)
	bahar := beta.join(beta.invite("bahar", "Bahar"), 200)
	leyla := gamma.join(gamma.invite("leyla", "Leyla"), 200)
	connect(t, alpha, beta)
	connect(t, alpha, gamma)
	alpha.access("beta.e2e.test", []string{"aylin", "murad"}, 200)
	alpha.access("gamma.e2e.test", []string{"murad"}, 200)
	beta.access("alpha.e2e.test", []string{"kamran"}, 200)
	gamma.access("alpha.e2e.test", []string{"leyla"}, 200)
	quiet(t, alpha, beta, gamma)

	// Before: files both ways, and Kamran knows Aylin.
	kamran.send(aylin, 200)
	fromAylin := aylin.upload(murad.address, []byte("a file Aylin sent before she left"))
	aylin.sendFile(murad, fromAylin, 200)
	toAylin := murad.upload(aylin.address, []byte("a file waiting for Aylin"))
	murad.sendFile(aylin, toAylin, 200)
	if got := kamran.leftSeen(true); len(got) != 0 {
		t.Fatalf("departures before anyone left: %+v", got)
	}

	var res struct {
		Left bool `json:"left"`
	}
	alpha.adminCall("people/remove", map[string]any{"username": "aylin", "erase": false}, &res, 200)
	if !res.Left {
		t.Fatal("removing someone who joined was not recorded as leaving")
	}
	alpha.adminCall("people/remove", map[string]any{"username": "nigar", "erase": false}, &res, 200)
	if res.Left {
		t.Fatal("withdrawing an invite was recorded as leaving")
	}
	alpha.adminCall("people/remove", map[string]any{"username": "nobody", "erase": false}, nil, 400)
	quiet(t, alpha, beta, gamma)

	// Her device is told, once it proves its key; nothing else learns it.
	if code, _ := aylin.raw("GET", "/api/v1/contacts", nil); code != 401 {
		t.Fatalf("a removed device read contacts: %d", code)
	}
	code, msg := aylin.signInRaw()
	if code != 410 || !strings.HasPrefix(msg, "Alpha LLC removed you from Mohur on ") || !strings.Contains(msg, "Your conversations stay on this computer.") {
		t.Fatalf("the removed device heard %d %q", code, msg)
	}
	forged := *aylin
	_, forged.auth, _ = ed25519.GenerateKey(rand.Reader)
	if code, msg := forged.signInRaw(); code != 401 || strings.Contains(msg, "removed") {
		t.Fatalf("another key heard %d %q", code, msg)
	}

	// Colleagues and Beta see it, signed by Alpha; Gamma and Bahar do not.
	check := func(who string, got []proto.Departure) {
		t.Helper()
		if len(got) != 1 || got[0].Address != aylin.address || got[0].Name != "Aylin" || got[0].Check(alpha.key, "alpha.e2e.test") != nil {
			t.Fatalf("%s sees %+v", who, got)
		}
	}
	check("murad", murad.leftSeen(false))
	check("kamran", kamran.leftSeen(true))
	if got := leyla.leftSeen(true); len(got) != 0 {
		t.Fatalf("a partner who never saw her is told: %+v", got)
	}
	if got := bahar.leftSeen(true); len(got) != 0 {
		t.Fatalf("someone who may not write with Alpha is told: %+v", got)
	}
	if cached, _, _ := gamma.st.Directory("alpha.e2e.test"); slices.ContainsFunc(cached, func(p proto.Person) bool { return p.Address == aylin.address }) {
		t.Fatal("Gamma's server holds her name")
	}
	if addrs, _ := murad.contacts(false); slices.Contains(addrs, aylin.address) {
		t.Fatal("she is still among the people")
	}

	// Writing to her, here and from Beta, says why it cannot be done.
	refused := func(d *device, method, path string, in any, want string) {
		t.Helper()
		if code, msg := d.raw(method, path, in); code != 410 || msg != want {
			t.Fatalf("%s %s: %d %q, want 410 %q", method, path, code, msg, want)
		}
	}
	env := map[string]any{"envelopes": []map[string]any{{"to": aylin.address, "toDevice": 1, "type": 2, "body": randomB64(64, 0)}}}
	here := "Aylin left Alpha LLC on " + day(time.Now().Unix()) + "."
	refused(murad, "POST", "/api/v1/send", env, here)
	refused(murad, "GET", "/api/v1/keys?address="+aylin.address, nil, here)
	refused(murad, "POST", "/api/v1/blobs?to="+aylin.address, "bytes", here)
	there := "That person is no longer at Alpha LLC."
	refused(kamran, "POST", "/api/v1/send", env, there)
	refused(kamran, "POST", "/api/v1/blobs?to="+aylin.address, "bytes", there)
	// Without the list Beta read, Alpha's own answer says it.
	if err := beta.st.DropDirectory("alpha.e2e.test"); err != nil {
		t.Fatal(err)
	}
	refused(kamran, "POST", "/api/v1/send", env, there)
	refused(kamran, "GET", "/api/v1/keys?address="+aylin.address, nil, there)
	// To Gamma she is only someone it may not write to.
	if code, msg := leyla.raw("POST", "/api/v1/send", env); code != 403 || strings.Contains(msg, "no longer") || strings.Contains(msg, "left") {
		t.Fatalf("Gamma heard %d %q", code, msg)
	}

	// Files waiting for her are gone; the one she sent is still delivered.
	if _, err := alpha.st.Blob(toAylin); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a file waiting for her stayed: %v", err)
	}
	if b, code := murad.download(fromAylin); code != 200 || string(b) != "a file Aylin sent before she left" {
		t.Fatalf("her earlier file: %d", code)
	}

	// Her user name is never given again; a withdrawn invite's is.
	var problem Problem
	alpha.adminCall("people/invite", map[string]any{"username": "aylin", "name": "Another Aylin"}, &problem, 409)
	if problem.Error != "The user name aylin belonged to Aylin, who left on "+day(time.Now().Unix())+". Choose another, so no one takes a new person for them." {
		t.Fatalf("invite refused with %q", problem.Error)
	}
	alpha.invite("nigar", "Nigar")

	// The People page lists her.
	var left []struct {
		Username string `json:"username"`
		Address  string `json:"address"`
		Name     string `json:"name"`
		Left     int64  `json:"left"`
		By       string `json:"by"`
		Partners int    `json:"partners"`
	}
	alpha.adminCall("people/left", nil, &left, 200)
	if len(left) != 1 || left[0].Username != "aylin" || left[0].Address != aylin.address || left[0].By != "admin" || left[0].Partners != 1 || left[0].Left == 0 {
		t.Fatalf("people/left = %+v", left)
	}
	var people []personView
	alpha.adminCall("people", nil, &people, 200)
	for _, p := range people {
		if p.Known != (p.Username == "murad") {
			t.Fatalf("%s known = %v", p.Username, p.Known)
		}
	}
	// Someone between devices joined before: removing them still counts.
	alpha.adminCall("people/reset", map[string]any{"username": "murad"}, nil, 200)
	alpha.adminCall("people", nil, &people, 200)
	for _, p := range people {
		if p.Username == "murad" && (p.State == "active" || !p.Known) {
			t.Fatalf("murad between devices: %+v", p)
		}
	}
}

// Apps are told for LeftShown, the newest first and at most maxDepartures;
// the refusal stays for good.
func TestDeparturesAreShownForNinetyDays(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	for _, u := range []string{"aylin", "nigar", "samir"} {
		alpha.join(alpha.invite(u, strings.ToUpper(u[:1])+u[1:]), 200)
	}
	at := time.Now().Truncate(time.Second)
	for i, u := range []string{"aylin", "nigar", "samir"} {
		alpha.st.SetClock(func() time.Time { return at.Add(time.Duration(i) * time.Minute) })
		if _, _, err := alpha.st.Remove(u, "admin", false); err != nil {
			t.Fatal(err)
		}
	}
	names := func() []string {
		var out []string
		for _, d := range alpha.srv.departuresFor("") {
			out = append(out, d.Name)
		}
		return out
	}
	if got := names(); !slices.Equal(got, []string{"Samir", "Nigar", "Aylin"}) {
		t.Fatalf("shown %v", got)
	}
	defer func(n int) { maxDepartures = n }(maxDepartures)
	maxDepartures = 2
	if got := names(); !slices.Equal(got, []string{"Samir", "Nigar"}) {
		t.Fatalf("past the bound: %v", got)
	}
	maxDepartures = 1000
	alpha.srv.SetClock(func() time.Time { return at.Add(LeftShown + time.Minute) })
	if got := names(); !slices.Equal(got, []string{"Samir", "Nigar"}) {
		t.Fatalf("a day past for Aylin: %v", got)
	}
	alpha.srv.SetClock(func() time.Time { return at.Add(LeftShown + time.Hour) })
	if got := names(); len(got) != 0 {
		t.Fatalf("after %v: %v", LeftShown, got)
	}
	// Long after, writing to them is still refused, with the reason.
	alpha.srv.SetClock(time.Now)
	alpha.st.SetClock(time.Now)
	if code, msg := murad.raw("GET", "/api/v1/keys?address=aylin@alpha.e2e.test", nil); code != 410 || !strings.HasPrefix(msg, "Aylin left Alpha LLC on ") {
		t.Fatalf("keys for someone long gone: %d %q", code, msg)
	}
}

// orgPub is the organization key of o.
func orgPub(t *testing.T, o *org) ed25519.PublicKey {
	t.Helper()
	g, _, err := o.st.Org()
	if err != nil {
		t.Fatal(err)
	}
	return ed25519.PublicKey(g.Pub)
}

// countSigned counts the departures signed from now until the test ends.
func countSigned(t *testing.T) *atomic.Int64 {
	var n atomic.Int64
	sign := signDeparture
	signDeparture = func(d *proto.Departure, key ed25519.PrivateKey) {
		n.Add(1)
		sign(d, key)
	}
	t.Cleanup(func() { signDeparture = sign })
	return &n
}

// The departures apps and partners are told of are signed once, and read
// from the database and signed again only when one is recorded, or the
// clock went back before the list was made (C79). Each read is a list of its
// own.
func TestDeparturesAreSignedOnceUntilOneIsRecorded(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	for _, u := range []string{"murad", "aylin", "nigar", "samir"} {
		alpha.join(alpha.invite(u, strings.ToUpper(u[:1])+u[1:]), 200)
	}
	at := time.Now().Truncate(time.Second)
	alpha.st.SetClock(func() time.Time { return at })
	alpha.srv.SetClock(func() time.Time { return at })
	if _, _, err := alpha.st.Remove("aylin", "admin", false); err != nil {
		t.Fatal(err)
	}
	signed := countSigned(t)
	names := func(partner string) []string {
		var out []string
		for _, d := range alpha.srv.departuresFor(partner) {
			if d.Check(orgPub(t, alpha), "alpha.e2e.test") != nil {
				t.Fatalf("not signed: %+v", d)
			}
			out = append(out, d.Name)
		}
		return out
	}
	for range 3 {
		if got := names(""); !slices.Equal(got, []string{"Aylin"}) {
			t.Fatalf("shown %v", got)
		}
	}
	if got := names("beta.e2e.test"); len(got) != 0 {
		t.Fatalf("to a partner she did not write with: %v", got)
	}
	if n := signed.Load(); n != 1 {
		t.Fatalf("signed %d times", n)
	}
	// What a caller does with its list is its own.
	mine := alpha.srv.departuresFor("")
	mine[0].Name = "Someone Else"
	_ = append(mine[:0], proto.Departure{Name: "Another"})
	if got := names(""); !slices.Equal(got, []string{"Aylin"}) {
		t.Fatalf("after a caller changed its list: %v", got)
	}

	// One more recorded: built again, at once.
	alpha.st.SetClock(func() time.Time { return at.Add(time.Minute) })
	if _, _, err := alpha.st.Remove("nigar", "admin", false); err != nil {
		t.Fatal(err)
	}
	if got := names(""); !slices.Equal(got, []string{"Nigar", "Aylin"}) {
		t.Fatalf("after a removal: %v", got)
	}
	if n := signed.Load(); n != 3 {
		t.Fatalf("signed %d times after a removal", n)
	}
	// Time going on only filters.
	alpha.srv.SetClock(func() time.Time { return at.Add(LeftShown + 30*time.Second) })
	if got := names(""); !slices.Equal(got, []string{"Nigar"}) {
		t.Fatalf("past Aylin's days: %v", got)
	}
	alpha.srv.SetClock(func() time.Time { return at.Add(LeftShown + 2*time.Minute) })
	if got := names(""); len(got) != 0 {
		t.Fatalf("past both: %v", got)
	}
	if n := signed.Load(); n != 3 {
		t.Fatalf("signed %d times as time went on", n)
	}
	// Built when both were past, then the clock put back: both are back.
	alpha.st.SetClock(func() time.Time { return at.Add(LeftShown + 2*time.Minute) })
	if _, _, err := alpha.st.Remove("samir", "admin", false); err != nil {
		t.Fatal(err)
	}
	if got := names(""); !slices.Equal(got, []string{"Samir"}) {
		t.Fatalf("built late: %v", got)
	}
	if n := signed.Load(); n != 4 {
		t.Fatalf("signed %d times, built late: only what is shown is signed", n)
	}
	alpha.srv.SetClock(func() time.Time { return at.Add(2 * time.Minute) })
	if got := names(""); !slices.Equal(got, []string{"Samir", "Nigar", "Aylin"}) {
		t.Fatalf("the clock put back: %v", got)
	}
	if n := signed.Load(); n != 7 {
		t.Fatalf("signed %d times after the clock was put back", n)
	}
}

// Apps and partners read the departures at once, many at a time, while
// people are removed: each sees a whole list, and every removal shows once
// it is done. CI runs this under the race detector.
func TestDeparturesReadByManyWhilePeopleLeave(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	const leaving = 8
	for i := range leaving {
		u := "p" + strconv.Itoa(i)
		alpha.join(alpha.invite(u, "Person "+u), 200)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var bad atomic.Value
	for range 16 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				for _, d := range alpha.srv.departuresFor("") {
					if d.Check(orgPub(t, alpha), "alpha.e2e.test") != nil {
						bad.Store(d.Address)
					}
				}
			}
		})
	}
	for i := range leaving {
		if _, _, err := alpha.st.Remove("p"+strconv.Itoa(i), "admin", false); err != nil {
			t.Fatal(err)
		}
		if got := len(alpha.srv.departuresFor("")); got != i+1 {
			t.Fatalf("after removal %d: %d shown", i+1, got)
		}
	}
	close(stop)
	wg.Wait()
	if v := bad.Load(); v != nil {
		t.Fatalf("a departure read meanwhile did not check: %v", v)
	}
}

// A partner's directory counts only for what its own key signed: a departure
// signed by another key, for an address outside its domain, beside devices,
// for another address or changed is dropped, and so are departures past
// the bound.
func TestOnlyAPartnersOwnSignedDeparturesCount(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	c := store.Connection{Domain: "beta.e2e.test", Key: proto.B64(pub)}
	departure := func(addr, name string, key ed25519.PrivateKey) *proto.Departure {
		d := &proto.Departure{Address: addr, Name: name, Left: 1764750000}
		proto.SignDeparture(d, key)
		return d
	}
	ik := make([]byte, 33)
	ik[0] = 5
	cert := proto.DeviceCert{Address: "kamran@beta.e2e.test", Name: "Kamran", Device: 1, IdentityKey: proto.B64(ik), AuthKey: proto.B64(pub), Issued: 1764750000}
	proto.SignDevice(&cert, priv)
	changed := departure("nigar@beta.e2e.test", "Nigar", priv)
	changed.Name = "Someone Else"
	got := checkDirectory(c, []proto.Person{
		{Address: "kamran@beta.e2e.test", Name: "Kamran", Devices: []proto.DeviceCert{cert}},
		{Address: "aylin@beta.e2e.test", Name: "ignored", Left: departure("aylin@beta.e2e.test", "Aylin", priv)},
		{Address: "murad@beta.e2e.test", Left: departure("murad@beta.e2e.test", "Murad", otherPriv)},
		{Address: "samir@gamma.e2e.test", Left: departure("samir@gamma.e2e.test", "Samir", priv)},
		{Address: "leyla@beta.e2e.test", Devices: []proto.DeviceCert{cert}, Left: departure("leyla@beta.e2e.test", "Leyla", priv)},
		{Address: "bahar@beta.e2e.test", Left: departure("kamran@beta.e2e.test", "Kamran", priv)},
		{Address: "nigar@beta.e2e.test", Left: changed},
	}, nil)
	if len(got) != 2 || got[0].Address != "kamran@beta.e2e.test" || got[0].Left != nil ||
		got[1].Address != "aylin@beta.e2e.test" || got[1].Name != "Aylin" || got[1].Left == nil || len(got[1].Devices) != 0 {
		t.Fatalf("kept %+v", got)
	}

	defer func(n int) { maxDepartures = n }(maxDepartures)
	maxDepartures = 3
	var many []proto.Person
	for _, u := range []string{"a1", "a2", "a3", "a4", "a5"} {
		many = append(many, proto.Person{Address: u + "@beta.e2e.test", Left: departure(u+"@beta.e2e.test", "Person "+u, priv)})
	}
	if got := checkDirectory(c, many, nil); len(got) != 3 {
		t.Fatalf("past the bound, %d kept", len(got))
	}
}
