package autotls

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/acme"

	"github.com/denyfirst/mohur/internal/certs"
	"github.com/denyfirst/mohur/internal/store"
)

const name = "mohur.example.test"

// logBuf collects what a Manager logs.
type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// waitFor returns the first log line holding want.
func (l *logBuf) waitFor(t *testing.T, want string) string {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		if line := l.line(want); line != "" {
			return line
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no %q in the log:\n%s", want, l.String())
	return ""
}

// line returns the last log line holding want, or "".
func (l *logBuf) line(want string) string {
	lines := strings.Split(l.String(), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], want) {
			return lines[i]
		}
	}
	return ""
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir, filepath.Join(dir, "instance.key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// newManager is a Manager asking ca, waiting an hour after a failure unless
// other waits are given.
func newManager(t *testing.T, ca *CAServer, st *store.Store, logs io.Writer, waits ...time.Duration) *Manager {
	t.Helper()
	if len(waits) == 0 {
		waits = []time.Duration{time.Hour}
	}
	m, err := New(Config{Name: name, Store: st, Log: slog.New(slog.NewTextHandler(logs, nil)),
		directory: ca.URL(), client: &http.Client{Timeout: 30 * time.Second}, waits: waits})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// serve runs an HTTPS server with m's configuration and returns its address.
func serve(t *testing.T, m *Manager) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{
		Handler:           http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("mohur")) }),
		TLSConfig:         m.TLSConfig(),
		ReadHeaderTimeout: 5 * time.Second,
		ErrorLog:          slog.NewLogLogger(slog.DiscardHandler, slog.LevelDebug),
	}
	go func() { _ = srv.ServeTLS(ln, "", "") }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().String()
}

// closedAddr is an address nothing listens on, as a closed port is to Let's
// Encrypt.
func closedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func counts(ca *CAServer) (orders, certs int) {
	ca.mu.Lock()
	defer ca.mu.Unlock()
	return len(ca.orders), ca.certCount
}

// refused checks that a handshake naming sni gets no certificate, and is
// told so at once. The client checks nothing itself, so only the server can
// refuse.
func refused(t *testing.T, addr, sni string, protos ...string) {
	t.Helper()
	start := time.Now()
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", addr,
		&tls.Config{ServerName: sni, InsecureSkipVerify: true, MinVersion: tls.VersionTLS12, NextProtos: protos})
	if err == nil {
		_ = conn.Close()
		t.Errorf("a handshake naming %q with %v got a certificate", sni, protos)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("a handshake naming %q waited %v for its refusal", sni, d)
	}
}

var otherNames = []string{"", "other.example.test", "example.test", "mohur.example.test.evil.test", "www.mohur.example.test", "127.0.0.1"}

func TestACertificateIsGotForTheServerNameOnlyAndKept(t *testing.T) {
	ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
	st := openStore(t)
	var logs logBuf
	m := newManager(t, ca, st, &logs)
	addr := serve(t, m)
	ca.Resolve(name, addr)

	// Before there is a certificate, every handshake is refused at once,
	// the server's own name too, and none asks Let's Encrypt for anything.
	for _, sni := range append(otherNames, name) {
		refused(t, addr, sni)
	}
	if n, _, _ := ca.Counts(); n != 0 {
		t.Fatalf("handshakes made %d orders", n)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	line := logs.waitFor(t, `msg="certificate ready"`)
	if !strings.Contains(line, "name="+name) || !strings.Contains(line, "until=") {
		t.Errorf("the log says %q", line)
	}
	// Whose terms that accepted is there too, as the authority names them.
	if line := logs.waitFor(t, `msg="accepting the terms of Let's Encrypt"`); !strings.Contains(line, "terms="+strings.TrimSuffix(ca.URL(), "/")+"/terms") {
		t.Errorf("the log says %q", line)
	}
	cancel()
	<-done

	// A client that trusts the authority gets the certificate for the name,
	// and a page.
	conn, err := tls.Dial("tcp", addr, &tls.Config{ServerName: name, RootCAs: ca.Roots(), NextProtos: []string{"http/1.1"}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	leaf := conn.ConnectionState().PeerCertificates[0]
	_ = conn.Close()
	if len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != name {
		t.Fatalf("the certificate names %v", leaf.DNSNames)
	}
	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: ca.Roots(), MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}}
	resp, err := client.Get("https://" + name + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "mohur" {
		t.Fatalf("the page says %q", body)
	}

	// Still nothing for other names, the check's certificate is gone with
	// the check, one order with one check, and one certificate.
	for _, sni := range otherNames {
		refused(t, addr, sni)
	}
	refused(t, addr, name, acme.ALPNProto)
	if n, checks, _ := ca.Counts(); n != 1 || checks != 1 {
		t.Fatalf("%d orders and %d checks, want 1 and 1", n, checks)
	}
	if _, certs := counts(ca); certs != 1 {
		t.Fatalf("%d certificates", certs)
	}

	// It is kept in the store, and a restart serves it without asking again.
	if v, err := st.ACMEGet(name); err != nil || !bytes.Contains(v, []byte("PRIVATE KEY")) {
		t.Fatalf("the store holds %d bytes, %v", len(v), err)
	}
	var again logBuf
	m2 := newManager(t, ca, st, &again)
	if l := m2.leaf(); l == nil || l.SerialNumber.Cmp(leaf.SerialNumber) != 0 {
		t.Fatal("a restart does not serve the kept certificate")
	}
	if wait := m2.step(context.Background()); wait < time.Hour {
		t.Errorf("a restart looks again after %v", wait)
	}
	if again.line(`msg="certificate ready"`) == "" {
		t.Errorf("a restart does not say the certificate is ready:\n%s", again.String())
	}
	if n, _, _ := ca.Counts(); n != 1 {
		t.Fatalf("a restart asked again: %d orders", n)
	}
}

func TestManyOtherNamesAskForNothing(t *testing.T) {
	ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
	m := newManager(t, ca, openStore(t), io.Discard)
	addr := serve(t, m)
	for i := range 30 {
		refused(t, addr, "n"+strings.Repeat("x", i)+".example.test")
		refused(t, addr, name)
	}
	if n, _, _ := ca.Counts(); n != 0 {
		t.Fatalf("%d orders", n)
	}
}

// Each way a check fails is said in Let's Encrypt's own terms, after one
// order with one check: nothing is asked twice and nothing given back.
func TestWhyACheckFailedIsSaidPlainlyAfterOneOrder(t *testing.T) {
	other := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(other.Close)
	for _, c := range []struct {
		why     string
		resolve func(ca *CAServer, t *testing.T)
		problem []string
	}{
		{"a closed port", func(ca *CAServer, t *testing.T) { ca.Resolve(name, closedAddr(t)) },
			[]string{"could not connect to " + name + " on port 443", "Hetzner Cloud Firewall", "nftables"}},
		{"a name that points nowhere", func(*CAServer, *testing.T) {},
			[]string{name + " does not point at an address"}},
		{"another server on the port", func(ca *CAServer, _ *testing.T) { ca.Resolve(name, other.Listener.Addr().String()) },
			[]string{"Something other than this Mohur answered for " + name}},
	} {
		t.Run(c.why, func(t *testing.T) {
			ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
			c.resolve(ca, t)
			var logs logBuf
			m := newManager(t, ca, openStore(t), &logs)
			serve(t, m)
			if wait := m.step(context.Background()); wait != time.Hour {
				t.Errorf("it asks again after %v", wait)
			}
			line := logs.line(`msg="no certificate yet"`)
			for _, want := range append(c.problem, "name="+name, "next=1h0m0s", `detail="`) {
				if !strings.Contains(line, want) {
					t.Errorf("no %q in %q", want, line)
				}
			}
			if n, checks, given := ca.Counts(); n != 1 || checks != 1 || given != 0 {
				t.Fatalf("%d orders, %d checks, %d given back; want 1, 1, 0", n, checks, given)
			}
			if _, certs := counts(ca); certs != 0 {
				t.Fatalf("%d certificates", certs)
			}
		})
	}
}

// A limit Let's Encrypt reports is waited out between attempts: the attempt
// ends at once, and neither the next step nor a restart asks before the
// limit ends.
func TestALimitIsWaitedOutBetweenAttemptsNotInOne(t *testing.T) {
	ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
	ca.Limit("3600")
	st := openStore(t)
	var logs logBuf
	m := newManager(t, ca, st, &logs, time.Millisecond)
	serve(t, m)
	start := time.Now()
	wait := m.step(context.Background())
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("the attempt waited %v inside itself", d)
	}
	if wait < 59*time.Minute || wait > time.Hour {
		t.Fatalf("it asks again after %v, want the hour Let's Encrypt gave", wait)
	}
	if line := logs.line(`msg="no certificate yet"`); !strings.Contains(line, "limit for "+name+" is reached") {
		t.Fatalf("the log says %q", line)
	}
	for _, mm := range []*Manager{m, newManager(t, ca, st, &logs, time.Millisecond)} {
		if wait := mm.step(context.Background()); wait < 59*time.Minute {
			t.Fatalf("it asks again after %v", wait)
		}
	}
	if line := logs.line(`msg="no certificate yet"`); !strings.Contains(line, "Mohur asks Let's Encrypt again at") {
		t.Fatalf("waiting, the log says %q", line)
	}
	if n, _, _ := ca.Counts(); n != 1 {
		t.Fatalf("%d orders asked under the limit", n)
	}
}

// However short the waits, failed checks stay under Let's Encrypt's limit of
// five an hour, and a restart does not reset that.
func TestFailedChecksStayUnderTheHourlyLimit(t *testing.T) {
	ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
	ca.Resolve(name, closedAddr(t))
	st := openStore(t)
	m := newManager(t, ca, st, io.Discard, time.Millisecond)
	var wait time.Duration
	for range 8 {
		if wait = m.step(context.Background()); wait > time.Minute {
			break
		}
		time.Sleep(wait)
	}
	if _, checks, _ := ca.Counts(); checks != hourlyFailures {
		t.Fatalf("%d failed checks in the hour, want %d", checks, hourlyFailures)
	}
	if wait < 59*time.Minute {
		t.Fatalf("after %d failed checks it asks again after %v", hourlyFailures, wait)
	}
	if wait := newManager(t, ca, st, io.Discard, time.Millisecond).step(context.Background()); wait < 59*time.Minute {
		t.Fatalf("a restart asks again after %v", wait)
	}
	if _, checks, _ := ca.Counts(); checks != hourlyFailures {
		t.Fatalf("a restart made %d failed checks in the hour", checks)
	}
}

// After the cause is fixed, a restart asks again at once, without the wait
// the failure set.
func TestARestartAsksAgainAtOnce(t *testing.T) {
	ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
	ca.Resolve(name, closedAddr(t))
	st := openStore(t)
	if wait := newManager(t, ca, st, io.Discard).step(context.Background()); wait != time.Hour {
		t.Fatalf("it asks again after %v", wait)
	}
	var logs logBuf
	m := newManager(t, ca, st, &logs)
	ca.Resolve(name, serve(t, m))
	m.step(context.Background())
	if logs.line(`msg="certificate ready"`) == "" {
		t.Fatalf("the restart got no certificate:\n%s", logs.String())
	}
	if _, err := st.ACMEGet(name + paceSuffix); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the failures are still remembered: %v", err)
	}
}

// A restart under Let's Encrypt's limits waits only for the limit and says
// when it asks again. It asks then, not after the wait the failures set.
func TestARestartUnderALimitAsksWhenItSays(t *testing.T) {
	for _, tc := range []struct {
		name string
		pace func(now time.Time) pace
	}{
		{"the hourly limit of failed checks", func(now time.Time) pace {
			first := now.Add(-time.Hour + 2*time.Second) // the hour ends in two seconds
			return pace{Count: 5, Last: now.Add(-time.Minute), Problem: "Port 443 is closed.",
				Checks: []time.Time{first, now.Add(-30 * time.Minute), now.Add(-20 * time.Minute), now.Add(-time.Minute)}}
		}},
		{"a limit Let's Encrypt reported", func(now time.Time) pace {
			return pace{Count: 5, Last: now.Add(-time.Minute), NotBefore: now.Add(2 * time.Second), Problem: "The limit is reached."}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
			st := openStore(t)
			v, err := json.Marshal(tc.pace(time.Now()))
			if err != nil {
				t.Fatal(err)
			}
			if err := st.ACMEPut(name+paceSuffix, v); err != nil {
				t.Fatal(err)
			}
			var logs logBuf
			m := newManager(t, ca, st, &logs, 6*time.Hour) // the wait after five failures in a row
			ca.Resolve(name, serve(t, m))
			wait := m.step(context.Background())
			if wait <= 0 || wait > 3*time.Second {
				t.Fatalf("the restart waits %v, want the two seconds left of the limit", wait)
			}
			if line := logs.line(`msg="no certificate yet"`); !strings.Contains(line, "Mohur asks Let's Encrypt again at") {
				t.Fatalf("the log says %q", line)
			}
			if n, _, _ := ca.Counts(); n != 0 {
				t.Fatalf("%d orders asked under the limit", n)
			}
			time.Sleep(wait)
			if wait := m.step(context.Background()); wait < time.Hour {
				t.Fatalf("after the limit it asks again in %v, with a certificate", wait)
			}
			if n, _, _ := ca.Counts(); n != 1 {
				t.Fatalf("%d orders when the limit ended, want 1: the log promised it\n%s", n, logs.String())
			}
			if logs.line(`msg="certificate ready"`) == "" {
				t.Fatalf("no certificate when the limit ended:\n%s", logs.String())
			}
		})
	}
}

// keep puts a certificate with its key in the store, as the Manager keeps
// one.
func keep(t *testing.T, st *store.Store, c *tls.Certificate) {
	t.Helper()
	der, err := x509.MarshalECPrivateKey(c.PrivateKey.(*ecdsa.PrivateKey))
	if err != nil {
		t.Fatal(err)
	}
	v := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
	v = append(v, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Certificate[0]})...)
	if err := st.ACMEPut(name, v); err != nil {
		t.Fatal(err)
	}
}

func TestACertificateIsRenewedBeforeItEnds(t *testing.T) {
	ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
	st := openStore(t)
	now := time.Now()
	old := ca.LeafCert(name, "ECDSA", now.Add(-80*24*time.Hour), now.Add(10*24*time.Hour))
	keep(t, st, old)
	var logs logBuf
	m := newManager(t, ca, st, &logs)
	if l := m.leaf(); l == nil || !bytes.Equal(l.Raw, old.Certificate[0]) {
		t.Fatal("the kept certificate is not served")
	}
	ca.Resolve(name, serve(t, m))
	m.step(context.Background())
	if logs.line(`msg="certificate renewed"`) == "" {
		t.Fatalf("not renewed:\n%s", logs.String())
	}
	if l := m.leaf(); l == nil || l.NotAfter.Sub(now) < 80*24*time.Hour {
		t.Fatal("the renewed certificate is not served")
	}
}

// A kept certificate is served only for the server's name and only before
// it ends; otherwise a new one is asked for.
func TestAKeptCertificateIsServedOnlyIfItFits(t *testing.T) {
	ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
	now := time.Now()
	for why, c := range map[string]*tls.Certificate{
		"another name": ca.LeafCert("other.example.test", "ECDSA", now.Add(-time.Hour), now.Add(80*24*time.Hour)),
		"ended":        ca.LeafCert(name, "ECDSA", now.Add(-90*24*time.Hour), now.Add(-time.Hour)),
	} {
		st := openStore(t)
		keep(t, st, c)
		if l := newManager(t, ca, st, io.Discard).leaf(); l != nil {
			t.Errorf("a certificate for %s is served", why)
		}
	}
}

// The check's certificate goes only to Let's Encrypt's kind of connection,
// only for the server's name, and only while a check runs.
func TestOnlyLetsEncryptsCheckGetsTheCheckCertificate(t *testing.T) {
	ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
	m := newManager(t, ca, openStore(t), io.Discard)
	addr := serve(t, m)
	refused(t, addr, name, acme.ALPNProto)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	token, err := (&acme.Client{Key: key}).TLSALPN01ChallengeCert("token", name)
	if err != nil {
		t.Fatal(err)
	}
	m.setToken(&token)
	conn, err := tls.Dial("tcp", addr, &tls.Config{ServerName: name, InsecureSkipVerify: true, NextProtos: []string{acme.ALPNProto}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	got := conn.ConnectionState()
	_ = conn.Close()
	if got.NegotiatedProtocol != acme.ALPNProto || !bytes.Equal(got.PeerCertificates[0].Raw, token.Certificate[0]) {
		t.Fatal("Let's Encrypt's check does not get the check's certificate")
	}
	refused(t, addr, name, "h2", "http/1.1")
	refused(t, addr, name, "http/1.1", acme.ALPNProto)
	refused(t, addr, "other.example.test", acme.ALPNProto)
	m.setToken(nil)
	refused(t, addr, name, acme.ALPNProto)
}

func TestEachProblemIsExplained(t *testing.T) {
	authz := func(typ string) error {
		return &acme.AuthorizationError{Identifier: name, Errors: []error{
			&acme.Error{StatusCode: 400, ProblemType: "urn:ietf:params:acme:error:" + typ, Detail: "detail"}}}
	}
	for _, c := range []struct {
		err  error
		want string
	}{
		{authz("dns"), "does not point at an address"},
		{authz("caa"), "A CAA record of " + name + ", or of a domain above it,"},
		{authz("caa"), "no accounturi, and tls-alpn-01"},
		{authz("caa"), "A CAA record on " + name + ` itself overrides those above it, for example: 0 issue "letsencrypt.org; validationmethods=tls-alpn-01".`},
		{authz("connection"), "could not connect to " + name + " on port 443"},
		{authz("connection"), "the hosting provider's, such as a Hetzner Cloud Firewall or an AWS security group, and the server's own, such as nftables, ufw or firewalld"},
		{authz("unauthorized"), "Something other than this Mohur answered"},
		{authz("tls"), "Something other than this Mohur answered"},
		{authz("incorrectResponse"), "Something other than this Mohur answered"},
		{&acme.Error{StatusCode: 429, ProblemType: "urn:ietf:params:acme:error:rateLimited"}, "limit for " + name},
		{&acme.Error{StatusCode: 429, ProblemType: "urn:ietf:params:acme:error:rateLimited", Detail: "Please visit https://portal.letsencrypt.org/sfe/v1/unpause?jwt=x"},
			"paused certificates for " + name},
		{&acme.Error{StatusCode: 400, ProblemType: "urn:ietf:params:acme:error:rejectedIdentifier"}, "does not issue"},
		{context.DeadlineExceeded, "did not finish with " + name + " in time"},
		{&url.Error{Op: "Post", URL: LetsEncrypt, Err: errUnreachable}, "could not reach Let's Encrypt"},
		{errors.New("Post: dial tcp 192.0.2.1:443: i/o timeout"), "could not reach Let's Encrypt"},
		{errors.New("something else"), "did not issue a certificate for " + name},
	} {
		if got := Explain(name, c.err); !strings.Contains(got, c.want) {
			t.Errorf("%v: %q", c.err, got)
		}
	}
}

func TestALimitsEndIsReadFromLetsEncrypt(t *testing.T) {
	now := time.Date(2026, 11, 30, 15, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{
		"120": 2 * time.Minute, " 60 ": time.Minute, "Mon, 30 Nov 2026 15:30:00 GMT": 30 * time.Minute, "soon": 0, "": 0,
	} {
		if got := retryAfter(v, now); got != want {
			t.Errorf("Retry-After %q: %v, want %v", v, got, want)
		}
	}
	limited := func(h string) error {
		return &acme.Error{StatusCode: 429, ProblemType: "urn:ietf:params:acme:error:rateLimited", Header: http.Header{"Retry-After": {h}}}
	}
	for h, want := range map[string]time.Duration{"600": 10 * time.Minute, "": time.Hour, "-5": time.Hour, "99999999": time.Hour} {
		var p pace
		p.record(now, name, limited(h))
		if got := p.NotBefore.Sub(now); got != want {
			t.Errorf("Retry-After %q: waits %v, want %v", h, got, want)
		}
		if len(p.Checks) != 0 {
			t.Errorf("a limit counts as a failed check")
		}
	}
}

func TestOnlyAServerNameCanHaveACertificate(t *testing.T) {
	for _, good := range []string{"mohur.example.com", "chat.example.az", "xn--bcher-kva.example"} {
		if err := CheckName(good); err != nil {
			t.Errorf("%q refused", good)
		}
	}
	for _, bad := range []string{"", "example", "Mohur.example.com", "mohur.example.com.", "mohur.example.com:443",
		"*.example.com", "192.0.2.1", "::1", "[::1]", "mohur..example.com", "-mohur.example.com", "mohur_x.example.com",
		"bücher.example", "https://mohur.example.com", " mohur.example.com", "mohur.example.com/"} {
		if err := CheckName(bad); !errors.Is(err, ErrName) {
			t.Errorf("%q accepted", bad)
		}
		if _, err := New(Config{Name: bad, Store: openStore(t), Log: slog.New(slog.DiscardHandler)}); !errors.Is(err, ErrName) {
			t.Errorf("New(%q): %v", bad, err)
		}
	}
}

func TestLetsEncryptIsAskedOnlyAtPublicAddressesOnPort443(t *testing.T) {
	ips := func(s ...string) []net.IPAddr {
		var out []net.IPAddr
		for _, x := range s {
			out = append(out, net.IPAddr{IP: net.ParseIP(x)})
		}
		return out
	}
	var dialed []string
	d := publicDialer{
		lookup: func(_ context.Context, host string) ([]net.IPAddr, error) {
			switch host {
			case "inside.test":
				return ips("10.0.0.1", "127.0.0.1", "169.254.169.254", "100.64.0.1", "0.1.2.3", "::1", "fd00::1", "fe80::1"), nil
			case "mixed.test":
				return ips("192.168.1.1", "1.1.1.1"), nil
			case "two.test":
				return ips("2606:4700:4700::1111", "10.0.0.1", "1.0.0.1"), nil
			}
			return nil, errors.New("no such host")
		},
		dial: func(_ context.Context, _, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			if addr == "1.0.0.1:443" {
				c, _ := net.Pipe()
				return c, nil
			}
			return nil, errors.New("not dialled in tests")
		},
	}
	ctx := context.Background()
	for _, addr := range []string{"inside.test:443", "mixed.test:80", "mixed.test:8443", "mixed.test"} {
		if _, err := d.DialContext(ctx, "tcp", addr); !errors.Is(err, errUnreachable) {
			t.Errorf("%s: %v", addr, err)
		}
	}
	if len(dialed) != 0 {
		t.Fatalf("dialled %v", dialed)
	}
	_, _ = d.DialContext(ctx, "tcp", "mixed.test:443")
	if len(dialed) != 1 || dialed[0] != "1.1.1.1:443" {
		t.Fatalf("dialled %v, want the public address", dialed)
	}

	// An address that does not answer is followed by the next public one.
	dialed = nil
	conn, err := d.DialContext(ctx, "tcp", "two.test:443")
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if strings.Join(dialed, " ") != "[2606:4700:4700::1111]:443 1.0.0.1:443" {
		t.Fatalf("dialled %v", dialed)
	}

	c := publicClient()
	if tr, ok := c.Transport.(*http.Transport); !ok || tr.Proxy != nil || tr.DialContext == nil {
		t.Fatal("the client may go through a proxy, or dials anywhere")
	}
	if c.CheckRedirect == nil || c.CheckRedirect(&http.Request{URL: &url.URL{Scheme: "https", Host: "acme-v02.api.letsencrypt.org"}}, nil) == nil {
		t.Fatal("the client follows redirects")
	}

	// A Manager given no client uses this one: an authority on this machine
	// is not even asked.
	m, err := New(Config{Name: name, Store: openStore(t), Log: slog.New(slog.DiscardHandler), directory: "https://127.0.0.1:1/directory"})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.obtain(ctx); err == nil || !strings.Contains(Explain(name, err), "could not reach Let's Encrypt") || !strings.Contains(err.Error(), errUnreachable.Error()) {
		t.Fatalf("an authority on this machine: %v", err)
	}
}

func TestTheConfigurationAnswersLetsEncryptsCheck(t *testing.T) {
	m, err := New(Config{Name: name, Store: openStore(t), Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	c := m.TLSConfig()
	if c.MinVersion != tls.VersionTLS12 || c.GetCertificate == nil {
		t.Fatal("the configuration has no minimum version or no certificate")
	}
	if !slices.Equal(c.CipherSuites, certs.Suites()) {
		t.Fatalf("TLS 1.2 ciphers %v", c.CipherSuites)
	}
	found := false
	for _, p := range c.NextProtos {
		found = found || p == acme.ALPNProto
	}
	if !found {
		t.Fatalf("protocols %v do not answer Let's Encrypt's check", c.NextProtos)
	}
}
