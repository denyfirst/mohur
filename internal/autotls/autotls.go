// Package autotls gets the server's TLS certificate from Let's Encrypt and
// renews it, so an organization needs no certificate of its own: only a name
// that points at the server, and port 443 open to the internet.
//
// Let's Encrypt checks the name by connecting to it on port 443 (TLS-ALPN-01),
// and the server answers that itself, so nothing listens on port 80. A
// certificate is asked for the server's own name only, and only by Run: a
// connection never starts a request or waits for one, so a browser that
// arrives before there is a certificate is refused at once.
//
// Each attempt is one order with one check. When the check fails, Let's
// Encrypt's own reason is kept and said in plain words. Attempts stay under
// Let's Encrypt's limit of failed checks of a name, across restarts too, and
// a limit Let's Encrypt reports is waited out between attempts, never inside
// one. The account key, the certificate and what is remembered of the
// attempts are kept in the database, sealed with the instance key. A database
// that takes no writes costs none of them while Mohur runs: a certificate
// that was issued is served at once and kept as soon as it can be.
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
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"

	"github.com/denyfirst/mohur/internal/certs"
	"github.com/denyfirst/mohur/internal/discover"
	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// LetsEncrypt is where certificates come from.
const LetsEncrypt = acme.LetsEncryptURL

const (
	// renewBefore is how long before its end a certificate is renewed.
	renewBefore = 30 * 24 * time.Hour
	// attemptTime bounds one attempt: the order, its check and the
	// certificate.
	attemptTime = 3 * time.Minute
	// hourlyFailures is how many failed checks of the name an hour Mohur
	// allows itself. Let's Encrypt refuses new orders after five.
	hourlyFailures = 4
	// longestLimit is the longest limit Let's Encrypt sets.
	longestLimit = 7 * 24 * time.Hour

	// The names the values are kept under. The first two are autocert's, so
	// a server that had its certificate from autocert keeps it.
	accountName = "acme_account+key"
	paceSuffix  = "+pace"
)

// ErrName means the name cannot have a certificate of its own.
var ErrName = errors.New("give the server's name, such as mohur.example.com, in lower case and without a port")

var (
	// errUnreachable means Let's Encrypt was not asked: its name led
	// somewhere other than a public address on port 443.
	errUnreachable = errors.New("autotls: only public addresses on port 443 are asked")
	// errOtherName refuses a connection for a name that is not the server's.
	errOtherName = errors.New("autotls: a certificate is served for the server's name only")
	// errNoCertificate refuses a connection while there is no certificate.
	errNoCertificate = errors.New("autotls: no certificate yet")
	// errNoCheck refuses Let's Encrypt's kind of connection when no check
	// of its is running.
	errNoCheck = errors.New("autotls: no check is running")
	// errNoALPN means Let's Encrypt offered no check this server answers.
	errNoALPN = errors.New("autotls: Let's Encrypt offered no TLS-ALPN-01 check")
	// errStore means the database did not take or give a value.
	errStore = errors.New("autotls: the database")
)

// CheckName reports whether name can have a certificate: a DNS name of two
// labels or more, in lower case, with no port, trailing dot or wildcard.
func CheckName(name string) error {
	if d, err := proto.Domain(name); err != nil || d != name {
		return ErrName
	}
	return nil
}

// Store keeps the account key, the certificate and the attempts;
// store.Store seals them with the instance key.
type Store interface {
	ACMEGet(name string) ([]byte, error)
	ACMEPut(name string, value []byte) error
	ACMEDelete(name string) error
}

// Config is what a Manager needs.
type Config struct {
	Name  string // the server's name, as CheckName accepts it
	Store Store
	Log   *slog.Logger

	// Tests only: another ACME directory and client, other waits, and
	// another clock.
	directory string
	client    *http.Client
	waits     []time.Duration
	now       func() time.Time
}

// Manager serves the certificate and keeps it renewed.
type Manager struct {
	name  string
	st    Store
	log   *slog.Logger
	dir   string
	hc    *http.Client
	waits []time.Duration
	now   func() time.Time

	mu     sync.RWMutex
	cert   *tls.Certificate // served; nil until there is one
	token  *tls.Certificate // answers Let's Encrypt's check while one runs
	unkept []byte           // the served certificate with its key, while the store does not have it
	pace   pace             // the failed attempts; the store has a copy for the next start
	next   time.Time        // when Let's Encrypt is asked again after them

	// Run's alone.
	started    bool // since the start, an attempt was made or the certificate was ready
	registered bool // Let's Encrypt knows the account key
}

// New returns a Manager for c.Name, serving the certificate kept in the
// store if there is one for the name. Nothing is asked of Let's Encrypt
// until Run.
func New(c Config) (*Manager, error) {
	if err := CheckName(c.Name); err != nil {
		return nil, err
	}
	if c.Store == nil || c.Log == nil {
		return nil, errors.New("autotls: a store and a log are needed")
	}
	m := &Manager{name: c.Name, st: c.Store, log: c.Log, dir: c.directory, hc: c.client, waits: c.waits, now: c.now}
	if m.dir == "" {
		m.dir = LetsEncrypt
	}
	if m.hc == nil {
		m.hc = publicClient()
	}
	if m.now == nil {
		m.now = time.Now
	}
	if len(m.waits) == 0 {
		m.waits = []time.Duration{2 * time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 3 * time.Hour, 6 * time.Hour}
	}
	if v, err := m.st.ACMEGet(m.name); err == nil {
		if cert, err := m.parse(v); err == nil && m.now().Before(cert.Leaf.NotAfter) {
			m.cert = cert
		}
	}
	if v, err := m.st.ACMEGet(m.name + paceSuffix); err == nil {
		_ = json.Unmarshal(v, &m.pace)
	}
	return m, nil
}

// TLSConfig serves the certificate and answers Let's Encrypt's check.
func (m *Manager) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:     tls.VersionTLS12,
		CipherSuites:   certs.Suites(),
		NextProtos:     []string{"h2", "http/1.1", acme.ALPNProto},
		GetCertificate: m.getCertificate,
	}
}

// getCertificate answers at once: the certificate for the server's name, or
// the check's certificate to Let's Encrypt while a check runs, or a refusal.
func (m *Manager) getCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if strings.ToLower(strings.TrimSuffix(hello.ServerName, ".")) != m.name {
		return nil, errOtherName
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(hello.SupportedProtos) == 1 && hello.SupportedProtos[0] == acme.ALPNProto {
		if m.token == nil {
			return nil, errNoCheck
		}
		return m.token, nil
	}
	if m.cert == nil {
		return nil, errNoCertificate
	}
	return m.cert, nil
}

// leaf is the served certificate, or nil.
func (m *Manager) leaf() *x509.Certificate {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.cert == nil {
		return nil
	}
	return m.cert.Leaf
}

// State is how the certificate stands. Why it was not renewed is told once
// it is due: what is remembered from before that is over.
func (m *Manager) State() certs.State {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := certs.State{Auto: true, Unkept: m.unkept != nil}
	if m.cert != nil {
		s.From, s.Until, s.Renew = m.cert.Leaf.NotBefore, m.cert.Leaf.NotAfter, renewAt(m.cert.Leaf)
	}
	if m.pace.Count > 0 && !m.now().Before(s.Renew) {
		s.Problem, s.Tried, s.Next = m.pace.Problem, m.pace.Last, m.next
	}
	return s
}

// Run gets the certificate as the server starts, so it is ready before
// anyone opens a page, and says plainly why when it cannot be had, trying
// again later. Once it is ready, Run looks daily whether it is due for
// renewal.
func (m *Manager) Run(ctx context.Context) {
	for {
		wait := m.step(ctx)
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// step makes sure there is a certificate that is not due for renewal,
// asking Let's Encrypt when there is not and the attempts so far allow it.
// It logs the outcome and returns when to look again.
func (m *Manager) step(ctx context.Context) time.Duration {
	first := !m.started
	now := m.now()
	kept := m.keep()
	leaf := m.leaf()
	if leaf != nil && now.Before(renewAt(leaf)) {
		if first {
			m.log.Info("certificate ready", "name", m.name, "until", day(leaf.NotAfter))
		}
		m.started = true
		return look(renewAt(leaf).Sub(now), kept)
	}

	p := m.pace
	p.back(now)
	// The first attempt after a start is made at once, so a restart tries
	// again after the cause is fixed; Let's Encrypt's limits still hold. Until
	// that attempt is made, a start stays a start: the time the log gives is
	// the time Mohur asks.
	if wait := p.wait(now, m.waits, first); wait > 0 {
		m.remember(p, now.Add(wait))
		m.failed(leaf, wait, p.Problem+" Mohur asks Let's Encrypt again at "+now.Add(wait).UTC().Format("15:04")+" UTC.", "")
		return wait
	}
	m.started = true

	m.log.Info("asking Let's Encrypt for a certificate", "name", m.name)
	err := m.obtain(ctx)
	if err != nil && ctx.Err() != nil {
		return 0
	}
	if err == nil {
		m.remember(pace{}, time.Time{})
		kept := m.keep()
		got := m.leaf()
		if leaf == nil {
			m.log.Info("certificate ready", "name", m.name, "until", day(got.NotAfter))
		} else {
			m.log.Info("certificate renewed", "name", m.name, "until", day(got.NotAfter))
		}
		return look(renewAt(got).Sub(now), kept)
	}
	p.record(now, m.name, err)
	wait := p.wait(now, m.waits, false)
	m.remember(p, now.Add(wait))
	m.failed(leaf, wait, p.Problem, err.Error())
	return wait
}

// look is when to look at a certificate again that is due for renewal in due:
// in a day at most, and in an hour while it is not kept. One that is due as
// soon as it was issued, as by a clock that is far ahead, waits that day too,
// so a wrong clock does not use up Let's Encrypt's certificates of a week.
func look(due time.Duration, kept bool) time.Duration {
	switch {
	case !kept:
		return time.Hour
	case due <= 0:
		return 24 * time.Hour
	}
	return min(24*time.Hour, due)
}

// remember keeps the failed attempts, and when Let's Encrypt is asked again:
// here, so they hold whatever the store does, and in the store for the next
// start.
func (m *Manager) remember(p pace, next time.Time) {
	m.mu.Lock()
	m.pace, m.next = p, next
	m.mu.Unlock()
	if p.Count == 0 {
		_ = m.st.ACMEDelete(m.name + paceSuffix)
	} else if v, err := json.Marshal(p); err == nil {
		_ = m.st.ACMEPut(m.name+paceSuffix, v)
	}
}

// keep puts the served certificate in the store when the store does not have
// it yet, and reports whether it does now.
func (m *Manager) keep() bool {
	m.mu.RLock()
	v := m.unkept
	m.mu.RUnlock()
	if v == nil {
		return true
	}
	if err := m.st.ACMEPut(m.name, v); err != nil {
		m.log.Warn("certificate not kept", "name", m.name, "next", time.Hour,
			"problem", "The new certificate is served, but the database did not take it, so a restart is without it. "+storeAdvice, "detail", err.Error())
		return false
	}
	m.mu.Lock()
	m.unkept = nil
	m.mu.Unlock()
	return true
}

// failed logs why there is no certificate, or no renewed one.
func (m *Manager) failed(leaf *x509.Certificate, next time.Duration, problem, detail string) {
	args := []any{"name", m.name, "next", next.Round(time.Second), "problem", problem}
	if detail != "" {
		args = append(args, "detail", detail)
	}
	if leaf == nil {
		m.log.Warn("no certificate yet", args...)
		return
	}
	m.log.Warn("certificate not renewed", append(args, "until", day(leaf.NotAfter))...)
}

func day(t time.Time) string { return t.UTC().Format(time.DateOnly) }

// renewAt is when a certificate is due for renewal: 30 days before its end,
// or after two thirds of its life if it is shorter than 60 days.
func renewAt(leaf *x509.Certificate) time.Time {
	life := leaf.NotAfter.Sub(leaf.NotBefore)
	if life < 2*renewBefore {
		return leaf.NotBefore.Add(life * 2 / 3)
	}
	return leaf.NotAfter.Add(-renewBefore)
}

// obtain makes one order for the name, answers its check, and serves the
// certificate. Whether the store takes it changes nothing of that: it was
// issued, and Let's Encrypt issues only five of a name in a week (C92).
func (m *Manager) obtain(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, attemptTime)
	defer cancel()
	c, err := m.account(ctx)
	if err != nil {
		return err
	}
	o, err := c.AuthorizeOrder(ctx, acme.DomainIDs(m.name))
	if err != nil {
		return err
	}
	for _, u := range o.AuthzURLs {
		if err := m.check(ctx, c, u); err != nil {
			return err
		}
	}
	if o, err = c.WaitOrder(ctx, o.URI); err != nil {
		return err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: []string{m.name}}, key)
	if err != nil {
		return err
	}
	chain, _, err := c.CreateOrderCert(ctx, o.FinalizeURL, csr, true)
	if err != nil {
		return err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	var kept bytes.Buffer
	_ = pem.Encode(&kept, &pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
	for _, b := range chain {
		_ = pem.Encode(&kept, &pem.Block{Type: "CERTIFICATE", Bytes: b})
	}
	cert, err := m.parse(kept.Bytes())
	if err != nil {
		return fmt.Errorf("autotls: Let's Encrypt's certificate: %w", err)
	}
	m.mu.Lock()
	m.cert, m.unkept = cert, kept.Bytes()
	m.mu.Unlock()
	return nil
}

// parse reads a certificate with its key, and takes it only for the server's
// name.
func (m *Manager) parse(v []byte) (*tls.Certificate, error) {
	cert, err := tls.X509KeyPair(v, v)
	if err != nil {
		return nil, err
	}
	if cert.Leaf == nil {
		if cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0]); err != nil {
			return nil, err
		}
	}
	if err := cert.Leaf.VerifyHostname(m.name); err != nil {
		return nil, err
	}
	return &cert, nil
}

// check answers the check of one authorization with TLS-ALPN-01 and waits
// for Let's Encrypt's verdict. A failed check returns Let's Encrypt's
// reason; an authorization left pending is given back.
func (m *Manager) check(ctx context.Context, c *acme.Client, url string) error {
	z, err := c.GetAuthorization(ctx, url)
	if err != nil {
		return err
	}
	switch z.Status {
	case acme.StatusValid:
		return nil
	case acme.StatusPending:
	default:
		return fmt.Errorf("autotls: Let's Encrypt holds the check of %s as %s", m.name, z.Status)
	}
	var chal *acme.Challenge
	for _, ch := range z.Challenges {
		if ch.Type == "tls-alpn-01" {
			chal = ch
			break
		}
	}
	if chal == nil {
		giveBack(c, url)
		return errNoALPN
	}
	token, err := c.TLSALPN01ChallengeCert(chal.Token, m.name)
	if err != nil {
		giveBack(c, url)
		return err
	}
	m.setToken(&token)
	defer m.setToken(nil)
	if _, err := c.Accept(ctx, chal); err != nil {
		giveBack(c, url)
		return err
	}
	_, err = c.WaitAuthorization(ctx, url)
	var failed *acme.AuthorizationError
	if err != nil && !errors.As(err, &failed) {
		giveBack(c, url)
	}
	return err
}

func (m *Manager) setToken(t *tls.Certificate) {
	m.mu.Lock()
	m.token = t
	m.mu.Unlock()
}

// giveBack deactivates an authorization that was left pending, so that it
// holds nothing at Let's Encrypt.
func giveBack(c *acme.Client, url string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = c.RevokeAuthorization(ctx, url)
}

// account returns a client with the account key, registering it once.
func (m *Manager) account(ctx context.Context) (*acme.Client, error) {
	key, fresh, err := m.accountKey()
	if err != nil {
		return nil, err
	}
	c := &acme.Client{Key: key, DirectoryURL: m.dir, HTTPClient: m.hc, RetryBackoff: backoff}
	if fresh || !m.registered {
		if _, err := c.Register(ctx, &acme.Account{}, m.accept); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
			return nil, err
		}
		m.registered = true
	}
	return c, nil
}

// accept accepts the authority's terms, as getting a certificate needs, and
// says in the log where they are.
func (m *Manager) accept(terms string) bool {
	m.log.Info("accepting the terms of Let's Encrypt", "terms", terms)
	return true
}

// accountKey is the kept account key, or a new one. One that is damaged is of
// no use to anyone, so a new one takes its place. All that can hang on the
// account is a CAA record that names it.
func (m *Manager) accountKey() (key *ecdsa.PrivateKey, fresh bool, _ error) {
	v, err := m.st.ACMEGet(accountName)
	if err == nil {
		if b, _ := pem.Decode(v); b != nil {
			if key, err := x509.ParseECPrivateKey(b.Bytes); err == nil {
				return key, false, nil
			}
		}
		err = store.ErrRefused
	}
	switch {
	case errors.Is(err, store.ErrRefused):
		m.log.Warn("the Let's Encrypt account key does not read: a new one takes its place; a CAA record that names the old account must be changed", "name", m.name)
	case !errors.Is(err, store.ErrNotFound):
		return nil, false, fmt.Errorf("%w: %w", errStore, err)
	}
	if key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		return nil, false, err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, false, err
	}
	if err := m.st.ACMEPut(accountName, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})); err != nil {
		return nil, false, fmt.Errorf("%w: %w", errStore, err)
	}
	return key, true, nil
}

// backoff retries a request a few times, quickly, and never when Let's
// Encrypt answers that a limit is reached: that is waited out between
// attempts, where it is logged, not inside one.
func backoff(n int, _ *http.Request, resp *http.Response) time.Duration {
	if n > 3 || resp == nil || resp.StatusCode == http.StatusTooManyRequests {
		return -1
	}
	return time.Duration(n) * time.Second
}

// pace is what is remembered of the failed attempts, so that neither the
// retries nor restarts reach Let's Encrypt's limits.
type pace struct {
	Count     int         `json:"count"`      // failed attempts in a row
	Last      time.Time   `json:"last"`       // the last failed attempt
	Checks    []time.Time `json:"checks"`     // failed checks of the last hour
	NotBefore time.Time   `json:"not_before"` // a limit Let's Encrypt reported ends
	Problem   string      `json:"problem"`    // why the last attempt failed, in plain words
}

// back puts right what a clock that has gone back since left behind. When the
// last attempt lies after now, all of it was written by that clock, so all of
// it moves back until the attempt is now: what Let's Encrypt asked for is
// waited out from here, and no longer (C93).
func (p *pace) back(now time.Time) {
	ahead := p.Last.Sub(now)
	if ahead <= 0 {
		return
	}
	p.Last = now
	for i := range p.Checks {
		p.Checks[i] = p.Checks[i].Add(-ahead)
	}
	if !p.NotBefore.IsZero() {
		p.NotBefore = p.NotBefore.Add(-ahead)
	}
}

// record adds a failed attempt. Only a failed check counts towards Let's
// Encrypt's limit of failed checks; a reported limit sets when to ask again.
func (p *pace) record(now time.Time, name string, err error) {
	p.Count++
	p.Last = now
	p.Checks = lastHour(p.Checks, now)
	var failed *acme.AuthorizationError
	if errors.As(err, &failed) {
		p.Checks = append(p.Checks, now)
	}
	var limit *acme.Error
	if errors.As(err, &limit) && limit.StatusCode == http.StatusTooManyRequests {
		d := time.Hour
		if limit.Header != nil {
			if r := retryAfter(limit.Header.Get("Retry-After"), now); r > 0 && r <= longestLimit {
				d = r
			}
		}
		p.NotBefore = now.Add(d)
	}
	p.Problem = Explain(name, err)
}

// wait is how long to wait before asking again: the waits after failures in
// a row (not after a start), a limit Let's Encrypt reported, and an hour
// after the oldest of the failed checks that would reach the hourly limit.
func (p pace) wait(now time.Time, waits []time.Duration, start bool) time.Duration {
	var until time.Time
	if p.Count > 0 && !start {
		until = p.Last.Add(waits[min(p.Count, len(waits))-1])
	}
	if p.NotBefore.After(until) && p.NotBefore.Sub(p.Last) <= longestLimit {
		until = p.NotBefore
	}
	if c := lastHour(p.Checks, now); len(c) >= hourlyFailures {
		if t := c[len(c)-hourlyFailures].Add(time.Hour); t.After(until) {
			until = t
		}
	}
	return max(until.Sub(now), 0)
}

func lastHour(ts []time.Time, now time.Time) []time.Time {
	var out []time.Time
	for _, t := range ts {
		if t.After(now.Add(-time.Hour)) && !t.After(now) {
			out = append(out, t)
		}
	}
	return out
}

// retryAfter reads a Retry-After header: seconds, or a date.
func retryAfter(v string, now time.Time) time.Duration {
	if s, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
		return time.Duration(s) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return t.Sub(now)
	}
	return 0
}

// storeAdvice is what helps when the database takes no writes.
const storeAdvice = "Check that the disk with Mohur's data has free space: df -h /var/lib/mohur."

// Explain says in plain words what stopped the certificate.
func Explain(name string, err error) string {
	s := err.Error()
	problem := func(t string) bool {
		return strings.Contains(s, "urn:ietf:params:acme:error:"+t+" ") || strings.Contains(s, "urn:ietf:params:acme:error:"+t+":")
	}
	var ue *url.Error
	var date x509.CertificateInvalidError
	switch {
	case errors.Is(err, errStore):
		return "Mohur could not keep the key of its Let's Encrypt account in its database, so Let's Encrypt was not asked. " + storeAdvice
	case errors.As(err, &date) && date.Reason == x509.Expired:
		return "This server's clock is wrong: at the time it shows, Let's Encrypt's own certificate is not valid. Set it right; timedatectl shows it."
	case problem("rateLimited") && strings.Contains(s, "unpause"):
		return "Let's Encrypt has paused certificates for " + name + " after many failed checks. Open the unpause address, which sudo journalctl -u mohurd shows, " +
			"fix the cause, then run sudo systemctl restart mohurd."
	case problem("rateLimited"):
		return "Let's Encrypt's limit for " + name + " is reached for now."
	case problem("caa"):
		// CAA applies from the closest name up that has one, so the record
		// in the way is often the parent domain's, and it may name Let's
		// Encrypt yet allow only another account or validation method.
		return "A CAA record of " + name + ", or of a domain above it, does not let Mohur get a certificate from Let's Encrypt. " +
			"Mohur needs letsencrypt.org with no accounturi, and tls-alpn-01 if validationmethods is set. " +
			"A CAA record on " + name + " itself overrides those above it, for example: 0 issue \"letsencrypt.org; validationmethods=tls-alpn-01\"."
	case problem("dns"):
		return name + " does not point at an address. Add an A record for it, with this server's public address, at your DNS provider."
	case problem("connection"):
		return "Let's Encrypt could not connect to " + name + " on port 443. Check that the name points at this server, and open TCP port 443 " +
			"to the internet in every firewall in front of it: the hosting provider's, such as a Hetzner Cloud Firewall or an AWS security group, " +
			"and the server's own, such as nftables, ufw or firewalld."
	case problem("unauthorized"), problem("tls"), problem("incorrectResponse"):
		return "Something other than this Mohur answered for " + name + " on port 443: another server, or a proxy in front of this one."
	case problem("rejectedIdentifier"):
		return "Let's Encrypt does not issue certificates for " + name + "."
	case errors.Is(err, context.DeadlineExceeded):
		return "Let's Encrypt did not finish with " + name + " in time."
	case errors.Is(err, errUnreachable), errors.As(err, &ue), strings.Contains(s, errUnreachable.Error()), strings.Contains(s, "dial tcp"):
		return "This server could not reach Let's Encrypt. It needs to reach acme-v02.api.letsencrypt.org on port 443."
	default:
		return "Let's Encrypt did not issue a certificate for " + name + "."
	}
}

// publicDialer connects only to public addresses on port 443, whatever a name
// resolves to, so Let's Encrypt's name cannot be pointed at this server's own
// network. It tries each public address in turn.
type publicDialer struct {
	lookup func(ctx context.Context, host string) ([]net.IPAddr, error)
	dial   func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (d publicDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port != "443" {
		return nil, errUnreachable
	}
	ips, err := d.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	last := errUnreachable
	for _, ip := range ips {
		if !discover.Public(ip.IP) {
			continue
		}
		conn, err := d.dial(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		if last = err; ctx.Err() != nil {
			break
		}
	}
	return nil, last
}

func publicClient() *http.Client {
	d := publicDialer{lookup: net.DefaultResolver.LookupIPAddr, dial: (&net.Dialer{Timeout: 10 * time.Second}).DialContext}
	return &http.Client{
		Timeout:       time.Minute,
		CheckRedirect: noRedirect,
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         d.DialContext,
			TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout: 10 * time.Second,
			IdleConnTimeout:     30 * time.Second,
		},
	}
}

// noRedirect refuses redirects: Let's Encrypt's API answers where it is asked.
func noRedirect(*http.Request, []*http.Request) error { return errUnreachable }
