package server

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
)

// keysFor is what d's server answers for address's keys, asking with query
// after the address.
func keysFor(d *device, address, query string) []proto.Bundle {
	d.org.lab.t.Helper()
	var res struct {
		Bundles []proto.Bundle `json:"bundles"`
	}
	d.call("GET", "/api/v1/keys?address="+address+query, nil, &res, http.StatusOK)
	if res.Bundles == nil {
		d.org.lab.t.Fatalf("keys for %s%s: no list", address, query)
	}
	return res.Bundles
}

// devicesOf lists the devices bundles are for, and which of them came with a
// one-time prekey.
func devicesOf(bundles []proto.Bundle) (devices, spent []uint32) {
	for _, b := range bundles {
		devices = append(devices, b.Cert.Device)
		if b.PreKey != nil {
			spent = append(spent, b.Cert.Device)
		}
	}
	return devices, spent
}

// left is how many one-time prekeys d still has on its server.
func left(d *device) int {
	d.org.lab.t.Helper()
	user, _, _ := proto.Address(d.address)
	p, err := d.org.st.Person(user)
	if err != nil || p.Device(d.id) == nil {
		d.org.lab.t.Fatalf("%s %d: %v", d.address, d.id, err)
	}
	return len(p.Device(d.id).PreKeys)
}

// topUp gives d n more one-time prekeys.
func topUp(d *device, n int) {
	d.org.lab.t.Helper()
	keys := make([]map[string]any, n)
	for i := range keys {
		keys[i] = map[string]any{"id": 100 + i, "pub": randomB64(33, 5)}
	}
	d.call("POST", "/api/v1/prekeys", map[string]any{"preKeys": keys}, nil, http.StatusOK)
}

// withBudgets sets the hour budgets for a test.
func withBudgets(t *testing.T, asker, partner, person int) {
	was := [3]int{keysPerAsker, keysPerPartner, keysPerPerson}
	keysPerAsker, keysPerPartner, keysPerPerson = asker, partner, person
	t.Cleanup(func() { keysPerAsker, keysPerPartner, keysPerPerson = was[0], was[1], was[2] })
}

func same(a, b []uint32) bool { return fmt.Sprint(a) == fmt.Sprint(b) }

// An app names the devices it needs keys for, and only those give bundles
// and spend one-time prekeys. An app never gets, or spends, its own (C31).
func TestAnAppGetsKeysOnlyForTheDevicesItNames(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), http.StatusOK)
	phone, tablet := aylin.addDevice(), aylin.addDevice()
	leyla := alpha.join(alpha.invite("leyla", "Leyla"), http.StatusOK)
	for _, d := range []*device{aylin, phone, tablet} {
		topUp(d, 10)
	}
	before := map[*device]int{aylin: left(aylin), phone: left(phone), tablet: left(tablet)}
	spentOf := func(want map[*device]int) {
		t.Helper()
		for d, n := range want {
			if got := before[d] - left(d); got != n {
				t.Fatalf("device %d gave %d one-time prekeys, not %d", d.id, got, n)
			}
		}
	}

	all := []uint32{aylin.id, phone.id, tablet.id}
	for _, c := range []struct {
		name, query string
		want        []uint32
	}{
		{"one device", fmt.Sprintf("&device=%d", phone.id), []uint32{phone.id}},
		{"two devices", fmt.Sprintf("&device=%d&device=%d", tablet.id, aylin.id), []uint32{aylin.id, tablet.id}},
		{"every device", "", all},
		{"a device named twice", fmt.Sprintf("&device=%d&device=%d", phone.id, phone.id), []uint32{phone.id}},
		{"a device she does not have", "&device=99", nil},
	} {
		got, spent := devicesOf(keysFor(leyla, aylin.address, c.query))
		if !same(got, c.want) || !same(spent, c.want) {
			t.Fatalf("%s: bundles for %v, with one-time prekeys %v", c.name, got, spent)
		}
	}
	spentOf(map[*device]int{aylin: 2, phone: 3, tablet: 2})
	// A request that wants none of her devices counts toward no budget.
	alpha.srv.mu.Lock()
	counted := alpha.srv.spends.windows["asker|leyla|aylin"].n
	alpha.srv.mu.Unlock()
	if counted != 4 {
		t.Fatalf("%d requests counted, not 4", counted)
	}

	// Aylin's own app gets her other devices' keys, never its own.
	before = map[*device]int{aylin: left(aylin), phone: left(phone), tablet: left(tablet)}
	if got, spent := devicesOf(keysFor(aylin, aylin.address, "")); !same(got, []uint32{phone.id, tablet.id}) || !same(spent, got) {
		t.Fatalf("her own keys: bundles for %v, with one-time prekeys %v", got, spent)
	}
	if got, _ := devicesOf(keysFor(aylin, aylin.address, fmt.Sprintf("&device=%d", aylin.id))); got != nil {
		t.Fatalf("naming itself, it got bundles for %v", got)
	}
	spentOf(map[*device]int{aylin: 0, phone: 1, tablet: 1})

	// Someone who is not here still has no device.
	leyla.call("GET", "/api/v1/keys?address=nobody@alpha.e2e.test", nil, nil, http.StatusNotFound)
}

// A request for keys names at most as many devices as one person has, each
// a device number written plainly; anything else is refused, from an app
// and from a partner.
func TestAMalformedDeviceListIsRefused(t *testing.T) {
	alpha, beta, _, aylin, kamran := fedLab(t)
	before := left(aylin)
	for _, q := range []string{
		"device=0", "device=128", "device=abc", "device=", "device=01", "device=+1", "device=-1", "device=1.0",
		"device=4294967297", "device=1&device=2&device=3&device=4&device=5&device=6", "device=%201",
	} {
		kamran.call("GET", "/api/v1/keys?address="+aylin.address+"&"+q, nil, nil, http.StatusBadRequest)
		if got := fedRaw(t, beta, alpha, "GET", "/fed/v1/keys?user=aylin&"+q, nil, nil); got != http.StatusBadRequest {
			t.Errorf("a partner's %s: %d", q, got)
		}
		aylin.call("GET", "/api/v1/keys?address="+kamran.address+"&"+q, nil, nil, http.StatusBadRequest)
	}
	if left(aylin) != before {
		t.Fatal("a refused request spent a one-time prekey")
	}
	// Five plain numbers are taken.
	kamran.call("GET", "/api/v1/keys?address="+aylin.address+"&device=1&device=2&device=3&device=4&device=5", nil, nil, http.StatusOK)
}

// One-time prekeys are spent within hour budgets: each person here for one
// person, and everyone together for one person. Past a budget the bundles
// still come, without one-time prekeys, so no message waits, and asking past
// one's own budget leaves the person's budget to the others (S4, S12, S45,
// S47).
func TestOneTimePrekeysAreSpentWithinBudgets(t *testing.T) {
	withBudgets(t, 3, 100, 5)
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), http.StatusOK)
	topUp(aylin, 50)
	leyla := alpha.join(alpha.invite("leyla", "Leyla"), http.StatusOK)
	murad := alpha.join(alpha.invite("murad", "Murad"), http.StatusOK)
	nigar := alpha.join(alpha.invite("nigar", "Nigar"), http.StatusOK)
	ask := func(d *device, spends bool) {
		t.Helper()
		was := left(aylin)
		got, spent := devicesOf(keysFor(d, aylin.address, ""))
		if !same(got, []uint32{aylin.id}) || (len(spent) == 1) != spends || was-left(aylin) != len(spent) {
			t.Fatalf("%s: bundles for %v, with one-time prekeys %v, %d spent", d.address, got, spent, was-left(aylin))
		}
	}
	for range 3 {
		ask(leyla, true)
	}
	// Leyla's budget for Aylin is spent; asking on spends nothing, and takes
	// nothing from Aylin's.
	for range 5 {
		ask(leyla, false)
	}
	ask(murad, true)
	ask(murad, true)
	// Aylin's budget is spent: Nigar, within her own, gets none either.
	ask(nigar, false)
	ask(murad, false)
	// Another person's budget is their own.
	leyla.call("GET", "/api/v1/keys?address="+murad.address, nil, nil, http.StatusOK)
	if got, spent := devicesOf(keysFor(leyla, nigar.address, "")); len(spent) != 1 {
		t.Fatalf("Nigar's keys for Leyla: %v, with one-time prekeys %v", got, spent)
	}
	// Asking for someone who is not here counts toward nothing.
	for range 10 {
		nigar.call("GET", "/api/v1/keys?address=nobody@alpha.e2e.test", nil, nil, http.StatusNotFound)
	}
	alpha.srv.mu.Lock()
	_, counted := alpha.srv.spends.windows["asker|nigar|nobody"]
	_, person := alpha.srv.spends.windows["person|nobody"]
	alpha.srv.mu.Unlock()
	if counted || person {
		t.Fatal("asking for someone who is not here was counted")
	}
}

// A partner spends one-time prekeys of one of our people within its own hour
// budget, whether its people ask through it or it asks itself, and passes
// the devices an app names on to us.
func TestAPartnerSpendsWithinItsBudget(t *testing.T) {
	withBudgets(t, 100, 3, 100)
	alpha, beta, _, aylin, kamran := fedLab(t)
	topUp(aylin, 20)
	for range 2 {
		if _, spent := devicesOf(keysFor(kamran, aylin.address, "")); len(spent) != 1 {
			t.Fatal("a partner within its budget got no one-time prekey")
		}
	}
	// The partner's server asking itself counts toward the same budget.
	conn, err := beta.st.Connection(alpha.domain)
	if err != nil {
		t.Fatal(err)
	}
	var got []proto.Bundle
	if err := beta.srv.fedCall(context.Background(), conn, "GET", keysPath("aylin", nil), nil, &got); err != nil || len(got) != 1 || got[0].PreKey == nil {
		t.Fatalf("the partner's own request: %+v, %v", got, err)
	}
	was := left(aylin)
	for range 3 {
		if _, spent := devicesOf(keysFor(kamran, aylin.address, "")); len(spent) != 0 {
			t.Fatal("a partner past its budget got a one-time prekey")
		}
	}
	if left(aylin) != was {
		t.Fatal("a partner past its budget spent one-time prekeys")
	}

	// The devices an app names reach the partner: only they give keys.
	tablet := kamran.addDevice()
	topUp(kamran, 5)
	topUp(tablet, 5)
	first, second := left(kamran), left(tablet)
	if got, spent := devicesOf(keysFor(aylin, kamran.address, fmt.Sprintf("&device=%d", tablet.id))); !same(got, []uint32{tablet.id}) || !same(spent, got) {
		t.Fatalf("Kamran's tablet's keys: bundles for %v, with one-time prekeys %v", got, spent)
	}
	if left(kamran) != first || left(tablet) != second-1 {
		t.Fatalf("Kamran's devices gave %d and %d one-time prekeys", first-left(kamran), second-left(tablet))
	}
}

// The budget table has a bound, as the per-source limits do: past it, keys
// go without one-time prekeys, never with them unlimited, and the log says
// so.
func TestTheBudgetTableHasABound(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), http.StatusOK)
	topUp(aylin, 20)
	leyla := alpha.join(alpha.invite("leyla", "Leyla"), http.StatusOK)
	murad := alpha.join(alpha.invite("murad", "Murad"), http.StatusOK)
	nigar := alpha.join(alpha.invite("nigar", "Nigar"), http.StatusOK)
	// The bound is set once everyone signed in, which the per-source limits
	// count in the same way.
	was := limitWindows
	limitWindows = 3
	t.Cleanup(func() { limitWindows = was })
	// Leyla's window, Aylin's and Murad's fill the table.
	for _, d := range []*device{leyla, murad} {
		if _, spent := devicesOf(keysFor(d, aylin.address, "")); len(spent) != 1 {
			t.Fatalf("%s got no one-time prekey", d.address)
		}
	}
	was2 := left(aylin)
	if got, spent := devicesOf(keysFor(nigar, aylin.address, "")); !same(got, []uint32{aylin.id}) || len(spent) != 0 || left(aylin) != was2 {
		t.Fatalf("past the bound: bundles for %v, with one-time prekeys %v", got, spent)
	}
	if !strings.Contains(alpha.logs.String(), spendsFull) {
		t.Fatalf("the log did not say the table was full:\n%s", alpha.logs)
	}
}

// A budget window lasts an hour: what was spent comes back only once it
// ends, and the table lets an ended window go.
func TestABudgetWindowLastsAnHour(t *testing.T) {
	s := New(nil, nil, slog.New(slog.DiscardHandler))
	clock := &testClock{t: time.Now()}
	s.SetClock(clock.Now)
	withBudgets(t, 2, 2, 100)
	for i, want := range []bool{true, true, false} {
		if s.spendKeys("asker|leyla", keysPerAsker, "aylin") != want {
			t.Fatalf("spend %d: not %v", i+1, want)
		}
	}
	clock.Add(59 * time.Minute)
	s.expireSessions()
	if s.spendKeys("asker|leyla", keysPerAsker, "aylin") {
		t.Fatal("a budget came back before its hour ended")
	}
	clock.Add(time.Minute)
	s.expireSessions()
	s.mu.Lock()
	n := len(s.spends.windows)
	s.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d windows after the hour", n)
	}
	if !s.spendKeys("asker|leyla", keysPerAsker, "aylin") {
		t.Fatal("a budget did not come back after its hour")
	}
}
