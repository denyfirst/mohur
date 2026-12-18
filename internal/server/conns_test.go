package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// testPace is quick enough for tests: a body or an answer must move at 256
// KiB a second once 300 ms have passed. The steady cases move four times as
// fast, the slow ones a third as fast, so a busy machine changes neither.
var testPace = pace{rate: 256 << 10, readGrace: 300 * time.Millisecond, writeGrace: 300 * time.Millisecond}

// waitPace gives an answer more grace than a body, as defaultPace does, so a
// request may wait past the body's grace and still be answered.
var waitPace = pace{rate: 256 << 10, readGrace: 300 * time.Millisecond, writeGrace: 5 * time.Second}

// smallListener makes the server's send buffer small, so an answer nobody
// takes soon stops being written, as over a real network. The client's
// receive buffer is fixed at 128 KiB: unfixed, Linux grows it to take a
// whole answer at once; far below the loopback's 64 KiB segments, it stalls
// TCP itself.
type smallListener struct{ net.Listener }

func (l smallListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetWriteBuffer(16 << 10)
	}
	return c, err
}

// pacedTest serves h at pace p, over HTTP/2 when h2 is set, and returns a
// client for it; with tight set, the server's send buffer is small.
func pacedTest(t *testing.T, p pace, h http.Handler, h2, tight bool) (*httptest.Server, *http.Client) {
	t.Helper()
	s := &Server{}
	s.setPace(p)
	ts := httptest.NewUnstartedServer(s.paced(h))
	if tight {
		ts.Listener = smallListener{ts.Listener}
	}
	ts.EnableHTTP2 = h2
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	t.Cleanup(ts.Close)
	tr := ts.Client().Transport.(*http.Transport).Clone()
	if tight {
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if tc, ok := c.(*net.TCPConn); ok {
				_ = tc.SetReadBuffer(128 << 10)
			}
			return c, err
		}
	}
	var protocols http.Protocols
	protocols.SetHTTP1(!h2)
	protocols.SetHTTP2(h2)
	tr.Protocols = &protocols
	t.Cleanup(tr.CloseIdleConnections)
	return ts, &http.Client{Transport: tr}
}

// trickle is a request body of left bytes that comes a chunk at a time, every
// gap; with stall set, nothing comes after the first chunk. With rate set it
// comes at that many bytes a second instead, however large the reads.
type trickle struct {
	chunk int
	gap   time.Duration
	rate  int
	left  int
	stall bool
	sent  bool
	stop  <-chan struct{}

	started time.Time
	total   int
}

func (b *trickle) Read(p []byte) (int, error) {
	if b.left == 0 {
		return 0, io.EOF
	}
	if b.rate > 0 {
		if b.started.IsZero() {
			b.started = time.Now()
		}
		for {
			if due := int(time.Since(b.started).Seconds()*float64(b.rate)) - b.total; due > 0 {
				n := min(len(p), due, b.left)
				clear(p[:n])
				b.left -= n
				b.total += n
				return n, nil
			}
			select {
			case <-time.After(5 * time.Millisecond):
			case <-b.stop:
				return 0, errors.New("stopped")
			}
		}
	}
	wait := b.gap
	if b.stall && b.sent {
		wait = time.Hour
	}
	select {
	case <-time.After(wait):
	case <-b.stop:
		return 0, errors.New("stopped")
	}
	n := min(len(p), b.chunk, b.left)
	clear(p[:n])
	b.left -= n
	b.sent = true
	return n, nil
}

type moved struct {
	n     int64
	err   error
	took  time.Duration
	proto int
}

// readBig reads r with a 4 MiB buffer, so each read asks for far more than a
// deadline counts.
func readBig(r io.Reader) (int64, error) {
	buf := make([]byte, 4<<20)
	var n int64
	for {
		k, err := r.Read(buf)
		n += int64(k)
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}

func waitMoved(t *testing.T, got <-chan moved) moved {
	t.Helper()
	select {
	case m := <-got:
		return m
	case <-time.After(20 * time.Second):
		t.Fatal("the request was not ended")
		return moved{}
	}
}

func protoName(h2 bool) string {
	if h2 {
		return "HTTP/2"
	}
	return "HTTP/1.1"
}

// S21: a request's body must come at a pace once past its grace, so a client
// that sends slowly or stops cannot hold a connection; a large body that
// comes steadily is read in full however long it takes.
func TestARequestBodyMustComeAtAPace(t *testing.T) {
	const size = 1 << 20
	for _, h2 := range []bool{false, true} {
		for _, c := range []struct {
			name string
			body trickle
			cut  bool
		}{
			{"trickled", trickle{chunk: 4 << 10, gap: 50 * time.Millisecond}, true},
			{"stalled", trickle{chunk: 64 << 10, stall: true}, true},
			{"steady", trickle{rate: 1 << 20}, false},
		} {
			t.Run(protoName(h2)+" "+c.name, func(t *testing.T) {
				t.Parallel()
				got := make(chan moved, 1)
				ts, client := pacedTest(t, testPace, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					start := time.Now()
					n, err := readBig(r.Body)
					got <- moved{n, err, time.Since(start), r.ProtoMajor}
				}), h2, false)
				stop := make(chan struct{})
				defer close(stop)
				body := c.body
				body.left, body.stop = size, stop
				req, _ := http.NewRequest("POST", ts.URL, &body)
				req.ContentLength = size
				answer := make(chan int, 1)
				go func() {
					resp, err := client.Do(req)
					if err != nil {
						answer <- -1
						return
					}
					_ = resp.Body.Close()
					answer <- resp.StatusCode
				}()
				m := waitMoved(t, got)
				if want := map[bool]int{false: 1, true: 2}[h2]; m.proto != want {
					t.Fatalf("served over HTTP/%d", m.proto)
				}
				if c.cut {
					if m.err == nil || m.took > 3*time.Second {
						t.Fatalf("a %s body was read for %v (%d bytes, %v)", c.name, m.took, m.n, m.err)
					}
					return
				}
				if m.err != nil || m.n != size {
					t.Fatalf("a steady body was cut after %v: %d bytes, %v", m.took, m.n, m.err)
				}
				if m.took < testPace.readGrace {
					t.Fatalf("the steady body took %v, less than the grace: it tests nothing", m.took)
				}
				// The answer's clock starts when the body is in.
				select {
				case code := <-answer:
					if code != 200 {
						t.Fatalf("a steady body was answered %d", code)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("a steady body was not answered")
				}
			})
		}
	}
}

// S21: an answer must be taken at a pace once past its grace, so a client that
// stops reading cannot hold a connection; one taken steadily is written in
// full however long it takes.
func TestAnAnswerMustBeTakenAtAPace(t *testing.T) {
	for _, c := range []struct {
		name string
		h2   bool
		p    pace
		size int
		gap  time.Duration // between the client's reads; 0 reads nothing
	}{
		{"not taken", false, testPace, 256 << 20, 0},
		// An HTTP/2 client takes 4 MiB before it reads, so the pace is faster.
		{"not taken", true, pace{rate: 16 << 20, readGrace: time.Second, writeGrace: 300 * time.Millisecond}, 256 << 20, 0},
		{"taken steadily", false, testPace, 2 << 20, 25 * time.Millisecond},
	} {
		t.Run(protoName(c.h2)+" "+c.name, func(t *testing.T) {
			t.Parallel()
			got := make(chan moved, 1)
			ts, client := pacedTest(t, c.p, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				start := time.Now()
				chunk := make([]byte, 32<<10)
				var n int64
				var err error
				for n < int64(c.size) && err == nil {
					var k int
					k, err = w.Write(chunk)
					n += int64(k)
				}
				got <- moved{n, err, time.Since(start), r.ProtoMajor}
			}), c.h2, true)
			resp, err := client.Get(ts.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if c.gap == 0 {
				// Not timed: Windows ends a blocked send seconds after its
				// deadline. Without one it is never ended at all.
				m := waitMoved(t, got)
				if m.err == nil {
					t.Fatalf("an answer nobody takes was written for %v (%d bytes, %v)", m.took, m.n, m.err)
				}
				return
			}
			var read int64
			buf := make([]byte, 64<<10)
			for {
				time.Sleep(c.gap)
				k, err := io.ReadFull(resp.Body, buf)
				read += int64(k)
				if err != nil {
					break
				}
			}
			m := waitMoved(t, got)
			if m.err != nil || read != int64(c.size) {
				t.Fatalf("an answer taken steadily was cut after %v: wrote %d, read %d, %v", m.took, m.n, read, m.err)
			}
			if m.took < c.p.writeGrace {
				t.Fatalf("the answer took %v, less than the grace: it tests nothing", m.took)
			}
		})
	}
}

// Once a request is read in full the client has nothing more to send, so a
// request that then waits, as the inbox does, is not ended by a read deadline.
func TestARequestReadInFullMayWait(t *testing.T) {
	for _, c := range []struct {
		method string
		h2     bool
	}{{"GET", false}, {"POST", false}, {"GET", true}, {"POST", true}} {
		method := c.method
		t.Run(protoName(c.h2)+" "+method, func(t *testing.T) {
			t.Parallel()
			ended := make(chan bool, 1)
			ts, client := pacedTest(t, waitPace, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					t.Error(err)
				}
				select {
				case <-r.Context().Done():
					ended <- true
				case <-time.After(4 * waitPace.readGrace):
					ended <- false
				}
			}), c.h2, false)
			var body io.Reader
			if method == "POST" {
				body = strings.NewReader(`{"waits": true}`)
			}
			req, _ := http.NewRequest(method, ts.URL, body)
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != 200 {
				t.Fatalf("answered %d", resp.StatusCode)
			}
			_ = resp.Body.Close()
			if <-ended {
				t.Fatal("a request read in full was ended while it waited")
			}
		})
	}
}

// S21: the server's own handler is paced: a file that trickles in is cut,
// and nothing of it stays on disk.
func TestATrickledUploadIsCutAndLeavesNothing(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	alpha.srv.setPace(testPace)
	stop := make(chan struct{})
	defer close(stop)
	const size = 4 << 20
	req, _ := http.NewRequest("POST", alpha.url("/api/v1/blobs?to="+url.QueryEscape(murad.address)),
		&trickle{chunk: 4 << 10, gap: 50 * time.Millisecond, left: size, stop: stop})
	req.ContentLength = size
	req.Header.Set("Authorization", "Bearer "+aylin.token)
	start := time.Now()
	resp, err := aylin.http.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Fatal("a trickled file was taken")
		}
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("a trickled file was read for %v", took)
	}
	files := filepath.Join(filepath.Dir(alpha.keyFile), "blobs")
	eventually(t, func() bool {
		left, err := os.ReadDir(files)
		return err == nil && len(left) == 0
	}, "a cut file left something on disk")
	// A file sent at once still goes.
	if id := aylin.upload(murad.address, bytes.Repeat([]byte{7}, 1<<20)); id == "" {
		t.Fatal("no file id")
	}
}

type inboxReply struct {
	status int
	envs   int
	took   time.Duration
}

// waitInbox asks for d's mail, waiting for it, and sends the answer on the
// returned channel.
func waitInbox(d *device) <-chan inboxReply {
	got := make(chan inboxReply, 1)
	go func() {
		start := time.Now()
		req, _ := http.NewRequest("GET", d.org.url("/api/v1/inbox?wait=1"), nil)
		req.Header.Set("Authorization", "Bearer "+d.token)
		resp, err := d.http.Do(req)
		if err != nil {
			got <- inboxReply{status: -1, took: time.Since(start)}
			return
		}
		defer resp.Body.Close()
		var res struct {
			Envelopes []json.RawMessage `json:"envelopes"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&res)
		got <- inboxReply{status: resp.StatusCode, envs: len(res.Envelopes), took: time.Since(start)}
	}()
	return got
}

func answered(t *testing.T, got <-chan inboxReply, within time.Duration) inboxReply {
	t.Helper()
	select {
	case a := <-got:
		return a
	case <-time.After(within):
		t.Fatalf("the inbox did not answer within %v", within)
		return inboxReply{}
	}
}

func stillWaiting(t *testing.T, got <-chan inboxReply, what string) {
	t.Helper()
	select {
	case a := <-got:
		t.Fatalf("%s: the inbox answered after %v with %d", what, a.took, a.status)
	default:
	}
}

// C82: when mohurd stops, an app waiting for mail is answered at once, not
// after its 25 seconds; until then the wait outlives any read deadline.
func TestStopAnswersAWaitingInbox(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	alpha.srv.setPace(waitPace)
	got := waitInbox(aylin)
	time.Sleep(4 * waitPace.readGrace)
	stillWaiting(t, got, "before the stop")
	alpha.srv.Stop()
	if a := answered(t, got, 2*time.Second); a.status != 200 || a.envs != 0 {
		t.Fatalf("stopping answered %d with %d envelopes", a.status, a.envs)
	}
	// One that asks after the stop is answered at once too.
	if a := answered(t, waitInbox(aylin), 2*time.Second); a.status != 200 {
		t.Fatalf("after the stop: %d", a.status)
	}
	alpha.srv.Stop()
}

// waits starts Wait and returns a channel closed when it returns.
func waits(s *Server) <-chan struct{} {
	waited := make(chan struct{})
	go func() {
		defer close(waited)
		s.Wait()
	}()
	return waited
}

func notYet(t *testing.T, waited <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-waited:
		t.Fatalf("Wait returned %s", what)
	case <-time.After(200 * time.Millisecond):
	}
}

func returnedNow(t *testing.T, waited <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-waited:
	case <-time.After(2 * time.Second):
		t.Fatalf("Wait did not return once %s ended", what)
	}
}

// C82: Wait returns only once every request being handled has ended, then
// only once the partner reads and the change notices they started have; a
// request that comes while it waits is turned away. Each is waited for on
// its own, so one cannot stand for another.
func TestWaitWaitsForRequestsAndTheWorkTheyStarted(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	s := alpha.srv
	requests := func() int {
		s.reqMu.Lock()
		defer s.reqMu.Unlock()
		return s.reqN
	}
	got := waitInbox(aylin)
	eventually(t, func() bool { return requests() == 1 }, "the inbox request was not counted")
	waited := waits(s)
	eventually(t, func() bool {
		s.reqMu.Lock()
		defer s.reqMu.Unlock()
		return s.reqClosed
	}, "Wait did not begin")
	if code, msg := murad.raw("GET", "/api/v1/contacts", nil); code != http.StatusServiceUnavailable || !strings.Contains(msg, "stopping") {
		t.Fatalf("a request while stopping: %d %s", code, msg)
	}
	notYet(t, waited, "while a request was being handled")
	s.Stop()
	answered(t, got, 2*time.Second)
	returnedNow(t, waited, "the request")
	if n := requests(); n != 0 {
		t.Fatalf("%d requests still counted", n)
	}

	for _, w := range []struct {
		what string
		wg   *sync.WaitGroup
	}{{"a partner read", &s.dirWork}, {"a change notice", &s.tellWork}} {
		w.wg.Add(1)
		waited := waits(s)
		notYet(t, waited, "while "+w.what+" was under way")
		w.wg.Done()
		returnedNow(t, waited, w.what)
	}
}

// C82: Run returns only once the held mail and owed notices it was sending
// have stopped, so the database is not closed under them. Each is waited
// for on its own, so one cannot stand for the other.
func TestRunReturnsOnlyOnceItsWorkEnds(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	s := alpha.srv
	for _, w := range []struct {
		what string
		wg   *sync.WaitGroup
	}{{"held mail", &s.heldWork}, {"owed notices", &s.owedWork}} {
		ctx, cancel := context.WithCancel(context.Background())
		var done atomic.Bool
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			<-ctx.Done()
			time.Sleep(200 * time.Millisecond)
			done.Store(true)
		}()
		ran := make(chan struct{})
		go func() {
			defer close(ran)
			s.Run(ctx)
		}()
		time.Sleep(100 * time.Millisecond)
		cancel()
		select {
		case <-ran:
		case <-time.After(5 * time.Second):
			t.Fatal("Run did not return")
		}
		if !done.Load() {
			t.Fatalf("Run returned before the %s being sent stopped", w.what)
		}
	}
}

type fakeAddr string

func (a fakeAddr) Network() string { return "tcp" }
func (a fakeAddr) String() string  { return string(a) }

type fakeConn struct {
	net.Conn
	from   string
	closed atomic.Int32
}

func (c *fakeConn) RemoteAddr() net.Addr { return fakeAddr(c.from) }
func (c *fakeConn) Close() error         { c.closed.Add(1); return nil }

type fakeListener struct {
	conns chan net.Conn
}

func (l *fakeListener) Accept() (net.Conn, error) {
	c, ok := <-l.conns
	if !ok {
		return nil, net.ErrClosed
	}
	return c, nil
}
func (l *fakeListener) Close() error   { return nil }
func (l *fakeListener) Addr() net.Addr { return fakeAddr("127.0.0.1:443") }

// counter opens connections from addresses on l and gives them back.
type counter struct {
	t    *testing.T
	l    *connLimiter
	open map[string][]*limitedConn
}

func newCounter(t *testing.T, most, share int) (*counter, *logBuffer) {
	logs := &logBuffer{}
	l := limitConnections(&fakeListener{}, slog.New(slog.NewTextHandler(logs, nil)), most, share)
	return &counter{t: t, l: l, open: map[string][]*limitedConn{}}, logs
}

// try opens up to n connections from addr and returns how many it got.
func (c *counter) try(addr string, n int) int {
	got := 0
	for range n {
		src, site := connSource(fakeAddr(addr))
		if !c.l.take(src, site) {
			break
		}
		c.open[addr] = append(c.open[addr], &limitedConn{Conn: &fakeConn{from: addr}, l: c.l, src: src, site: site})
		got++
	}
	return got
}

func (c *counter) want(addr string, n, want int) {
	c.t.Helper()
	if got := c.try(addr, n); got != want {
		c.t.Fatalf("%s: %d of %d opened, want %d (%d open)", addr, got, n, want, c.l.open)
	}
}

// end closes n of addr's connections.
func (c *counter) end(addr string, n int) {
	for range n {
		last := len(c.open[addr]) - 1
		_ = c.open[addr][last].Close()
		c.open[addr] = c.open[addr][:last]
	}
}

// S21: connections are limited in all, and by source: while there is room a
// source may open eight times its share, so an office behind one address
// works; once half are open a source past its share opens no more, so a few
// hosts cannot take every connection.
func TestConnectionsAreLimitedInAllAndBySource(t *testing.T) {
	c, _ := newCounter(t, 40, 2)
	c.want("198.51.100.7:1000", 20, 16)
	c.want("198.51.100.8:1000", 4, 4) // 20 open: half
	c.want("198.51.100.8:1001", 1, 0)
	c.want("198.51.100.7:1001", 1, 0)
	c.want("198.51.100.9:1000", 3, 2)
	for i := range 9 {
		c.want("192.0.2."+string(rune('1'+i))+":1", 2, 2)
	}
	if c.l.open != 40 {
		t.Fatalf("%d open", c.l.open)
	}
	c.want("203.0.113.1:1", 1, 0) // all are in use
	c.end("198.51.100.7:1000", 1)
	c.want("198.51.100.7:1002", 1, 0) // still past its share
	c.want("203.0.113.1:1", 2, 1)
	c.end("198.51.100.7:1000", 15)
	c.end("203.0.113.1:1", 1)
	c.end("198.51.100.9:1000", 2)
	if c.l.open != 22 {
		t.Fatalf("%d open", c.l.open)
	}
	c.end("198.51.100.8:1000", 3) // 19 open: below half
	c.want("198.51.100.7:1003", 20, 2)
	if len(c.l.by) != 11 {
		t.Fatalf("%d sources counted: %v", len(c.l.by), c.l.by)
	}
	for addr := range c.open {
		c.end(addr, len(c.open[addr]))
	}
	if c.l.open != 0 || len(c.l.by) != 0 {
		t.Fatalf("after every connection ended: %d open, %v", c.l.open, c.l.by)
	}
}

// S21: an IPv6 /64 is one source, as for the request limits; once half are
// open, a /48 opens at most eight shares, so a site cannot get round the
// share with addresses of its own. An IPv4 address written as IPv6 is that
// IPv4 address.
func TestIPv6ConnectionsCountBySlash64AndSite(t *testing.T) {
	c, _ := newCounter(t, 40, 2)
	c.want("[2001:db8:1:2::1]:1", 10, 10)
	c.want("[2001:db8:1:2::ffff%eth0]:2", 10, 6)
	c.want("[198.51.100.7]:1", 3, 3)
	c.want("[::ffff:198.51.100.7]:1", 1, 1) // 20 open: half
	c.want("198.51.100.7:1", 1, 0)
	c.want("[2001:db8:1:3::1]:1", 1, 0) // the /48 has 16
	c.want("[2001:db8:2:3::1]:1", 3, 2)
	c.end("[2001:db8:1:2::1]:1", 1)
	c.want("[2001:db8:1:3::1]:1", 2, 1)
	if n := c.l.by["2001:db8:1::/48"]; n != 16 {
		t.Fatalf("the site counts %d", n)
	}
}

// S21: mohurd's listener has the limits the documentation gives.
func TestTheConnectionLimitsAreAsDocumented(t *testing.T) {
	l, ok := LimitConnections(&fakeListener{}, slog.New(slog.DiscardHandler)).(*connLimiter)
	if !ok || l.most != 3072 || l.share != 64 {
		t.Fatalf("%+v", l)
	}
}

// S21: a connection past the limits is closed at once and the next is taken;
// refusals are logged once a minute, a connection gives its place back once
// however often it is closed, and the listener's errors pass through.
func TestARefusedConnectionIsClosedAtOnce(t *testing.T) {
	logs := &logBuffer{}
	fl := &fakeListener{conns: make(chan net.Conn, 4)}
	l := limitConnections(fl, slog.New(slog.NewTextHandler(logs, nil)), 1, 1)
	first, second, third, fourth := &fakeConn{from: "198.51.100.7:1"}, &fakeConn{from: "198.51.100.8:1"}, &fakeConn{from: "198.51.100.9:1"}, &fakeConn{from: "198.51.100.8:2"}
	fl.conns <- first
	got, err := l.Accept()
	if err != nil || got.RemoteAddr().String() != first.from {
		t.Fatalf("first: %v %v", got, err)
	}
	accepted := make(chan net.Conn, 1)
	go func() {
		c, _ := l.Accept()
		accepted <- c
	}()
	fl.conns <- second
	fl.conns <- third
	eventually(t, func() bool { return third.closed.Load() == 1 }, "a refused connection was not closed")
	_ = got.Close()
	_ = got.Close()
	fl.conns <- fourth
	select {
	case c := <-accepted:
		if c.RemoteAddr().String() != fourth.from {
			t.Fatalf("took %v", c.RemoteAddr())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a connection after a refusal was not taken")
	}
	if first.closed.Load() != 2 || second.closed.Load() != 1 || fourth.closed.Load() != 0 {
		t.Fatalf("closed: %d %d %d", first.closed.Load(), second.closed.Load(), fourth.closed.Load())
	}
	if l.open != 1 {
		t.Fatalf("%d open after a connection closed twice", l.open)
	}
	if n := strings.Count(logs.String(), "connections refused"); n != 1 {
		t.Fatalf("%d refusals logged: %s", n, logs)
	}
	close(fl.conns)
	if _, err := l.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("the listener's error: %v", err)
	}
}
