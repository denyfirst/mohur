package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/store"
)

// A partner's clock is read from its answers: its time as our request came,
// against the time we signed. Only Mohur's own answer counts, a minute or
// more is kept, and less forgets it (C162).
func TestAnAnswerSaysHowFarAPartnersClockIs(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	const d = "beta.e2e.test"
	const ours = int64(1_800_000_000)
	answer := func(fed, theirs, signed string, withRequest bool) *http.Response {
		resp := &http.Response{StatusCode: 200, Header: http.Header{}}
		if fed != "" {
			resp.Header.Set(hFed, fed)
		}
		if theirs != "" {
			resp.Header.Set(hTime, theirs)
		}
		if withRequest {
			resp.Request = &http.Request{Header: http.Header{}}
			if signed != "" {
				resp.Request.Header.Set(hTime, signed)
			}
		}
		return resp
	}
	at := func(n int64) string { return strconv.FormatInt(n, 10) }
	kept := func() int64 {
		off, ok := alpha.srv.clockOffBy(d)
		if !ok {
			return 0
		}
		return off
	}
	if off, seen := alpha.srv.clockSeen(d, answer(fedVersion, at(ours-420), at(ours), true)); !seen || off != -420 || kept() != -420 {
		t.Fatalf("seven minutes behind: %d, %v, kept %d", off, seen, kept())
	}
	// Nothing here says anything: the seven minutes stay.
	for name, resp := range map[string]*http.Response{
		"not Mohur's":         answer("", at(ours), at(ours), true),
		"a version before":    answer("1", at(ours), at(ours), true),
		"no time (0.2.0)":     answer(fedVersion, "", at(ours), true),
		"a time not a number": answer(fedVersion, "soon", at(ours), true),
		"a time of zero":      answer(fedVersion, "0", at(ours), true),
		"a time before 1970":  answer(fedVersion, "-5", at(ours), true),
		"no request":          answer(fedVersion, at(ours), at(ours), false),
		"a request unsigned":  answer(fedVersion, at(ours), "", true),
	} {
		if _, seen := alpha.srv.clockSeen(d, resp); seen || kept() != -420 {
			t.Fatalf("%s changed it: %v, kept %d", name, seen, kept())
		}
	}
	if off, seen := alpha.srv.clockSeen(d, answer("3", at(ours+90), at(ours), true)); !seen || off != 90 || kept() != 90 {
		t.Fatalf("a later release a minute and a half ahead: %d, %v, kept %d", off, seen, kept())
	}
	if off, seen := alpha.srv.clockSeen(d, answer(fedVersion, at(ours+59), at(ours), true)); !seen || off != 59 || kept() != 0 {
		t.Fatalf("under a minute: %d, %v, kept %d", off, seen, kept())
	}
	if minutes(-420) != -7 || minutes(90) != 2 || minutes(89) != 1 || minutes(-29) != 0 {
		t.Fatal("minutes rounds wrong")
	}
}

// A partner whose clock is off: every answer says its time, a request too far
// out is refused with words that say why, the app hears why its message
// waits, and the Partners page shows by how much until the clocks agree.
func TestAPartnersClockThatIsOffIsShownUntilItIsRight(t *testing.T) {
	alpha, beta, aylin, kamran, clock := heldLab(t)
	ctx := context.Background()
	var lag atomic.Int64
	beta.srv.SetClock(func() time.Time { return clock.Now().Add(time.Duration(lag.Load())) })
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
	conn, err := alpha.st.Connection(beta.domain)
	if err != nil {
		t.Fatal(err)
	}
	keys := "/api/v1/keys?address=" + kamran.address
	// What the lab's setup set going between the two ends first: an answer
	// beta gave before its clock moved would otherwise reach alpha after
	// it, and say the clocks agree.
	for _, o := range []*org{alpha, beta} {
		o.srv.owedWork.Wait()
		o.srv.heldWork.Wait()
	}
	quiet(t, alpha, beta)

	// Seven minutes behind: refused, with why.
	lag.Store(int64(-7 * time.Minute))
	err = alpha.srv.fedCall(ctx, conn, "GET", "/fed/v1/directory", nil, nil)
	var fe *fedError
	if !clockOff(err) || !errors.As(err, &fe) || fe.status != http.StatusForbidden || fe.msg != "Refused: the clocks of this server and yours differ by more than five minutes." {
		t.Fatalf("seven minutes behind: %v", err)
	}
	if p := partner(); p.Clock != -420 || p.Now != clock.Now().Unix() {
		t.Fatalf("the page: clock %d, now %d", p.Clock, p.Now)
	}
	if code, msg := aylin.raw("GET", keys, nil); code != http.StatusServiceUnavailable || msg != "Your server and Beta LLC's ("+beta.domain+") do not agree on the time, so they cannot exchange messages. Your message waits until an admin puts the clock right." {
		t.Fatalf("keys: %d %q", code, msg)
	}
	body := randomB64(64, 0)
	aylin.say(kamran, body, 200)
	if got := heldBodies(t, alpha, beta.domain); len(got) != 1 {
		t.Fatalf("held: %v", got)
	}

	// An answer with no time says nothing of the clock.
	beta.gate.Store(gateRefuse)
	if code, _ := aylin.raw("GET", keys, nil); code != http.StatusServiceUnavailable {
		t.Fatalf("keys behind a refusal: %d", code)
	}
	if p := partner(); p.Clock != -420 {
		t.Fatalf("an answer with no time changed the clock: %d", p.Clock)
	}

	// Three minutes behind: taken, and still shown, before it breaks.
	beta.gate.Store(gateOpen)
	lag.Store(int64(-3 * time.Minute))
	clock.Add(11 * time.Minute)
	alpha.srv.deliverHeld(ctx)
	if got := inboxBodies(t, kamran); len(got) != 1 || got[0] != body {
		t.Fatalf("kamran got %v", got)
	}
	if p := partner(); p.Clock != -180 {
		t.Fatalf("three minutes behind: %d", p.Clock)
	}
	aylin.call("GET", keys, nil, nil, 200)

	// Right again: nothing shown.
	lag.Store(0)
	aylin.call("GET", keys, nil, nil, 200)
	if p := partner(); p.Clock != 0 || p.Now != 0 {
		t.Fatalf("once right: %+v", p)
	}
}

// Every way in says why a request too far out in time is refused, and says
// this server's time: a known partner's, a file's and a request to connect.
func TestARequestTooFarOutInTimeIsToldWhy(t *testing.T) {
	l := newLab(t)
	alpha, beta, gamma := l.start("alpha.e2e.test"), l.start("beta.e2e.test"), l.start("gamma.e2e.test")
	connect(t, alpha, beta)
	now := time.Now().Unix()
	for _, c := range []struct {
		from, path, method string
	}{
		{"alpha", "/fed/v1/directory", "GET"},
		{"alpha", "/fed/v1/blobs/" + randomID() + "?from=aylin@alpha.e2e.test&to=kamran@beta.e2e.test", "PUT"},
		{"gamma", "/fed/v1/connect", "POST"},
	} {
		from := map[string]*org{"alpha": alpha, "gamma": gamma}[c.from]
		for _, off := range []int64{-6 * 60, 6 * 60} {
			code, msg, h := fedAt(t, from, beta, c.method, c.path, []byte("{}"), now+off)
			if code != http.StatusForbidden || msg != "Refused: the clocks of this server and yours differ by more than five minutes." {
				t.Fatalf("%s %s, %d seconds out: %d %q", c.method, c.path, off, code, msg)
			}
			if got, err := strconv.ParseInt(h.Get(hTime), 10, 64); err != nil || got < now-5 || got > time.Now().Unix()+5 {
				t.Fatalf("%s: the answer's time %q", c.path, h.Get(hTime))
			}
		}
	}
	// Within five minutes the time is not what is refused.
	if code, msg, _ := fedAt(t, gamma, beta, "POST", "/fed/v1/connect", []byte("{}"), now-4*60); msg == "Refused: the clocks of this server and yours differ by more than five minutes." {
		t.Fatalf("four minutes out: %d %q", code, msg)
	}
	// Malformed headers are refused as before, with no word of the clock.
	if code, msg, _ := fedAt(t, alpha, beta, "GET", "/fed/v1/directory", nil, 0); code != http.StatusForbidden || msg != "Refused." {
		t.Fatalf("no time: %d %q", code, msg)
	}
}

// Asking a partner whose clock is off says so, and the request is kept.
func TestAskingAPartnerWhoseClockIsOffSaysSo(t *testing.T) {
	l := newLab(t)
	alpha, gamma := l.start("alpha.e2e.test"), l.start("gamma.e2e.test")
	gamma.srv.SetClock(func() time.Time { return time.Now().Add(10 * time.Minute) })
	a := alpha.partners("partners/connect", gamma.domain, http.StatusOK)
	if a.State != store.Outgoing || a.Note != "Request saved. The clocks of this server and gamma.e2e.test differ by more than five minutes, so it refused the request. It goes once they agree; the Partners page says which clock is off." {
		t.Fatalf("connect said %+v", a)
	}
	if off, ok := alpha.srv.clockOffBy(gamma.domain); !ok || off < 595 || off > 605 {
		t.Fatalf("clock %d, %v", off, ok)
	}
}

// fedAt sends a signed federation request whose time is at (none when 0),
// and returns the status, the refusal's words and the answer's headers.
func fedAt(t *testing.T, o, target *org, method, path string, body []byte, at int64) (int, string, http.Header) {
	t.Helper()
	req, _ := http.NewRequest(method, target.url(path), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if err := o.srv.signRequest(req, target.domain, sha256Sum(body)); err != nil {
		t.Fatal(err)
	}
	if at == 0 {
		req.Header.Del(hTime)
	} else {
		req.Header.Set(hTime, strconv.FormatInt(at, 10))
	}
	resp, err := o.lab.client(nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var p Problem
	b, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(b, &p)
	return resp.StatusCode, p.Error, resp.Header
}
