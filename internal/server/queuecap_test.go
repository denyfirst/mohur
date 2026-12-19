package server

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// got reports whether an envelope with the body waits for d's device.
func got(t *testing.T, d *device, body string) bool {
	t.Helper()
	user, _, _ := proto.Address(d.address)
	envs, err := d.org.st.Inbox(user, d.id, 2*store.MaxQueued)
	if err != nil {
		t.Fatal(err)
	}
	return slices.Contains(bodiesOf(envs), body)
}

// Someone at a partner who floods a person here stops at their own bound:
// their mail past it is left out, the partner keeps none of it, and nothing
// anyone else sends is held up. The admin's log says so once a minute.
func TestAFloodFromOnePersonLeavesRoomForEveryoneElse(t *testing.T) {
	alpha, beta, aylin, kamran, clock := heldLab(t)
	samir := beta.join(beta.invite("samir", "Samir"), 200)
	beta.access("alpha.e2e.test", []string{"kamran", "samir"}, 200)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	flood(t, aylin, store.MaxQueued/4-1, kamran.address)

	last, past := randomB64(64, 0), randomB64(64, 0)
	kamran.say(aylin, last, 200)
	if !got(t, aylin, last) {
		t.Fatal("kamran's last within the bound did not arrive")
	}
	for range 3 {
		kamran.say(aylin, past, 200)
	}
	if got(t, aylin, past) || beta.st.Holds("alpha.e2e.test") {
		t.Fatal("kamran's mail past the bound was kept")
	}
	const line = "mail from a partner left out"
	if n := strings.Count(alpha.logs.String(), line); n != 1 {
		t.Fatalf("logged %d times:\n%s", n, alpha.logs)
	}
	// It names the partner, and neither of the two people.
	for l := range strings.Lines(alpha.logs.String()) {
		if strings.Contains(l, line) && (!strings.Contains(l, "partner=beta.e2e.test") || strings.Contains(l, "aylin") || strings.Contains(l, "kamran")) {
			t.Fatalf("the log: %s", l)
		}
	}

	fromSamir, fromMurad := randomB64(64, 0), randomB64(64, 0)
	samir.say(aylin, fromSamir, 200)
	murad.say(aylin, fromMurad, 200)
	if !got(t, aylin, fromSamir) || !got(t, aylin, fromMurad) {
		t.Fatal("another sender was held up")
	}

	clock.Set(clock.Now().Add(61 * time.Second))
	kamran.say(aylin, past, 200)
	if n := strings.Count(alpha.logs.String(), line); n != 2 {
		t.Fatalf("a minute later logged %d times", n)
	}
	// Once Aylin's computer took some, Kamran's mail arrives again.
	envs := aylin.inbox()
	ids := make([]string, len(envs))
	for i, e := range envs {
		ids[i] = e.ID
	}
	aylin.call("POST", "/api/v1/inbox/ack", map[string]any{"ids": ids}, nil, 200)
	again := randomB64(64, 0)
	kamran.say(aylin, again, 200)
	if !got(t, aylin, again) {
		t.Fatal("kamran's mail did not arrive after there was room")
	}
}

// A partner's server that makes up people takes at most a half of what may
// wait for a device; our own people's mail still arrives.
func TestAPartnerThatMakesUpPeopleLeavesRoom(t *testing.T) {
	alpha, _, aylin, kamran, _ := heldLab(t)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	flood(t, aylin, store.MaxQueued/2, "x1@beta.e2e.test", "x2@beta.e2e.test", "x3@beta.e2e.test", "x4@beta.e2e.test")
	past, body := randomB64(64, 0), randomB64(64, 0)
	kamran.say(aylin, past, 200)
	murad.say(aylin, body, 200)
	if got(t, aylin, past) || !got(t, aylin, body) {
		t.Fatal("the partner's share was not held to, or held up our own people")
	}
}

// One of our own people at their bound is told to wait, and nothing of that
// message is stored; their mail to others and others' mail still goes.
func TestAColleagueAtTheirBoundWaits(t *testing.T) {
	alpha, _, aylin, _, _ := heldLab(t)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	leyla := alpha.join(alpha.invite("leyla", "Leyla"), 200)
	muradLaptop := murad.addDevice()
	flood(t, aylin, store.MaxQueued/4, murad.address)
	body := randomB64(64, 0)
	code, msg := murad.raw("POST", "/api/v1/send", map[string]any{"envelopes": []map[string]any{envTo(aylin, body), envTo(muradLaptop, body)}})
	if code != 503 || !strings.Contains(msg, "Too much is waiting") {
		t.Fatalf("past the bound: %d %q", code, msg)
	}
	if got(t, aylin, body) || waiting(t, muradLaptop) != 0 {
		t.Fatal("part of a message that was not sent was stored")
	}
	murad.say(leyla, body, 200)
	leyla.say(aylin, body, 200)
	if !got(t, leyla, body) || !got(t, aylin, body) {
		t.Fatal("other mail was held up")
	}
}
