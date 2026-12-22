package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/certs"
)

type someCertificate struct{ s atomic.Pointer[certs.State] }

func (c *someCertificate) State() certs.State { return *c.s.Load() }

// The Server page shows how the certificate stands, and every page hears of
// it only while it needs the admin (C88).
func TestThePagesSayWhatTheCertificateNeeds(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	const day = 24 * time.Hour
	ask := func(path string) map[string]any {
		t.Helper()
		var out map[string]any
		alpha.adminCall(path, nil, &out, 200)
		return out
	}
	if c := ask("certificate"); c != nil {
		t.Fatalf("a server that knows nothing of its certificate says %v", c)
	}
	if _, ok := ask("state")["certificate"]; ok {
		t.Fatal("the pages hear of a certificate no one knows")
	}

	clock := &testClock{t: time.Now()}
	alpha.srv.SetClock(clock.Now)
	src := &someCertificate{}
	alpha.srv.SetCertificate(src)
	set := func(s certs.State) { src.s.Store(&s) }
	now := clock.Now()
	from, until := now.Add(-50*day), now.Add(40*day)
	set(certs.State{Auto: true, From: from, Until: until, Renew: until.Add(-30 * day)})
	c := ask("certificate")
	if c["auto"] != true || c["from"] != float64(from.Unix()) || c["until"] != float64(until.Unix()) || c["renew"] != float64(until.Add(-30*day).Unix()) || len(c) != 4 {
		t.Fatalf("a good certificate: %v", c)
	}
	if _, ok := ask("state")["certificate"]; ok {
		t.Fatal("every page hears of a good certificate")
	}

	// Twelve days later, and it was never renewed.
	from, until = from.Add(-12*day), until.Add(-12*day)
	set(certs.State{Auto: true, From: from, Until: until, Renew: until.Add(-30 * day), Problem: "Port 443 is closed.", Tried: now, Next: now.Add(time.Hour)})
	c = ask("certificate")
	if c["attention"] != "warn" || c["problem"] != "Port 443 is closed." || c["tried"] != float64(now.Unix()) || c["next"] != float64(now.Add(time.Hour).Unix()) {
		t.Fatalf("not renewed: %v", c)
	}
	all, ok := ask("state")["certificate"].(map[string]any)
	if !ok || all["attention"] != "warn" || all["until"] != c["until"] {
		t.Fatalf("every page hears %v", all)
	}
	set(certs.State{Auto: true, From: now.Add(-90 * day), Until: now})
	if c := ask("certificate"); c["attention"] != "bad" || c["ended"] != true {
		t.Fatalf("ended: %v", c)
	}
	set(certs.State{Auto: true})
	if c := ask("certificate"); c["attention"] != "bad" || c["until"] != nil || c["ended"] != nil {
		t.Fatalf("none yet: %v", c)
	}
	set(certs.State{From: now, Until: now.Add(90 * day), File: "/etc/mohur/tls/fullchain.pem", Unkept: true})
	if c := ask("certificate"); c["file"] != "/etc/mohur/tls/fullchain.pem" || c["unkept"] != true || c["auto"] != false {
		t.Fatalf("an own one: %v", c)
	}
}

// Only a signed-in admin hears of the certificate.
func TestOnlyAnAdminHearsOfTheCertificate(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	src := &someCertificate{}
	src.s.Store(&certs.State{Auto: true, Problem: "Port 443 is closed."})
	alpha.srv.SetCertificate(src)
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("X-Mohur", "1")
		w := httptest.NewRecorder()
		alpha.srv.Handler().ServeHTTP(w, r)
		return w
	}
	if w := get("/admin/api/certificate"); w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "443") {
		t.Fatalf("without a session: %d %s", w.Code, w.Body)
	}
	var state map[string]any
	if w := get("/admin/api/state"); json.Unmarshal(w.Body.Bytes(), &state) != nil || state["certificate"] != nil {
		t.Fatalf("the sign-in page hears %s", w.Body)
	}
}
