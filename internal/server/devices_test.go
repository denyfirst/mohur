package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// addDevice gives d's person one more device, approved by d, through the
// store step an approved link code takes. TestAddingAComputerWithACode goes
// the whole way; this keeps other tests clear of the codes' limits.
func (d *device) addDevice() *device {
	t := d.org.lab.t
	t.Helper()
	_, key, _ := d.org.srv.org()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	user, _, _ := proto.Address(d.address)
	nd, err := d.org.st.AddDevice(user, d.id, store.Join{Label: "Second laptop", IdentityKey: randomB64(33, 5), AuthKey: proto.B64(pub), RegistrationID: 1235,
		SignedPreKey: proto.PreKey{ID: 1, Pub: randomB64(33, 5), Sig: randomB64(64, 0)},
		KyberPreKey:  proto.PreKey{ID: 1, Pub: randomB64(1569, 8), Sig: randomB64(64, 0)},
		PreKeys:      []proto.PreKey{{ID: 1, Pub: randomB64(33, 5)}}},
		func(c *proto.DeviceCert) { proto.SignDevice(c, key) })
	if err != nil {
		t.Fatal(err)
	}
	d.org.srv.changed()
	x := &device{org: d.org, address: d.address, id: nd.ID, auth: priv, http: d.org.lab.client(nil), cert: nd.Cert, app: d.app}
	x.signIn(200)
	return x
}

func envTo(d *device, body string, blobs ...string) map[string]any {
	e := map[string]any{"to": d.address, "toDevice": d.id, "type": 2, "body": body}
	if len(blobs) > 0 {
		e["blobs"] = blobs
	}
	return e
}

func (d *device) sendAll(want int, envs ...map[string]any) {
	d.org.lab.t.Helper()
	d.call("POST", "/api/v1/send", map[string]any{"envelopes": envs}, nil, want)
}

func (d *device) contact(address string) proto.Person {
	d.org.lab.t.Helper()
	var res struct {
		People []proto.Person `json:"people"`
	}
	d.call("GET", "/api/v1/contacts", nil, &res, 200)
	for _, p := range res.People {
		if p.Address == address {
			return p
		}
	}
	d.org.lab.t.Fatalf("%s does not see %s in %+v", d.address, address, res.People)
	return proto.Person{}
}

// Every device of a person is in the directory and has its own keys and its
// own mail; a person's copies of what they send reach their other devices,
// with the files.
func TestEveryDeviceGetsItsOwnMail(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	laptop := aylin.addDevice()
	nigar := alpha.join(alpha.invite("nigar", "Nigar"), 200)
	kamran := beta.join(beta.invite("kamran", "Kamran"), 200)
	connect(t, alpha, beta)
	alpha.access("beta.e2e.test", []string{"aylin"}, 200)
	beta.access("alpha.e2e.test", []string{"kamran"}, 200)

	// Each device counts its own prekeys.
	for _, c := range []struct {
		d    *device
		want int
	}{{aylin, 2}, {laptop, 1}} {
		var count struct {
			Count int `json:"count"`
		}
		c.d.call("GET", "/api/v1/prekeys", nil, &count, 200)
		if count.Count != c.want {
			t.Fatalf("device %d counts %d prekeys, want %d", c.d.id, count.Count, c.want)
		}
	}

	// Colleagues and partners see both devices, oldest first.
	for _, who := range []*device{nigar, kamran} {
		p := who.contact(aylin.address)
		if len(p.Devices) != 2 || p.Devices[0].Device != aylin.id || p.Devices[1].Device != laptop.id ||
			p.Devices[0].Check(alpha.key, alpha.domain) != nil || p.Devices[1].Check(alpha.key, alpha.domain) != nil {
			t.Fatalf("%s sees %+v", who.address, p.Devices)
		}
		var keys struct {
			Bundles []proto.Bundle `json:"bundles"`
		}
		who.call("GET", "/api/v1/keys?address="+aylin.address, nil, &keys, 200)
		if len(keys.Bundles) != 2 || keys.Bundles[0].Cert.Device != aylin.id || keys.Bundles[1].Cert.Device != laptop.id || keys.Bundles[0].PreKey == nil {
			t.Fatalf("%s got bundles %+v", who.address, keys.Bundles)
		}
	}

	// Each device gets only the mail for it, from a colleague and a partner.
	local, remote := randomB64(64, 0), randomB64(64, 0)
	nigar.sendAll(200, envTo(aylin, local), envTo(laptop, local))
	kamran.sendAll(200, envTo(aylin, remote), envTo(laptop, remote))
	for _, d := range []*device{aylin, laptop} {
		got := d.inbox()
		if len(got) != 2 || got[0].Body != local || got[1].Body != remote || got[0].ToDevice != d.id || got[1].ToDevice != d.id {
			t.Fatalf("device %d got %+v", d.id, got)
		}
	}
	// A device acknowledges only its own mail.
	first := aylin.inbox()
	laptop.call("POST", "/api/v1/inbox/ack", map[string]any{"ids": []string{first[0].ID, first[1].ID}}, nil, 200)
	if got := aylin.inbox(); len(got) != 2 {
		t.Fatalf("the laptop acknowledged the first device's mail: %d left", len(got))
	}
	mine := laptop.inbox()
	laptop.call("POST", "/api/v1/inbox/ack", map[string]any{"ids": []string{mine[0].ID, mine[1].ID}}, nil, 200)
	if len(laptop.inbox()) != 0 || len(aylin.inbox()) != 2 {
		t.Fatal("acknowledging its own mail did not take exactly that")
	}
	aylin.call("POST", "/api/v1/inbox/ack", map[string]any{"ids": []string{first[0].ID, first[1].ID}}, nil, 200)

	// A message to a partner with a file, and a copy for the laptop. The
	// partner gets the file, and it stays here for the laptop.
	file := bytes.Repeat([]byte("sealed "), 3000)
	blob := aylin.upload(kamran.address, file)
	body, copied := randomB64(64, 0), randomB64(64, 0)
	aylin.sendAll(200, envTo(kamran, body, blob), envTo(laptop, copied, blob))
	got := kamran.inbox()
	if len(got) != 1 || got[0].Body != body || got[0].FromDevice != aylin.id || got[0].FromCert.Device != aylin.id {
		t.Fatalf("kamran got %+v", got)
	}
	if data, status := kamran.download(got[0].Blobs[0]); status != 200 || !bytes.Equal(data, file) {
		t.Fatalf("kamran's file: %d", status)
	}
	own := laptop.inbox()
	if len(own) != 1 || own[0].Body != copied || own[0].From != aylin.address || own[0].FromDevice != aylin.id ||
		own[0].FromCert.Device != aylin.id || own[0].FromCert.Check(alpha.key, alpha.domain) != nil || own[0].Blobs[0] != blob {
		t.Fatalf("the laptop got %+v", own)
	}
	if data, status := laptop.download(blob); status != 200 || !bytes.Equal(data, file) {
		t.Fatalf("the laptop's file: %d", status)
	}
	if _, status := nigar.download(blob); status != 404 {
		t.Fatalf("a colleague fetched someone else's file: %d", status)
	}

	// What the laptop sends carries the laptop's certificate.
	laptop.sendAll(200, envTo(nigar, body))
	if got := nigar.inbox(); len(got) != 1 || got[0].FromDevice != laptop.id || got[0].FromCert.Device != laptop.id || got[0].FromCert.AuthKey != laptop.cert.AuthKey {
		t.Fatalf("nigar got %+v", got)
	}
	// A file sent without copies stays the recipient's alone.
	alone := aylin.upload(nigar.address, file)
	aylin.sendAll(200, envTo(nigar, body, alone))
	if _, status := laptop.download(alone); status != 404 {
		t.Fatalf("the laptop fetched a file sent without a copy for it: %d", status)
	}
	if _, status := nigar.download(alone); status != 200 {
		t.Fatalf("nigar's file: %d", status)
	}

	// A partner's mail for a device that is not there is taken and dropped.
	env := proto.Envelope{ID: randomID(), From: aylin.address, FromDevice: aylin.id, FromCert: aylin.cert, To: kamran.address, ToDevice: kamran.id + 7,
		Type: 2, Body: randomB64(64, 0), Time: time.Now().Unix()}
	lost, _ := json.Marshal(map[string]any{"envelopes": []proto.Envelope{env}})
	if s := fedRaw(t, alpha, beta, "POST", "/fed/v1/deliver", lost, nil); s != 200 {
		t.Fatalf("mail for a device that is not there: %d", s)
	}
	if got := kamran.inbox(); len(got) != 1 {
		t.Fatalf("kamran has %d envelopes", len(got))
	}
	if kept, err := beta.st.Inbox("kamran", kamran.id+7, 10, store.MaxQueuedBytes); err != nil || len(kept) != 0 {
		t.Fatalf("queued for a device that is not there: %d, %v", len(kept), err)
	}

	// The People page lists the devices.
	var people []personView
	alpha.adminCall("people", nil, &people, 200)
	for _, p := range people {
		if p.Username == "aylin" && (len(p.Devices) != 2 || p.Devices[0].ID != aylin.id || p.Devices[1].ID != laptop.id ||
			p.Devices[0].AddedBy != 0 || p.Devices[1].AddedBy != aylin.id || p.Devices[0].Label != "Test laptop") {
			t.Fatalf("People page: %+v", p)
		}
	}
}

// A device sends and fetches only for its own person, and a message whose
// recipient's devices changed is refused whole.
func TestDevicesTakeOnlyWhatIsTheirs(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	laptop := aylin.addDevice()
	nigar := alpha.join(alpha.invite("nigar", "Nigar"), 200)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	muradLaptop := murad.addDevice()
	body := randomB64(64, 0)

	// Not to the device that sends.
	aylin.sendAll(400, envTo(aylin, body))
	// A device the recipient does not have: nothing of the message goes.
	ghost := &device{address: aylin.address, id: laptop.id + 1}
	nigar.sendAll(409, envTo(aylin, body), envTo(ghost, body))
	if len(aylin.inbox()) != 0 || len(laptop.inbox()) != 0 {
		t.Fatal("part of a refused message was delivered")
	}
	// A copy may carry only the sender's own files.
	theirs := nigar.upload(aylin.address, []byte("nigar's sealed file"))
	aylin.sendAll(400, envTo(laptop, body, theirs))
	if b, err := alpha.st.Blob(theirs); err != nil || b.Own {
		t.Fatalf("someone else's file was kept for aylin: %+v, %v", b, err)
	}
	// A file sent to a person is theirs on every device, and no one else's.
	for _, d := range []*device{aylin, laptop} {
		if _, status := d.download(theirs); status != 200 {
			t.Fatalf("the recipient's device %d: %d", d.id, status)
		}
	}
	if _, status := murad.download(theirs); status != 404 {
		t.Fatalf("someone else fetched aylin's file: %d", status)
	}
	// A device number the person does not have cannot sign in, even with
	// one of their keys.
	stranger := &device{org: alpha, address: aylin.address, id: laptop.id + 1, auth: laptop.auth, http: l.client(nil), app: laptop.app}
	stranger.signIn(401)
	other := &device{org: alpha, address: aylin.address, id: aylin.id, auth: laptop.auth, http: l.client(nil), app: laptop.app}
	other.signIn(401)

	// New device takes every device of the person, and their tokens stay
	// dead after they join again with a new one. Each is told, with the key
	// it had, that it was removed.
	var reset struct {
		Invite string `json:"invite"`
	}
	alpha.adminCall("people/reset", map[string]any{"username": "aylin"}, &reset, 200)
	for _, d := range []*device{aylin, laptop} {
		d.call("GET", "/api/v1/contacts", nil, nil, 401)
	}
	fresh := alpha.join(reset.Invite, 200)
	if fresh.id <= laptop.id {
		t.Fatalf("the new device has number %d, the laptop had %d", fresh.id, laptop.id)
	}
	for _, d := range []*device{aylin, laptop} {
		d.call("GET", "/api/v1/contacts", nil, nil, 401)
		d.signIn(410)
	}
	// Leaving tells each device, with the key it had.
	alpha.adminCall("people/remove", map[string]any{"username": "murad", "erase": false}, nil, 200)
	for _, d := range []*device{murad, muradLaptop} {
		d.call("GET", "/api/v1/contacts", nil, nil, 401)
		d.signIn(410)
	}
	wrongKey := &device{org: alpha, address: murad.address, id: muradLaptop.id, auth: murad.auth, http: l.client(nil), app: murad.app}
	wrongKey.signIn(401)
}

// A partner's directory is taken person by person: someone with too many
// devices, a device twice, or one device the partner did not certify for
// them is left out whole.
func TestPartnerDirectoryKeepsOnlyWholePeople(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	_, otherKey, _ := ed25519.GenerateKey(rand.Reader)
	c := store.Connection{Domain: "beta.e2e.test", Key: proto.B64(pub)}
	cert := func(user string, id uint32, key ed25519.PrivateKey) proto.DeviceCert {
		authPub, _, _ := ed25519.GenerateKey(rand.Reader)
		d := proto.DeviceCert{Address: user + "@beta.e2e.test", Name: "Someone", Device: id, IdentityKey: randomB64(33, 5), AuthKey: proto.B64(authPub), Issued: 1}
		proto.SignDevice(&d, key)
		return d
	}
	person := func(user string, certs ...proto.DeviceCert) proto.Person {
		return proto.Person{Address: user + "@beta.e2e.test", Name: "Someone", Devices: certs}
	}
	var five, six []proto.DeviceCert
	for i := range uint32(6) {
		six = append(six, cert("six", i+1, priv))
		if i < 5 {
			five = append(five, cert("five", i+1, priv))
		}
	}
	got := checkDirectory(c, []proto.Person{
		person("five", five...),
		person("six", six...),
		person("twice", cert("twice", 1, priv), cert("twice", 1, priv)),
		person("forged", cert("forged", 1, priv), cert("forged", 2, otherKey)),
		person("borrowed", cert("borrowed", 1, priv), cert("five", 6, priv)),
		person("none"),
		person("one", cert("one", 3, priv)),
	}, nil)
	if len(got) != 2 || got[0].Address != "five@beta.e2e.test" || len(got[0].Devices) != 5 || got[1].Address != "one@beta.e2e.test" {
		var kept []string
		for _, p := range got {
			kept = append(kept, p.Address+"/"+strconv.Itoa(len(p.Devices)))
		}
		t.Fatalf("kept %v", kept)
	}
}

// signedV1 sends a federation request signed the way servers before several
// devices sign, and returns the answer.
func signedV1(t *testing.T, o, target *org, method, path string, body []byte) (*http.Response, string) {
	t.Helper()
	return signedV1Nonce(t, o, target, method, path, body, randomID())
}

// signedV1Nonce is signedV1 with the nonce given, to send a request again.
func signedV1Nonce(t *testing.T, o, target *org, method, path string, body []byte, nonce string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, target.url(path), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	od, key, _ := o.srv.org()
	at := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set(hFrom, od.Domain)
	req.Header.Set(hTo, target.domain)
	req.Header.Set(hTime, at)
	req.Header.Set(hNonce, nonce)
	req.Header.Set(hSig, proto.Sign(key, proto.ContextFedV1, fedFields(method, req.URL.RequestURI(), od.Domain, target.domain, at, nonce, sha256Sum(body))...))
	resp, err := o.lab.client(nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var p Problem
	b, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(b, &p)
	return resp, p.Error
}

// A server from before several devices is told, on every request it signs
// the old way, that it must update; nothing it sends is taken but a request
// to connect, kept for the admin, who sees that it must update. Its answers
// tell a newer server the same, which holds its mail until then.
func TestOlderServersAreToldToUpdate(t *testing.T) {
	alpha, beta, aylin, kamran, clock := heldLab(t)
	ctx := context.Background()
	gamma := alpha.lab.start("gamma.e2e.test")

	// Alpha signing the old way, as if it had not updated.
	env := proto.Envelope{ID: randomID(), From: aylin.address, FromDevice: aylin.id, FromCert: aylin.cert, To: kamran.address, ToDevice: kamran.id,
		Type: 2, Body: randomB64(64, 0), Time: time.Now().Unix()}
	good, _ := json.Marshal(map[string]any{"envelopes": []proto.Envelope{env}})
	clock.Set(time.Now())
	blobBody := []byte("an old server's sealed file")
	blobID := randomID()
	for _, try := range []struct {
		from         *org
		method, path string
		body         []byte
	}{
		{alpha, "POST", "/fed/v1/deliver", good},
		{alpha, "GET", "/fed/v1/directory", nil},
		{alpha, "PUT", "/fed/v1/blobs/" + blobID + "?from=" + aylin.address + "&to=" + kamran.address, blobBody},
		{gamma, "POST", "/fed/v1/connect", []byte("{}")},
	} {
		resp, msg := signedV1(t, try.from, beta, try.method, try.path, try.body)
		if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get(hFed) != "2" ||
			!strings.Contains(msg, "runs a newer version of Mohur") || !strings.Contains(msg, "Update Mohur") {
			t.Fatalf("%s %s signed the old way: %d %q %q", try.method, try.path, resp.StatusCode, resp.Header.Get(hFed), msg)
		}
	}
	if len(kamran.inbox()) != 0 {
		t.Fatal("mail signed the old way was taken")
	}
	if _, err := beta.st.Blob(blobID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a file signed the old way was kept: %v", err)
	}
	if c, err := beta.st.Connection(gamma.domain); err != nil || c.State != store.Incoming || !beta.srv.mustUpdate(gamma.domain) {
		t.Fatalf("a request signed the old way: %+v, %v, must update %v", c, err, beta.srv.mustUpdate(gamma.domain))
	}
	// Any other bad signature is refused as before, and also says the version.
	status := fedRaw(t, alpha, beta, "POST", "/fed/v1/deliver", good, func(r *http.Request) { r.Header.Set(hSig, randomB64(64, 0)) })
	if status != http.StatusForbidden {
		t.Fatalf("a forged signature: %d", status)
	}
	req, _ := http.NewRequest("GET", beta.url("/fed/v1/directory"), nil)
	r, err := alpha.lab.client(nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden || r.Header.Get(hFed) != "2" {
		t.Fatalf("an unsigned request: %d %q", r.StatusCode, r.Header.Get(hFed))
	}

	// Beta has not updated: alpha holds the mail and its Partners page says so.
	partner := func() partnerView {
		t.Helper()
		var list []partnerView
		alpha.adminCall("partners", nil, &list, 200)
		for _, p := range list {
			if p.Domain == beta.domain {
				return p
			}
		}
		t.Fatal("beta is not on the Partners page")
		return partnerView{}
	}
	beta.gate.Store(gateOld)
	waiting := randomB64(64, 0)
	aylin.say(kamran, waiting, 200)
	if got := heldBodies(t, alpha, beta.domain); len(got) != 1 || got[0] != waiting {
		t.Fatalf("held = %v", got)
	}
	if partner().Version != store.VersionOlder {
		t.Fatal("the Partners page does not say beta must update")
	}
	// A current server that refuses is not mistaken for an older one.
	beta.gate.Store(gateRefuse)
	clock.Add(time.Minute)
	alpha.srv.deliverHeld(ctx)
	if partner().Version == store.VersionOlder {
		t.Fatal("a current server's refusal reads as an older server")
	}
	beta.gate.Store(gateOld)
	clock.Add(2 * time.Minute)
	alpha.srv.deliverHeld(ctx)
	if partner().Version != store.VersionOlder {
		t.Fatal("the older server's refusal was forgotten")
	}
	// Once beta updates, the mail goes and the page is quiet again.
	beta.gate.Store(gateOpen)
	clock.Add(5 * time.Minute)
	alpha.srv.deliverHeld(ctx)
	if got := inboxBodies(t, kamran); len(got) != 1 || got[0] != waiting {
		t.Fatalf("kamran got %v", got)
	}
	if partner().Version == store.VersionOlder {
		t.Fatal("the Partners page still says beta must update")
	}

	// Asking an older server to connect says what is wrong; the request is
	// saved and sent once it has updated.
	gamma.gate.Store(gateOld)
	if a := alpha.partners("partners/connect", "gamma.e2e.test", http.StatusOK); a.State != store.Outgoing || !strings.Contains(a.Note, "gamma.e2e.test runs an older version of Mohur") {
		t.Fatalf("connect said %+v", a)
	}
}
