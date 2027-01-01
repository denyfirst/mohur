package updates

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/sshsig/sshsigtest"
)

// host is a stand-in for GitHub's release downloads.
type host struct {
	srv   *httptest.Server
	mu    sync.Mutex
	files map[string][]byte
	hits  map[string]int
}

func newHost(t *testing.T) *host {
	h := &host{files: map[string][]byte{}, hits: map[string]int{}}
	h.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.hits[r.URL.Path]++
		body, ok := h.files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *host) hit(path string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hits[path]
}

func (h *host) set(path string, body []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.files[path] = body
}

func sumsFor(files map[string][]byte) []byte {
	var names []string
	for n := range files {
		names = append(names, n)
	}
	slices.Sort(names)
	var b strings.Builder
	for _, n := range names {
		h := sha256.Sum256(files[n])
		fmt.Fprintf(&b, "%s  %s\n", hex.EncodeToString(h[:]), n)
	}
	return []byte(b.String())
}

// publish puts a release on the host as the latest: its files, and their
// list signed by priv.
func (h *host) publish(priv ed25519.PrivateKey, version string, files map[string][]byte) []byte {
	sums := sumsFor(files)
	for n, body := range files {
		h.set("/download/"+version+"/"+n, body)
	}
	h.set("/latest/download/SHA256SUMS", sums)
	h.set("/latest/download/SHA256SUMS.sig", sshsigtest.Sign(priv, Namespace(version), sums))
	return sums
}

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func (h *host) checker(pub ed25519.PublicKey) *Checker {
	return &Checker{Client: h.srv.Client(), Base: h.srv.URL + "/", Key: sshsigtest.KeyText(pub)}
}

func TestALatestReleaseIsReadOnlyWhenItsListVerifies(t *testing.T) {
	h := newHost(t)
	pub, priv := newKey(t)
	c := h.checker(pub)
	ctx := context.Background()
	sums := h.publish(priv, "v0.2.0", map[string][]byte{
		"mohurd_v0.2.0_linux_amd64": []byte("amd64 build"), "mohurd_v0.2.0_linux_arm64": []byte("arm64 build"), "install.sh": []byte("#!/bin/sh\n"),
	})
	r, err := c.Latest(ctx)
	if err != nil || r.Version != "v0.2.0" {
		t.Fatalf("latest: %q, %v", r.Version, err)
	}
	if _, ok := r.Hash("mohurd_v0.2.0_linux_arm64"); !ok {
		t.Fatal("the arm64 build is missing from the list")
	}

	_, otherPriv := newKey(t)
	refused := []struct {
		name string
		sums []byte
		sig  []byte
		want error
	}{
		{"a list changed after signing", bytes.Replace(sums, []byte("  mohurd_v0.2.0_linux_amd64"), []byte("  mohurd_v0.2.0_linux_amd64\n"+strings.Repeat("0", 64)+"  mohurd_v0.2.0_linux_amd65"), 1), sshsigtest.Sign(priv, "file", sums), ErrNotVerified},
		{"a list signed by another key", sums, sshsigtest.Sign(otherPriv, "file", sums), ErrNotVerified},
		{"a signature for another namespace", sums, sshsigtest.Sign(priv, "git", sums), ErrNotVerified},
		{"no signature", sums, nil, ErrUnreachable},
		{"two versions in one list", sumsFor(map[string][]byte{"mohurd_v0.2.0_linux_amd64": {1}, "mohurd_v0.3.0_linux_arm64": {2}}), nil, ErrUnreadable},
		{"a release candidate", sumsFor(map[string][]byte{"mohurd_v0.2.1-rc1_linux_amd64": {1}, "install.sh": {1}}), nil, ErrUnreadable},
		{"no mohurd build", sumsFor(map[string][]byte{"install.sh": {1}}), nil, ErrUnreadable},
		{"a version name too long", sumsFor(map[string][]byte{"mohurd_v12345.0.0_linux_amd64": {1}}), nil, ErrUnreadable},
		{"a malformed line", []byte("abc  mohurd_v0.2.0_linux_amd64\n"), nil, ErrUnreadable},
		{"the same name twice", []byte(strings.Repeat(strings.Repeat("a", 64)+"  mohurd_v0.2.0_linux_amd64\n", 2)), nil, ErrUnreadable},
		{"a list too long", bytes.Repeat([]byte(strings.Repeat("a", 64)+"  x\n"), 300), nil, ErrUnreadable},
	}
	for _, tc := range refused {
		h.set("/latest/download/SHA256SUMS", tc.sums)
		sig := tc.sig
		if sig == nil && tc.want != ErrUnreachable {
			sig = sshsigtest.Sign(priv, "file", tc.sums)
		}
		if sig == nil {
			h.mu.Lock()
			delete(h.files, "/latest/download/SHA256SUMS.sig")
			h.mu.Unlock()
		} else {
			h.set("/latest/download/SHA256SUMS.sig", sig)
		}
		if _, err := c.Latest(ctx); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
}

// From LastShared on a server reads each release only when it is signed for
// what that release is signed for: a list denyfirst's key signed for "file",
// as another product's is, makes no newer Mohur.
func TestEachReleaseIsReadOnlyWhenSignedForItsPurpose(t *testing.T) {
	for v, want := range map[string]string{
		"v0.0.1": "file", "v0.2.0": "file", "v0.2.99": "file", "v0.3.0": "file",
		"v0.3.1": ReleaseNamespace, "v0.4.0": ReleaseNamespace, "v0.10.0": ReleaseNamespace, "v1.0.0": ReleaseNamespace,
		"": ReleaseNamespace, "dev": ReleaseNamespace, "v0.1": ReleaseNamespace, "v0.1.0-rc1": ReleaseNamespace,
	} {
		if got := Namespace(v); got != want {
			t.Errorf("%q is signed for %q, want %q", v, got, want)
		}
	}
	h := newHost(t)
	pub, priv := newKey(t)
	_, otherPriv := newKey(t)
	c := h.checker(pub)
	for _, tc := range []struct {
		version, namespace string
		by                 ed25519.PrivateKey
		want               error
	}{
		{"v0.3.0", "file", priv, nil},
		{"v0.3.1", ReleaseNamespace, priv, nil},
		{"v1.0.0", ReleaseNamespace, priv, nil},
		{"v0.3.1", "file", priv, ErrNotVerified},
		{"v1.0.0", "file", priv, ErrNotVerified},
		{"v0.3.0", ReleaseNamespace, priv, ErrNotVerified},
		{"v0.3.1", "porch-release@denyfirst.dev", priv, ErrNotVerified},
		{"v0.3.0", "git", priv, ErrNotVerified},
		{"v0.3.1", ReleaseNamespace, otherPriv, ErrNotVerified},
	} {
		sums := h.publish(priv, tc.version, map[string][]byte{BinaryName(tc.version, "amd64"): {1}})
		h.set("/latest/download/SHA256SUMS.sig", sshsigtest.Sign(tc.by, tc.namespace, sums))
		r, err := c.Latest(context.Background())
		if !errors.Is(err, tc.want) || (tc.want == nil) != (r.Version == tc.version) {
			t.Errorf("%s signed for %s: read as %q, %v; want %v", tc.version, tc.namespace, r.Version, err, tc.want)
		}
	}
}

// What a release is signed for is written in several places, and one that
// differs signs a release nobody can check, or checks for the wrong thing. They
// all say what the server reads after LastShared.
func TestEveryPlaceNamesTheSamePurpose(t *testing.T) {
	read := func(name string) string {
		raw, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	signers := ""
	for _, line := range strings.Split(read(".allowed_signers"), "\n") {
		if f := strings.Fields(line); len(f) > 0 && !strings.HasPrefix(f[0], "#") {
			if signers != "" || len(f) < 4 || f[0] != "releases@denyfirst.dev" || f[2] != "ssh-ed25519" || f[3] != ReleaseKey {
				t.Fatalf(".allowed_signers holds something else than the compiled-in key: %s", line)
			}
			signers = strings.TrimSuffix(strings.TrimPrefix(f[1], `namespaces="`), `"`)
		}
	}
	if signers != ReleaseNamespace {
		t.Fatalf(".allowed_signers trusts the key for %q", signers)
	}
	for _, place := range []struct {
		file, pattern string
		times         int
	}{
		{".allowed_signers", `-n (\S+) -s SHA256SUMS`, 1},
		{"scripts/release.ps1", `(?m)^\$Namespace = '([^']*)'`, 1},
		{"internal/sshsig/sshsig.go", `-n (\S+) -s SHA256SUMS`, 1},
		{"scripts/release-verify.sh", `-I releases@denyfirst\.dev -n (\S+)`, 1},
		{"docs/INSTALL.md", `-n (\S+) -s SHA256SUMS`, 1},
		{"docs/INSTALL.md", `echo 'releases@denyfirst\.dev namespaces="([^"]*)" ssh-ed25519 `, 1},
		{"docs/INSTALL.md", `Good "([^"]*)" signature`, 1},
		{"docs/RELEASING.md", `Good "([^"]*)" signature`, 1},
	} {
		found := regexp.MustCompile(place.pattern).FindAllStringSubmatch(read(place.file), -1)
		if len(found) != place.times {
			t.Errorf("%s names a purpose %d time(s) as %s, want %d", place.file, len(found), place.pattern, place.times)
		}
		for _, m := range found {
			if m[1] != ReleaseNamespace {
				t.Errorf("%s says %q, the server takes %q", place.file, m[1], ReleaseNamespace)
			}
		}
	}
	if last := regexp.MustCompile(`(?m)^\$LastShared = \[version\]'([0-9.]+)'`).FindStringSubmatch(read("scripts/release.ps1")); last == nil || "v"+last[1] != LastShared {
		t.Errorf("release.ps1 takes %q for the last release signed for \"file\", the server %s", last, LastShared)
	}
}

// A page that shows another key, or the fingerprint of another, sends people to
// check against it. What is not in the list below names none.
func TestThePagesNameTheReleaseKey(t *testing.T) {
	blob, err := base64.StdEncoding.DecodeString(ReleaseKey)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(blob)
	want := map[string][]string{filepath.FromSlash("docs/INSTALL.md"): {ReleaseKey, "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])}}
	names := regexp.MustCompile(`AAAA[A-Za-z0-9+/]{20,}=*|SHA256:[A-Za-z0-9+/]{20,}=*`)
	for _, dir := range []string{"", "docs", "docs/*", "packaging/windows"} {
		found, err := filepath.Glob(filepath.Join("..", "..", dir, "*.md"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range found {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			page := strings.TrimPrefix(file, filepath.Join("..", "..")+string(filepath.Separator))
			if got := names.FindAllString(string(raw), -1); !slices.Equal(got, want[page]) {
				t.Errorf("%s names the keys %q, want %q", page, got, want[page])
			}
			delete(want, page)
		}
	}
	if len(want) != 0 {
		t.Errorf("not found: %v", want)
	}
}

func TestNewerComparesReleaseNamesOnly(t *testing.T) {
	for _, tc := range []struct {
		running, latest string
		want            bool
	}{
		{"v0.1.0", "v0.2.0", true}, {"v0.1.9", "v0.1.10", true}, {"v0.9.9", "v1.0.0", true},
		{"v0.2.0", "v0.2.0", false}, {"v0.3.0", "v0.2.0", false}, {"dev", "v0.2.0", false},
		{"v0.1.0", "v0.2", false}, {"v0.1.0", "0.2.0", false}, {"v0.1.0", "v0.2.0-rc1", false},
	} {
		if got := Newer(tc.running, tc.latest); got != tc.want {
			t.Errorf("Newer(%q, %q) = %v", tc.running, tc.latest, got)
		}
	}
}

func TestRequestsStayOnGitHub(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://github.com/denyfirst/mohur/releases/latest/download/SHA256SUMS": true,
		"https://objects.githubusercontent.com/x":                                true,
		"https://release-assets.githubusercontent.com/x":                         true,
		"https://GitHub.com:443/x":                                               true,
		"http://github.com/x":                                                    false,
		"https://github.com:8443/x":                                              false,
		"https://evil.example/x":                                                 false,
		"https://github.com.evil.example/x":                                      false,
		"https://user@github.com/x":                                              false,
	} {
		u, _ := url.Parse(raw)
		if allowedURL(u) != want {
			t.Errorf("%s: allowed = %v", raw, !want)
		}
	}
	req := &http.Request{URL: &url.URL{Scheme: "https", Host: "github.com"}}
	if checkRedirect(req, make([]*http.Request, maxRedirect)) == nil {
		t.Fatal("redirects are not limited")
	}
	// The real client refuses private addresses and other ports outright.
	c := &Checker{Base: "https://127.0.0.1/", Key: ReleaseKey}
	if _, err := c.Latest(context.Background()); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("a loopback base: %v", err)
	}
}

func TestChecksReachOnlyPublicAddressesOnPort443(t *testing.T) {
	var dialed []string
	d := publicDialer{dial: func(_ context.Context, _, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		return nil, errors.New("not dialing in a test")
	}}
	answer := func(ips ...string) func(context.Context, string) ([]net.IPAddr, error) {
		return func(context.Context, string) ([]net.IPAddr, error) {
			var out []net.IPAddr
			for _, ip := range ips {
				out = append(out, net.IPAddr{IP: net.ParseIP(ip)})
			}
			return out, nil
		}
	}
	for _, private := range [][]string{{"127.0.0.1"}, {"10.0.0.7", "192.168.1.1"}, {"::1"}, {"169.254.169.254"}, {"100.64.0.1"}, {"0.0.0.0"}, {"fe80::1"}, {"fd00::1"}} {
		d.lookup = answer(private...)
		if _, err := d.DialContext(context.Background(), "tcp", "github.com:443"); !errors.Is(err, ErrUnreachable) {
			t.Fatalf("%v: %v", private, err)
		}
	}
	if len(dialed) != 0 {
		t.Fatalf("dialed private addresses: %v", dialed)
	}
	d.lookup = answer("10.0.0.7", "140.82.121.4")
	_, _ = d.DialContext(context.Background(), "tcp", "github.com:443")
	if len(dialed) != 1 || dialed[0] != "140.82.121.4:443" {
		t.Fatalf("dialed %v, want only the public address", dialed)
	}
	if _, err := d.DialContext(context.Background(), "tcp", "github.com:8443"); !errors.Is(err, ErrUnreachable) || len(dialed) != 1 {
		t.Fatalf("another port: %v, dialed %v", err, dialed)
	}
	d.lookup = func(context.Context, string) ([]net.IPAddr, error) { return nil, errors.New("no such host") }
	if _, err := d.DialContext(context.Background(), "tcp", "github.com:443"); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("a failed lookup: %v", err)
	}
}

// A name is asked for as the whole name it is, and only so long that a name
// server which gives no answer is what the message names.
func TestANameServerThatGivesNothingIsNamed(t *testing.T) {
	_, priv := newKey(t)
	pub := priv.Public().(ed25519.PublicKey)
	// A name server on this machine that says nothing, or answers each question
	// with an error.
	server := func(rcode byte) *net.Resolver {
		pc, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pc.Close() })
		go func() {
			buf := make([]byte, 1500)
			for {
				n, from, err := pc.ReadFrom(buf)
				if err != nil {
					return
				}
				if rcode == 0 || n < 12 {
					continue
				}
				buf[2] |= 0x80
				buf[3] = buf[3]&0xf0 | rcode
				_, _ = pc.WriteTo(buf[:n], from)
			}
		}()
		return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "udp", pc.LocalAddr().String())
		}}
	}
	private := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.IPv4(192, 168, 1, 1)}}, nil
	}
	none := func(context.Context, string) ([]net.IPAddr, error) { return nil, nil }
	late := "GitHub could not be reached: this server's name server did not answer in time when asked for github.com"
	nothing := "GitHub could not be reached: this server's name server gave no public address for github.com"
	for _, c := range []struct {
		name   string
		lookup func(context.Context, string) ([]net.IPAddr, error)
		want   string
	}{
		{"no answer", server(0).LookupIPAddr, late},
		{"an answer that it failed", server(2).LookupIPAddr, nothing},
		{"no such name", server(3).LookupIPAddr, nothing},
		{"private addresses only", private, nothing},
		{"no address", none, nothing},
	} {
		d := publicDialer{wait: 200 * time.Millisecond, lookup: c.lookup, dial: func(context.Context, string, string) (net.Conn, error) {
			t.Errorf("%s: dialed", c.name)
			return nil, errors.New("not dialing in a test")
		}}
		if c.want == nothing {
			d.wait = 10 * time.Second
		}
		s := &Service{Checker: &Checker{Client: clientOver(d, nil), Key: sshsigtest.KeyText(pub)}, Settings: &memSettings{}, Running: "v0.1.0"}
		if _, err := s.Checker.Latest(context.Background()); !errors.Is(err, ErrUnreachable) || err.Error() != c.want {
			t.Errorf("%s: %v", c.name, err)
		}
		// The admin page is told the same, and that it is no bad list.
		if st := s.CheckNow(context.Background()); st.Error != c.want || st.Tampered {
			t.Errorf("%s: the page is told %+v", c.name, st)
		}
	}
	// What breaks after the name was answered is not put on the name server.
	d := publicDialer{lookup: func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.IPv4(140, 82, 121, 4)}}, nil
	}, dial: func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("refused") }}
	c := &Checker{Client: clientOver(d, nil), Key: sshsigtest.KeyText(pub)}
	if _, err := c.Latest(context.Background()); err != ErrUnreachable {
		t.Errorf("a refused connection: %v", err)
	}
}

func TestANameIsAskedForWholeAndForALimitedTime(t *testing.T) {
	for host, want := range map[string]string{"github.com": "github.com.", "github.com.": "github.com.", "127.0.0.1": "127.0.0.1", "::1": "::1"} {
		var asked string
		var left time.Duration
		d := publicDialer{lookup: func(ctx context.Context, name string) ([]net.IPAddr, error) {
			asked = name
			if end, ok := ctx.Deadline(); ok {
				left = time.Until(end)
			}
			return nil, nil
		}}
		_, _ = d.DialContext(context.Background(), "tcp", net.JoinHostPort(host, "443"))
		if asked != want {
			t.Errorf("%s: asked for %q, want %q", host, asked, want)
		}
		if left <= 0 || left > nameTimeout {
			t.Errorf("%s: a name may take %v", host, left)
		}
	}
	// A list needs two names, GitHub's and the one it is sent on to, and the
	// time to read it.
	if 2*nameTimeout >= timeout {
		t.Errorf("two names may take %v of the %v a list has", 2*nameTimeout, timeout)
	}
	// It needs no third: GitHub's connection is still there for the signature
	// when the other name took its time.
	if kept := newClient(nil).Transport.(*http.Transport).IdleConnTimeout; kept <= nameTimeout {
		t.Errorf("a connection is kept for %v, and a name may take %v", kept, nameTimeout)
	}
}

type memSettings struct {
	mu     sync.Mutex
	on     bool
	newest string
	by     string // the key that newest is kept with
	full   bool   // takes no writes
}

func (m *memSettings) NewestRelease(key string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.by != key {
		return ""
	}
	return m.newest
}
func (m *memSettings) SetNewestRelease(key, v string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.full {
		return errors.New("no space left on device")
	}
	m.newest, m.by = v, key
	return nil
}

func (m *memSettings) UpdatesDaily() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.on }
func (m *memSettings) SetUpdatesDaily(on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.on = on
	return nil
}

func TestCheckNowIsSpacedAndKeepsTheLastVerifiedAnswer(t *testing.T) {
	h := newHost(t)
	pub, priv := newKey(t)
	h.publish(priv, "v0.2.0", map[string][]byte{"mohurd_v0.2.0_linux_amd64": {1}})
	now := time.Unix(1_800_000_000, 0)
	var mu sync.Mutex
	s := &Service{Checker: h.checker(pub), Settings: &memSettings{}, Running: "v0.1.0", Now: func() time.Time { mu.Lock(); defer mu.Unlock(); return now }}
	ctx := context.Background()
	st := s.CheckNow(ctx)
	if st.Latest != "v0.2.0" || !st.Newer || st.Daily || st.CheckedAt != now.Unix() || st.Error != "" {
		t.Fatalf("first check: %+v", st)
	}
	// Pressing again within the minute asks GitHub nothing.
	s.CheckNow(ctx)
	if n := h.hit("/latest/download/SHA256SUMS"); n != 1 {
		t.Fatalf("GitHub was asked %d times within a minute", n)
	}
	// A list that does not verify is a warning, and the verified answer stays.
	h.set("/latest/download/SHA256SUMS.sig", sshsigtest.Sign(priv, "file", []byte("something else")))
	mu.Lock()
	now = now.Add(time.Minute)
	mu.Unlock()
	st = s.CheckNow(ctx)
	if !st.Tampered || st.Latest != "v0.2.0" || !strings.Contains(st.Error, "do not update") {
		t.Fatalf("after a bad list: %+v", st)
	}
	// A development build is never told it is behind.
	s.Running = "dev"
	if s.State().Newer {
		t.Fatal("a development build was told to update")
	}
}

// Every signed list verifies for ever, so an old one that GitHub names as its
// latest is told from the newest only by what is known here: the newest
// release stays known, also over a restart, and the page hears that GitHub
// went back (S26).
func TestAnOlderListTakesNothingBack(t *testing.T) {
	h := newHost(t)
	pub, priv := newKey(t)
	name := func(v string) {
		h.publish(priv, v, map[string][]byte{BinaryName(v, "amd64"): []byte(v)})
	}
	now := time.Unix(1_800_000_000, 0)
	set := &memSettings{}
	start := func(running string) *Service {
		return &Service{Checker: h.checker(pub), Settings: set, Running: running, Now: func() time.Time { return now }}
	}
	check := func(s *Service) State {
		now = now.Add(time.Minute)
		return s.CheckNow(context.Background())
	}
	is := func(what string, st State, latest string, newer bool, older string) {
		t.Helper()
		if st.Latest != latest || st.Newer != newer || st.Older != older || st.Error != "" || st.Tampered {
			t.Errorf("%s: %+v, want latest %q, newer %v, older %q", what, st, latest, newer, older)
		}
	}
	s := start("v0.2.0")
	is("before any check", s.State(), "", false, "")
	name("v0.2.1")
	is("v0.2.1 is out", check(s), "v0.2.1", true, "")
	name("v0.2.0")
	is("GitHub names what runs here", check(s), "v0.2.1", true, "v0.2.0")
	name("v0.1.6")
	is("GitHub names one before it", check(s), "v0.2.1", true, "v0.1.6")

	s = start("v0.2.0")
	is("after a restart", s.State(), "v0.2.1", true, "")
	is("and a check", check(s), "v0.2.1", true, "v0.1.6")
	name("v0.2.10")
	is("GitHub is right again", check(s), "v0.2.10", true, "")
	if set.newest != "v0.2.10" {
		t.Fatalf("kept %q", set.newest)
	}

	// Upgraded past all that was seen: what runs here is the newest known.
	s = start("v0.3.0")
	is("a newer one runs", s.State(), "v0.3.0", false, "")
	is("and GitHub names an older one", check(s), "v0.3.0", false, "v0.2.10")
	// A first server that never saw another list still knows its own.
	*set = memSettings{}
	s = start("v0.3.0")
	is("a new server", check(s), "v0.3.0", false, "v0.2.10")

	// A database that takes nothing forgets only at a restart, and an odd
	// value in it is none.
	*set = memSettings{full: true}
	s = start("v0.2.0")
	is("nothing can be kept", check(s), "v0.2.10", true, "")
	name("v0.2.0")
	is("and it is known all the same", check(s), "v0.2.10", true, "v0.2.0")
	*set = memSettings{full: true, newest: "v0.1.6", by: sshsigtest.KeyText(pub)}
	s = start("v0.2.0")
	name("v0.2.10")
	is("only an old one is kept", check(s), "v0.2.10", true, "")
	name("v0.2.0")
	is("and the newer one is known", check(s), "v0.2.10", true, "v0.2.0")
	*set = memSettings{newest: "v99.x", by: sshsigtest.KeyText(pub)}
	s = start("v0.2.0")
	is("an odd value", s.State(), "", false, "")
	is("does not stand in the way", check(s), "v0.2.0", false, "")
	*set = memSettings{}
	s = start("dev")
	name("v0.2.1")
	is("a development build", check(s), "v0.2.1", false, "")
	name("v0.2.0")
	is("hears of an older list too", check(s), "v0.2.1", false, "v0.2.0")
}

// Whoever stole the release key can name a release that never was. A server that
// carries a new key does not believe it any more, nor call ours older than it.
func TestWhatAnotherKeyVouchedForIsForgotten(t *testing.T) {
	stolen, thief := newKey(t)
	pub, priv := newKey(t)
	set := &memSettings{}
	h := newHost(t)
	h.publish(thief, "v9.9.9", map[string][]byte{BinaryName("v9.9.9", "amd64"): []byte("theirs")})
	old := &Service{Checker: h.checker(stolen), Settings: set, Running: "v0.3.0"}
	if st := old.CheckNow(context.Background()); st.Latest != "v9.9.9" || !st.Newer {
		t.Fatalf("the list the stolen key signed: %+v", st)
	}

	// Updated by hand to our next release, which carries the new key.
	s := &Service{Checker: h.checker(pub), Settings: set, Running: "v0.4.0"}
	if st := s.State(); st.Latest != "" || st.Newer || st.Older != "" {
		t.Errorf("before a check: %+v", st)
	}
	if st := s.CheckNow(context.Background()); !st.Tampered || st.Latest != "" || st.Newer {
		t.Errorf("the thief's list is still up: %+v", st)
	}
	ours := newHost(t)
	ours.publish(priv, "v0.4.1", map[string][]byte{BinaryName("v0.4.1", "amd64"): []byte("ours")})
	for _, what := range []string{"our list", "and after a restart"} {
		s = &Service{Checker: ours.checker(pub), Settings: set, Running: "v0.4.0"}
		if what == "our list" {
			s.CheckNow(context.Background())
		}
		if st := s.State(); st.Latest != "v0.4.1" || !st.Newer || st.Older != "" || st.Tampered {
			t.Errorf("%s: %+v", what, st)
		}
	}
}

// The upgrade says what GitHub named, and takes an older list for no answer.
func TestUpgradeDoesNotCallAnOldListTheLatest(t *testing.T) {
	h := newHost(t)
	pub, priv := newKey(t)
	h.publish(priv, "v0.2.0", map[string][]byte{"mohurd_v0.2.0_linux_amd64": []byte("a build")})
	run := func(running string) (string, error) {
		var out strings.Builder
		up := &Upgrader{Checker: h.checker(pub), Running: running, Exe: "nothing", Arch: "amd64", Out: &out}
		err := up.Run(context.Background())
		return out.String(), err
	}
	if out, err := run("v0.2.0"); !errors.Is(err, ErrUpToDate) || !strings.Contains(out, "GitHub names v0.2.0 as its latest release") || strings.Contains(out, "the latest release") {
		t.Fatalf("the same release: %q, %v", out, err)
	}
	if out, err := run("v0.2.1"); err == nil || errors.Is(err, ErrUpToDate) || !strings.Contains(err.Error(), "older than v0.2.1") || strings.Contains(out, "Downloading") {
		t.Fatalf("an older list: %q, %v", out, err)
	}
}

// The release key signs other products too. Their lists name no mohurd, so
// none is a release of Mohur, whatever version it is for (S28).
func TestAListOfAnotherProductIsNoRelease(t *testing.T) {
	h := newHost(t)
	pub, priv := newKey(t)
	for _, files := range [][]string{
		{"porch_v9.0.0_linux_amd64", "install.sh"},
		{"rootwelld_v9.0.0_linux_amd64", "install.sh", "BUILD"},
		{"mohurd-gate_v9.0.0_linux_amd64"}, {"xmohurd_v9.0.0_linux_amd64"}, {"mohurd_v9.0.0_linux_amd64.txt"},
	} {
		list := map[string][]byte{}
		for _, f := range files {
			list[f] = []byte(f)
		}
		h.publish(priv, "v9.0.0", list)
		if r, err := h.checker(pub).Latest(context.Background()); !errors.Is(err, ErrUnreadable) {
			t.Errorf("%v: %+v, %v", files, r, err)
		}
	}
}

// A check made while the clock was ahead does not hold up the next one (C96).
func TestCheckNowAsksAfterTheClockWentBack(t *testing.T) {
	h := newHost(t)
	pub, priv := newKey(t)
	h.publish(priv, "v0.2.0", map[string][]byte{"mohurd_v0.2.0_linux_amd64": {1}})
	now := time.Unix(1_800_000_000, 0)
	s := &Service{Checker: h.checker(pub), Settings: &memSettings{}, Running: "v0.1.0", Now: func() time.Time { return now }}
	ctx := context.Background()
	s.CheckNow(ctx)
	now = now.Add(-24 * time.Hour)
	if st := s.CheckNow(ctx); st.CheckedAt != now.Unix() || h.hit("/latest/download/SHA256SUMS") != 2 {
		t.Fatalf("a day back: %+v, asked %d times", st, h.hit("/latest/download/SHA256SUMS"))
	}
	now = now.Add(59 * time.Second)
	if s.CheckNow(ctx); h.hit("/latest/download/SHA256SUMS") != 2 {
		t.Fatal("asked again within the minute")
	}
}

func TestTheDailyCheckRunsOnlyWhileItIsOn(t *testing.T) {
	h := newHost(t)
	pub, priv := newKey(t)
	h.publish(priv, "v0.2.0", map[string][]byte{"mohurd_v0.2.0_linux_amd64": {1}})
	settings := &memSettings{}
	tick := func() time.Duration { return 5 * time.Millisecond }
	s := &Service{Checker: h.checker(pub), Settings: settings, Running: "v0.1.0", MinInterval: time.Nanosecond, FirstWait: tick, Interval: tick}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	asked := func() int { return h.hit("/latest/download/SHA256SUMS") }

	time.Sleep(100 * time.Millisecond)
	if n := asked(); n != 0 {
		t.Fatalf("off by default, yet GitHub was asked %d times", n)
	}
	if err := s.SetDaily(true); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for asked() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if asked() < 2 {
		t.Fatal("turned on, the daily check did not run")
	}
	if err := s.SetDaily(false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	before := asked()
	time.Sleep(100 * time.Millisecond)
	if after := asked(); after != before {
		t.Fatalf("turned off, GitHub was still asked (%d then %d)", before, after)
	}
}

// upgrade is one upgrade's stand-ins: the binary, the services and the log
// of what was restarted.
type upgrade struct {
	exe       string
	restarted []string
	active    bool
	units     []string
	// refused do not restart, and go on as they are; down do not come back.
	refused, down []string
	said          strings.Builder
	pause, within time.Duration
}

func newUpgrade(t *testing.T) *upgrade {
	exe := filepath.Join(t.TempDir(), "mohurd")
	if err := os.WriteFile(exe, []byte("old build"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &upgrade{exe: exe, active: true, units: []string{"mohurd.service", "mohurd-gamma.service"}}
}

func (u *upgrade) run(c *Checker, running, arch string) error {
	return u.runIn(context.Background(), c, running, arch)
}

func (u *upgrade) runIn(ctx context.Context, c *Checker, running, arch string) error {
	pause := u.pause
	if pause == 0 {
		pause = time.Millisecond
	}
	up := &Upgrader{Checker: c, Running: running, Exe: u.exe, Arch: arch, Settle: time.Millisecond, Pause: pause, within: u.within, Out: &u.said,
		Units: func() ([]string, error) { return u.units, nil },
		Restart: func(unit string) error {
			u.restarted = append(u.restarted, unit)
			if slices.Contains(u.refused, unit) {
				return errors.New("the job was refused")
			}
			return nil
		},
		Active: func(unit string) bool { return u.active && !slices.Contains(u.down, unit) }}
	return up.Run(ctx)
}

func (u *upgrade) binary(t *testing.T) string {
	b, err := os.ReadFile(u.exe)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUpgradeInstallsOnlyAVerifiedNewerBuild(t *testing.T) {
	h := newHost(t)
	pub, priv := newKey(t)
	h.publish(priv, "v0.2.0", map[string][]byte{"mohurd_v0.2.0_linux_amd64": []byte("new build"), "mohurd_v0.2.0_linux_arm64": []byte("arm build")})
	c := h.checker(pub)

	// Nothing older is kept, and what an earlier upgrade kept goes.
	u := newUpgrade(t)
	if err := os.WriteFile(u.exe+".previous", []byte("older build"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := u.run(c, "v0.1.0", "amd64"); err != nil {
		t.Fatal(err)
	}
	if u.binary(t) != "new build" || !slices.Equal(u.restarted, u.units) {
		t.Fatalf("binary %q, restarted %v", u.binary(t), u.restarted)
	}
	if left, _ := filepath.Glob(u.exe + "?*"); len(left) != 0 {
		t.Fatalf("left beside the binary: %v", left)
	}
	if _, err := os.Stat(u.exe + ".new"); !os.IsNotExist(err) {
		t.Fatal("the download was left beside the binary")
	}

	// The same or a later version running: nothing is downloaded or touched.
	for running, upToDate := range map[string]bool{"v0.2.0": true, "v0.3.0": false} {
		u := newUpgrade(t)
		if err := u.run(c, running, "amd64"); err == nil || errors.Is(err, ErrUpToDate) != upToDate || u.binary(t) != "old build" || len(u.restarted) != 0 {
			t.Fatalf("running %s: %v, %q, %v", running, err, u.binary(t), u.restarted)
		}
	}
	if n := h.hit("/download/v0.2.0/mohurd_v0.2.0_linux_amd64"); n != 1 {
		t.Fatalf("the build was downloaded %d times", n)
	}
	// A development build takes the release.
	u = newUpgrade(t)
	if err := u.run(c, "dev", "arm64"); err != nil || u.binary(t) != "arm build" {
		t.Fatalf("from a development build: %v, %q", err, u.binary(t))
	}
	// No running service: installed, nothing restarted.
	u = newUpgrade(t)
	u.units = nil
	if err := u.run(c, "v0.1.0", "amd64"); err != nil || u.binary(t) != "new build" || len(u.restarted) != 0 {
		t.Fatalf("without a service: %v, %q, %v", err, u.binary(t), u.restarted)
	}
}

func TestUpgradeRefusesAnythingItCannotVerify(t *testing.T) {
	h := newHost(t)
	pub, priv := newKey(t)
	_, otherPriv := newKey(t)
	good := map[string][]byte{"mohurd_v0.2.0_linux_amd64": []byte("new build")}
	cases := []struct {
		name  string
		setup func()
		arch  string
		units []string
		want  error
	}{
		{"a build that differs from the signed list", func() {
			h.publish(priv, "v0.2.0", good)
			h.set("/download/v0.2.0/mohurd_v0.2.0_linux_amd64", []byte("swapped build"))
		}, "amd64", nil, ErrNotVerified},
		{"a list signed by another key", func() { h.publish(otherPriv, "v0.2.0", good) }, "amd64", nil, ErrNotVerified},
		{"no build for this processor", func() { h.publish(priv, "v0.2.0", good) }, "riscv64", nil, nil},
		{"a build too large", func() {
			h.publish(priv, "v0.2.0", map[string][]byte{"mohurd_v0.2.0_linux_amd64": make([]byte, maxBinary+1)})
		}, "amd64", nil, ErrUnreadable},
		{"a unit that is not mohurd", func() { h.publish(priv, "v0.2.0", good) }, "amd64", []string{"sshd.service"}, nil},
		{"a unit name with a path", func() { h.publish(priv, "v0.2.0", good) }, "amd64", []string{"mohurd-../x.service"}, nil},
	}
	for _, tc := range cases {
		tc.setup()
		u := newUpgrade(t)
		if tc.units != nil {
			u.units = tc.units
		}
		err := u.run(h.checker(pub), "v0.1.0", tc.arch)
		if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) {
			t.Errorf("%s: %v", tc.name, err)
		}
		if u.binary(t) != "old build" || len(u.restarted) != 0 {
			t.Errorf("%s: binary %q, restarted %v", tc.name, u.binary(t), u.restarted)
		}
		if _, err := os.Stat(u.exe + ".new"); !os.IsNotExist(err) {
			t.Errorf("%s: a partial download was left", tc.name)
		}
	}
}

// failing answers the first n requests for path as how says, and everything
// else as h does.
func (h *host) failing(path string, n int, how string) {
	next := h.srv.Config.Handler
	h.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		fail := r.URL.Path == path && h.hits[path] < n
		if fail {
			h.hits[path]++
		}
		h.mu.Unlock()
		switch {
		case !fail:
			next.ServeHTTP(w, r)
		case how == "busy":
			http.Error(w, "try later", http.StatusServiceUnavailable)
		case how == "cut":
			w.Header().Set("Content-Length", "1000")
			_, _ = w.Write([]byte("half"))
		case how == "broken":
			panic(http.ErrAbortHandler)
		case how == "stalled":
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
	})
}

const (
	listPath  = "/latest/download/SHA256SUMS"
	sigPath   = "/latest/download/SHA256SUMS.sig"
	buildPath = "/download/v0.2.0/mohurd_v0.2.0_linux_amd64"
)

// A download that GitHub does not give is asked for three times, and a build
// that came at last is checked like any other.
func TestAnUpgradeAsksAgainWhenGitHubDoesNotAnswer(t *testing.T) {
	for _, path := range []string{listPath, sigPath, buildPath} {
		for _, how := range []string{"busy", "cut", "broken"} {
			for fails := 1; fails <= tries; fails++ {
				t.Run(fmt.Sprintf("%s %s %d", path[strings.LastIndex(path, "/")+1:], how, fails), func(t *testing.T) {
					h := newHost(t)
					pub, priv := newKey(t)
					h.publish(priv, "v0.2.0", map[string][]byte{"mohurd_v0.2.0_linux_amd64": []byte("new build")})
					h.failing(path, fails, how)
					// A connection of its own for each request: net/http asks
					// once more by itself when one that it kept is broken.
					h.srv.Client().Transport.(*http.Transport).DisableKeepAlives = true
					u := newUpgrade(t)
					err := u.run(h.checker(pub), "v0.1.0", "amd64")
					asked := min(fails+1, tries)
					if n := h.hit(path); n != asked {
						t.Errorf("asked %d times, want %d", n, asked)
					}
					for n := 2; n <= tries; n++ {
						if got := strings.Contains(u.said.String(), fmt.Sprintf("Trying again in a moment, %d of 3…", n)); got != (n <= asked) {
							t.Errorf("said to try for the %d. time: %v in\n%s", n, got, &u.said)
						}
					}
					if fails < tries {
						if err != nil || u.binary(t) != "new build" || !slices.Equal(u.restarted, u.units) {
							t.Errorf("%v, binary %q, restarted %v", err, u.binary(t), u.restarted)
						}
						return
					}
					if !errors.Is(err, ErrUnreachable) || err.Error() != "GitHub could not be reached. Nothing was installed. Run the upgrade again later" {
						t.Errorf("after the last try: %v", err)
					}
					if u.binary(t) != "old build" || len(u.restarted) != 0 {
						t.Errorf("binary %q, restarted %v", u.binary(t), u.restarted)
					}
				})
			}
		}
	}
}

// A check is asked for by someone who can press again, and runs once a day
// otherwise, so it asks GitHub once.
func TestACheckAsksOnce(t *testing.T) {
	h := newHost(t)
	pub, priv := newKey(t)
	h.publish(priv, "v0.2.0", map[string][]byte{"mohurd_v0.2.0_linux_amd64": {1}})
	h.failing(listPath, tries, "busy")
	s := &Service{Checker: h.checker(pub), Settings: &memSettings{}, Running: "v0.1.0"}
	if st := s.CheckNow(context.Background()); st.Error != ErrUnreachable.Error() || h.hit(listPath) != 1 {
		t.Fatalf("asked %d times: %+v", h.hit(listPath), st)
	}
}

// What does not verify, or cannot be read, is not asked for again: another
// answer would not make the first one good.
func TestAnUpgradeDoesNotAskAgainForWhatDoesNotVerify(t *testing.T) {
	good := map[string][]byte{"mohurd_v0.2.0_linux_amd64": []byte("new build")}
	for _, c := range []struct {
		name  string
		setup func(h *host, priv, other ed25519.PrivateKey)
		asked map[string]int
		want  error
	}{
		{"a list signed by another key", func(h *host, _, other ed25519.PrivateKey) { h.publish(other, "v0.2.0", good) },
			map[string]int{listPath: 1, sigPath: 1, buildPath: 0}, ErrNotVerified},
		{"a list that cannot be read", func(h *host, priv, _ ed25519.PrivateKey) {
			h.set(listPath, []byte("no list\n"))
			h.set(sigPath, sshsigtest.Sign(priv, "file", []byte("no list\n")))
		}, map[string]int{listPath: 1, sigPath: 1, buildPath: 0}, ErrUnreadable},
		{"a build that differs from the list", func(h *host, priv, _ ed25519.PrivateKey) {
			h.publish(priv, "v0.2.0", good)
			h.set(buildPath, []byte("swapped build"))
		}, map[string]int{listPath: 1, sigPath: 1, buildPath: 1}, ErrNotVerified},
		// Also when it is what comes after a try that got no answer.
		{"a build that differs, at the second try", func(h *host, priv, _ ed25519.PrivateKey) {
			h.publish(priv, "v0.2.0", good)
			h.set(buildPath, []byte("swapped build"))
			h.failing(buildPath, 1, "busy")
		}, map[string]int{listPath: 1, sigPath: 1, buildPath: 2}, ErrNotVerified},
	} {
		h := newHost(t)
		pub, priv := newKey(t)
		_, other := newKey(t)
		c.setup(h, priv, other)
		u := newUpgrade(t)
		if err := u.run(h.checker(pub), "v0.1.0", "amd64"); err != c.want || u.binary(t) != "old build" || len(u.restarted) != 0 {
			t.Errorf("%s: %v, binary %q, restarted %v", c.name, err, u.binary(t), u.restarted)
		}
		for path, want := range c.asked {
			if n := h.hit(path); n != want {
				t.Errorf("%s: %s was asked for %d times, want %d", c.name, path, n, want)
			}
		}
	}
}

// Ctrl+C ends an upgrade at once, while it waits for GitHub or for the next
// try, and says that nothing was installed.
func TestAnUpgradeCanBeStoppedWhileItTries(t *testing.T) {
	for _, how := range []string{"busy", "stalled"} {
		for _, path := range []string{listPath, buildPath} {
			h := newHost(t)
			pub, priv := newKey(t)
			h.publish(priv, "v0.2.0", map[string][]byte{"mohurd_v0.2.0_linux_amd64": []byte("new build")})
			h.failing(path, tries, how)
			u := newUpgrade(t)
			u.pause = time.Hour
			ctx, stop := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- u.runIn(ctx, h.checker(pub), "v0.1.0", "amd64") }()
			for end := time.Now().Add(10 * time.Second); h.hit(path) == 0; time.Sleep(time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("%s %s: never asked", how, path)
				}
			}
			stop()
			select {
			case err := <-done:
				if err != errStopped {
					t.Errorf("%s %s: %v", how, path, err)
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("%s %s: went on after it was stopped", how, path)
			}
			if n := h.hit(path); n != 1 || u.binary(t) != "old build" || len(u.restarted) != 0 {
				t.Errorf("%s %s: asked %d times, binary %q, restarted %v", how, path, n, u.binary(t), u.restarted)
			}
			if how == "stalled" && strings.Contains(u.said.String(), "Trying again") {
				t.Errorf("%s %s: said to try again after it was stopped:\n%s", how, path, &u.said)
			}
		}
	}
}

type tripper func(*http.Request) (*http.Response, error)

func (f tripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type reader func([]byte) (int, error)

func (f reader) Read(b []byte) (int, error) { return f(b) }

// What was read when the time was up, or the operator stopped, may be half a
// file. It is never called a bad one, also when it ends as a whole one does.
func TestHalfAnAnswerIsNoBadList(t *testing.T) {
	pub, _ := newKey(t)
	ctx, stop := context.WithCancel(context.Background())
	c := &Checker{Key: sshsigtest.KeyText(pub), Client: &http.Client{Transport: tripper(func(r *http.Request) (*http.Response, error) {
		body := reader(func([]byte) (int, error) { stop(); return 0, io.EOF })
		if strings.HasSuffix(r.URL.Path, ".sig") {
			t.Error("the signature was asked for after the end")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body), Request: r}, nil
	})}}
	if _, err := c.Latest(ctx); err != ErrUnreachable {
		t.Fatalf("half a list: %v", err)
	}
}

// All tries of the program have the time of one.
func TestTheTriesOfAProgramShareItsTime(t *testing.T) {
	h := newHost(t)
	pub, priv := newKey(t)
	h.publish(priv, "v0.2.0", map[string][]byte{"mohurd_v0.2.0_linux_amd64": []byte("new build")})
	h.failing(buildPath, tries, "stalled")
	u := newUpgrade(t)
	u.within = 300 * time.Millisecond
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- u.runIn(ctx, h.checker(pub), "v0.1.0", "amd64") }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrUnreachable) || !strings.HasSuffix(err.Error(), "Run the upgrade again later") || h.hit(buildPath) > 1 || u.binary(t) != "old build" {
			t.Fatalf("%v, asked %d times, binary %q", err, h.hit(buildPath), u.binary(t))
		}
	case <-time.After(20 * time.Second):
		stop()
		t.Fatalf("went on after its time, asked %d times", h.hit(buildPath))
	}
}

// When it is the name that gets no answer, the operator is told so, with the
// line that shows what the name server gives.
func TestAnUpgradeNamesTheNameServer(t *testing.T) {
	pub, _ := newKey(t)
	var asked atomic.Int32
	d := publicDialer{wait: 20 * time.Millisecond, lookup: func(ctx context.Context, _ string) ([]net.IPAddr, error) {
		asked.Add(1)
		<-ctx.Done()
		return nil, &net.DNSError{Err: "i/o timeout", IsTimeout: true}
	}}
	u := newUpgrade(t)
	err := u.run(&Checker{Client: clientOver(d, nil), Key: sshsigtest.KeyText(pub)}, "v0.1.0", "amd64")
	want := "GitHub could not be reached: this server's name server did not answer in time when asked for github.com. Nothing was installed. See what getent hosts github.com gives on this server, and run the upgrade again once that is a public address"
	if err == nil || err.Error() != want || !errors.Is(err, ErrUnreachable) {
		t.Fatalf("%v", err)
	}
	if asked.Load() != tries || u.binary(t) != "old build" || !strings.Contains(u.said.String(), "when asked for github.com. Trying again in a moment, 2 of 3…") {
		t.Fatalf("asked %d times, binary %q, said\n%s", asked.Load(), u.binary(t), &u.said)
	}
}

// An upgrade goes straight to the latest release, past the ones between.
func TestAnUpgradeGoesStraightToTheLatest(t *testing.T) {
	h := newHost(t)
	pub, priv := newKey(t)
	h.publish(priv, "v0.2.0", map[string][]byte{"mohurd_v0.2.0_linux_amd64": []byte("second build")})
	h.publish(priv, "v0.3.0", map[string][]byte{"mohurd_v0.3.0_linux_amd64": []byte("third build")})
	u := newUpgrade(t)
	if err := u.run(h.checker(pub), "v0.1.0", "amd64"); err != nil || u.binary(t) != "third build" {
		t.Fatalf("from v0.1.0: %v, %q", err, u.binary(t))
	}
	if n := h.hit("/download/v0.2.0/mohurd_v0.2.0_linux_amd64"); n != 0 {
		t.Fatalf("the release between was downloaded %d times", n)
	}
}

// Each service on a server is an organization of its own, so all of them get
// the new release whatever becomes of one, and the report names just the ones
// that are not running with it (F25).
func TestAnUpgradeRestartsEveryService(t *testing.T) {
	h := newHost(t)
	pub, priv := newKey(t)
	h.publish(priv, "v0.2.0", map[string][]byte{"mohurd_v0.2.0_linux_amd64": []byte("new build")})
	units := []string{"mohurd.service", "mohurd-beta.service", "mohurd-gamma.service"}
	for _, c := range []struct {
		refused, down, named []string
	}{
		{nil, nil, nil},
		{units[:1], nil, units[:1]},
		{nil, units[1:2], units[1:2]},
		{units[2:], nil, units[2:]},
		{units[:1], units[2:], []string{units[0], units[2]}},
	} {
		u := newUpgrade(t)
		u.units, u.refused, u.down = units, c.refused, c.down
		err := u.run(h.checker(pub), "v0.1.0", "amd64")
		if !slices.Equal(u.restarted, units) {
			t.Fatalf("%v: restarted %v", c, u.restarted)
		}
		if (err == nil) != (len(c.named) == 0) || (err == nil) != strings.Contains(u.said.String(), "Upgraded to v0.2.0.") {
			t.Fatalf("%v: %v, said %s", c, err, &u.said)
		}
		for _, unit := range units {
			down := slices.Contains(c.named, unit)
			if got := err != nil && strings.Contains(err.Error(), unit); got != down {
				t.Errorf("%v: %s named: %v in %v", c, unit, got, err)
			}
			if got := strings.Contains(u.said.String(), unit+" runs the new release."); got == down {
				t.Errorf("%v: %s said to run the new one: %v", c, unit, got)
			}
		}
	}
	// One service alone is named as one.
	u := newUpgrade(t)
	u.units, u.down = units[:1], units[:1]
	if err := u.run(h.checker(pub), "v0.1.0", "amd64"); err == nil || !strings.HasSuffix(err.Error(), "see why with journalctl -u mohurd.service -n 50, put that right, and start it with systemctl start mohurd.service") {
		t.Fatalf("one service: %v", err)
	}
}

// A release that does not start is not rolled back: Mohur never goes back to
// an older release. The message says where to see why.
func TestAnUpgradeThatDoesNotStartIsNotRolledBack(t *testing.T) {
	h := newHost(t)
	pub, priv := newKey(t)
	h.publish(priv, "v0.2.0", map[string][]byte{"mohurd_v0.2.0_linux_amd64": []byte("new build")})
	u := newUpgrade(t)
	u.active = false
	err := u.run(h.checker(pub), "v0.1.0", "amd64")
	if err == nil {
		t.Fatal("a service that did not start was not reported")
	}
	if want := "v0.2.0 is installed, and mohurd.service and mohurd-gamma.service did not start with it. Mohur does not go back to an older release: see why with journalctl -u mohurd.service -u mohurd-gamma.service -n 50, put that right, and start them with systemctl start mohurd.service mohurd-gamma.service"; err.Error() != want {
		t.Fatalf("the report: %v", err)
	}
	if u.binary(t) != "new build" || !slices.Equal(u.restarted, u.units) {
		t.Fatalf("binary %q, restarted %v: the old one was put back", u.binary(t), u.restarted)
	}
	if left, _ := filepath.Glob(u.exe + "?*"); len(left) != 0 {
		t.Fatalf("left beside the binary: %v", left)
	}
}
