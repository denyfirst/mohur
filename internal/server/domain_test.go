package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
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

// The Domain page says which way the record is wrong, and a check DNS gave
// no answer to changes nothing, the verified mark included (C113).
func TestTheDomainCheckSaysWhatIsWrong(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	const name = "_mohur.alpha.e2e.test"
	record := proto.TXTValue(alpha.server, alpha.key)
	old, _, _ := ed25519.GenerateKey(rand.Reader)
	type answer struct {
		OK      bool   `json:"ok"`
		Unsure  bool   `json:"unsure"`
		Problem string `json:"problem"`
	}
	check := func() answer {
		t.Helper()
		var a answer
		alpha.adminCall("domain/check", map[string]any{}, &a, 200)
		return a
	}
	marked := func() int64 {
		t.Helper()
		var state struct {
			Org stateOrg `json:"org"`
		}
		alpha.adminCall("state", nil, &state, 200)
		return state.Org.DNSChecked
	}
	if a := check(); !a.OK || a.Unsure || marked() == 0 {
		t.Fatalf("the right record: %+v", a)
	}
	was := marked()

	// DNS not answering: nothing checked, nothing changed.
	l.dns.SetFail(name, true)
	if a := check(); a.OK || !a.Unsure || a.Problem != "DNS did not answer about "+name+", so nothing was checked and nothing changed. This server's DNS resolver or your domain's DNS servers failed; try again in a few minutes. If it keeps failing, partners cannot find you either: check your domain's DNS with its provider." {
		t.Fatalf("DNS failing: %+v", a)
	}
	if marked() != was {
		t.Fatalf("DNS failing changed the mark: %d, was %d", marked(), was)
	}
	l.dns.SetFail(name, false)

	for _, c := range []struct {
		name    string
		records []string
		gate    int32
		want    string
	}{
		{"the old record left beside the new", []string{record, proto.TXTValue(alpha.server, old)}, gateOpen,
			"There is more than one Mohur record at " + name + ", so partners cannot tell which is yours. Keep only the record shown here and delete the others, such as one left from before Mohur was set up again."},
		{"the record pasted with quotes", []string{`"` + record + `"`}, gateOpen,
			"The record at " + name + " is not as shown here, so partners cannot read it. Copy the record shown here into its value again, with nothing around it, such as quotes."},
		{"a record cut short", []string{record[:len(record)-4]}, gateOpen,
			"The record at " + name + " is not as shown here, so partners cannot read it. Copy the record shown here into its value again, with nothing around it, such as quotes."},
		{"no record", nil, gateOpen,
			"No Mohur record was found at " + name + ". DNS changes can take a few minutes to appear."},
		{"another key", []string{proto.TXTValue(alpha.server, old)}, gateOpen,
			"The record exists but does not match this server. Replace it with the record shown here."},
		{"another Mohur answering at the name", []string{record}, gateImpostor,
			"The record is right, but https://" + alpha.server + " does not answer with this server's details. Check that mohur.alpha.e2e.test points at this server, and at nothing else."},
		{"a server without the document at the name", []string{record}, gateNoDoc,
			"The record is right, but https://" + alpha.server + " does not answer with this server's details. Check that mohur.alpha.e2e.test points at this server, and at nothing else."},
		{"a web page at the name", []string{record}, gateWebPage,
			"The record is right, but https://" + alpha.server + " does not answer with this server's details. Check that mohur.alpha.e2e.test points at this server, and at nothing else."},
		{"the server not reached", []string{record}, gateDocCut,
			"The record is right, but https://" + alpha.server + " could not be reached with a valid certificate."},
	} {
		l.dns.SetTXT(name, c.records...)
		alpha.gate.Store(c.gate)
		a := check()
		alpha.gate.Store(gateOpen)
		if a.OK || a.Unsure || a.Problem != c.want {
			t.Errorf("%s: %+v", c.name, a)
		}
		// Partners cannot find the domain this way: it is no longer
		// marked, and the next right check marks it again.
		if marked() != 0 {
			t.Errorf("%s kept the mark", c.name)
		}
		l.dns.SetTXT(name, record)
		if a := check(); !a.OK || marked() == 0 {
			t.Fatalf("put right after %s: %+v", c.name, a)
		}
	}
}

// A partner asking to connect hears which way the domain's record is wrong,
// and that DNS did not answer when it did not (C60).
func TestConnectingSaysWhatIsWrongWithTheRecord(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	const name = "_mohur.beta.e2e.test"
	record := proto.TXTValue(beta.server, beta.key)
	old, _, _ := ed25519.GenerateKey(rand.Reader)
	for _, c := range []struct {
		name    string
		records []string
		fail    bool
		want    string
	}{
		{"no record", nil, false, "That domain has no Mohur DNS record yet. Its admin adds it on their Domain page."},
		{"two records", []string{record, proto.TXTValue(beta.server, old)}, false, "That domain has more than one Mohur DNS record, so it cannot be trusted until its admin deletes all but one. Their Domain page says so."},
		{"a record that cannot be read", []string{`"` + record + `"`}, false, "That domain's Mohur DNS record cannot be read. Its admin checks it on their Domain page."},
		{"DNS failing", []string{record}, true, "DNS did not answer about that domain, from this server's resolver or that domain's DNS servers. Try again in a few minutes."},
	} {
		l.dns.SetTXT(name, c.records...)
		l.dns.SetFail(name, c.fail)
		for _, path := range []string{"partners/preview", "partners/connect"} {
			if a := alpha.partners(path, beta.domain, http.StatusBadGateway); a.Error != c.want {
				t.Errorf("%s, %s: %q", c.name, path, a.Error)
			}
		}
	}
	l.dns.SetFail(name, false)
	l.dns.SetTXT(name, record)
	// The record is right, and the server is what does not answer, or not
	// as Mohur does.
	const odd = "That organization's server answered, but not as Mohur does. Try again in a few minutes. If it stays so, ask its admin to check their Domain page."
	for _, c := range []struct {
		name string
		gate int32
		want string
	}{
		{"no document", gateNoDoc, odd},
		{"a web page", gateWebPage, odd},
		{"another Mohur", gateImpostor, "That domain's DNS record and its server do not agree, so it cannot be trusted. Ask its admin to check their Domain page."},
		{"cut off", gateDocCut, "That organization's Mohur server could not be reached with a valid certificate."},
	} {
		beta.gate.Store(c.gate)
		for _, path := range []string{"partners/preview", "partners/connect"} {
			if a := alpha.partners(path, beta.domain, http.StatusBadGateway); a.Error != c.want {
				t.Errorf("%s, %s: %q", c.name, path, a.Error)
			}
		}
		beta.gate.Store(gateOpen)
	}
	if _, err := alpha.st.Connection(beta.domain); err == nil {
		t.Fatal("a refused domain was kept as a partner")
	}
	connect(t, alpha, beta)
}
