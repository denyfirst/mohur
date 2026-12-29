package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/discover"
	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// askAnswer is what an organization asking to connect hears.
type askAnswer struct {
	status int
	conn   string
	body   string
}

// ask sends target o's request to connect, as o's server signs it; mutate
// changes it before it goes.
func ask(t *testing.T, o, target *org, mutate func(*http.Request)) askAnswer {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, target.url("/fed/v1/connect"), bytes.NewReader([]byte("{}")))
	req.Header.Set("Content-Type", "application/json")
	if err := o.srv.signRequest(req, target.domain, sha256Sum([]byte("{}"))); err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(req)
	}
	a, err := askWith(target.lab, req)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func askWith(l *lab, req *http.Request) (askAnswer, error) {
	resp, err := l.client(nil).Do(req)
	if err != nil {
		return askAnswer{}, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return askAnswer{resp.StatusCode, resp.Header.Get(hConnection), string(b)}, nil
}

// signAs signs req as domain with key, as a Mohur server of this version
// signs its requests to target.
func signAs(req *http.Request, domain string, key ed25519.PrivateKey, target *org, body []byte) {
	at, nonce, sum := strconv.FormatInt(time.Now().Unix(), 10), randomID(), sha256Sum(body)
	req.Header.Set(hFrom, domain)
	req.Header.Set(hTo, target.domain)
	req.Header.Set(hTime, at)
	req.Header.Set(hNonce, nonce)
	req.Header.Set(hBody, proto.B64(sum))
	req.Header.Set(hSig, proto.Sign(key, proto.ContextFed, fedFields(req.Method, req.URL.RequestURI(), domain, target.domain, at, nonce, sum)...))
}

func checkConnected(t *testing.T, a, b *org) {
	t.Helper()
	for _, side := range []struct{ o, other *org }{{a, b}, {b, a}} {
		c, err := side.o.st.Connection(side.other.domain)
		if err != nil || c.State != store.Connected || c.Key != proto.B64(side.other.key) {
			t.Fatalf("%s sees %s as %v (%v)", side.o.domain, side.other.domain, c.State, err)
		}
	}
}

// Two servers on a private network, as mohurd runs them with
// -allow-private-partners, connect when each admin adds the other: a request
// alone never makes a server look at a private address, but its admin's own
// lookups still go there (S10).
func TestPartnersOnAPrivateNetworkConnectByAddingEachOther(t *testing.T) {
	l := newLab(t)
	l.strict = true
	alpha, beta, gamma := l.start("alpha.e2e.test"), l.start("beta.e2e.test"), l.start("gamma.e2e.test")

	a := alpha.partners("partners/connect", beta.domain, http.StatusOK)
	if a.State != store.Outgoing || a.Note != "Request saved. "+addNote(beta.domain) {
		t.Fatalf("alpha adds beta: %+v", a)
	}
	// Beta keeps nothing of it, and alpha does not send it again: beta's
	// admin adding alpha connects them.
	if got := stateAt(beta, alpha.domain); got != "none" {
		t.Fatalf("beta sees alpha as %s", got)
	}
	if got := owes(t, alpha); len(got) != 0 {
		t.Fatalf("alpha owes %v", got)
	}
	if b := beta.partners("partners/connect", alpha.domain, http.StatusOK); b.State != store.Connected || b.Note != "" {
		t.Fatalf("beta adds alpha: %+v", b)
	}
	checkConnected(t, alpha, beta)

	// A request that could not be delivered, sent again, hears the same
	// and is not sent after.
	gamma.gate.Store(gateFedCut)
	if a := alpha.partners("partners/connect", gamma.domain, http.StatusOK); a.State != store.Outgoing {
		t.Fatalf("alpha adds gamma while it cannot be reached: %+v", a)
	}
	if got := owes(t, alpha); got[gamma.domain] != store.OweConnect {
		t.Fatalf("alpha owes %v", got)
	}
	gamma.gate.Store(gateOpen)
	payOwed(alpha)
	if got := owes(t, alpha); len(got) != 0 {
		t.Fatalf("alpha still owes %v", got)
	}
	if got := [2]string{stateAt(alpha, gamma.domain), stateAt(gamma, alpha.domain)}; got != [2]string{store.Outgoing, "none"} {
		t.Fatalf("alpha and gamma see each other as %v", got)
	}
	gamma.partners("partners/connect", alpha.domain, http.StatusOK)
	checkConnected(t, alpha, gamma)
}

// Whom our admin added on a private network is not told to anyone else: a
// request in that partner's name, without its key, hears what any stranger
// at a private address hears, and so does one that asked before and waits
// (S10).
func TestAStrangerCannotTellWhomOurAdminAdded(t *testing.T) {
	l := newLab(t)
	l.strict = true
	alpha, beta, gamma, delta := l.start("alpha.e2e.test"), l.start("beta.e2e.test"), l.start("gamma.e2e.test"), l.start("delta.e2e.test")
	alpha.partners("partners/connect", beta.domain, http.StatusOK)
	// Delta asked before, from a public address; its request waits.
	disc, _ := discover.New(discover.Config{Resolver: l.dns.Addr(), ExtraRoots: []*x509.Certificate{l.ca}, AllowPrivate: true})
	doc, err := disc.Lookup(context.Background(), delta.domain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := alpha.st.Asked(doc); err != nil {
		t.Fatal(err)
	}

	want := ask(t, gamma, alpha, nil)
	if want.status != http.StatusForbidden || want.conn != connectionAdd {
		t.Fatalf("a stranger at a private address: %+v", want)
	}
	_, gammaKey, _ := gamma.srv.org()
	for name, got := range map[string]askAnswer{
		"one in beta's name": ask(t, gamma, alpha, func(r *http.Request) { r.Header.Set(hFrom, beta.domain) }),
		"one in beta's name, signed with another key": ask(t, gamma, alpha, func(r *http.Request) {
			signAs(r, beta.domain, gammaKey, alpha, []byte("{}"))
		}),
		"delta, which asked before": ask(t, delta, alpha, nil),
	} {
		if got != want {
			t.Errorf("%s: %+v; a stranger hears %+v", name, got, want)
		}
	}
	if got := [3]string{stateAt(alpha, beta.domain), stateAt(alpha, gamma.domain), stateAt(alpha, delta.domain)}; got != [3]string{store.Outgoing, "none", store.Incoming} {
		t.Fatalf("alpha sees beta, gamma and delta as %v", got)
	}

	// Beta itself is taken, and connected.
	if got := ask(t, beta, alpha, nil); got.status != http.StatusOK {
		t.Fatalf("beta asks: %+v", got)
	}
	if got := stateAt(alpha, beta.domain); got != store.Connected {
		t.Fatalf("alpha sees beta as %s", got)
	}
}

// stall holds every connection made to it until let go.
type stall struct {
	ln   net.Listener
	mu   sync.Mutex
	held []net.Conn
}

func newStall(t *testing.T) *stall {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &stall{ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.held = append(s.held, c)
			s.mu.Unlock()
		}
	}()
	t.Cleanup(s.letGo)
	return s
}

func (s *stall) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.held)
}

func (s *stall) letGo() {
	_ = s.ln.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.held {
		_ = c.Close()
	}
	s.held = nil
}

// Strangers' requests to connect are looked up only a few at a time; past
// that one hears to try again, while a partner our admin added gets in
// (S54).
func TestOnlyAFewStrangersAreLookedUpAtOnce(t *testing.T) {
	const atOnce = 16 // discover's strangerLookups
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	alpha.partners("partners/connect", beta.domain, http.StatusOK)
	slow := newStall(t)
	_, port, _ := net.SplitHostPort(slow.ln.Addr().String())
	stranger := func(i int) *http.Request {
		domain := "slow" + strconv.Itoa(i) + ".e2e.test"
		pub, key, _ := ed25519.GenerateKey(rand.Reader)
		l.dns.SetA("mohur."+domain, net.IPv4(127, 0, 0, 1))
		l.dns.SetTXT("_mohur."+domain, proto.TXTValue("mohur."+domain+":"+port, pub))
		req, _ := http.NewRequest(http.MethodPost, alpha.url("/fed/v1/connect"), bytes.NewReader([]byte("{}")))
		signAs(req, domain, key, alpha, []byte("{}"))
		return req
	}
	answers := make(chan askAnswer, atOnce)
	for i := range atOnce {
		req := stranger(i)
		go func() {
			a, err := askWith(l, req)
			if err != nil {
				a.body = err.Error()
			}
			answers <- a
		}()
	}
	for end := time.Now().Add(10 * time.Second); slow.count() < atOnce; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d lookups started", slow.count())
		}
	}

	busy, err := askWith(l, stranger(atOnce))
	if err != nil || busy.status != http.StatusServiceUnavailable {
		t.Fatalf("one more stranger: %+v, %v", busy, err)
	}
	if got := ask(t, beta, alpha, nil); got.status != http.StatusOK || stateAt(alpha, beta.domain) != store.Connected {
		t.Fatalf("beta asks while strangers are looked up: %+v", got)
	}
	if n := slow.count(); n != atOnce {
		t.Fatalf("%d lookups started", n)
	}

	slow.letGo()
	for range atOnce {
		if a := <-answers; a.status != http.StatusForbidden {
			t.Fatalf("a stranger whose server was let go: %+v", a)
		}
	}
	// A stranger no one else is looked up beside is looked up again.
	gamma := l.start("gamma.e2e.test")
	if got := ask(t, gamma, alpha, nil); got.status != http.StatusOK || stateAt(alpha, gamma.domain) != store.Incoming {
		t.Fatalf("a stranger once the others ended: %+v", got)
	}
}

// F23: a request to connect counts for the address it came from, so one
// outsider that keeps asking takes no other's lookup. What is put off shows
// in the journal, once a minute, as no page of ours says it.
func TestARequestToConnectCountsForWhereItCameFrom(t *testing.T) {
	const share = 6 // discover's strangerShare
	l := newLab(t)
	l.strict = true
	alpha, gamma := l.start("alpha.e2e.test"), l.start("gamma.e2e.test")
	from := func(ip string) askAnswer {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, alpha.url("/fed/v1/connect"), bytes.NewReader([]byte("{}")))
		if err := gamma.srv.signRequest(req, alpha.domain, sha256Sum([]byte("{}"))); err != nil {
			t.Fatal(err)
		}
		client := l.client(nil)
		tr := client.Transport.(*http.Transport)
		defer tr.CloseIdleConnections()
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, _ := net.SplitHostPort(addr)
			l.mu.Lock()
			to := l.addrs[host]
			l.mu.Unlock()
			d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(ip)}}
			return d.DialContext(ctx, network, to)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return askAnswer{status: resp.StatusCode, conn: resp.Header.Get(hConnection)}
	}
	lookedUp := askAnswer{status: http.StatusForbidden, conn: connectionAdd}
	const line = "connection request put off"
	for i := range share {
		if got := from("127.0.0.1"); got != lookedUp {
			t.Fatalf("request %d: %+v", i+1, got)
		}
	}
	if strings.Contains(alpha.logs.String(), line) {
		t.Fatal("the journal says a request was put off")
	}
	for range 3 {
		if got := from("127.0.0.1"); got.status != http.StatusServiceUnavailable || got.conn != "" {
			t.Fatalf("one past its share: %+v", got)
		}
	}
	if got := from("127.0.0.2"); got != lookedUp {
		t.Fatalf("from another address: %+v", got)
	}
	if n := strings.Count(alpha.logs.String(), line); n != 1 {
		t.Fatalf("the journal says %d times that a request was put off", n)
	}
}
