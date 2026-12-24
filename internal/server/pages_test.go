package server

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// waiting is how many partners the pages say wait for the admin.
func (o *org) waiting() int {
	o.lab.t.Helper()
	var st struct {
		WaitingPartners *int `json:"waitingPartners"`
	}
	o.adminCall("state", nil, &st, 200)
	if st.WaitingPartners == nil {
		o.lab.t.Fatal("the state does not say how many partners wait")
	}
	return *st.WaitingPartners
}

// partner is one partner's row on the Partners page.
func (o *org) partner(domain string) partnerView {
	o.lab.t.Helper()
	var list []partnerView
	o.adminCall("partners", nil, &list, 200)
	i := slices.IndexFunc(list, func(p partnerView) bool { return p.Domain == domain })
	if i < 0 {
		o.lab.t.Fatalf("no row for %s", domain)
	}
	return list[i]
}

// Every page says how many partners wait for the admin: requests, and those
// whose key changed. No one who is not signed in learns it (C118).
func TestEveryPageSaysHowManyPartnersWait(t *testing.T) {
	l := newLab(t)
	alpha, beta, gamma := l.start("alpha.e2e.test"), l.start("beta.e2e.test"), l.start("gamma.lab.test")
	if n := alpha.waiting(); n != 0 {
		t.Fatalf("%d wait before anyone asked", n)
	}
	beta.adminCall("partners/connect", map[string]any{"domain": alpha.domain}, nil, 200)
	gamma.adminCall("partners/connect", map[string]any{"domain": alpha.domain}, nil, 200)
	if n := alpha.waiting(); n != 2 {
		t.Fatalf("%d wait after two asked", n)
	}
	if n := beta.waiting(); n != 0 {
		t.Fatalf("%d wait for an admin who only asked", n)
	}
	alpha.adminCall("partners/accept", map[string]any{"domain": beta.domain}, nil, 200)
	if n := alpha.waiting(); n != 1 {
		t.Fatalf("%d wait after one was accepted", n)
	}
	if err := alpha.st.KeyMismatch(proto.OrgDoc{Domain: beta.domain, Name: "Beta LLC", Server: beta.server, Key: "another"}); err != nil {
		t.Fatal(err)
	}
	if n := alpha.waiting(); n != 2 {
		t.Fatalf("%d wait with a changed key", n)
	}

	req, _ := http.NewRequest("GET", alpha.url("/admin/api/state"), nil)
	req.Header.Set("X-Mohur", "1")
	resp, err := l.client(nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if b, _ := io.ReadAll(resp.Body); resp.StatusCode != 200 || strings.TrimSpace(string(b)) != `{"setup":false}` {
		t.Fatalf("signed out, the state says %d %s", resp.StatusCode, b)
	}
}

// The Partners page counts the people of a partner who are there, not those
// who left, and says when its list is old or was never read (C59).
func TestTheCountOfAPartnersPeopleIsOfThoseWhoAreThere(t *testing.T) {
	l := newLab(t)
	alpha, beta, gamma := l.start("alpha.e2e.test"), l.start("beta.e2e.test"), l.start("gamma.lab.test")
	clock := &testClock{}
	clock.Set(time.Now())
	for _, o := range []*org{alpha, beta, gamma} {
		o.srv.SetClock(clock.Now)
		o.st.SetClock(clock.Now)
	}
	connect(t, alpha, beta)
	beta.join(beta.invite("kamran", "Kamran"), 200)
	beta.join(beta.invite("nigar", "Nigar"), 200)
	beta.access(alpha.domain, []string{"kamran", "nigar"}, 200)
	quiet(t, alpha, beta)
	count := func(o *org, want int, old bool, when string) {
		t.Helper()
		p := alpha.partner(o.domain)
		if want < 0 && p.Theirs == nil && !p.TheirsOld {
			return
		}
		if p.Theirs == nil || *p.Theirs != want || p.TheirsOld != old {
			t.Fatalf("%s: %+v", when, p)
		}
	}
	clock.Set(clock.Now().Add(2 * dirFresh))
	count(beta, 2, false, "two chosen")
	beta.adminCall("people/remove", map[string]any{"username": "nigar", "erase": false}, nil, 200)
	quiet(t, alpha, beta)
	clock.Set(clock.Now().Add(2 * dirFresh))
	count(beta, 1, false, "one left")
	if people, _, err := alpha.st.Directory(beta.domain); err != nil || len(people) != 2 {
		t.Fatalf("the departure did not come with the list: %v, %v", people, err)
	}

	// Beta stops answering: the count stays, and is said to be old once it is.
	beta.gate.Store(gateCut)
	count(beta, 1, false, "read a moment ago")
	clock.Set(clock.Now().Add(dirFresh))
	count(beta, 1, true, "not answering")

	// Gamma accepts a connection and never answers after.
	gamma.adminCall("partners/connect", map[string]any{"domain": alpha.domain}, nil, 200)
	gamma.gate.Store(gateCut)
	if _, err := alpha.st.Accept(gamma.domain); err != nil {
		t.Fatal(err)
	}
	count(gamma, -1, false, "never read")
	if p := alpha.partner(gamma.domain); p.Theirs != nil || p.State != store.Connected || p.Since == 0 {
		t.Fatalf("never read: %+v", p)
	}
	// Nor is a list emptied by a new key a list of no one.
	if err := alpha.st.StaleDirectory(gamma.domain); err != nil {
		t.Fatal(err)
	}
	count(gamma, -1, false, "marked old before it was read")
}

// New device pressed twice, or on an older page, makes one invite: the first
// keeps working, and the answer says how things are (C116, C122).
func TestResettingSomeoneWithoutADeviceChangesNothing(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	alpha.join(alpha.invite("aylin", "Aylin"), 200)
	var reset struct {
		Invite  string `json:"invite"`
		Expires int64  `json:"expires"`
	}
	alpha.adminCall("people/reset", map[string]any{"username": "aylin"}, &reset, 200)
	if row, _ := peopleRow(t, alpha, "aylin"); row.State != store.Invited || row.InviteExpires != reset.Expires || !row.Known || len(row.Devices) != 0 {
		t.Fatalf("after a reset: %+v", row)
	}
	if p := alpha.refused("people/reset", map[string]any{"username": "aylin"}, 409); !p.Stale || !strings.HasPrefix(p.Error, "Aylin has no device now") {
		t.Fatalf("a second reset: %+v", p)
	}
	if p := alpha.refused("people/reset", map[string]any{"username": "nobody"}, 404); !p.Stale {
		t.Fatalf("no such person: %+v", p)
	}
	alpha.refused("people/reset", map[string]any{"username": 7}, 400)
	alpha.join(reset.Invite, 200)
}
