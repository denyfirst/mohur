package server

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/denyfirst/mohur/internal/store"
)

// Connection requests from organizations no one here chose, over the wire:
// one owner of domains holds one waiting request, a real partner still gets
// in, and a declined owner is refused until our admin connects to it.

func requestsAt(t *testing.T, o *org) map[string]partnerView {
	t.Helper()
	var list []partnerView
	o.adminCall("partners", nil, &list, http.StatusOK)
	out := map[string]partnerView{}
	for _, p := range list {
		if p.State == store.Incoming {
			out[p.Domain] = p
		}
	}
	return out
}

func asks(t *testing.T, from, to *org, want int) string {
	t.Helper()
	var p Problem
	from.adminCall("partners/connect", map[string]any{"domain": to.domain}, &p, want)
	return p.Error
}

func TestAStrangersNamesHoldOneRequestAndARealPartnerStillGetsIn(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	beta := l.start("beta.partner.test")
	evil := []*org{l.start("a1.evil.test"), l.start("a2.evil.test"), l.start("evil.test")}

	asks(t, evil[0], alpha, http.StatusOK)
	for _, o := range evil[1:] {
		if msg := asks(t, o, alpha, http.StatusBadGateway); !strings.Contains(msg, "alpha.e2e.test has too many connection requests waiting. Ask its admin to answer them") {
			t.Fatalf("%s was told %q", o.domain, msg)
		}
		if _, err := alpha.st.Connection(o.domain); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("alpha holds a request from %s: %v", o.domain, err)
		}
	}
	got := requestsAt(t, alpha)
	if len(got) != 1 || got["a1.evil.test"].Owner != "evil.test" {
		t.Fatalf("requests at alpha: %+v", got)
	}
	// A partner of another owner asks, and is accepted.
	connect(t, beta, alpha)
	var list []partnerView
	alpha.adminCall("partners", nil, &list, http.StatusOK)
	for _, p := range list {
		if p.Domain == beta.domain && (p.State != store.Connected || p.Owner != "") {
			t.Fatalf("beta at alpha: %+v", p)
		}
	}
}

func TestADeclinedOwnerIsRefusedUntilWeConnectToIt(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	a1, a2 := l.start("a1.evil.test"), l.start("a2.evil.test")

	asks(t, a1, alpha, http.StatusOK)
	alpha.adminCall("partners/remove", map[string]any{"domain": a1.domain}, nil, http.StatusOK)
	if _, err := alpha.st.Connection(a1.domain); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the declined request stayed: %v", err)
	}
	if alpha.st.Declined("evil.test") == 0 {
		t.Fatal("evil.test was not declined")
	}
	for _, o := range []*org{a1, a2} {
		if msg := asks(t, o, alpha, http.StatusBadGateway); !strings.Contains(msg, "did not receive it") {
			t.Fatalf("%s was told %q", o.domain, msg)
		}
		if got := requestsAt(t, alpha); len(got) != 0 {
			t.Fatalf("after %s asked: %+v", o.domain, got)
		}
	}

	// Our admin connects to one of evil.test's names: its owner may ask
	// again.
	asks(t, alpha, a2, http.StatusOK)
	if alpha.st.Declined("evil.test") != 0 {
		t.Fatal("connecting did not lift the decline")
	}
	asks(t, a1, alpha, http.StatusOK)
	if got := requestsAt(t, alpha); len(got) != 1 || got[a1.domain].Owner != "evil.test" {
		t.Fatalf("after we connected: %+v", got)
	}
}
