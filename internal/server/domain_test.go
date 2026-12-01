package server

import (
	"reflect"
	"strings"
	"testing"

	"github.com/denyfirst/mohur/internal/proto"
)

// The record's name is offered for each zone the domain can be managed in,
// the registrable domain first, as a provider that adds its zone wants it.
func TestTheRecordNameIsOfferedForEachZone(t *testing.T) {
	for domain, want := range map[string][]shortName{
		"example.com": {{"example.com", "_mohur"}},
		"alpha.denyfirst.dev": {
			{"denyfirst.dev", "_mohur.alpha"},
			{"alpha.denyfirst.dev", "_mohur"},
		},
		"a.b.example.co.uk": {
			{"example.co.uk", "_mohur.a.b"},
			{"b.example.co.uk", "_mohur.a"},
			{"a.b.example.co.uk", "_mohur"},
		},
		"beta.e2e.test": {
			{"e2e.test", "_mohur.beta"},
			{"beta.e2e.test", "_mohur"},
		},
	} {
		if got := recordShort(domain); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", domain, got, want)
		}
	}
}

// A record a DNS provider put the domain on twice is found, and Check says
// which name to type instead; the admin page has the short names.
func TestCheckFindsTheDomainTwiceInTheName(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	var state struct {
		Org stateOrg `json:"org"`
	}
	alpha.adminCall("state", nil, &state, 200)
	if want := recordShort("alpha.e2e.test"); !reflect.DeepEqual(state.Org.RecordShort, want) {
		t.Fatalf("the page offers %v, want %v", state.Org.RecordShort, want)
	}

	record := proto.TXTValue(alpha.server, alpha.key)
	for _, c := range []struct {
		at   string
		want []string
	}{
		{"_mohur.alpha.e2e.test.e2e.test", []string{"added as _mohur.alpha.e2e.test.e2e.test", "adds e2e.test to the name itself", "Change its name to _mohur.alpha."}},
		{"_mohur.alpha.e2e.test.alpha.e2e.test", []string{"added as _mohur.alpha.e2e.test.alpha.e2e.test", "adds alpha.e2e.test to the name itself", "Change its name to _mohur."}},
		{"_mohur.elsewhere.e2e.test", []string{"No Mohur record was found at _mohur.alpha.e2e.test."}},
	} {
		l.dns.SetTXT("_mohur.alpha.e2e.test")
		l.dns.SetTXT(c.at, record)
		var check struct {
			OK      bool   `json:"ok"`
			Problem string `json:"problem"`
		}
		alpha.adminCall("domain/check", map[string]any{}, &check, 200)
		for _, w := range c.want {
			if check.OK || !strings.Contains(check.Problem, w) {
				t.Errorf("a record at %s: %+v, want %q", c.at, check, w)
			}
		}
		l.dns.SetTXT(c.at)
	}

	// Another organization's record under the doubled name is not taken
	// for this one's.
	l.dns.SetTXT("_mohur.alpha.e2e.test.e2e.test", proto.TXTValue("mohur.other.test", alpha.key))
	var check struct {
		Problem string `json:"problem"`
	}
	alpha.adminCall("domain/check", map[string]any{}, &check, 200)
	if !strings.Contains(check.Problem, "No Mohur record was found") {
		t.Errorf("another organization's record: %q", check.Problem)
	}

	// Put right, it verifies.
	l.dns.SetTXT("_mohur.alpha.e2e.test.e2e.test")
	l.dns.SetTXT("_mohur.alpha.e2e.test", record)
	var ok struct {
		OK bool `json:"ok"`
	}
	alpha.adminCall("domain/check", map[string]any{}, &ok, 200)
	if !ok.OK {
		t.Fatal("the right record does not verify")
	}
}
