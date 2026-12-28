// Package discover finds and verifies another Mohur organization from its
// domain alone. It trusts an organization only when three independent things
// name the same key: the domain's _mohur TXT record, a TLS certificate for a
// server under that domain, and the organization document that key signed.
package discover

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
)

// Errors a person can act on. Every other failure is ErrUnreachable.
var (
	ErrNoRecord    = errors.New("the domain has no Mohur DNS record")
	ErrRecords     = errors.New("the domain has more than one Mohur DNS record")
	ErrBadRecord   = errors.New("the domain's Mohur DNS record cannot be read")
	ErrLookup      = errors.New("DNS did not answer")
	ErrUnreachable = errors.New("the organization's server could not be reached securely")
	// ErrNotMohur is a server that answered, over a connection that checks
	// out, with something else than an organization's document.
	ErrNotMohur = errors.New("the organization's server did not answer as Mohur does")
	ErrMismatch = errors.New("the server's signed details do not match the domain's DNS record")
	// ErrNotPublic is a stranger's server that is not at a public address
	// on port 443, where a stranger's lookup never goes (Stranger).
	ErrNotPublic = errors.New("the organization's server is not at a public address on port 443")
	// ErrBusy is a stranger's lookup while as many as may run are running,
	// or as many as may start in a minute have.
	ErrBusy = errors.New("too many lookups for strangers now")
)

// Config says how to reach other organizations.
type Config struct {
	// Resolver is a DNS server address (host:port) to use instead of the
	// system's; empty uses the system resolver.
	Resolver string
	// ExtraRoots adds certificate authorities to the system's, for private CAs.
	ExtraRoots []*x509.Certificate
	// AllowPrivate permits partner servers on private and loopback addresses.
	// Without it, discovery refuses them, so a stranger's DNS record cannot
	// make this server open connections inside its own network. A lookup a
	// stranger starts never goes there, whatever it says (Stranger).
	AllowPrivate bool
	// LabStrangers lets a lookup a stranger starts go wherever a partner's
	// may. Only tests and mohur-lab set it, whose servers all listen on
	// loopback, each at a port of its own; mohurd has no option for it.
	LabStrangers bool
}

// strangerLookups is how many lookups strangers may have running at once,
// and strangerRate how many they may start in a minute, all together.
const (
	strangerLookups = 4
	strangerRate    = 60
)

// Verifier performs discovery and makes the HTTP client used for federation.
type Verifier struct {
	resolver *net.Resolver
	client   *http.Client
	// strangers is the client for lookups strangers start: it reaches only
	// public addresses on port 443, and keeps no connection.
	strangers    *http.Client
	labStrangers bool
	// lookups holds a place for each stranger's lookup running; started
	// counts those begun since window, at most rate.
	lookups chan struct{}
	mu      sync.Mutex
	window  time.Time
	started int
	rate    int
	now     func() time.Time
}

// New builds a Verifier.
func New(cfg Config) (*Verifier, error) {
	resolver := net.DefaultResolver
	if cfg.Resolver != "" {
		addr := cfg.Resolver
		resolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		}}
	}
	roots, err := x509.SystemCertPool()
	if err != nil || roots == nil {
		roots = x509.NewCertPool()
	}
	for _, c := range cfg.ExtraRoots {
		roots.AddCert(c)
	}
	partner := func(_, address string, _ syscall.RawConn) error {
		ip, _, err := dialed(address)
		if err != nil {
			return err
		}
		if !cfg.AllowPrivate && !public(ip) {
			return fmt.Errorf("refusing private address %s", ip)
		}
		return nil
	}
	stranger := strangerAddress
	if cfg.LabStrangers {
		stranger = partner
	}
	newClient := func(control func(string, string, syscall.RawConn) error, keepAlive bool) *http.Client {
		dialer := &net.Dialer{Timeout: 10 * time.Second, Resolver: resolver, Control: control}
		transport := &http.Transport{
			DialContext:           dialer.DialContext,
			TLSClientConfig:       &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			// A file asks its partner first (Expect); one that says nothing for
			// this long is sent it all the same.
			ExpectContinueTimeout: 5 * time.Second,
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       90 * time.Second,
			ForceAttemptHTTP2:     true,
			DisableKeepAlives:     !keepAlive,
		}
		return &http.Client{Transport: transport, Timeout: 10 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}
	}
	return &Verifier{resolver: resolver, client: newClient(partner, true), strangers: newClient(stranger, false), labStrangers: cfg.LabStrangers,
		lookups: make(chan struct{}, strangerLookups), rate: strangerRate, now: time.Now}, nil
}

// dialed reads the address a dialer is about to connect to.
func dialed(address string) (net.IP, string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, "", err
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return nil, "", fmt.Errorf("refusing unresolved address")
	}
	return ip, port, nil
}

// strangerAddress lets a stranger's lookup connect only to a public address
// on port 443: its record cannot make this server open a connection inside
// its network, or to another port anywhere (S10, S54).
func strangerAddress(_, address string, _ syscall.RawConn) error {
	ip, port, err := dialed(address)
	if err != nil {
		return err
	}
	if port != "443" || !public(ip) {
		return ErrNotPublic
	}
	return nil
}

// ParseRoots reads PEM certificates for Config.ExtraRoots.
func ParseRoots(pemBytes []byte) ([]*x509.Certificate, error) {
	var certs []*x509.Certificate
	for {
		var block *pem.Block
		block, pemBytes = pem.Decode(pemBytes)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		certs = append(certs, c)
	}
	if len(certs) == 0 {
		return nil, errors.New("no certificates found")
	}
	return certs, nil
}

// Public reports whether ip is an ordinary internet address: not loopback,
// private, link-local, multicast, shared, reserved, for documentation or
// benchmarks, or an IPv6 address that carries or leads to an IPv4 one.
func Public(ip net.IP) bool { return public(ip) }

// globalIPv6 is where every ordinary IPv6 address is. Outside it are, among
// others, NAT64 (64:ff9b::/96), which a gateway turns into any IPv4
// address, unique local and link-local addresses, and IPv4-compatible ones.
var globalIPv6 = netip.MustParsePrefix("2000::/3")

// notPublic are the ranges no ordinary server is in that the net package
// does not name: shared (carrier-grade NAT), reserved, documentation and
// benchmarking addresses, IETF protocol assignments such as Teredo, and the
// IPv6 ranges that carry an IPv4 address to a relay, as 6to4 does (S10).
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func public(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	a = a.Unmap()
	if a.Is6() && !globalIPv6.Contains(a) {
		return false
	}
	if a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsUnspecified() || a.IsMulticast() || a.IsInterfaceLocalMulticast() {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// Client is the HTTP client for talking to partner servers.
func (v *Verifier) Client() *http.Client { return v.client }

// TXT reads and parses the domain's _mohur record.
func (v *Verifier) TXT(ctx context.Context, domain string) (proto.TXT, error) {
	return v.TXTAt(ctx, "_mohur."+domain, domain)
}

// TXTAt reads and parses a _mohur record for domain kept under another
// name, such as one a DNS provider put the domain on twice. Each way it can
// fail has its own error, as each asks something else of the domain's admin
// (C60).
func (v *Verifier) TXTAt(ctx context.Context, name, domain string) (proto.TXT, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// The name ends in a dot, so it is looked up only as written. Without
	// it, a resolver with search domains, as most Linux servers have, tries
	// the name with each one added once this lookup fails, and the answer
	// for that other name, or its "no such name", would be taken as this
	// domain's.
	if !strings.HasSuffix(name, ".") {
		name += "."
	}
	records, err := v.resolver.LookupTXT(ctx, name)
	if err != nil {
		// Only DNS saying the name, or a TXT record under it, does not
		// exist is no record. A failure, a timeout or a refusal says
		// nothing of the record.
		var de *net.DNSError
		if errors.As(err, &de) && de.IsNotFound {
			return proto.TXT{}, ErrNoRecord
		}
		return proto.TXT{}, ErrLookup
	}
	switch found := proto.MohurRecords(records); {
	case len(found) > 1:
		return proto.TXT{}, ErrRecords
	case len(found) == 0:
		// A value with v=mohur1 inside but not at its start is the record
		// pasted with something around it, such as quotes.
		for _, r := range records {
			if strings.Contains(r, "v=mohur1") {
				return proto.TXT{}, ErrBadRecord
			}
		}
		return proto.TXT{}, ErrNoRecord
	}
	t, err := proto.ParseTXT(records, domain)
	if err != nil {
		return proto.TXT{}, ErrBadRecord
	}
	return t, nil
}

// maxDocument is the most of an organization's document that is read.
const maxDocument = 16 << 10

// Document fetches a server's signed organization document over verified TLS.
func (v *Verifier) Document(ctx context.Context, server string) (proto.OrgDoc, error) {
	return v.document(ctx, v.client, server)
}

func (v *Verifier) document(ctx context.Context, client *http.Client, server string) (proto.OrgDoc, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+server+"/.well-known/mohur", nil)
	if err != nil {
		return proto.OrgDoc{}, ErrUnreachable
	}
	resp, err := client.Do(req)
	if errors.Is(err, ErrNotPublic) {
		return proto.OrgDoc{}, ErrNotPublic
	}
	if err != nil {
		return proto.OrgDoc{}, ErrUnreachable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return proto.OrgDoc{}, ErrNotMohur
	}
	// An answer that is cut off or does not end in time is no answer; one
	// that came, or is longer than any document, is what the server says.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDocument))
	if err != nil {
		return proto.OrgDoc{}, ErrUnreachable
	}
	var d proto.OrgDoc
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return proto.OrgDoc{}, ErrNotMohur
	}
	return d, nil
}

// Lookup verifies an organization from its domain and returns its document.
func (v *Verifier) Lookup(ctx context.Context, domain string) (proto.OrgDoc, error) {
	t, err := v.TXT(ctx, domain)
	if err != nil {
		return proto.OrgDoc{}, err
	}
	return v.Verify(ctx, domain, t)
}

// Stranger looks up an organization for a request that comes before its
// signature can be checked, as a request to connect does: anyone can start
// one. Its server is reached only at a public address on port 443, whatever
// AllowPrivate says, so a stranger's record cannot make this server open a
// connection inside its network, or to another port anywhere (S10, S54).
// Only strangerLookups run at once and strangerRate start in a minute, all
// together; past that it is ErrBusy.
func (v *Verifier) Stranger(ctx context.Context, domain string) (proto.OrgDoc, error) {
	select {
	case v.lookups <- struct{}{}:
		defer func() { <-v.lookups }()
	default:
		return proto.OrgDoc{}, ErrBusy
	}
	if !v.start() {
		return proto.OrgDoc{}, ErrBusy
	}
	t, err := v.TXT(ctx, domain)
	if err != nil {
		return proto.OrgDoc{}, err
	}
	// A record naming another port is refused before anything is dialled.
	if _, port, err := net.SplitHostPort(t.Server); err == nil && port != "443" && !v.labStrangers {
		return proto.OrgDoc{}, ErrNotPublic
	}
	return v.verify(ctx, v.strangers, domain, t)
}

// start counts a stranger's lookup, and reports whether it may begin.
func (v *Verifier) start() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if now := v.now(); now.Sub(v.window) >= time.Minute {
		v.window, v.started = now, 0
	}
	if v.started >= v.rate {
		return false
	}
	v.started++
	return true
}

// Verify checks an organization against the record already read for its
// domain: its server's signed document must name the same key.
func (v *Verifier) Verify(ctx context.Context, domain string, t proto.TXT) (proto.OrgDoc, error) {
	return v.verify(ctx, v.client, domain, t)
}

func (v *Verifier) verify(ctx context.Context, client *http.Client, domain string, t proto.TXT) (proto.OrgDoc, error) {
	d, err := v.document(ctx, client, t.Server)
	if err != nil {
		return proto.OrgDoc{}, err
	}
	key, err := d.Check()
	if err != nil || d.Domain != domain || d.Server != t.Server || !key.Equal(t.Key) {
		return proto.OrgDoc{}, ErrMismatch
	}
	return d, nil
}
