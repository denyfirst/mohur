package server

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// A partner's key changes when it sets up its server again: what we had with
// it is paused until our admin accepts the new key, then asked for again; it
// goes on as it was when the earlier key comes back.

func pausedFor(t *testing.T, o *org, domain string) store.Connection {
	t.Helper()
	c, err := o.st.Connection(domain)
	if err != nil || c.State != store.KeyChanged {
		t.Fatalf("%s sees %s as %s (%v), not paused", o.domain, domain, c.State, err)
	}
	return c
}

func TestARebuiltPartnerThatAsksAgainIsConnectedOnceItsKeyIsAccepted(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	connect(t, alpha, beta)

	// beta sets up its server again and asks alpha, which pauses at once.
	rebuilt := l.start(beta.domain)
	var res map[string]any
	rebuilt.adminCall("partners/connect", map[string]any{"domain": alpha.domain}, &res, 200)
	if res["state"] != store.Outgoing || res["note"] != keyChangedNote(alpha.domain) {
		t.Fatalf("the rebuilt server was told %v", res)
	}
	c := pausedFor(t, alpha, beta.domain)
	if c.Key != proto.B64(beta.key) || c.NewKey != proto.B64(rebuilt.key) {
		t.Fatal("paused with the wrong keys")
	}
	aylin.call("GET", "/api/v1/keys?address=kamran@"+beta.domain, nil, nil, 403)
	if s := fedRaw(t, rebuilt, alpha, "GET", "/fed/v1/directory", nil, nil); s != 403 {
		t.Fatalf("the rebuilt server read alpha while paused: %d", s)
	}

	// Its admin accepts the new key: both are connected at once.
	alpha.adminCall("partners/trust", map[string]any{"domain": beta.domain, "key": c.NewKey}, &res, 200)
	if res["state"] != store.Connected || stateAt(alpha, beta.domain) != store.Connected || stateAt(rebuilt, alpha.domain) != store.Connected {
		t.Fatalf("after the key was accepted: %v, alpha %s, rebuilt %s", res, stateAt(alpha, beta.domain), stateAt(rebuilt, alpha.domain))
	}
	for _, pair := range [][2]*org{{rebuilt, alpha}, {alpha, rebuilt}} {
		if s := fedRaw(t, pair[0], pair[1], "GET", "/fed/v1/directory", nil, nil); s != 200 {
			t.Fatalf("%s reads %s: %d", pair[0].domain, pair[1].domain, s)
		}
	}
}

func TestAcceptingANewKeyAsksAPartnerThatCannotBeReachedLater(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	connect(t, alpha, beta)
	rebuilt := l.start(beta.domain)
	alpha.srv.recheckPartners(context.Background(), 0)
	c := pausedFor(t, alpha, beta.domain)

	rebuilt.gate.Store(gateFedCut)
	var res map[string]any
	alpha.adminCall("partners/trust", map[string]any{"domain": beta.domain, "key": c.NewKey}, &res, 200)
	note, _ := res["note"].(string)
	if res["state"] != store.Outgoing || !strings.HasPrefix(note, "New key accepted. Request saved. "+beta.domain+" could not be reached now") {
		t.Fatalf("accepted while the partner is away: %v", res)
	}
	if got := owes(t, alpha); got[beta.domain] != store.OweConnect {
		t.Fatalf("alpha owes %v", got)
	}
	rebuilt.gate.Store(gateOpen)
	payOwed(alpha)
	if stateAt(rebuilt, alpha.domain) != store.Incoming || stateAt(alpha, beta.domain) != store.Outgoing {
		t.Fatalf("once it can be reached: rebuilt %s, alpha %s", stateAt(rebuilt, alpha.domain), stateAt(alpha, beta.domain))
	}
	if got := owes(t, alpha); len(got) != 0 {
		t.Fatalf("alpha still owes %v", got)
	}
}

func TestAPausedPartnerWhoseEarlierKeyIsBackGoesOn(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	connect(t, alpha, beta)
	ctx := context.Background()

	// beta set up its server again by mistake, then put the old one back.
	rebuilt := l.start(beta.domain)
	alpha.srv.recheckPartners(ctx, 0)
	shown := pausedFor(t, alpha, beta.domain).NewKey
	l.route(beta)
	alpha.srv.recheckPartners(ctx, 0)
	c, _ := alpha.st.Connection(beta.domain)
	if c.State != store.Connected || c.Key != proto.B64(beta.key) || c.NewKey != "" {
		t.Fatalf("the earlier key back, on a check: %+v", c)
	}
	// A review left open on the page finds nothing to accept.
	var stale map[string]any
	alpha.adminCall("partners/trust", map[string]any{"domain": beta.domain, "key": shown}, &stale, 409)
	if stale["error"] != "There is no key change to accept." {
		t.Fatalf("a stale review: %v", stale)
	}
	if s := fedRaw(t, beta, alpha, "GET", "/fed/v1/directory", nil, nil); s != 200 {
		t.Fatalf("beta reads alpha: %d", s)
	}

	// The same, found when the admin reviews the key.
	l.route(rebuilt)
	alpha.srv.recheckPartners(ctx, 0)
	c = pausedFor(t, alpha, beta.domain)
	l.route(beta)
	var res map[string]any
	alpha.adminCall("partners/trust", map[string]any{"domain": beta.domain, "key": c.NewKey}, &res, 200)
	if res["state"] != store.Connected || res["note"] != beta.domain+" shows its earlier key again, so nothing changed: you go on as before." {
		t.Fatalf("the earlier key back, on a review: %v", res)
	}
	if c, _ := alpha.st.Connection(beta.domain); c.State != store.Connected || c.Key != proto.B64(beta.key) || c.NewKey != "" {
		t.Fatalf("after the review: %+v", c)
	}
}

func TestAKeyThatChangesAgainIsShownForReview(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	connect(t, alpha, beta)
	ctx := context.Background()
	first := l.start(beta.domain)
	alpha.srv.recheckPartners(ctx, 0)
	if c := pausedFor(t, alpha, beta.domain); c.NewKey != proto.B64(first.key) {
		t.Fatal("the first new key is not shown")
	}
	// Another one since: a check shows it.
	second := l.start(beta.domain)
	alpha.srv.recheckPartners(ctx, 0)
	if c := pausedFor(t, alpha, beta.domain); c.NewKey != proto.B64(second.key) {
		t.Fatal("a check did not show the newest key")
	}
	// And another one, found by the review of the one shown.
	third := l.start(beta.domain)
	var res map[string]any
	alpha.adminCall("partners/trust", map[string]any{"domain": beta.domain, "key": proto.B64(second.key)}, &res, 409)
	if res["error"] != "The organization's key changed again. Review the new one." {
		t.Fatalf("a review of a key that changed again: %v", res)
	}
	c := pausedFor(t, alpha, beta.domain)
	if c.NewKey != proto.B64(third.key) || c.Key != proto.B64(beta.key) {
		t.Fatal("a review did not show the newest key")
	}
	alpha.adminCall("partners/trust", map[string]any{"domain": beta.domain, "key": c.NewKey}, nil, 200)
	if c, _ := alpha.st.Connection(beta.domain); c.Key != proto.B64(third.key) || c.State != store.Outgoing {
		t.Fatalf("after the review: %+v", c)
	}
}

func TestOurRequestIsPausedWhenThePartnersKeyChanges(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	ctx := context.Background()
	alpha.adminCall("partners/connect", map[string]any{"domain": beta.domain}, nil, 200)
	rebuilt := l.start(beta.domain)
	alpha.srv.recheckPartners(ctx, 0)
	if c := pausedFor(t, alpha, beta.domain); c.Paused != store.Outgoing {
		t.Fatalf("paused from %q", c.Paused)
	}
	// The earlier key back: the request again, sent again.
	l.route(beta)
	alpha.srv.recheckPartners(ctx, 0)
	if stateAt(alpha, beta.domain) != store.Outgoing {
		t.Fatalf("alpha sees %s", stateAt(alpha, beta.domain))
	}
	if got := owes(t, alpha); got[beta.domain] != store.OweConnect {
		t.Fatalf("alpha owes %v", got)
	}
	payOwed(alpha)
	if stateAt(beta, alpha.domain) != store.Incoming {
		t.Fatalf("beta sees %s", stateAt(beta, alpha.domain))
	}
	// A new key accepted: the rebuilt server is asked.
	l.route(rebuilt)
	alpha.srv.recheckPartners(ctx, 0)
	c := pausedFor(t, alpha, beta.domain)
	alpha.adminCall("partners/trust", map[string]any{"domain": beta.domain, "key": c.NewKey}, nil, 200)
	if stateAt(alpha, beta.domain) != store.Outgoing || stateAt(rebuilt, alpha.domain) != store.Incoming {
		t.Fatalf("after the review: alpha %s, rebuilt %s", stateAt(alpha, beta.domain), stateAt(rebuilt, alpha.domain))
	}
}

func TestRemovingAPausedPartnerTellsItsNewServer(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	connect(t, alpha, beta)
	rebuilt := l.start(beta.domain)
	rebuilt.adminCall("partners/connect", map[string]any{"domain": alpha.domain}, nil, 200)
	pausedFor(t, alpha, beta.domain)
	alpha.adminCall("partners/remove", map[string]any{"domain": beta.domain, "state": store.KeyChanged}, nil, 200)
	if stateAt(alpha, beta.domain) != "none" || stateAt(rebuilt, alpha.domain) != "none" {
		t.Fatalf("after the removal: alpha %s, rebuilt %s", stateAt(alpha, beta.domain), stateAt(rebuilt, alpha.domain))
	}
}

func TestNoOneElseCanPauseAConnection(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	gamma := l.start("gamma.e2e.test")
	connect(t, alpha, beta)
	// gamma asks in beta's name: the key beta's domain shows does not sign it.
	s := fedRaw(t, gamma, alpha, "POST", "/fed/v1/connect", []byte("{}"), func(r *http.Request) { r.Header.Set(hFrom, beta.domain) })
	if s != http.StatusForbidden || stateAt(alpha, beta.domain) != store.Connected {
		t.Fatalf("a request in beta's name: %d, alpha sees beta as %s", s, stateAt(alpha, beta.domain))
	}
}

func TestAnOlderServersRequestIsKeptAndShown(t *testing.T) {
	l := newLab(t)
	alpha, gamma := l.start("alpha.e2e.test"), l.start("gamma.e2e.test")
	nonce := randomID()
	resp, msg := signedV1Nonce(t, gamma, alpha, "POST", "/fed/v1/connect", []byte("{}"), nonce)
	if resp.StatusCode != http.StatusServiceUnavailable || msg != "Alpha LLC (alpha.e2e.test) runs a newer version of Mohur and has your request. Update Mohur on this server to connect with them." {
		t.Fatalf("the older server was told %d %q", resp.StatusCode, msg)
	}
	var list []map[string]any
	alpha.adminCall("partners", nil, &list, 200)
	if len(list) != 1 || list[0]["domain"] != gamma.domain || list[0]["state"] != store.Incoming || list[0]["version"] != store.VersionOlder {
		t.Fatalf("the Partners page shows %v", list)
	}
	// The same request again is not taken.
	if err := alpha.st.Disconnect(gamma.domain); err != nil {
		t.Fatal(err)
	}
	if resp, _ := signedV1Nonce(t, gamma, alpha, "POST", "/fed/v1/connect", []byte("{}"), nonce); resp.StatusCode != http.StatusServiceUnavailable || stateAt(alpha, gamma.domain) != "none" {
		t.Fatalf("sent again: %d, alpha sees %s", resp.StatusCode, stateAt(alpha, gamma.domain))
	}
	// Signed the old way by another key than its domain shows, it is refused.
	s := fedRaw(t, gamma, alpha, "POST", "/fed/v1/connect", []byte("{}"), func(r *http.Request) {
		_, key, _ := alpha.srv.org()
		r.Header.Set(hSig, proto.Sign(key, proto.ContextFedV1, fedFields(r.Method, r.URL.RequestURI(), gamma.domain, alpha.domain, r.Header.Get(hTime), r.Header.Get(hNonce), sha256Sum([]byte("{}")))...))
	})
	if s != http.StatusForbidden || stateAt(alpha, gamma.domain) != "none" {
		t.Fatalf("a request signed by another key: %d, alpha sees %s", s, stateAt(alpha, gamma.domain))
	}
}

func TestAKnownPartnerSigningTheOldWayIsMarked(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	connect(t, alpha, beta)
	nonce := randomID()
	if resp, _ := signedV1Nonce(t, alpha, beta, "GET", "/fed/v1/directory", nil, nonce); resp.StatusCode != http.StatusServiceUnavailable || !beta.srv.mustUpdate(alpha.domain) {
		t.Fatalf("signed the old way: %d, marked %v", resp.StatusCode, beta.srv.mustUpdate(alpha.domain))
	}
	// alpha answers as this version; the same request again marks nothing.
	c, err := beta.st.Connection(alpha.domain)
	if err != nil {
		t.Fatal(err)
	}
	if err := beta.srv.answered(c, &http.Response{StatusCode: http.StatusOK, Header: http.Header{hFed: {fedVersion}}}, ""); err != nil {
		t.Fatal(err)
	}
	if resp, _ := signedV1Nonce(t, alpha, beta, "GET", "/fed/v1/directory", nil, nonce); resp.StatusCode != http.StatusServiceUnavailable || beta.srv.mustUpdate(alpha.domain) {
		t.Fatalf("sent again: %d, marked %v", resp.StatusCode, beta.srv.mustUpdate(alpha.domain))
	}
}

// The check every six hours looks at every partner, even one whose last check
// seems to come later, as after the clock was put back.
func TestTheFullCheckLooksAtEveryPartner(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	connect(t, alpha, beta)
	later := time.Now().Add(time.Hour)
	alpha.st.SetClock(func() time.Time { return later })
	c, _ := alpha.st.Connection(beta.domain)
	if err := alpha.st.Checked(proto.OrgDoc{Domain: c.Domain, Name: c.Name, Server: c.Server, Key: c.Key}); err != nil {
		t.Fatal(err)
	}
	alpha.st.SetClock(time.Now)
	l.start(beta.domain)
	alpha.srv.recheckPartners(context.Background(), 0)
	pausedFor(t, alpha, beta.domain)
}

func TestPartnersNotCheckedForSixHoursAreCheckedAtStart(t *testing.T) {
	l := newLab(t)
	alpha, beta, gamma := l.start("alpha.e2e.test"), l.start("beta.e2e.test"), l.start("gamma.e2e.test")
	connect(t, alpha, beta)
	connect(t, alpha, gamma)
	// gamma was last checked seven hours ago, beta just now; both set up
	// their servers again.
	then := time.Now().Add(-7 * time.Hour)
	alpha.st.SetClock(func() time.Time { return then })
	c, _ := alpha.st.Connection(gamma.domain)
	if err := alpha.st.Checked(proto.OrgDoc{Domain: c.Domain, Name: c.Name, Server: c.Server, Key: c.Key}); err != nil {
		t.Fatal(err)
	}
	alpha.st.SetClock(time.Now)
	l.start(beta.domain)
	l.start(gamma.domain)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go alpha.srv.Run(ctx)
	deadline := time.Now().Add(20 * time.Second)
	for stateAt(alpha, gamma.domain) != store.KeyChanged {
		if time.Now().After(deadline) {
			t.Fatal("gamma was not checked at start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// beta comes first and was checked just now.
	if stateAt(alpha, beta.domain) != store.Connected {
		t.Fatalf("beta, checked just now, is %s", stateAt(alpha, beta.domain))
	}
}
