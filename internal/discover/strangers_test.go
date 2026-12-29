package discover

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/labdns"
	"github.com/denyfirst/mohur/internal/proto"
)

// Only ordinary internet addresses are public: none a gateway or relay turns
// into another address, as NAT64 and 6to4 do, and none reserved (S10).
func TestOnlyOrdinaryInternetAddressesArePublic(t *testing.T) {
	for _, c := range []struct {
		ip     string
		public bool
	}{
		{"8.8.8.8", true},
		{"1.1.1.1", true},
		{"100.63.255.255", true},
		{"100.128.0.0", true},
		{"192.0.1.1", true},
		{"198.17.255.255", true},
		{"198.20.0.0", true},
		{"223.255.255.254", true},
		{"::ffff:8.8.8.8", true},
		{"2606:4700:4700::1111", true},
		{"2001:4860:4860::8888", true},
		{"2001:200::1", true},
		{"3ffe::1", true},

		{"127.0.0.1", false},
		{"10.1.2.3", false},
		{"172.16.0.1", false},
		{"192.168.1.1", false},
		{"169.254.169.254", false},
		{"100.64.0.1", false},
		{"100.127.255.255", false},
		{"0.1.2.3", false},
		{"192.0.0.1", false},
		{"192.0.2.1", false},
		{"192.88.99.1", false},
		{"198.18.0.1", false},
		{"198.19.255.255", false},
		{"198.51.100.1", false},
		{"203.0.113.1", false},
		{"224.0.0.1", false},
		{"240.0.0.1", false},
		{"255.255.255.255", false},
		{"::ffff:10.0.0.1", false},
		{"::ffff:127.0.0.1", false},
		{"::", false},
		{"::1", false},
		{"::a00:1", false},
		{"64:ff9b::a00:1", false},
		{"64:ff9b::808:808", false},
		{"64:ff9b:1::1", false},
		{"100::1", false},
		{"fc00::1", false},
		{"fd12:3456::1", false},
		{"fe80::1", false},
		{"ff02::1", false},
		{"1fff:ffff::1", false},
		{"4000::1", false},
		{"2001::1", false},
		{"2001:1ff::1", false},
		{"2001:db8::1", false},
		{"2002:a00:1::1", false},
		{"3fff::1", false},
	} {
		if got := Public(net.ParseIP(c.ip)); got != c.public {
			t.Errorf("%s: public %v, want %v", c.ip, got, c.public)
		}
	}
	// Nothing that is not an address is public.
	for _, ip := range []net.IP{nil, {}, {1, 2, 3}, make(net.IP, 5)} {
		if Public(ip) {
			t.Errorf("%v is public", ip)
		}
	}
}

// A stranger's lookup connects only to a public address on port 443, as
// its dialer sees it once DNS answered (S10, S54).
func TestAStrangersLookupConnectsOnlyToAPublicAddressOnPort443(t *testing.T) {
	for _, c := range []struct {
		address string
		ok      bool
	}{
		{"8.8.8.8:443", true},
		{"[2606:4700:4700::1111]:443", true},
		{"8.8.8.8:8443", false},
		{"8.8.8.8:80", false},
		{"8.8.8.8:0443", false},
		{"[2606:4700:4700::1111]:22", false},
		{"127.0.0.1:443", false},
		{"10.0.0.1:443", false},
		{"169.254.169.254:443", false},
		{"[::1]:443", false},
		{"[64:ff9b::a9fe:a9fe]:443", false},
		{"[fd00::1]:443", false},
		{"mohur.far.test:443", false},
		{"8.8.8.8", false},
		{"", false},
	} {
		err := strangerAddress("tcp", c.address, nil)
		if (err == nil) != c.ok {
			t.Errorf("%q: %v", c.address, err)
		}
	}
}

// listener counts the connections made to it and closes each at once, or
// holds it when hold is set, until release.
type listener struct {
	net.Listener
	accepted atomic.Int32
	hold     bool
	mu       sync.Mutex
	held     []net.Conn
}

func listen(t *testing.T, hold bool) *listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := &listener{Listener: ln, hold: hold}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			l.mu.Lock()
			if l.hold {
				l.held = append(l.held, c)
			} else {
				_ = c.Close()
			}
			l.mu.Unlock()
			l.accepted.Add(1)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		l.release(-1)
	})
	return l
}

func (l *listener) port() string {
	_, p, _ := net.SplitHostPort(l.Addr().String())
	return p
}

// release closes n of the connections held, or all of them when n < 0.
func (l *listener) release(n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n < 0 || n > len(l.held) {
		n = len(l.held)
	}
	for _, c := range l.held[:n] {
		_ = c.Close()
	}
	l.held = l.held[n:]
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); {
		if time.Now().After(end) {
			t.Fatalf("waited in vain for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A lookup a stranger starts reaches only a public address on port 443,
// whatever AllowPrivate says: a record naming another port is refused before
// anything is dialled, and one naming a private address is refused before
// its connection is made. Our admin's own lookups still go there (S10, S54).
func TestAStrangersLookupReachesOnlyAPublicAddressOnPort443(t *testing.T) {
	dns, err := labdns.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer dns.Close()
	ln := listen(t, false)
	key, _, _ := ed25519.GenerateKey(rand.Reader)
	const domain, host = "far.test", "mohur.far.test"
	dns.SetA(host, net.IPv4(127, 0, 0, 1))
	strict, err := New(Config{Resolver: dns.Addr(), AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	lab, err := New(Config{Resolver: dns.Addr(), AllowPrivate: true, LabStrangers: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	dns.SetTXT("_mohur."+domain, proto.TXTValue(host+":"+ln.port(), key))
	from := func(v *Verifier) func(context.Context, string) (proto.OrgDoc, error) {
		return func(ctx context.Context, domain string) (proto.OrgDoc, error) {
			return v.Stranger(ctx, "192.0.2.1", domain)
		}
	}
	for _, c := range []struct {
		name string
		look func(context.Context, string) (proto.OrgDoc, error)
		want error
		dial bool
	}{
		{"a stranger's lookup", from(strict), ErrNotPublic, false},
		{"our admin's lookup", strict.Lookup, ErrUnreachable, true},
		{"a stranger's lookup in the lab", from(lab), ErrUnreachable, true},
	} {
		before := ln.accepted.Load()
		_, err := c.look(ctx, domain)
		if c.dial {
			waitFor(t, c.name+" to connect", func() bool { return ln.accepted.Load() == before+1 })
		}
		if !errors.Is(err, c.want) || ln.accepted.Load() != before+map[bool]int32{false: 0, true: 1}[c.dial] {
			t.Errorf("%s: %v, %d connections; want %v", c.name, err, ln.accepted.Load()-before, c.want)
		}
	}

	// Port 443, named or not, at a private address: refused when dialled,
	// not unreachable, so the connection was never made.
	for _, server := range []string{host, host + ":443"} {
		dns.SetTXT("_mohur."+domain, proto.TXTValue(server, key))
		if _, err := strict.Stranger(ctx, "192.0.2.1", domain); !errors.Is(err, ErrNotPublic) {
			t.Errorf("a stranger's server %s at loopback: %v", server, err)
		}
	}

	// Another port is refused before its name is even looked up.
	dns.SetTXT("_mohur."+domain, proto.TXTValue("nowhere."+domain+":8443", key))
	if _, err := strict.Stranger(ctx, "192.0.2.1", domain); !errors.Is(err, ErrNotPublic) {
		t.Errorf("a stranger's server at another port: %v", err)
	}
	if _, err := strict.Lookup(ctx, domain); !errors.Is(err, ErrUnreachable) {
		t.Errorf("our admin's lookup of a server with no address: %v", err)
	}

	// A record that cannot be read says so before anything is dialled.
	dns.SetTXT("_mohur."+domain, "v=mohur1 server="+host+":0443 key=x")
	if _, err := strict.Stranger(ctx, "192.0.2.1", domain); !errors.Is(err, ErrBadRecord) {
		t.Errorf("a record that cannot be read: %v", err)
	}
}

// strangersLab is a verifier that takes sources as they are given, as mohurd
// does, but reaches the lab's servers, and a stranger, slow.test, whose
// server takes connections and never answers.
func strangersLab(t *testing.T) (*Verifier, *listener, func(time.Duration)) {
	t.Helper()
	dns, err := labdns.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dns.Close() })
	ln := listen(t, true)
	key, _, _ := ed25519.GenerateKey(rand.Reader)
	dns.SetA("mohur.slow.test", net.IPv4(127, 0, 0, 1))
	dns.SetTXT("_mohur.slow.test", proto.TXTValue("mohur.slow.test:443", key))
	v, err := New(Config{Resolver: dns.Addr()})
	if err != nil {
		t.Fatal(err)
	}
	v.strangers = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, ln.Addr().String())
	}}}
	var mu sync.Mutex
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	v.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	return v, ln, func(d time.Duration) { mu.Lock(); defer mu.Unlock(); now = now.Add(d) }
}

// look has source start a lookup of slow.test, and returns what ends with it.
func look(ctx context.Context, v *Verifier, source string) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := v.Stranger(ctx, source, "slow.test")
		done <- err
	}()
	return done
}

func source(i int) string { return "192.0.2." + strconv.Itoa(i) }

// F23: one source with a slow server held every place, so no one else's
// first request was looked up. It has one, and its other lookups wait for
// their turn without counting toward anything.
func TestOneSourceHoldsOneOfTheStrangersPlaces(t *testing.T) {
	v, ln, _ := strangersLab(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	slow := look(ctx, v, "one")
	waitFor(t, "the slow lookup to connect", func() bool { return ln.accepted.Load() == 1 })
	for i := range strangerRate {
		if _, err := v.Stranger(ctx, "one", "none.test"); !errors.Is(err, ErrBusy) {
			t.Fatalf("lookup %d of the same source while one runs: %v", i+2, err)
		}
	}
	if _, err := v.Stranger(ctx, "another", "none.test"); !errors.Is(err, ErrNoRecord) {
		t.Fatalf("another source's lookup meanwhile: %v", err)
	}
	ln.release(-1)
	if err := <-slow; !errors.Is(err, ErrUnreachable) {
		t.Fatalf("the slow lookup let go: %v", err)
	}
	// Its place is free again, and those refused did not count.
	for i := 1; i < strangerShare; i++ {
		if _, err := v.Stranger(ctx, "one", "none.test"); !errors.Is(err, ErrNoRecord) {
			t.Fatalf("lookup %d of the source's minute: %v", i+1, err)
		}
	}
}

// One source starts only its share of a minute's lookups, however quickly
// each ends, and leaves the rest to others (F23).
func TestOneSourceStartsOnlyItsShareOfAMinute(t *testing.T) {
	v, _, later := strangersLab(t)
	ctx := context.Background()
	share := func(when string) {
		t.Helper()
		for i := range strangerShare {
			if _, err := v.Stranger(ctx, "one", "none.test"); !errors.Is(err, ErrNoRecord) {
				t.Fatalf("lookup %d %s: %v", i+1, when, err)
			}
		}
		for range strangerRate {
			if _, err := v.Stranger(ctx, "one", "none.test"); !errors.Is(err, ErrBusy) {
				t.Fatalf("one past its share %s: %v", when, err)
			}
		}
		if _, err := v.Stranger(ctx, "another", "none.test"); !errors.Is(err, ErrNoRecord) {
			t.Fatalf("another source %s: %v", when, err)
		}
	}
	share("of the first minute")
	later(59 * time.Second)
	if _, err := v.Stranger(ctx, "one", "none.test"); !errors.Is(err, ErrBusy) {
		t.Fatalf("a second before the minute ends: %v", err)
	}
	later(time.Second)
	share("of the next minute")
}

// Only a few strangers' lookups run at once, whoever starts them; past that
// a stranger hears to try again, while our admin's lookups go on. One refused
// so does not count toward the minute's (S54).
func TestOnlyAFewStrangersLookupsRunAtOnce(t *testing.T) {
	v, ln, _ := strangersLab(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var running []<-chan error
	for i := range strangerLookups {
		running = append(running, look(ctx, v, source(i)))
	}
	waitFor(t, "every place taken", func() bool { return ln.accepted.Load() == strangerLookups })
	for i := range strangerRate {
		if _, err := v.Stranger(ctx, source(strangerLookups+i), "none.test"); !errors.Is(err, ErrBusy) {
			t.Fatalf("one more stranger's lookup: %v", err)
		}
	}
	if _, err := v.Lookup(ctx, "none.test"); !errors.Is(err, ErrNoRecord) {
		t.Fatalf("our admin's lookup while strangers' are busy: %v", err)
	}
	if n := ln.accepted.Load(); n != strangerLookups {
		t.Fatalf("%d connections made", n)
	}
	// They end: others may start, and the minute has the rest.
	ln.release(-1)
	for _, done := range running {
		if err := <-done; !errors.Is(err, ErrUnreachable) {
			t.Fatalf("a lookup let go: %v", err)
		}
	}
	for i := strangerLookups; i < strangerRate; i++ {
		if _, err := v.Stranger(ctx, source(i), "none.test"); !errors.Is(err, ErrNoRecord) {
			t.Fatalf("lookup %d of the minute: %v", i+1, err)
		}
	}
	if _, err := v.Stranger(ctx, source(strangerRate), "none.test"); !errors.Is(err, ErrBusy) {
		t.Fatalf("one past the minute's: %v", err)
	}
}

// Strangers may start only so many lookups a minute, all together, however
// quickly each ends; our admin's lookups are not counted (S54).
func TestStrangersStartOnlySoManyLookupsAMinute(t *testing.T) {
	v, _, later := strangersLab(t)
	ctx := context.Background()
	for i := range strangerRate {
		if _, err := v.Stranger(ctx, source(i), "none.test"); !errors.Is(err, ErrNoRecord) {
			t.Fatalf("lookup %d: %v", i+1, err)
		}
	}
	for _, c := range []struct {
		after time.Duration
		want  error
	}{
		{0, ErrBusy},
		{59 * time.Second, ErrBusy},
		{time.Second, ErrNoRecord},
	} {
		later(c.after)
		if _, err := v.Stranger(ctx, "new", "none.test"); !errors.Is(err, c.want) {
			t.Fatalf("%v later: %v, want %v", c.after, err, c.want)
		}
		if _, err := v.Lookup(ctx, "none.test"); !errors.Is(err, ErrNoRecord) {
			t.Fatalf("our admin's lookup %v later: %v", c.after, err)
		}
	}
	// The new minute has as many again.
	for i := 1; i < strangerRate; i++ {
		if _, err := v.Stranger(ctx, source(i), "none.test"); !errors.Is(err, ErrNoRecord) {
			t.Fatalf("lookup %d of the new minute: %v", i+1, err)
		}
	}
	if _, err := v.Stranger(ctx, "newer", "none.test"); !errors.Is(err, ErrBusy) {
		t.Fatalf("one past the new minute's: %v", err)
	}
}

// A stranger's lookup ends after strangerTime in all, by itself: neither a
// server nor a DNS server that never answers keeps its place for longer
// (F23). That is as long as a Mohur that asks waits for its answer.
func TestAStrangersLookupEndsByItself(t *testing.T) {
	if strangerTime != 10*time.Second {
		t.Fatalf("a stranger's lookup may take %v; a Mohur that asks waits 10s", strangerTime)
	}
	v, ln, _ := strangersLab(t)
	if v.most != strangerTime {
		t.Fatalf("a lookup may take %v", v.most)
	}
	v.most = 300 * time.Millisecond
	began := time.Now()
	if err := <-look(context.Background(), v, "one"); !errors.Is(err, ErrUnreachable) || ln.accepted.Load() != 1 {
		t.Fatalf("a server that never answers: %v, %d connections", err, ln.accepted.Load())
	}
	silent, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	quiet, err := New(Config{Resolver: silent.LocalAddr().String()})
	if err != nil {
		t.Fatal(err)
	}
	quiet.most = 300 * time.Millisecond
	if err := <-look(context.Background(), quiet, "one"); !errors.Is(err, ErrLookup) {
		t.Fatalf("a DNS server that never answers: %v", err)
	}
	if took := time.Since(began); took < 600*time.Millisecond || took > 8*time.Second {
		t.Fatalf("the two took %v", took)
	}
	for name, v := range map[string]*Verifier{"the server": v, "the DNS server": quiet} {
		if len(v.running) != 0 {
			t.Fatalf("%s keeps its place", name)
		}
	}
}
