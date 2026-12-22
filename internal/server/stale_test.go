package server

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/denyfirst/mohur/internal/store"
)

// refused makes an admin call that must be refused, and returns why.
func (o *org) refused(path string, in any, want int) Problem {
	o.lab.t.Helper()
	var p Problem
	o.adminCall(path, in, &p, want)
	if p.Error == "" {
		o.lab.t.Fatalf("%s was refused without a word", path)
	}
	return p
}

// directory is the version of what apps read: it changes when they are told
// to read their contacts again.
func (d *device) directory() int64 {
	d.org.lab.t.Helper()
	var a inboxAnswer
	d.call("GET", "/api/v1/inbox", nil, &a, 200)
	return a.Directory
}

// What one admin chose is never undone by a page that another opened before:
// the save is refused, says so, and changes and announces nothing (C5, C58,
// C65).
func TestAnOlderPageUndoesNothing(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	alpha.join(alpha.invite("kamran", "Kamran"), 200)
	alpha.invite("leyla", "Leyla")
	connect(t, alpha, beta)
	alpha.access(beta.domain, []string{"aylin", "kamran"}, 200)

	// The dialog reads one partner's list as it is, and asks the partner
	// nothing.
	var list struct {
		Domain, Name string
		People       []string
	}
	beta.gate.Store(gateCut)
	alpha.adminCall("partners/access?domain="+beta.domain, nil, &list, 200)
	beta.gate.Store(gateOpen)
	if list.Domain != beta.domain || list.Name != "Beta LLC" || !slices.Equal(list.People, []string{"aylin", "kamran"}) {
		t.Fatalf("the list: %+v", list)
	}
	alpha.refused("partners/access?domain=gamma.e2e.test", nil, 404)
	alpha.refused("partners/access?domain=not+a+domain", nil, 400)
	alpha.refused("partners/access", nil, 400)
	req, _ := http.NewRequest("GET", alpha.url("/admin/api/partners/access?domain="+beta.domain), nil)
	req.Header.Set("X-Mohur", "1")
	if resp, err := l.client(nil).Do(req); err != nil || resp.StatusCode != 401 {
		t.Fatalf("signed out: %v, %v", resp, err)
	}
	if code, _ := aylin.raw("GET", "/admin/api/partners/access?domain="+beta.domain, nil); code != 401 && code != 403 {
		t.Fatalf("an app read the list: %d", code)
	}

	// Kamran is taken off, a limit is lifted and erasing chosen; every older
	// page still shows the opposite.
	created := func(username string) int64 {
		t.Helper()
		p, err := alpha.st.Person(username)
		if err != nil {
			t.Fatal(err)
		}
		return p.Created
	}
	alpha.access(beta.domain, []string{"aylin"}, 200)
	alpha.adminCall("retention", chosen(0, true, 0, false), nil, 200)
	before := aylin.directory()
	both, none := []string{"aylin", "kamran"}, []string{}
	for _, c := range []struct {
		path string
		in   map[string]any
	}{
		{"partners/access", map[string]any{"domain": beta.domain, "was": both, "people": []string{"aylin", "kamran", "leyla"}}},
		{"people/partners", map[string]any{"username": "kamran", "was": []string{beta.domain}, "partners": []string{beta.domain}}},
		{"people/partners", map[string]any{"username": "aylin", "was": none, "partners": none}},
		{"retention", chosen(30, false, 0, false)},
		{"people/remove", map[string]any{"username": "kamran", "erase": false}},
		{"partners/remove", map[string]any{"domain": beta.domain, "state": store.Incoming}},
		{"partners/remove", map[string]any{"domain": beta.domain, "state": store.Outgoing}},
		{"partners/remove", map[string]any{"domain": beta.domain, "state": "anything"}},
	} {
		if p := alpha.refused(c.path, c.in, 409); !p.Stale || !strings.Contains(p.Error, "meanwhile") {
			t.Fatalf("%s %v: %+v", c.path, c.in, p)
		}
	}
	if p := alpha.refused("people/invite", map[string]any{"username": "leyla", "name": "Leyla", "renew": created("leyla"),
		"was": []string{beta.domain}, "partners": []string{beta.domain}}, 409); !p.Stale || !strings.Contains(p.Error, "no invite was made") {
		t.Fatalf("a renewal from an older page: %+v", p)
	}
	// What is no choice any more, a partner or a person who went, says to
	// read again too.
	for path, in := range map[string]map[string]any{
		"partners/access": {"domain": beta.domain, "was": []string{"aylin"}, "people": []string{"aylin", "nobody"}},
		"people/partners": {"username": "aylin", "was": []string{beta.domain}, "partners": []string{"gamma.e2e.test"}},
		"people/invite":   {"username": "rauf", "name": "Rauf", "partners": []string{"gamma.e2e.test"}},
	} {
		if p := alpha.refused(path, in, 400); !p.Stale {
			t.Fatalf("%s %v: %+v", path, in, p)
		}
	}
	for _, in := range []map[string]any{{"domain": "gamma.e2e.test", "was": none, "people": none}, {"domain": "gamma.e2e.test", "was": []string{"aylin"}, "people": both}} {
		if p := alpha.refused("partners/access", in, 404); !p.Stale {
			t.Fatalf("a partner that went: %+v", p)
		}
	}
	if p := alpha.refused("people/partners", map[string]any{"username": "nobody", "was": none, "partners": []string{beta.domain}}, 404); !p.Stale {
		t.Fatalf("a person who went: %+v", p)
	}
	if p := alpha.refused("partners/remove", map[string]any{"domain": "gamma.e2e.test", "state": store.Connected}, 404); !p.Stale {
		t.Fatalf("removing a partner that went: %+v", p)
	}

	c := mustConnection(t, alpha, beta.domain)
	if r := alpha.st.Retention(); c.State != store.Connected || !slices.Equal(c.People, []string{"aylin"}) || r != (store.Retention{EraseOnRemoval: true}) {
		t.Fatalf("a refused save changed something: %+v, %+v", c, r)
	}
	if p, err := alpha.st.Person("kamran"); err != nil || p.State != store.Active {
		t.Fatalf("a refused removal removed: %+v, %v", p, err)
	}
	if stateAt(beta, alpha.domain) != store.Connected {
		t.Fatal("the partner was told of an end that was refused")
	}

	// The same choice twice, as a double click sends it, is no change: no one
	// is told to read anything again.
	alpha.adminCall("partners/access", map[string]any{"domain": beta.domain, "was": both, "people": []string{"aylin"}}, nil, 200)
	alpha.adminCall("people/partners", map[string]any{"username": "kamran", "was": []string{beta.domain}, "partners": none}, nil, 200)
	alpha.adminCall("retention", chosen(0, true, 0, false), nil, 200)
	if aylin.directory() != before {
		t.Fatal("apps were told of a change that was none")
	}
}

// A page from before an update says nothing of what it showed. It is told to
// load again, and changes nothing.
func TestAPageThatDoesNotSayWhatItShowedChangesNothing(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	alpha.join(alpha.invite("aylin", "Aylin"), 200)
	alpha.invite("leyla", "Leyla")
	connect(t, alpha, beta)
	leyla, err := alpha.st.Person("leyla")
	if err != nil {
		t.Fatal(err)
	}
	for path, in := range map[string]map[string]any{
		"partners/access": {"domain": beta.domain, "people": []string{"aylin"}},
		"people/partners": {"username": "aylin", "partners": []string{beta.domain}},
		"people/invite":   {"username": "leyla", "name": "Leyla", "renew": leyla.Created, "partners": []string{beta.domain}},
		"people/remove":   {"username": "aylin"},
		"partners/remove": {"domain": beta.domain},
		"retention":       {"days": 7, "eraseOnRemoval": true},
	} {
		if p := alpha.refused(path, in, 400); p.Error != oldPage || p.Stale {
			t.Fatalf("%s: %+v", path, p)
		}
	}
	if c := mustConnection(t, alpha, beta.domain); c.State != store.Connected || len(c.People) != 0 || alpha.st.Retention() != (store.Retention{}) {
		t.Fatalf("something changed: %+v, %+v", c, alpha.st.Retention())
	}
	if _, err := alpha.st.Person("aylin"); err != nil {
		t.Fatal(err)
	}
}

// A partner's refusal of our request arrives after its admin connected to us:
// the connection stays. The refusal of a request that still waits drops it.
func TestARefusalOfARequestEndsNoConnection(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	alpha.adminCall("partners/connect", map[string]any{"domain": beta.domain}, nil, 200)
	beta.adminCall("partners/accept", map[string]any{"domain": alpha.domain}, nil, 200)
	alpha.srv.dropRequest(beta.domain)
	if ours, theirs := stateAt(alpha, beta.domain), stateAt(beta, alpha.domain); ours != store.Connected || theirs != store.Connected {
		t.Fatalf("alpha %s, beta %s", ours, theirs)
	}
	gamma := l.start("gamma.e2e.test")
	gamma.adminCall("partners/connect", map[string]any{"domain": beta.domain}, nil, 200)
	gamma.srv.dropRequest(beta.domain)
	if got := stateAt(gamma, beta.domain); got != "none" {
		t.Fatalf("a refused request is %s", got)
	}
}

// One admin accepts a request while another declines it: one of the two
// happens, the other is told, and both organizations end up agreeing.
func TestAcceptAndDeclineAtOnceLeaveBothSidesAgreeing(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	for round := range 6 {
		beta.adminCall("partners/connect", map[string]any{"domain": alpha.domain}, nil, 200)
		if stateAt(alpha, beta.domain) != store.Incoming {
			t.Fatalf("round %d: %s", round, stateAt(alpha, beta.domain))
		}
		codes := make([]int, 2)
		var wg sync.WaitGroup
		for i, call := range []struct {
			path string
			body string
		}{{"accept", `{"domain":"beta.e2e.test"}`}, {"remove", `{"domain":"beta.e2e.test","state":"incoming"}`}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				req, _ := http.NewRequest("POST", alpha.url("/admin/api/partners/"+call.path), strings.NewReader(call.body))
				req.Header.Set("X-Mohur", "1")
				req.Header.Set("Origin", "https://"+alpha.server)
				req.Header.Set("Content-Type", "application/json")
				resp, err := alpha.admin.Do(req)
				if err != nil {
					t.Error(err)
					return
				}
				resp.Body.Close()
				codes[i] = resp.StatusCode
			}()
		}
		wg.Wait()
		ours, theirs := stateAt(alpha, beta.domain), stateAt(beta, alpha.domain)
		switch {
		case codes[0] == 200 && codes[1] == 409 && ours == store.Connected && theirs == store.Connected:
			// Accepted. Ended as seen now, for the next round.
			alpha.partners("partners/remove", beta.domain, 200)
		case codes[0] == 409 && codes[1] == 200 && ours == "none" && theirs == "none":
			// Declined; our own request lets them ask again.
			alpha.adminCall("partners/connect", map[string]any{"domain": beta.domain}, nil, 200)
			alpha.partners("partners/remove", beta.domain, 200)
		default:
			t.Fatalf("round %d: answers %v, alpha %s, beta %s", round, codes, ours, theirs)
		}
	}
}
