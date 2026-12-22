package autotls

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/certs"
	"github.com/denyfirst/mohur/internal/store"
)

// clock is a clock that a test sets.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

func (c *clock) add(d time.Duration) { c.mu.Lock(); defer c.mu.Unlock(); c.t = c.t.Add(d) }

// fullStore takes no writes while full, as on a disk without space.
type fullStore struct {
	*store.Store
	mu   sync.Mutex
	full bool
}

func (f *fullStore) set(full bool) { f.mu.Lock(); defer f.mu.Unlock(); f.full = full }

func (f *fullStore) ACMEPut(name string, v []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.full {
		return errors.New("write mohur.db: no space left on device")
	}
	return f.Store.ACMEPut(name, v)
}

func (f *fullStore) ACMEDelete(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.full {
		return errors.New("write mohur.db: no space left on device")
	}
	return f.Store.ACMEDelete(name)
}

// managerAt is a Manager with its own store, clock and client.
func managerAt(t *testing.T, ca *CAServer, st Store, logs io.Writer, c *clock, hc *http.Client, waits ...time.Duration) *Manager {
	t.Helper()
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	m, err := New(Config{Name: name, Store: st, Log: slog.New(slog.NewTextHandler(logs, nil)), directory: ca.URL(), client: hc, waits: waits, now: c.now})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func serial(m *Manager) string {
	if l := m.leaf(); l != nil {
		return l.SerialNumber.String()
	}
	return ""
}

// What Let's Encrypt issued is served even when the database takes nothing:
// no other is asked for, the pages and the log say so, and it is kept as soon
// as it can be (C92).
func TestAnIssuedCertificateIsServedThoughItCannotBeKept(t *testing.T) {
	ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
	c := &clock{t: time.Now()}
	st := &fullStore{Store: openStore(t)}
	keep(t, st.Store, ca.LeafCert(name, "ECDSA", c.now().Add(-80*24*time.Hour), c.now().Add(10*24*time.Hour)))
	var logs logBuf
	m := managerAt(t, ca, st, &logs, c, nil)
	old := serial(m)
	// The account key is there from the first certificate.
	if _, _, err := m.accountKey(); err != nil {
		t.Fatal(err)
	}
	ca.Resolve(name, serve(t, m))
	st.set(true)
	for i := range 6 {
		if wait := m.step(context.Background()); wait != time.Hour {
			t.Fatalf("step %d looks again after %v", i+1, wait)
		}
		c.add(time.Hour)
	}
	if n, _, _ := ca.Counts(); n != 1 {
		t.Fatalf("%d orders for one certificate", n)
	}
	if s := serial(m); s == "" || s == old {
		t.Fatalf("certificate %q is served, the old one is %q", s, old)
	}
	if s := m.State(); !s.Unkept || s.Problem != "" || s.Attention(c.now()) != certs.Warn {
		t.Fatalf("not kept: %+v", s)
	}
	if line := logs.line(`msg="certificate not kept"`); !strings.Contains(line, "df -h /var/lib/mohur") || !strings.Contains(line, "no space left on device") {
		t.Fatalf("the log says %q", line)
	}
	if logs.line(`msg="certificate renewed"`) == "" || logs.line("did not issue") != "" {
		t.Fatalf("the log:\n%s", logs.String())
	}

	st.set(false)
	if wait := m.step(context.Background()); wait != 24*time.Hour {
		t.Fatalf("once kept it looks again after %v", wait)
	}
	if s := m.State(); s.Unkept || s.Attention(c.now()) != certs.Fine {
		t.Fatalf("kept: %+v", s)
	}
	if again := managerAt(t, ca, st, io.Discard, c, nil); serial(again) != serial(m) {
		t.Fatal("a restart does not serve the kept certificate")
	}
	if n, _, _ := ca.Counts(); n != 1 {
		t.Fatalf("%d orders at the end", n)
	}
}

// The attempts keep their pace also when the database does not take it.
func TestAttemptsKeepTheirPaceWithoutTheDatabase(t *testing.T) {
	ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
	ca.Resolve(name, closedAddr(t))
	c := &clock{t: time.Now()}
	st := &fullStore{Store: openStore(t)}
	m := managerAt(t, ca, st, io.Discard, c, nil, 2*time.Minute, 5*time.Minute, 15*time.Minute)
	if _, _, err := m.accountKey(); err != nil {
		t.Fatal(err)
	}
	st.set(true)
	for i, want := range []time.Duration{2 * time.Minute, 5 * time.Minute, 15 * time.Minute} {
		if wait := m.step(context.Background()); wait != want {
			t.Fatalf("after failure %d it asks again after %v, want %v", i+1, wait, want)
		}
		c.add(want)
	}
	// Four checks in the hour is all, whatever the waits say.
	if wait := m.step(context.Background()); wait < 30*time.Minute {
		t.Fatalf("after four failed checks it asks again after %v", wait)
	}
}

// Mohur stopped in the moment the certificate comes keeps it all the same.
func TestACertificateThatComesAsMohurStopsIsKept(t *testing.T) {
	ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	c := &clock{t: time.Now()}
	st := openStore(t)
	hc := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		resp, err := http.DefaultTransport.RoundTrip(r)
		if err == nil && strings.HasPrefix(r.URL.Path, "/issued-cert/") {
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			resp.Body = io.NopCloser(bytes.NewReader(b))
			stop()
		}
		return resp, err
	})}
	m := managerAt(t, ca, st, io.Discard, c, hc)
	ca.Resolve(name, serve(t, m))
	m.step(ctx)
	if ctx.Err() == nil {
		t.Fatal("the certificate was never fetched")
	}
	if again := managerAt(t, ca, st, io.Discard, c, nil); serial(again) == "" || serial(again) != serial(m) {
		t.Fatal("the issued certificate was not kept")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A limit written while the clock was far ahead is waited out from when the
// clock is right again, once, and across restarts (C93).
func TestAClockThatWentBackMakesNoLongWait(t *testing.T) {
	for _, ahead := range []time.Duration{time.Hour, 24 * time.Hour, 365 * 24 * time.Hour, 20 * 365 * 24 * time.Hour} {
		t.Run(ahead.String(), func(t *testing.T) {
			ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
			ca.Limit("3600")
			st := openStore(t)
			c := &clock{t: time.Now().Add(ahead).Round(0)}
			m := managerAt(t, ca, st, io.Discard, c, nil)
			if wait := m.step(context.Background()); wait != time.Hour {
				t.Fatalf("under the limit it waits %v", wait)
			}
			c.add(-ahead)
			orders := func() int { n, _, _ := ca.Counts(); return n }
			// Neither this Mohur nor one started now waits longer than the
			// limit, or asks before it ends.
			again := managerAt(t, ca, st, io.Discard, c, nil)
			for _, mm := range []*Manager{m, again} {
				if wait := mm.step(context.Background()); wait != time.Hour || orders() != 1 {
					t.Fatalf("the clock right, it waits %v, %d orders", wait, orders())
				}
			}
			c.add(20 * time.Minute)
			third := managerAt(t, ca, st, io.Discard, c, nil)
			if wait := third.step(context.Background()); wait != 40*time.Minute {
				t.Fatalf("a later start waits %v, want what is left of the hour", wait)
			}
			if s := third.State(); s.Next.Sub(c.now()) != 40*time.Minute || s.Tried.After(c.now()) || !strings.Contains(s.Problem, "limit") {
				t.Fatalf("the pages would say %+v", s)
			}
			c.add(40 * time.Minute)
			ca.Limit("")
			ca.Resolve(name, serve(t, third))
			third.step(context.Background())
			if orders() != 2 {
				t.Fatalf("%d orders once the limit ended", orders())
			}
		})
	}
}

// Whatever was written, and whatever the clock says now, no wait is longer
// than the longest limit Let's Encrypt sets.
func TestNoWaitIsLongerThanLetsEncryptsLongestLimit(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	waits := []time.Duration{2 * time.Minute, time.Hour, 6 * time.Hour}
	base := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	some := func() time.Time {
		span := []time.Duration{time.Hour, 24 * time.Hour, 30 * 24 * time.Hour, 5 * 365 * 24 * time.Hour}[r.IntN(4)]
		return base.Add(time.Duration(r.Int64N(int64(2*span))) - span)
	}
	for range 20000 {
		p := pace{Count: r.IntN(9), Last: some(), NotBefore: some(), Checks: []time.Time{some(), some(), some(), some(), some()}}
		if r.IntN(3) == 0 {
			p.NotBefore = time.Time{}
		}
		was, now := p, some()
		p.back(now)
		if p.Last.After(now) {
			t.Fatalf("%+v at %v: the last attempt is still ahead", was, now)
		}
		for _, start := range []bool{true, false} {
			if w := p.wait(now, waits, start); w > longestLimit {
				t.Fatalf("%+v at %v waits %v", was, now, w)
			}
		}
	}
}

// By a clock so far ahead that a new certificate is due for renewal, or has
// ended, as soon as it comes, the certificate is served and no other is asked
// for before a day has gone.
func TestAClockAheadDoesNotUseUpTheCertificates(t *testing.T) {
	for _, ahead := range []time.Duration{70 * 24 * time.Hour, 400 * 24 * time.Hour} {
		ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
		c := &clock{t: time.Now().Add(ahead)}
		m := managerAt(t, ca, openStore(t), io.Discard, c, nil)
		ca.Resolve(name, serve(t, m))
		if wait := m.step(context.Background()); wait != 24*time.Hour || serial(m) == "" {
			t.Fatalf("%v ahead: served %q, and it looks again after %v", ahead, serial(m), wait)
		}
		if n, _, _ := ca.Counts(); n != 1 {
			t.Fatalf("%d orders", n)
		}
	}
}

func TestWhenItLooksAgain(t *testing.T) {
	const day = 24 * time.Hour
	for _, c := range []struct {
		due  time.Duration
		kept bool
		want time.Duration
	}{{60 * day, true, day}, {day, true, day}, {5 * time.Minute, true, 5 * time.Minute}, {0, true, day}, {-day, true, day}, {60 * day, false, time.Hour}, {-day, false, time.Hour}} {
		if got := look(c.due, c.kept); got != c.want {
			t.Errorf("due in %v, kept %v: %v, want %v", c.due, c.kept, got, c.want)
		}
	}
}

// brokenStore gives err for the account key until one is put.
type brokenStore struct {
	*store.Store
	err error
	put bool
}

func (b *brokenStore) ACMEGet(n string) ([]byte, error) {
	if n == accountName && !b.put {
		return nil, b.err
	}
	return b.Store.ACMEGet(n)
}

func (b *brokenStore) ACMEPut(n string, v []byte) error {
	b.put = b.put || n == accountName
	return b.Store.ACMEPut(n, v)
}

// A damaged account key would keep the certificate from ever being renewed: a
// new account takes its place. A database that only does not answer keeps it.
func TestADamagedAccountKeyIsReplaced(t *testing.T) {
	c := &clock{t: time.Now()}
	for why, damage := range map[string]func(*store.Store) Store{
		"does not open": func(st *store.Store) Store { return &brokenStore{Store: st, err: store.ErrRefused} },
		"is no key": func(st *store.Store) Store {
			if err := st.ACMEPut(accountName, []byte("-----BEGIN EC PRIVATE KEY-----\nAAAA\n-----END EC PRIVATE KEY-----\n")); err != nil {
				t.Fatal(err)
			}
			return st
		},
		"is no PEM": func(st *store.Store) Store {
			if err := st.ACMEPut(accountName, []byte("odd")); err != nil {
				t.Fatal(err)
			}
			return st
		},
	} {
		ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
		var logs logBuf
		m := managerAt(t, ca, damage(openStore(t)), &logs, c, nil)
		ca.Resolve(name, serve(t, m))
		m.step(context.Background())
		if serial(m) == "" || logs.line("a new one takes its place") == "" {
			t.Errorf("an account key that %s:\n%s", why, logs.String())
		}
	}

	ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
	st := &brokenStore{Store: openStore(t), err: errors.New("read mohur.db: input/output error")}
	var logs logBuf
	m := managerAt(t, ca, st, &logs, c, nil)
	m.step(context.Background())
	if n, _, _ := ca.Counts(); n != 0 || st.put || !strings.Contains(m.State().Problem, "so Let's Encrypt was not asked") {
		t.Fatalf("a database that does not answer: %d orders, a new key %v, %+v", n, st.put, m.State())
	}
}

// The pages hear why the certificate was not renewed once it is due, and
// nothing of older attempts.
func TestThePagesHearWhyItWasNotRenewed(t *testing.T) {
	ca := NewCAServer(t).ChallengeTypes("tls-alpn-01").Start()
	ca.Resolve(name, closedAddr(t))
	c := &clock{t: time.Now()}
	st := openStore(t)
	m := managerAt(t, ca, st, io.Discard, c, nil, time.Hour)
	if s := m.State(); !s.Auto || !s.Until.IsZero() || s.Attention(c.now()) != certs.Bad {
		t.Fatalf("before the first certificate: %+v", s)
	}
	m.step(context.Background())
	if s := m.State(); !strings.Contains(s.Problem, "could not connect to "+name) || !s.Tried.Equal(c.now()) || s.Next.Sub(c.now()) != time.Hour {
		t.Fatalf("why there is none: %+v", s)
	}

	// A renewal that fails: said at once, and asked of the admin a day later.
	crt := ca.LeafCert(name, "ECDSA", c.now().Add(-59*24*time.Hour), c.now().Add(31*24*time.Hour))
	keep(t, st, crt)
	leaf, err := x509.ParseCertificate(crt.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	m = managerAt(t, ca, st, io.Discard, c, nil, time.Hour)
	if s := m.State(); s.Problem != "" || !s.Until.Equal(leaf.NotAfter) || !s.From.Equal(leaf.NotBefore) || !s.Renew.Equal(leaf.NotAfter.Add(-renewBefore)) {
		t.Fatalf("not due: %+v", s)
	}
	m.step(context.Background())
	c.add(25 * time.Hour)
	m.step(context.Background())
	if s := m.State(); !strings.Contains(s.Problem, "could not connect") || s.Attention(c.now()) != certs.Fine {
		t.Fatalf("an hour overdue: %+v", s)
	}
	c.add(24 * time.Hour)
	if s := m.State(); s.Attention(c.now()) != certs.Warn {
		t.Fatalf("a day overdue: %+v", s)
	}
	c.add(time.Hour)
	ca.Resolve(name, serve(t, m))
	m.step(context.Background())
	if s := m.State(); s.Problem != "" || !s.Tried.IsZero() || !s.Next.IsZero() || s.Attention(c.now()) != certs.Fine {
		t.Fatalf("renewed: %+v", s)
	}
	if _, err := st.ACMEGet(name + paceSuffix); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the failures are still remembered: %v", err)
	}
}

// Failures that are this server's own are not said to be Let's Encrypt's.
func TestThisServersOwnProblemsAreExplained(t *testing.T) {
	over := func(r x509.InvalidReason) error {
		return &url.Error{Op: "Get", URL: LetsEncrypt, Err: &tls.CertificateVerificationError{Err: x509.CertificateInvalidError{Reason: r}}}
	}
	for _, c := range []struct {
		err         error
		want, never string
	}{
		{over(x509.Expired), "This server's clock is wrong", "could not reach"},
		{over(x509.NotAuthorizedToSign), "could not reach Let's Encrypt", "clock"},
		{errors.Join(errStore, errors.New("no space left on device")), "could not keep the key of its Let's Encrypt account", "did not issue"},
	} {
		if got := Explain(name, c.err); !strings.Contains(got, c.want) || strings.Contains(got, c.never) {
			t.Errorf("%v: %q", c.err, got)
		}
	}
}

// A pace as an older Mohur wrote it still holds.
func TestAnOlderPaceStillHolds(t *testing.T) {
	c := &clock{t: time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)}
	var p pace
	if err := json.Unmarshal([]byte(`{"count":2,"last":"2027-01-02T11:50:00Z","checks":null,"not_before":"2027-01-05T12:00:00Z","problem":"The limit is reached."}`), &p); err != nil {
		t.Fatal(err)
	}
	p.back(c.now())
	if w := p.wait(c.now(), []time.Duration{time.Minute}, true); w != 72*time.Hour {
		t.Fatalf("it waits %v", w)
	}
}
