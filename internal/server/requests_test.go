package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// What becomes of our requests to connect: one that nobody answers any more,
// one the partner cannot take, one it had taken back, and one from a server
// that was set up again since.

// rowAt is how o's Partners page shows domain.
func rowAt(t *testing.T, o *org, domain string) partnerView {
	t.Helper()
	var list []partnerView
	o.adminCall("partners", nil, &list, http.StatusOK)
	for _, p := range list {
		if p.Domain == domain {
			return p
		}
	}
	t.Fatalf("%s does not list %s", o.domain, domain)
	return partnerView{}
}

// sharedClock has the orgs' servers and stores go by one clock.
type sharedClock struct {
	testClock
	orgs []*org
}

func clockOf(orgs ...*org) *sharedClock {
	c := &sharedClock{orgs: orgs}
	c.testClock.Set(time.Now())
	for _, o := range orgs {
		o.srv.SetClock(c.Now)
		o.st.SetClock(c.Now)
	}
	return c
}

// Set moves the clock and keeps the admins signed in, however far it goes.
func (c *sharedClock) Set(at time.Time) {
	c.testClock.Set(at)
	for _, o := range c.orgs {
		o.srv.mu.Lock()
		for k, v := range o.srv.admins {
			v.expires = at.Add(time.Hour)
			o.srv.admins[k] = v
		}
		o.srv.mu.Unlock()
	}
}

const month = 30 * 24 * time.Hour

// F24: a request the partner dropped unanswered said "Waiting for them" for
// good, though its admin found none, and cancelling it told the partner for
// thirty days more.
func TestARequestNoOneAnsweredIsSaidToBeSoAndAskedAgain(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	clock := clockOf(alpha, beta)
	asked := clock.Now()
	alpha.partners("partners/connect", beta.domain, http.StatusOK)
	if p := rowAt(t, alpha, beta.domain); p.Unanswered || p.Unsent || p.AddUs {
		t.Fatalf("just asked: %+v", p)
	}
	// Asking again while the partner keeps the first changes nothing: it
	// counts from the first there too.
	clock.Set(asked.Add(20 * 24 * time.Hour))
	alpha.partners("partners/connect", beta.domain, http.StatusOK)
	clock.Set(asked.Add(month - time.Minute))
	if p := rowAt(t, alpha, beta.domain); p.Unanswered || stateAt(beta, alpha.domain) != store.Incoming {
		t.Fatalf("a minute before the partner drops it: %+v, beta %s", p, stateAt(beta, alpha.domain))
	}

	clock.Set(asked.Add(month + time.Minute))
	beta.srv.tidy()
	if got := stateAt(beta, alpha.domain); got != "none" {
		t.Fatalf("beta keeps the request: %s", got)
	}
	if p := rowAt(t, alpha, beta.domain); !p.Unanswered || p.State != store.Outgoing {
		t.Fatalf("once it went unanswered: %+v", p)
	}

	// Asked again, it is a new request there, and counts anew here.
	if a := alpha.partners("partners/connect", beta.domain, http.StatusOK); a.State != store.Outgoing || a.Note != "" {
		t.Fatalf("asked again: %+v", a)
	}
	if p := rowAt(t, alpha, beta.domain); p.Unanswered || p.Since != clock.Now().Unix() || stateAt(beta, alpha.domain) != store.Incoming {
		t.Fatalf("after asking again: %+v, beta %s", p, stateAt(beta, alpha.domain))
	}
	clock.Set(asked.Add(2*month - time.Minute))
	if p := rowAt(t, alpha, beta.domain); p.Unanswered {
		t.Fatalf("the new request ended with the first: %+v", p)
	}
	beta.partners("partners/accept", alpha.domain, http.StatusOK)
	checkConnected(t, alpha, beta)
	clock.Set(asked.Add(5 * month))
	if p := rowAt(t, alpha, beta.domain); p.Unanswered || p.State != store.Connected {
		t.Fatalf("connected: %+v", p)
	}
}

// F24: cancelling a request no one has any more ends it here, says nothing
// and owes nothing, whether the partner answers or not. One the partner may
// still have is told of until it hears.
func TestCancellingARequestThePartnerNoLongerHasOwesNothing(t *testing.T) {
	l := newLab(t)
	alpha, beta, gamma, delta := l.start("alpha.e2e.test"), l.start("beta.e2e.test"), l.start("gamma.e2e.test"), l.start("delta.e2e.test")
	clock := clockOf(alpha, beta, gamma, delta)
	asked := clock.Now()
	alpha.partners("partners/connect", beta.domain, http.StatusOK)
	alpha.partners("partners/connect", gamma.domain, http.StatusOK)
	clock.Set(asked.Add(20 * 24 * time.Hour))
	alpha.partners("partners/connect", delta.domain, http.StatusOK)
	clock.Set(asked.Add(month + time.Minute))
	beta.srv.tidy()
	gamma.srv.tidy()

	gamma.gate.Store(gateFedCut)
	delta.gate.Store(gateFedCut)
	for _, o := range []*org{beta, gamma} {
		if a := alpha.partners("partners/remove", o.domain, http.StatusOK); a.Note != "" {
			t.Fatalf("cancelling the request to %s: %+v", o.domain, a)
		}
	}
	if a := alpha.partners("partners/remove", delta.domain, http.StatusOK); a.Note != notReached(delta.domain) {
		t.Fatalf("cancelling the request delta has: %+v", a)
	}
	if got := owes(t, alpha); len(got) != 1 || got[delta.domain] != store.OweDisconnect {
		t.Fatalf("alpha owes %v", got)
	}
	delta.gate.Store(gateOpen)
	payOwed(alpha)
	if got := [2]string{stateAt(delta, alpha.domain), stateAt(alpha, delta.domain)}; got != [2]string{"none", "none"} || len(owes(t, alpha)) != 0 {
		t.Fatalf("delta and alpha see each other as %v; alpha owes %v", got, owes(t, alpha))
	}
}

// F24: a request that never got through in thirty days was given up, and the
// page then said "Waiting for them" as if it had arrived.
func TestARequestThatNeverGotThroughSaysSoOnceGivenUp(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	clock := clockOf(alpha, beta)
	asked := clock.Now()
	beta.gate.Store(gateFedCut)
	alpha.partners("partners/connect", beta.domain, http.StatusOK)
	clock.Set(asked.Add(month - time.Minute))
	payOwed(alpha)
	if p := rowAt(t, alpha, beta.domain); !p.Unsent || p.Unanswered {
		t.Fatalf("while it is still sent: %+v", p)
	}
	clock.Set(asked.Add(month + time.Minute))
	if p := rowAt(t, alpha, beta.domain); !p.Unsent || p.Unanswered {
		t.Fatalf("until it is given up: %+v", p)
	}
	payOwed(alpha)
	if p := rowAt(t, alpha, beta.domain); p.Unsent || !p.Unanswered || len(owes(t, alpha)) != 0 {
		t.Fatalf("once given up: %+v, owes %v", p, owes(t, alpha))
	}
	// Asked again while it is still away, it is sent for as long again.
	alpha.partners("partners/connect", beta.domain, http.StatusOK)
	if p := rowAt(t, alpha, beta.domain); !p.Unsent || p.Unanswered {
		t.Fatalf("asked again: %+v", p)
	}
	clock.Set(asked.Add(month + time.Hour))
	beta.gate.Store(gateOpen)
	payOwed(alpha)
	if p := rowAt(t, alpha, beta.domain); p.Unsent || p.Unanswered || stateAt(beta, alpha.domain) != store.Incoming {
		t.Fatalf("once it got through: %+v, beta %s", p, stateAt(beta, alpha.domain))
	}
	// Beta keeps it from when it came, so that is when it counts from here.
	clock.Set(asked.Add(2*month + time.Hour - time.Minute))
	if p := rowAt(t, alpha, beta.domain); p.Unanswered || stateAt(beta, alpha.domain) != store.Incoming {
		t.Fatalf("a month after it got through, less a minute: %+v", p)
	}
}

// F22: a partner on a private network cannot check us from a request, and
// said so to a server that asked it again after a new key; the admin read
// that it could not be reached, and nothing after.
func TestAPartnerThatHasToAddUsIsSaidToBeSo(t *testing.T) {
	l := newLab(t)
	l.strict = true
	alpha, beta, gamma := l.start("alpha.e2e.test"), l.start("beta.e2e.test"), l.start("gamma.e2e.test")
	alpha.partners("partners/connect", beta.domain, http.StatusOK)
	beta.partners("partners/connect", alpha.domain, http.StatusOK)
	checkConnected(t, alpha, beta)
	payOwed(alpha)

	// Beta sets up its server again, and alpha's admin accepts its new key.
	rebuilt := l.start(beta.domain)
	alpha.srv.recheckPartners(context.Background(), 0)
	var res adminAnswer
	alpha.adminCall("partners/trust", map[string]any{"domain": beta.domain, "key": pausedFor(t, alpha, beta.domain).NewKey}, &res, http.StatusOK)
	if res.State != store.Outgoing || res.Note != "New key accepted. "+addNote(beta.domain) {
		t.Fatalf("alpha accepts beta's new key: %+v", res)
	}
	if p := rowAt(t, alpha, beta.domain); !p.AddUs || p.Unsent || p.Unanswered || len(owes(t, alpha)) != 0 {
		t.Fatalf("alpha's page: %+v, owes %v", p, owes(t, alpha))
	}
	rebuilt.partners("partners/connect", alpha.domain, http.StatusOK)
	checkConnected(t, alpha, rebuilt)
	if p := rowAt(t, alpha, beta.domain); p.AddUs {
		t.Fatalf("alpha's page once connected: %+v", p)
	}

	// The same when the request got through only later.
	gamma.gate.Store(gateFedCut)
	alpha.partners("partners/connect", gamma.domain, http.StatusOK)
	if p := rowAt(t, alpha, gamma.domain); p.AddUs || !p.Unsent {
		t.Fatalf("alpha's page while gamma is away: %+v", p)
	}
	gamma.gate.Store(gateOpen)
	payOwed(alpha)
	if p := rowAt(t, alpha, gamma.domain); !p.AddUs || p.Unsent {
		t.Fatalf("alpha's page once gamma answered: %+v", p)
	}
	// Gamma keeps nothing of it: cancelling tells it nothing.
	if a := alpha.partners("partners/remove", gamma.domain, http.StatusOK); a.Note != "" || len(owes(t, alpha)) != 0 {
		t.Fatalf("alpha cancels: %+v, owes %v", a, owes(t, alpha))
	}
}

// withdrawnAt has beta ask alpha and take it back while alpha cannot be told.
func withdrawnAt(t *testing.T, alpha, beta *org) {
	t.Helper()
	beta.partners("partners/connect", alpha.domain, http.StatusOK)
	alpha.gate.Store(gateFedCut)
	beta.partners("partners/remove", alpha.domain, http.StatusOK)
	alpha.gate.Store(gateOpen)
	if got := [2]string{stateAt(alpha, beta.domain), stateAt(beta, alpha.domain)}; got != [2]string{store.Incoming, "none"} {
		t.Fatalf("alpha and beta see each other as %v", got)
	}
}

// F33: Connect on a request the partner had taken back connected this side
// alone.
func TestConnectOnARequestTakenBackAsksInstead(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	withdrawnAt(t, alpha, beta)
	a := alpha.partners("partners/connect", beta.domain, http.StatusOK)
	if a.State != store.Outgoing || a.Note != withdrawnNote(beta.domain) {
		t.Fatalf("alpha's Connect: %+v", a)
	}
	if got := [2]string{stateAt(alpha, beta.domain), stateAt(beta, alpha.domain)}; got != [2]string{store.Outgoing, store.Incoming} {
		t.Fatalf("alpha and beta see each other as %v", got)
	}
	if got := owes(t, alpha); len(got) != 0 {
		t.Fatalf("alpha owes %v", got)
	}
	beta.partners("partners/accept", alpha.domain, http.StatusOK)
	checkConnected(t, alpha, beta)
}

// The same on a private network, where the partner cannot take the request.
func TestConnectOnARequestTakenBackByAPartnerThatHasToAddUs(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	withdrawnAt(t, alpha, beta)
	refuse := func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/fed/v1/connect" {
			return false
		}
		w.Header().Set(hFed, fedVersion)
		w.Header().Set(hConnection, connectionAdd)
		fail(w, http.StatusForbidden, "Add us.")
		return true
	}
	beta.answer.Store(&refuse)
	a := alpha.partners("partners/connect", beta.domain, http.StatusOK)
	if a.State != store.Outgoing || a.Note != "Request saved. "+addNote(beta.domain) {
		t.Fatalf("alpha's Connect: %+v", a)
	}
	if p := rowAt(t, alpha, beta.domain); p.State != store.Outgoing || !p.AddUs {
		t.Fatalf("alpha's page: %+v", p)
	}
}

// The partner's admin may accept before the answer to our request is read
// here. Its acceptance then finds us connected and changes nothing, so the
// partner is asked once more, and both end up connected.
func TestAnAcceptanceThatOvertakesTheAnswerIsNotLost(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	withdrawnAt(t, alpha, beta)
	var asked atomic.Int32
	h := beta.srv.Handler()
	overtaken := func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/fed/v1/connect" || asked.Add(1) > 1 {
			return false
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if !strings.Contains(rec.Body.String(), store.Incoming) {
			t.Errorf("beta answers %s", rec.Body)
		}
		if a := beta.partners("partners/accept", alpha.domain, http.StatusOK); a.Note != "" {
			t.Errorf("beta's Accept: %+v", a)
		}
		for k, v := range rec.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
		return true
	}
	beta.answer.Store(&overtaken)
	if a := alpha.partners("partners/connect", beta.domain, http.StatusOK); a.State != store.Connected || a.Note != "" {
		t.Fatalf("alpha's Connect: %+v", a)
	}
	checkConnected(t, alpha, beta)
	if n := asked.Load(); n != 2 {
		t.Fatalf("beta was asked %d times", n)
	}
}

// When that second question gets no answer, it is owed and sent again.
func TestASecondQuestionThatGetsNoAnswerIsSentAgain(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	withdrawnAt(t, alpha, beta)
	var asked atomic.Int32
	cut := func(_ http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/fed/v1/connect" && asked.Add(1) > 1 {
			panic(http.ErrAbortHandler)
		}
		return false
	}
	beta.answer.Store(&cut)
	if a := alpha.partners("partners/connect", beta.domain, http.StatusOK); a.State != store.Outgoing || a.Note != withdrawnNote(beta.domain) {
		t.Fatalf("alpha's Connect: %+v", a)
	}
	if got := owes(t, alpha); got[beta.domain] != store.OweConnect {
		t.Fatalf("alpha owes %v", got)
	}
	beta.answer.Store(nil)
	beta.partners("partners/accept", alpha.domain, http.StatusOK)
	payOwed(alpha)
	checkConnected(t, alpha, beta)
}

// F21: the way out of a request whose sender has a new key since was to
// decline it, which then refused that organization for thirty days. Either
// side connecting again takes its place.
func TestARequestFromAnEarlierKeyIsReplacedByEitherSide(t *testing.T) {
	for _, from := range []string{"the one that asked", "the one that was asked"} {
		t.Run(from, func(t *testing.T) {
			l := newLab(t)
			alpha, old := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
			old.partners("partners/connect", alpha.domain, http.StatusOK)
			alpha.inviteFor("aylin", "Aylin", old.domain)
			beta := l.start(old.domain)
			a := alpha.partners("partners/accept", beta.domain, http.StatusConflict)
			if !strings.Contains(a.Error, "has a new key since it asked") || strings.Contains(a.Error, "ecline") {
				t.Fatalf("alpha's Accept: %+v", a)
			}
			if c, _ := alpha.st.Connection(beta.domain); c.State != store.Incoming || c.Key != proto.B64(old.key) {
				t.Fatalf("the request became %+v", c)
			}
			asker, asked := beta, alpha
			if from == "the one that was asked" {
				asker, asked = alpha, beta
			}
			if a := asker.partners("partners/connect", asked.domain, http.StatusOK); a.State != store.Outgoing || a.Note != "" {
				t.Fatalf("%s connects: %+v", asker.domain, a)
			}
			if c, err := asked.st.Connection(asker.domain); err != nil || c.State != store.Incoming || c.Key != proto.B64(asker.key) {
				t.Fatalf("%s has %+v (%v)", asked.domain, c, err)
			}
			asked.partners("partners/accept", asker.domain, http.StatusOK)
			checkConnected(t, alpha, beta)
			// Whom an invite chose for the partner stays chosen.
			if p := rowAt(t, alpha, beta.domain); len(p.People) != 1 || p.People[0] != "aylin" {
				t.Fatalf("alpha's people for beta: %v", p.People)
			}
		})
	}
}
