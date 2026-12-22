package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// The connection handshake arrives on both sides: the adminAnswer to Connect is
// read, and a request, acceptance, removal or decline that could not be
// delivered is owed and sent again until it is.

// adminAnswer is what the admin pages get back from Connect, Accept and Remove.
type adminAnswer struct {
	State string `json:"state"`
	Note  string `json:"note"`
	Error string `json:"error"`
}

func (o *org) partners(path, domain string, want int) adminAnswer {
	o.lab.t.Helper()
	var a adminAnswer
	in := map[string]any{"domain": domain}
	if path == "partners/remove" {
		// The page showed the partner as it is.
		c, _ := o.st.Connection(domain)
		in["state"] = c.State
	}
	o.adminCall(path, in, &a, want)
	return a
}

// payOwed makes every notice o owes due and waits for the tries.
func payOwed(o *org) {
	o.srv.mu.Lock()
	clear(o.srv.owedNext)
	o.srv.mu.Unlock()
	o.srv.startOwed(context.Background())
	o.srv.owedWork.Wait()
}

func owes(t *testing.T, o *org) map[string]string {
	t.Helper()
	all, err := o.st.OwedAll()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, x := range all {
		out[x.Conn.Domain] = x.What
	}
	return out
}

func stateAt(o *org, domain string) string {
	c, err := o.st.Connection(domain)
	if errors.Is(err, store.ErrNotFound) {
		return "none"
	}
	if err != nil {
		return err.Error()
	}
	return c.State
}

func unsentAt(t *testing.T, o *org, domain string) bool {
	t.Helper()
	var list []partnerView
	o.adminCall("partners", nil, &list, http.StatusOK)
	for _, p := range list {
		if p.Domain == domain {
			return p.Unsent
		}
	}
	t.Fatalf("%s does not list %s", o.domain, domain)
	return false
}

func orgDoc(o *org) proto.OrgDoc {
	return proto.OrgDoc{Domain: o.domain, Name: o.domain, Server: o.server, Key: proto.B64(o.key)}
}

// S8, C47: a Connect answered "connected" leaves the asking side waiting.
func TestAConnectAnsweredConnectedConnectsTheAskingSide(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	beta.gate.Store(gateFedCut)
	a := alpha.partners("partners/connect", beta.domain, http.StatusOK)
	if a.State != store.Outgoing || !strings.Contains(a.Note, "beta.e2e.test could not be reached now; Mohur sends the request when it can") {
		t.Fatalf("alpha's Connect: %+v", a)
	}
	if !unsentAt(t, alpha, beta.domain) {
		t.Fatal("alpha's list does not say the request has not reached beta")
	}
	beta.gate.Store(gateOpen)

	// Beta asks Alpha before Alpha's request is sent again.
	if a := beta.partners("partners/connect", alpha.domain, http.StatusOK); a.State != store.Connected || a.Note != "" {
		t.Fatalf("beta's Connect: %+v", a)
	}
	if got := [2]string{stateAt(alpha, beta.domain), stateAt(beta, alpha.domain)}; got != [2]string{store.Connected, store.Connected} {
		t.Fatalf("alpha and beta see each other as %v", got)
	}
	// Alpha's request is moot; the accept it owes now arrives.
	if got := owes(t, alpha); got[beta.domain] != store.OweAccept {
		t.Fatalf("alpha owes %v", got)
	}
	payOwed(alpha)
	if got := owes(t, alpha); len(got) != 0 {
		t.Fatalf("alpha still owes %v", got)
	}
	if unsentAt(t, alpha, beta.domain) || unsentAt(t, beta, alpha.domain) {
		t.Fatal("a list still says something has not arrived")
	}
}

// C47: a request that could not be delivered is sent again, not dropped.
func TestARequestThatDidNotArriveIsSentAgain(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	nextTry := func() retry {
		alpha.srv.mu.Lock()
		defer alpha.srv.mu.Unlock()
		return alpha.srv.owedNext[beta.domain]
	}
	beta.gate.Store(gateFedCut)
	alpha.partners("partners/connect", beta.domain, http.StatusOK)
	// The first try was just now: the next waits.
	if r := nextTry(); r.wait != owedFirst || !r.next.After(time.Now().Add(owedFirst-time.Second)) {
		t.Fatalf("after Connect, next try: %+v", r)
	}
	payOwed(alpha)
	if got := owes(t, alpha); got[beta.domain] != store.OweConnect {
		t.Fatalf("after a try that failed, alpha owes %v", got)
	}
	// The next try waits, twice as long after each try that fails.
	if r := nextTry(); r.wait != owedFirst || !r.next.After(time.Now().Add(owedFirst-time.Second)) {
		t.Fatalf("next try: %+v", r)
	}
	alpha.srv.startOwed(context.Background())
	alpha.srv.owedWork.Wait()
	if r := nextTry(); r.wait != owedFirst {
		t.Fatalf("a try that was not due ran: %+v", r)
	}
	alpha.srv.mu.Lock()
	alpha.srv.owedNext[beta.domain] = retry{next: time.Now(), wait: owedFirst}
	alpha.srv.mu.Unlock()
	alpha.srv.startOwed(context.Background())
	alpha.srv.owedWork.Wait()
	if r := nextTry(); r.wait != 2*owedFirst {
		t.Fatalf("next try after two that failed: %+v", r)
	}

	beta.gate.Store(gateOpen)
	// One try at a time: none starts while one is on its way.
	alpha.srv.mu.Lock()
	alpha.srv.paying[beta.domain] = true
	alpha.srv.mu.Unlock()
	payOwed(alpha)
	if got := stateAt(beta, alpha.domain); got != "none" {
		t.Fatalf("a second try started: beta sees alpha as %s", got)
	}
	alpha.srv.donePaying(beta.domain)
	payOwed(alpha)
	if got := stateAt(beta, alpha.domain); got != store.Incoming {
		t.Fatalf("beta sees alpha as %s", got)
	}
	if stateAt(alpha, beta.domain) != store.Outgoing || len(owes(t, alpha)) != 0 || unsentAt(t, alpha, beta.domain) {
		t.Fatalf("alpha: %s, owes %v", stateAt(alpha, beta.domain), owes(t, alpha))
	}
}

// C48: an acceptance that could not be delivered is sent again.
func TestAnAcceptanceThatDidNotArriveIsSentAgain(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	alpha.partners("partners/connect", beta.domain, http.StatusOK)
	alpha.gate.Store(gateFedRefuse)
	a := beta.partners("partners/accept", alpha.domain, http.StatusOK)
	if a.State != store.Connected || a.Note != "alpha.e2e.test could not be reached now; Mohur tells it when it can." {
		t.Fatalf("beta's Accept: %+v", a)
	}
	if stateAt(alpha, beta.domain) != store.Outgoing || !unsentAt(t, beta, alpha.domain) {
		t.Fatal("the acceptance arrived, or beta's list does not say it has not")
	}
	alpha.gate.Store(gateOpen)
	payOwed(beta)
	if got := stateAt(alpha, beta.domain); got != store.Connected {
		t.Fatalf("alpha sees beta as %s", got)
	}
	if len(owes(t, beta)) != 0 {
		t.Fatalf("beta still owes %v", owes(t, beta))
	}
}

// C48, C115: a removal that could not be delivered is sent again.
func TestARemovalThatDidNotArriveIsSentAgain(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	connect(t, alpha, beta)
	beta.gate.Store(gateFedCut)
	if a := alpha.partners("partners/remove", beta.domain, http.StatusOK); a.Note != "beta.e2e.test could not be reached now; Mohur tells it when it can." {
		t.Fatalf("alpha's Remove: %+v", a)
	}
	if stateAt(alpha, beta.domain) != "none" || stateAt(beta, alpha.domain) != store.Connected {
		t.Fatal("not as expected before the removal arrives")
	}
	beta.gate.Store(gateOpen)
	payOwed(alpha)
	if got := stateAt(beta, alpha.domain); got != "none" {
		t.Fatalf("beta still sees alpha as %s", got)
	}
	if len(owes(t, alpha)) != 0 {
		t.Fatalf("alpha still owes %v", owes(t, alpha))
	}
}

// C115: Decline tells the asker, now or later, so it waits for nothing.
func TestADeclineTellsTheAsker(t *testing.T) {
	l := newLab(t)
	alpha, beta, gamma := l.start("alpha.e2e.test"), l.start("beta.e2e.test"), l.start("gamma.other.test")
	alpha.partners("partners/connect", beta.domain, http.StatusOK)
	if a := beta.partners("partners/remove", alpha.domain, http.StatusOK); a.Note != "" {
		t.Fatalf("beta's Decline: %+v", a)
	}
	if got := stateAt(alpha, beta.domain); got != "none" {
		t.Fatalf("alpha still sees beta as %s", got)
	}

	gamma.partners("partners/connect", beta.domain, http.StatusOK)
	gamma.gate.Store(gateFedCut)
	if a := beta.partners("partners/remove", gamma.domain, http.StatusOK); a.Note == "" {
		t.Fatal("beta was not told gamma could not be reached")
	}
	gamma.gate.Store(gateOpen)
	payOwed(beta)
	if got := stateAt(gamma, beta.domain); got != "none" {
		t.Fatalf("gamma still sees beta as %s", got)
	}
}

// C47: a Mohur that does not read the adminAnswer to Connect hears the accept.
func TestAnAskerThatDoesNotReadTheAnswerIsAcceptedToo(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	if _, err := beta.st.Ask(orgDoc(alpha)); err != nil {
		t.Fatal(err)
	}
	if _, err := alpha.st.Ask(orgDoc(beta)); err != nil {
		t.Fatal(err)
	}
	if s := fedRaw(t, alpha, beta, "POST", "/fed/v1/connect", []byte("{}"), nil); s != http.StatusOK {
		t.Fatalf("connect: %d", s)
	}
	if stateAt(beta, alpha.domain) != store.Connected || stateAt(alpha, beta.domain) != store.Outgoing {
		t.Fatal("not as expected before the accept")
	}
	// The running server sends it on its own.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go beta.srv.Run(ctx)
	for end := time.Now().Add(3 * holdTick); stateAt(alpha, beta.domain) != store.Connected; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the accept was not sent")
		}
	}
}

// C48: Connect on a partner's request accepts it, and the partner is told
// when it can be reached.
func TestAConnectThatAcceptsARequestIsSentAgain(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	alpha.partners("partners/connect", beta.domain, http.StatusOK)
	alpha.gate.Store(gateFedCut)
	a := beta.partners("partners/connect", alpha.domain, http.StatusOK)
	if a.State != store.Connected || a.Note != "alpha.e2e.test could not be reached now; Mohur tells it when it can." {
		t.Fatalf("beta's Connect: %+v", a)
	}
	if got := owes(t, beta); got[alpha.domain] != store.OweAccept || !unsentAt(t, beta, alpha.domain) {
		t.Fatalf("beta owes %v", got)
	}
	alpha.gate.Store(gateOpen)
	payOwed(beta)
	if got := stateAt(alpha, beta.domain); got != store.Connected {
		t.Fatalf("alpha sees beta as %s", got)
	}
}

// A notice that no longer fits our state is dropped unsent: an old request
// does not ask again, an old acceptance does not accept, and the end of an
// old connection does not end a new one.
func TestAStaleOwedNoticeIsDroppedUnsent(t *testing.T) {
	l := newLab(t)
	alpha, beta, gamma := l.start("alpha.e2e.test"), l.start("beta.e2e.test"), l.start("gamma.e2e.test")
	delta := l.start("delta.e2e.test")
	owe := func(o *org, d, what string) {
		t.Helper()
		c, err := o.st.Connection(d)
		if err != nil {
			t.Fatal(err)
		}
		if err := o.st.Owe(c, what); err != nil {
			t.Fatal(err)
		}
	}
	// Connected with beta, which no longer knows us: a request would ask it.
	connect(t, alpha, beta)
	if err := beta.st.Disconnect(alpha.domain); err != nil {
		t.Fatal(err)
	}
	owe(alpha, beta.domain, store.OweConnect)
	// Connected with gamma: the end of a connection would end it.
	connect(t, alpha, gamma)
	owe(alpha, gamma.domain, store.OweDisconnect)
	// Asking delta: an acceptance is refused and would be sent again.
	alpha.partners("partners/connect", delta.domain, http.StatusOK)
	owe(alpha, delta.domain, store.OweAccept)

	payOwed(alpha)
	if got := owes(t, alpha); len(got) != 0 {
		t.Fatalf("alpha still owes %v", got)
	}
	if got := [3]string{stateAt(beta, alpha.domain), stateAt(gamma, alpha.domain), stateAt(delta, alpha.domain)}; got != [3]string{"none", store.Connected, store.Incoming} {
		t.Fatalf("beta, gamma and delta see alpha as %v", got)
	}
}

// What we owe a partner is dropped when something newer between us makes it
// moot: our own Connect, or the partner's removal.
func TestNewerStepsMakeWhatIsOwedMoot(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	connect(t, alpha, beta)
	beta.gate.Store(gateFedCut)
	alpha.partners("partners/remove", beta.domain, http.StatusOK)
	alpha.partners("partners/connect", beta.domain, http.StatusOK)
	if got := owes(t, alpha); got[beta.domain] != store.OweConnect {
		t.Fatalf("alpha owes %v", got)
	}
	beta.gate.Store(gateOpen)
	payOwed(alpha)
	if got := [2]string{stateAt(alpha, beta.domain), stateAt(beta, alpha.domain)}; got != [2]string{store.Connected, store.Connected} {
		t.Fatalf("alpha and beta see each other as %v", got)
	}
	// Alpha never heard that Beta removed it, so Beta asking again finds it
	// still connected; the removal Beta owed is not sent.
	alpha.gate.Store(gateFedRefuse)
	beta.partners("partners/remove", alpha.domain, http.StatusOK)
	alpha.gate.Store(gateOpen)
	if a := beta.partners("partners/connect", alpha.domain, http.StatusOK); a.State != store.Connected {
		t.Fatalf("beta asks again: %+v", a)
	}
	if got := owes(t, beta); len(got) != 0 {
		t.Fatalf("beta owes %v after asking again", got)
	}

	// A partner's removal drops the acceptance we still owed it.
	gamma := l.start("gamma.e2e.test")
	gamma.partners("partners/connect", beta.domain, http.StatusOK)
	gamma.gate.Store(gateFedRefuse)
	beta.partners("partners/accept", gamma.domain, http.StatusOK)
	gamma.gate.Store(gateOpen)
	if got := owes(t, beta); got[gamma.domain] != store.OweAccept {
		t.Fatalf("beta owes %v", got)
	}
	gamma.partners("partners/remove", beta.domain, http.StatusOK)
	if stateAt(beta, gamma.domain) != "none" || len(owes(t, beta)) != 0 {
		t.Fatalf("beta: %s, owes %v", stateAt(beta, gamma.domain), owes(t, beta))
	}
}

// A request the partner refuses for good is removed, now or when it is sent
// again.
func TestARequestThePartnerRefusesIsRemoved(t *testing.T) {
	l := newLab(t)
	alpha, beta, gamma := l.start("alpha.e2e.test"), l.start("beta.e2e.test"), l.start("gamma.e2e.test")
	alpha.partners("partners/connect", beta.domain, http.StatusOK)
	beta.partners("partners/remove", alpha.domain, http.StatusOK) // declines e2e.test
	if a := alpha.partners("partners/connect", beta.domain, http.StatusConflict); a.Error != "beta.e2e.test refused the request. Its admin can connect to you instead." {
		t.Fatalf("alpha's Connect: %+v", a)
	}
	if got := stateAt(alpha, beta.domain); got != "none" {
		t.Fatalf("alpha keeps a request: %s", got)
	}
	// Sent again later: the same.
	beta.gate.Store(gateFedCut)
	gamma.partners("partners/connect", beta.domain, http.StatusOK)
	beta.gate.Store(gateOpen)
	payOwed(gamma)
	if stateAt(gamma, beta.domain) != "none" || len(owes(t, gamma)) != 0 {
		t.Fatalf("gamma: %s, owes %v", stateAt(gamma, beta.domain), owes(t, gamma))
	}
}

// What cannot be delivered in 30 days is given up.
func TestAnOwedNoticeIsGivenUpAfterThirtyDays(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	connect(t, alpha, beta)
	beta.gate.Store(gateFedCut)
	alpha.partners("partners/remove", beta.domain, http.StatusOK)
	clock := &testClock{t: time.Now().Add(store.OwedKeep - time.Minute)}
	alpha.srv.SetClock(clock.Now)
	defer alpha.srv.SetClock(time.Now)
	payOwed(alpha)
	if got := owes(t, alpha); got[beta.domain] != store.OweDisconnect {
		t.Fatalf("before thirty days alpha owes %v", got)
	}
	clock.Add(time.Minute)
	payOwed(alpha)
	if got := owes(t, alpha); len(got) != 0 {
		t.Fatalf("after thirty days alpha owes %v", got)
	}
}
