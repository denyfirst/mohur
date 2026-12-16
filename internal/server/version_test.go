package server

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/store"
)

// Only an answer that is certain says what a partner's Mohur is: one from
// Mohur says so in Mohur-Fed, and an older one refuses with exactly the words
// every release before 0.2.0 uses. A firewall's or a proxy's answer says
// nothing (C61), and a later release is never taken for an older one (C155).
func TestOnlyACertainAnswerSaysAPartnersVersion(t *testing.T) {
	const refused = "{\"error\":\"Refused.\"}\n"
	for _, c := range []struct {
		name          string
		status        int
		fed, min, typ string
		body          string
		want          string
		certain       bool
	}{
		{"an older Mohur", 403, "", "", "application/json", refused, store.VersionOlder, true},
		{"an older Mohur, with a charset", 403, "", "", "application/json; charset=utf-8", refused, store.VersionOlder, true},
		{"a firewall's page", 403, "", "", "text/html", "<html>Forbidden</html>", "", false},
		{"a firewall's JSON", 403, "", "", "application/json", "{\"error\":\"Forbidden\"}", "", false},
		{"more than the words", 403, "", "", "application/json", "{\"error\":\"Refused.\",\"by\":\"waf\"}", "", false},
		{"the words twice", 403, "", "", "application/json", refused + refused, "", false},
		{"no type", 403, "", "", "", refused, "", false},
		{"another status", 401, "", "", "application/json", refused, "", false},
		{"a proxy's error", 502, "", "", "text/html", "Bad gateway", "", false},
		{"this version refuses", 403, "2", "", "application/json", refused, "", true},
		{"this version takes it", 200, "2", "2", "application/json", "", "", true},
		{"a later release refuses for another reason", 403, "3", "2", "application/json", refused, "", true},
		{"a later release no longer takes ours", 503, "3", "3", "application/json", "{\"error\":\"Update.\"}", store.VersionNewer, true},
		{"a later release with no lower bound", 403, "3", "", "application/json", refused, "", true},
		{"a lower bound that is not a number", 403, "2", "three", "application/json", refused, "", true},
		{"a version that is not a number", 403, "two", "", "application/json", refused, "", false},
		{"an empty version", 403, "", "", "application/json", refused, "", false},
		{"version zero", 403, "0", "", "application/json", refused, "", false},
		{"a version before this one", 403, "1", "", "application/json", refused, "", false},
	} {
		resp := &http.Response{StatusCode: c.status, Header: http.Header{}}
		if c.typ != "" {
			resp.Header.Set("Content-Type", c.typ)
		}
		if c.fed != "" || c.name == "an empty version" {
			resp.Header[hFed] = []string{c.fed}
		}
		if c.min != "" {
			resp.Header.Set(hFedMin, c.min)
		}
		if got, certain := answerVersion(resp, []byte(c.body)); got != c.want || certain != c.certain {
			t.Errorf("%s: %q, %v; want %q, %v", c.name, got, certain, c.want, c.certain)
		}
	}
}

// The Partners page says what a partner's answers showed, keeps it through
// answers that show nothing, and says since when mail waits for it.
func TestThePartnersPageSaysWhatAPartnersAnswersShow(t *testing.T) {
	alpha, beta, aylin, kamran, clock := heldLab(t)
	ctx := context.Background()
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
	keys := "/api/v1/keys?address=" + kamran.address
	again := func(gate int32) {
		t.Helper()
		beta.gate.Store(gate)
		clock.Add(11 * time.Minute)
		alpha.srv.deliverHeld(ctx)
	}

	// A firewall: the mail waits, and nothing is said of a version.
	beta.gate.Store(gateWall)
	sent := clock.Now().Unix()
	aylin.say(kamran, randomB64(64, 0), 200)
	if p := partner(); p.Version != "" || p.UpdateWords != "" || p.HeldSince != sent {
		t.Fatalf("behind a firewall: %+v", p)
	}
	if code, msg := aylin.raw("GET", keys, nil); code != http.StatusServiceUnavailable || msg != beta.domain+" could not be reached. Mohur will try again." {
		t.Fatalf("keys behind a firewall: %d %q", code, msg)
	}

	// An older Mohur: marked, with the words its admin needs.
	again(gateOld)
	p := partner()
	if p.Version != store.VersionOlder || p.UpdateWords != alpha.srv.updateWords() || p.HeldSince != sent {
		t.Fatalf("an older partner: %+v", p)
	}
	for _, w := range []string{"Alpha LLC (alpha.e2e.test) runs a newer version of Mohur.", "Update Mohur on your server to the latest release", "at most 30 days"} {
		if !strings.Contains(p.UpdateWords, w) {
			t.Fatalf("the words to pass on miss %q: %q", w, p.UpdateWords)
		}
	}
	if code, msg := aylin.raw("GET", keys, nil); code != http.StatusServiceUnavailable || !strings.Contains(msg, "runs an older version of Mohur. Your message waits until its admin updates Mohur.") {
		t.Fatalf("keys of an older partner: %d %q", code, msg)
	}
	// An answer that shows nothing keeps what the last certain one showed.
	again(gateWall)
	again(gateBusy)
	if p := partner(); p.Version != store.VersionOlder {
		t.Fatalf("a firewall's answer dropped the mark: %+v", p)
	}

	// A later release that refuses for another reason is not older.
	again(gateNewerRefuse)
	if p := partner(); p.Version != "" || p.UpdateWords != "" {
		t.Fatalf("a later release's refusal: %+v", p)
	}
	// One that no longer takes this version's requests: this server must
	// update.
	again(gateNewer)
	if p := partner(); p.Version != store.VersionNewer || p.UpdateWords != "" || p.HeldSince != sent {
		t.Fatalf("a newer partner: %+v", p)
	}
	if code, msg := aylin.raw("GET", keys, nil); code != http.StatusServiceUnavailable || msg != "Beta LLC ("+beta.domain+") runs a newer version of Mohur. Your message waits until your admin updates Mohur." {
		t.Fatalf("keys of a newer partner: %d %q", code, msg)
	}

	// Once the mail goes, the page is quiet.
	again(gateOpen)
	if p := partner(); p.Version != "" || p.HeldSince != 0 {
		t.Fatalf("once it went: %+v", p)
	}
}

// An older server hears the same words our admin is given to pass on.
func TestAnOlderServerHearsTheWordsPassedOn(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	connect(t, alpha, beta)
	if resp, msg := signedV1(t, alpha, beta, "GET", "/fed/v1/directory", nil); resp.StatusCode != http.StatusServiceUnavailable || msg != beta.srv.updateWords() {
		t.Fatalf("an older server heard %d %q", resp.StatusCode, msg)
	}
	if resp, msg := signedV1(t, alpha, beta, "GET", "/fed/v1/directory", nil); resp.Header.Get(hFed) != fedVersion || resp.Header.Get(hFedMin) != fedMin || msg == "" {
		t.Fatalf("answer headers: %v", resp.Header)
	}
}

// A partner marked older that then signs as this version does has updated.
func TestAPartnerThatSignsAsThisVersionIsNoLongerMarked(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	connect(t, alpha, beta)
	if resp, _ := signedV1(t, alpha, beta, "GET", "/fed/v1/directory", nil); resp.StatusCode != http.StatusServiceUnavailable || !beta.srv.mustUpdate(alpha.domain) {
		t.Fatalf("signed the old way: %d, marked %v", resp.StatusCode, beta.srv.mustUpdate(alpha.domain))
	}
	c, err := alpha.st.Connection(beta.domain)
	if err != nil {
		t.Fatal(err)
	}
	if err := alpha.srv.fedCall(context.Background(), c, "GET", "/fed/v1/directory", nil, nil); err != nil {
		t.Fatal(err)
	}
	if beta.srv.mustUpdate(alpha.domain) {
		t.Fatal("still marked after a request signed as this version does")
	}

	// The same for a request to connect: kept and marked when signed the
	// old way, and the mark goes when the asker signs as this version does.
	gamma := l.start("gamma.e2e.test")
	if resp, _ := signedV1(t, gamma, alpha, "POST", "/fed/v1/connect", []byte("{}")); resp.StatusCode != http.StatusServiceUnavailable || !alpha.srv.mustUpdate(gamma.domain) {
		t.Fatalf("a request to connect signed the old way: %d, marked %v", resp.StatusCode, alpha.srv.mustUpdate(gamma.domain))
	}
	if a := gamma.partners("partners/connect", alpha.domain, http.StatusOK); a.State != store.Outgoing {
		t.Fatalf("asked again: %+v", a)
	}
	if alpha.srv.mustUpdate(gamma.domain) {
		t.Fatal("still marked after a request to connect signed as this version does")
	}
}

// Asking a later release that no longer takes this version's requests says
// that this server must update.
func TestAskingANewerServerSaysToUpdateHere(t *testing.T) {
	l := newLab(t)
	alpha, gamma := l.start("alpha.e2e.test"), l.start("gamma.e2e.test")
	gamma.gate.Store(gateNewer)
	a := alpha.partners("partners/connect", gamma.domain, http.StatusOK)
	if a.State != store.Outgoing || a.Note != "Request saved. gamma.e2e.test runs a newer version of Mohur that no longer takes this server's requests. Update Mohur on this server; the request goes once it has." {
		t.Fatalf("connect said %+v", a)
	}
	if c, err := alpha.st.Connection(gamma.domain); err != nil || c.Version != store.VersionNewer {
		t.Fatalf("not marked: %+v, %v", c, err)
	}
}

// A later release says it has no connection with us as this one does; only
// Mohur's own answer says so.
func TestALaterReleaseCanSayItHasNoConnection(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		fed    string
		want   bool
	}{
		{"this version", 403, fedVersion, true},
		{"a later release", 403, "3", true},
		{"no version", 403, "", false},
		{"a version before this one", 403, "1", false},
		{"not a number", 403, "2x", false},
		{"not a refusal", 200, fedVersion, false},
	} {
		resp := &http.Response{StatusCode: c.status, Header: http.Header{hConnection: {connectionNone}}}
		if c.fed != "" {
			resp.Header.Set(hFed, c.fed)
		}
		if got := endedAnswer(resp); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
