package server

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/store"
)

// A partner whose connection ended without hearing it is told so when it
// next writes, and ends its side: it stops holding mail for 30 days behind a
// refusal that read like a clock off by minutes. No one without the key it
// had learns anything.

// fedAnswer sends a signed federation request, as fedRaw does, and returns
// the status and whether the answer says there is no connection.
func fedAnswer(t *testing.T, o, target *org, method, path string, body []byte, mutate func(*http.Request)) (int, bool) {
	t.Helper()
	req, _ := http.NewRequest(method, target.url(path), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if err := o.srv.signRequest(req, target.domain, sha256Sum(body)); err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(req)
	}
	resp, err := o.lab.client(nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode, resp.Header.Get(hConnection) == connectionNone && resp.Header.Get(hFed) == fedVersion
}

// endedLab is heldLab once the change notices its setup sent have ended:
// one arriving after a test ends a side would be answered that there is no
// connection, and end the other side too.
func endedLab(t *testing.T) (alpha, beta *org, aylin, kamran *device, clock *testClock) {
	t.Helper()
	alpha, beta, aylin, kamran, clock = heldLab(t)
	quiet(t, alpha, beta)
	return alpha, beta, aylin, kamran, clock
}

// endQuietly ends o's side of its connection with partner without telling
// it, as a removal before notices were sent again, or one given up, did.
func endQuietly(t *testing.T, o, partner *org) {
	t.Helper()
	if err := o.st.Disconnect(partner.domain); err != nil {
		t.Fatal(err)
	}
}

func TestAPartnerThatEndedTheConnectionSaysSoOnEveryPath(t *testing.T) {
	alpha, beta, aylin, kamran, _ := endedLab(t)
	endQuietly(t, beta, alpha)
	id := randomID()
	for _, p := range []struct{ method, path string }{
		{"POST", "/fed/v1/accept"},
		{"POST", "/fed/v1/disconnect"},
		{"GET", "/fed/v1/directory"},
		{"GET", "/fed/v1/keys?user=kamran"},
		{"POST", "/fed/v1/deliver"},
		{"POST", "/fed/v1/changed"},
		{"PUT", "/fed/v1/blobs/" + id + "?from=" + aylin.address + "&to=" + kamran.address},
	} {
		if s, none := fedAnswer(t, alpha, beta, p.method, p.path, []byte(`{"envelopes":[]}`), nil); s != http.StatusForbidden || !none {
			t.Errorf("%s %s: %d, no connection said: %v", p.method, p.path, s, none)
		}
	}
	// A connect request is a new request, as before.
	if s, none := fedAnswer(t, alpha, beta, "POST", "/fed/v1/connect", []byte("{}"), nil); s != http.StatusOK || none {
		t.Fatalf("connect: %d, %v", s, none)
	}
}

func TestNoOneElseLearnsThatAConnectionEnded(t *testing.T) {
	alpha, beta, _, _, _ := endedLab(t)
	gamma := alpha.lab.start("gamma.e2e.test")
	endQuietly(t, beta, alpha)
	// An organization beta never knew.
	if s, none := fedAnswer(t, gamma, beta, "GET", "/fed/v1/directory", nil, nil); s != http.StatusForbidden || none {
		t.Fatalf("a stranger: %d, %v", s, none)
	}
	// Another one claiming to be alpha.
	if s, none := fedAnswer(t, gamma, beta, "GET", "/fed/v1/directory", nil, func(r *http.Request) { r.Header.Set(hFrom, alpha.domain) }); s != http.StatusForbidden || none {
		t.Fatalf("alpha's name, gamma's key: %d, %v", s, none)
	}
	// Alpha's own answer, sent again, is a replay.
	var replay *http.Request
	if s, none := fedAnswer(t, alpha, beta, "GET", "/fed/v1/directory", nil, func(r *http.Request) { replay = r.Clone(context.Background()) }); s != http.StatusForbidden || !none {
		t.Fatalf("alpha: %d, %v", s, none)
	}
	replay.Body = io.NopCloser(bytes.NewReader(nil))
	resp, err := alpha.lab.client(nil).Do(replay)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || resp.Header.Get(hConnection) != "" {
		t.Fatalf("a replay: %d, %q", resp.StatusCode, resp.Header.Get(hConnection))
	}
	// Once the keys are no longer kept, alpha is refused like anyone.
	clock := &testClock{}
	clock.Set(time.Now().Add(store.EndedKeep + time.Minute))
	beta.srv.SetClock(clock.Now)
	beta.st.SetClock(clock.Now)
	alpha.srv.SetClock(clock.Now)
	if s, none := fedAnswer(t, alpha, beta, "GET", "/fed/v1/directory", nil, nil); s != http.StatusForbidden || none {
		t.Fatalf("a year on: %d, %v", s, none)
	}
}

func TestMailForAPartnerThatEndedTheConnectionIsNotHeld(t *testing.T) {
	alpha, beta, aylin, kamran, _ := endedLab(t)
	endQuietly(t, beta, alpha)
	status, msg := aylin.raw("POST", "/api/v1/send", map[string]any{"envelopes": []map[string]any{{"to": kamran.address, "toDevice": kamran.id, "type": 2, "body": randomB64(64, 0)}}})
	if status != http.StatusForbidden || msg != "Your organization is not connected with "+heldPartner+"." {
		t.Fatalf("aylin was told %d %q", status, msg)
	}
	if got := stateAt(alpha, beta.domain); got != "none" {
		t.Fatalf("alpha sees beta as %s", got)
	}
	if got := heldBodies(t, alpha, beta.domain); len(got) != 0 {
		t.Fatalf("held: %v", got)
	}
}

func TestAFileForAPartnerThatEndedTheConnectionIsNotHeld(t *testing.T) {
	alpha, beta, aylin, kamran, _ := endedLab(t)
	id := aylin.upload(kamran.address, []byte(randomB64(256, 0)))
	endQuietly(t, beta, alpha)
	status, msg := aylin.raw("POST", "/api/v1/send", map[string]any{"envelopes": []map[string]any{{"to": kamran.address, "toDevice": kamran.id, "type": 2, "body": randomB64(64, 0), "blobs": []string{id}}}})
	if status != http.StatusForbidden || msg != "Your organization is not connected with "+heldPartner+"." {
		t.Fatalf("aylin was told %d %q", status, msg)
	}
	if got := stateAt(alpha, beta.domain); got != "none" {
		t.Fatalf("alpha sees beta as %s", got)
	}
}

func TestKeysFromAPartnerThatEndedTheConnectionAreNotAwaited(t *testing.T) {
	alpha, beta, aylin, kamran, _ := endedLab(t)
	endQuietly(t, beta, alpha)
	status, msg := aylin.raw("GET", "/api/v1/keys?address="+kamran.address, nil)
	if status != http.StatusForbidden || msg != "Your organization is not connected with "+heldPartner+"." {
		t.Fatalf("aylin was told %d %q", status, msg)
	}
	if got := stateAt(alpha, beta.domain); got != "none" {
		t.Fatalf("alpha sees beta as %s", got)
	}
}

func TestHeldMailForAPartnerThatEndedTheConnectionGoesWithIt(t *testing.T) {
	alpha, beta, aylin, kamran, clock := endedLab(t)
	beta.gate.Store(gateFedCut)
	aylin.say(kamran, randomB64(64, 0), 200)
	if got := heldBodies(t, alpha, beta.domain); len(got) != 1 {
		t.Fatalf("held: %v", got)
	}
	endQuietly(t, beta, alpha)
	beta.gate.Store(gateOpen)
	clock.Add(retryFirst)
	alpha.srv.deliverHeld(context.Background())
	if got := stateAt(alpha, beta.domain); got != "none" {
		t.Fatalf("alpha sees beta as %s", got)
	}
	if got := heldBodies(t, alpha, beta.domain); len(got) != 0 {
		t.Fatalf("held: %v", got)
	}
}

func TestAPartnersAnswerEndsOnlyTheConnectionItWasFor(t *testing.T) {
	alpha, beta, _, _, _ := endedLab(t)
	c, err := alpha.st.Connection(beta.domain)
	if err != nil {
		t.Fatal(err)
	}
	for _, stale := range []store.Connection{
		func() store.Connection { x := c; x.Created--; return x }(),
		func() store.Connection { x := c; x.Key = "other"; return x }(),
	} {
		alpha.srv.endHere(stale)
		if got := stateAt(alpha, beta.domain); got != store.Connected {
			t.Fatalf("an answer for another connection ended it: %s", got)
		}
	}
	// Our request to a partner is not ended by it: it asks.
	gamma := alpha.lab.start("gamma.e2e.test")
	alpha.partners("partners/connect", gamma.domain, http.StatusOK)
	g, err := alpha.st.Connection(gamma.domain)
	if err != nil {
		t.Fatal(err)
	}
	alpha.srv.endHere(g)
	if got := stateAt(alpha, gamma.domain); got != store.Outgoing {
		t.Fatalf("a request was ended: %s", got)
	}
	alpha.srv.endHere(c)
	if got := stateAt(alpha, beta.domain); got != "none" {
		t.Fatalf("alpha sees beta as %s", got)
	}
}

func TestAcceptingAWithdrawnRequestSaysSo(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	beta.partners("partners/connect", alpha.domain, http.StatusOK)
	endQuietly(t, beta, alpha)
	if a := alpha.partners("partners/accept", beta.domain, http.StatusConflict); a.Error != "beta.e2e.test withdrew its request." {
		t.Fatalf("alpha's Accept: %+v", a)
	}
	if got := stateAt(alpha, beta.domain); got != "none" {
		t.Fatalf("alpha sees beta as %s", got)
	}
	if got := owes(t, alpha); len(got) != 0 {
		t.Fatalf("alpha owes %v", got)
	}
}

func TestAnOwedNoticeIsSettledWhenThePartnerHasNoConnection(t *testing.T) {
	alpha, beta, _, _, _ := endedLab(t)
	beta.gate.Store(gateFedCut)
	alpha.partners("partners/remove", beta.domain, http.StatusOK)
	if got := owes(t, alpha); got[beta.domain] != store.OweDisconnect {
		t.Fatalf("alpha owes %v", got)
	}
	endQuietly(t, beta, alpha)
	beta.gate.Store(gateOpen)
	payOwed(alpha)
	if got := owes(t, alpha); len(got) != 0 {
		t.Fatalf("alpha still owes %v", got)
	}
}
