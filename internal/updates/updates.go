// Package updates says whether a newer signed release of Mohur exists, when an
// admin asks or once a day if they turned that on, and installs one only when
// the server's operator runs `mohurd upgrade`.
//
// # What a check does, and nothing else
//
// It asks GitHub for two public files of the latest release, SHA256SUMS and
// SHA256SUMS.sig, and checks the signature with denyfirst's release key,
// which is compiled into this binary (the key in .allowed_signers; a test
// holds the two equal). Only once the list verifies does it read the version
// from the file names on it, and it believes the list only when that version
// is one signed for that purpose (Namespace). The request carries no cookie, no
// version and nothing about this server or its people. GitHub sees the
// server's address and that it asked, which is why the daily check is off
// until an admin turns it on, and why the page says so.
//
// A check never downloads a release and never changes anything. Upgrading is
// a command the operator runs as root; it checks the same signature and the
// file's hash before anything is replaced.
package updates

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/denyfirst/mohur/internal/discover"
	"github.com/denyfirst/mohur/internal/release"
	"github.com/denyfirst/mohur/internal/sshsig"
)

// ReleaseKey is denyfirst's release signing key, the base64 field of the
// releases@denyfirst.dev line in .allowed_signers. Compiled in rather than
// fetched: a key fetched beside the files it vouches for vouches for nothing.
const ReleaseKey = "AAAAC3NzaC1lZDI1NTE5AAAAIDD7Ie9zRf76RynH052/Abkv5k2nzosQd2DihyQMixVR"

// ReleaseNamespace is what Mohur's releases are signed for after LastShared.
// Until then every denyfirst product signed its list for "file", with the same
// key, so a good signature said only that denyfirst signed some list; this
// says that the list is Mohur's.
const ReleaseNamespace = "mohur-release@denyfirst.dev"

// LastShared is the last release that is signed for "file". Every server up to
// v0.2.0 takes nothing else, so this one still had to be, and it is the first
// to read what comes after. release.ps1 signs no number up to it any more (a
// test holds the versions equal).
const LastShared = "v0.3.0"

// Namespace is what release v is signed for. What is no release name gets the
// stricter of the two.
func Namespace(v string) string {
	if release.Is(v) && !Newer(LastShared, v) {
		return "file"
	}
	return ReleaseNamespace
}

// Releases is where Mohur's releases are published.
const Releases = "https://github.com/denyfirst/mohur/releases/"

const (
	maxSums     = 16 << 10
	maxBinary   = 64 << 20
	timeout     = 30 * time.Second // for a list and its signature
	fileTimeout = 5 * time.Minute  // for a program
	nameTimeout = 12 * time.Second // for one name: a list needs two of them
	maxRedirect = 5
	userAgent   = "mohurd"
)

// allowedHosts are the only hosts a request may be redirected to.
var allowedHosts = map[string]bool{
	"github.com":                           true,
	"objects.githubusercontent.com":        true,
	"release-assets.githubusercontent.com": true,
}

// What a check can fail with. The page shows the message as written here;
// nothing a server sent is repeated.
var (
	ErrUnreachable = errors.New("GitHub could not be reached")
	ErrNotVerified = errors.New("the release list GitHub served does not verify with denyfirst's release key: do not update")
	ErrUnreadable  = errors.New("the release list could not be read")
)

// noName is ErrUnreachable when the reason is not GitHub but what this server
// asks for names, which its operator can look at. The host is one of
// allowedHosts.
type noName struct {
	host string
	late bool
}

func (e *noName) Error() string {
	did := "gave no public address for "
	if e.late {
		did = "did not answer in time when asked for "
	}
	return ErrUnreachable.Error() + ": this server's name server " + did + e.host
}

func (e *noName) Unwrap() error { return ErrUnreachable }

// artifact is a release file whose name carries the version, matched whole.
var artifact = regexp.MustCompile(`^mohurd_(v\d{1,4}\.\d{1,4}\.\d{1,4})_linux_(amd64|arm64)$`)

// sumLine is one line of SHA256SUMS as sha256sum writes it.
var sumLine = regexp.MustCompile(`^([0-9a-f]{64}) [ *]([A-Za-z0-9._-]{1,128})$`)

// Release is a release list whose signature verified.
type Release struct {
	Version string
	sums    map[string][32]byte
}

// Hash returns the SHA-256 the signed list gives for a file.
func (r Release) Hash(name string) ([32]byte, bool) {
	h, ok := r.sums[name]
	return h, ok
}

// BinaryName is the release file of mohurd for a processor.
func BinaryName(v, arch string) string { return "mohurd_" + v + "_linux_" + arch }

// Checker fetches and verifies release lists.
type Checker struct {
	// Client is used for every request. Nil builds one that reaches only
	// public addresses on port 443, follows GitHub's redirects alone and
	// trusts Roots.
	Client *http.Client

	// Roots judges GitHub's certificate. Nil means the system store.
	Roots *x509.CertPool

	// Base replaces Releases; tests point it elsewhere.
	Base string

	// Key replaces ReleaseKey; tests sign with their own.
	Key string

	once   sync.Once
	client *http.Client
}

func (c *Checker) base() string {
	if c.Base != "" {
		return c.Base
	}
	return Releases
}

func (c *Checker) http() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	c.once.Do(func() { c.client = newClient(c.Roots) })
	return c.client
}

// Latest returns the latest release's verified list.
func (c *Checker) Latest(ctx context.Context) (Release, error) {
	return c.list(ctx, c.base()+"latest/download/")
}

// File downloads one file of release v and returns it only if its SHA-256 is
// the one the verified list gives.
func (c *Checker) File(ctx context.Context, r Release, name string) ([]byte, error) {
	want, ok := r.Hash(name)
	if !ok {
		return nil, ErrUnreadable
	}
	ctx, cancel := context.WithTimeout(ctx, fileTimeout)
	defer cancel()
	data, err := fetch(ctx, c.http(), c.base()+"download/"+r.Version+"/"+name, maxBinary)
	if err != nil {
		return nil, err
	}
	if sha256Sum(data) != want {
		return nil, ErrNotVerified
	}
	return data, nil
}

// keyText is the key that lists have to be signed with.
func (c *Checker) keyText() string {
	if c.Key != "" {
		return c.Key
	}
	return ReleaseKey
}

func (c *Checker) list(ctx context.Context, base string) (Release, error) {
	key, err := sshsig.ParseKey(c.keyText())
	if err != nil {
		return Release{}, ErrUnreadable
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	sums, err := fetch(ctx, c.http(), base+"SHA256SUMS", maxSums)
	if err != nil {
		return Release{}, err
	}
	sig, err := fetch(ctx, c.http(), base+"SHA256SUMS.sig", sshsig.MaxArmored)
	if err != nil {
		return Release{}, err
	}
	return verified(key, sums, sig)
}

// verified reads a list that key signed for one of the two purposes, and then
// only when it names a release that is signed for that one: a list signed for
// "file" that names a release after LastShared is refused, so from then on
// nothing but Mohur's own purpose makes a list a newer Mohur.
func verified(key sshsig.Key, sums, sig []byte) (Release, error) {
	for _, namespace := range []string{ReleaseNamespace, "file"} {
		if sshsig.Verify(key, namespace, sums, sig) != nil {
			continue
		}
		r, err := ReadList(sums)
		if err != nil {
			return Release{}, err
		}
		if Namespace(r.Version) != namespace {
			return Release{}, ErrNotVerified
		}
		return r, nil
	}
	return Release{}, ErrNotVerified
}

// ReadList reads a verified SHA256SUMS. Every Mohur file on it must name the
// same version, or the list is not read at all.
func ReadList(sums []byte) (Release, error) {
	r := Release{sums: map[string][32]byte{}}
	for _, line := range strings.Split(strings.TrimRight(string(sums), "\n"), "\n") {
		m := sumLine.FindStringSubmatch(strings.TrimSuffix(line, "\r"))
		if m == nil {
			return Release{}, ErrUnreadable
		}
		var h [32]byte
		if _, err := hex.Decode(h[:], []byte(m[1])); err != nil {
			return Release{}, ErrUnreadable
		}
		if _, dup := r.sums[m[2]]; dup {
			return Release{}, ErrUnreadable
		}
		r.sums[m[2]] = h
		a := artifact.FindStringSubmatch(m[2])
		if a == nil {
			continue
		}
		if r.Version != "" && a[1] != r.Version {
			return Release{}, ErrUnreadable
		}
		r.Version = a[1]
	}
	if !release.Is(r.Version) {
		return Release{}, ErrUnreadable
	}
	return r, nil
}

// publicDialer connects only to public addresses on port 443, whatever a
// name resolves to, so a check cannot be pointed at this server's own network.
type publicDialer struct {
	lookup func(ctx context.Context, host string) ([]net.IPAddr, error)
	dial   func(ctx context.Context, network, addr string) (net.Conn, error)
	// wait is how long a name may take; zero is nameTimeout. It is shorter
	// than what the caller has, so that a name that gets no answer is called
	// that.
	wait time.Duration
}

func (d publicDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port != "443" {
		return nil, ErrUnreachable
	}
	ips, err := d.addresses(ctx, host)
	if err != nil {
		var de *net.DNSError
		return nil, &noName{host: host, late: errors.As(err, &de) && de.IsTimeout}
	}
	for _, ip := range ips {
		if discover.Public(ip.IP) {
			return d.dial(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		}
	}
	return nil, &noName{host: host}
}

// addresses asks for host as the whole name it is. Without the dot at its end
// a name that got no answer is asked for once more below the domain this
// server is in, which takes as long again and is no name of GitHub's.
func (d publicDialer) addresses(ctx context.Context, host string) ([]net.IPAddr, error) {
	wait := d.wait
	if wait <= 0 {
		wait = nameTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	if net.ParseIP(host) == nil {
		host = strings.TrimSuffix(host, ".") + "."
	}
	return d.lookup(ctx, host)
}

func newClient(roots *x509.CertPool) *http.Client {
	return clientOver(publicDialer{lookup: net.DefaultResolver.LookupIPAddr, dial: (&net.Dialer{Timeout: 10 * time.Second}).DialContext}, roots)
}

func clientOver(d publicDialer, roots *x509.CertPool) *http.Client {
	return &http.Client{
		Timeout:       10 * time.Minute,
		CheckRedirect: checkRedirect,
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         d.DialContext,
			TLSClientConfig:     &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout: 10 * time.Second,
			MaxIdleConnsPerHost: 1,
			// Kept while a list is fetched, so that its signature needs no
			// name looked up again, which a slow name server makes too long.
			IdleConnTimeout: timeout,
		},
	}
}

// checkRedirect follows GitHub's redirects and nothing else: HTTPS, to a host
// on the list, a few times at most.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirect || !allowedURL(req.URL) {
		return ErrUnreachable
	}
	return nil
}

func allowedURL(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && allowedHosts[strings.ToLower(u.Hostname())] &&
		(u.Port() == "" || u.Port() == "443")
}

// fetch reads one file, refusing anything over limit rather than cutting it.
func fetch(ctx context.Context, client *http.Client, raw string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, ErrUnreadable
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		var name *noName
		if errors.As(err, &name) {
			return nil, name
		}
		return nil, ErrUnreachable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, ErrUnreachable
	}
	var buf bytes.Buffer
	// A connection that is given up at its end can close as one that said all
	// it had. What was read then may be half a file, which is no bad one.
	if _, err := io.Copy(&buf, io.LimitReader(resp.Body, limit+1)); err != nil || ctx.Err() != nil {
		return nil, ErrUnreachable
	}
	if int64(buf.Len()) > limit {
		return nil, ErrUnreadable
	}
	return buf.Bytes(), nil
}

// IsRelease reports whether v is a release name, not a development build.
func IsRelease(v string) bool { return release.Is(v) }

// Newer reports whether latest is a later release than running. A running
// version that is not a release name is never behind: the page then shows
// the latest and claims nothing.
func Newer(running, latest string) bool { return release.Newer(running, latest) }

// Settings keeps whether to check daily, and the newest release that a
// verified list named so far. That one is kept with the key that verified the
// list and given back only for the same key: once a server carries another, the
// old one may be in a stranger's hands, and what it vouched for counts for
// nothing. A release that a stranger made up would otherwise be announced for
// ever, and ours called older than it.
type Settings interface {
	UpdatesDaily() bool
	SetUpdatesDaily(on bool) error
	NewestRelease(key string) string
	SetNewestRelease(key, v string) error
}

// State is what the admin page is told.
type State struct {
	Running string `json:"running"`
	// Latest is the newest release known here. It never goes down: a
	// signature says who made a release, not that it is the newest, so an old
	// list verifies as well as the newest does (S26).
	Latest string `json:"latest,omitempty"`
	Newer  bool   `json:"newer"`
	// Older is the release GitHub named as its latest in the last check that
	// verified, when it is older than one that is known here.
	Older     string `json:"older,omitempty"`
	CheckedAt int64  `json:"checkedAt,omitempty"`
	Daily     bool   `json:"daily"`
	Error     string `json:"error,omitempty"`
	// Tampered says the last list GitHub served did not verify. The page says
	// it as a warning, never as an update.
	Tampered bool `json:"tampered,omitempty"`
}

// Service holds what was last found, runs the daily check when it is on, and
// spaces checks apart however often somebody presses Check now.
type Service struct {
	Checker  *Checker
	Settings Settings
	Running  string

	// MinInterval is the least time between two checks; zero means a minute.
	MinInterval time.Duration
	// FirstWait and Interval replace the random wait before the first daily
	// check (one to ten minutes) and between checks (23 to 25 hours); tests
	// shorten them.
	FirstWait, Interval func() time.Duration
	// Now replaces the clock in tests.
	Now func() time.Time

	mu       sync.Mutex
	checking sync.Mutex
	state    State  // CheckedAt, Error and Tampered of the last check
	named    string // the release GitHub named as its latest in the last check that verified
	newest   string // the newest named so far; Settings keeps it over a restart
	wake     chan struct{}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) wakeChan() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wake == nil {
		s.wake = make(chan struct{}, 1)
	}
	return s.wake
}

// State returns what was last found.
func (s *Service) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.state
	out.Running = s.Running
	out.Daily = s.Settings.UpdatesDaily()
	out.Latest = s.known()
	if out.Latest != "" && Newer(out.Latest, s.Running) {
		out.Latest = s.Running
	}
	out.Newer = Newer(s.Running, out.Latest)
	if Newer(s.named, out.Latest) {
		out.Older = s.named
	}
	return out
}

// known is the newest release that a verified list named, now or before a
// restart, or "". It needs s.mu.
func (s *Service) known() string {
	kept := s.Settings.NewestRelease(s.Checker.keyText())
	if !IsRelease(kept) || Newer(kept, s.newest) {
		return s.newest
	}
	return kept
}

// CheckNow checks, unless a check finished less than MinInterval ago, in
// which case it returns what that one found. Two at once wait for one. A
// check that lies after now was made before the clock went back, so it does
// not count (C96).
func (s *Service) CheckNow(ctx context.Context) State {
	s.checking.Lock()
	defer s.checking.Unlock()
	min := s.MinInterval
	if min <= 0 {
		min = time.Minute
	}
	s.mu.Lock()
	ago := s.now().Sub(time.Unix(s.state.CheckedAt, 0))
	recent := s.state.CheckedAt != 0 && ago >= 0 && ago < min
	s.mu.Unlock()
	if !recent {
		r, err := s.Checker.Latest(ctx)
		s.mu.Lock()
		s.state.CheckedAt = s.now().Unix()
		if err != nil {
			// A list that does not verify says nothing about the latest
			// release, so what an earlier, verified check found is kept.
			s.state.Error = err.Error()
			s.state.Tampered = errors.Is(err, ErrNotVerified)
		} else {
			s.state.Error, s.state.Tampered, s.named = "", false, r.Version
			if known := s.known(); known == "" || Newer(known, r.Version) {
				// Kept in memory whether or not the store takes it.
				s.newest = r.Version
				_ = s.Settings.SetNewestRelease(s.Checker.keyText(), r.Version)
			}
		}
		s.mu.Unlock()
	}
	return s.State()
}

// SetDaily turns the daily check on or off and keeps the choice.
func (s *Service) SetDaily(on bool) error {
	if err := s.Settings.SetUpdatesDaily(on); err != nil {
		return err
	}
	select {
	case s.wakeChan() <- struct{}{}:
	default:
	}
	return nil
}

// Run checks about once a day while the daily check is on, until ctx ends,
// at a time no two servers share.
func (s *Service) Run(ctx context.Context) {
	first := s.FirstWait
	if first == nil {
		first = func() time.Duration { return between(time.Minute, 10*time.Minute) }
	}
	interval := s.Interval
	if interval == nil {
		interval = func() time.Duration { return 23*time.Hour + between(0, 2*time.Hour) }
	}
	wake := s.wakeChan()
	next := s.now().Add(first())
	for {
		var t *time.Timer
		var due <-chan time.Time
		if s.Settings.UpdatesDaily() {
			t = time.NewTimer(time.Until(next))
			due = t.C
		}
		select {
		case <-ctx.Done():
			if t != nil {
				t.Stop()
			}
			return
		case <-wake:
			if t != nil {
				t.Stop()
			}
			next = s.now().Add(first())
		case <-due:
			if s.Settings.UpdatesDaily() {
				s.CheckNow(ctx)
			}
			next = s.now().Add(interval())
		}
	}
}

// between is a random duration in [lo, hi), from crypto/rand.
func between(lo, hi time.Duration) time.Duration {
	span := hi - lo
	if span <= 0 {
		return lo
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(span)))
	if err != nil {
		return lo + span/2
	}
	return lo + time.Duration(n.Int64())
}
