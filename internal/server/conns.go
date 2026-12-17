package server

import (
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// pace is how slowly a request may move (S21): once past its grace, its body
// must come, and its answer be taken, at rate bytes a second on average. A
// 100 MB file on a slow line still goes; a client that trickles or stops is
// cut, so it cannot hold a connection.
type pace struct {
	rate       int64
	readGrace  time.Duration
	writeGrace time.Duration
}

// defaultPace gives an answer more grace than a body: the inbox waits up to
// 25 seconds before it answers.
var defaultPace = pace{rate: 32 << 10, readGrace: 30 * time.Second, writeGrace: 60 * time.Second}

// paceChunk is the most of a read's buffer that counts toward its deadline,
// so a large buffer gives a trickling client no more time.
const paceChunk = 64 << 10

// due is when n bytes must have moved, for a request that started at start.
func (p pace) due(start time.Time, grace time.Duration, n int64) time.Time {
	return start.Add(grace + time.Duration(n)*time.Second/time.Duration(p.rate))
}

func (s *Server) setPace(p pace) { s.pace.Store(&p) }

// paced sets each request's read and write deadlines from the bytes it moved
// so far. Once a request is read in full, nothing more is read until it is
// answered, so it has no read deadline: a request that waits, as the inbox
// does, is not ended by one. The answer's clock starts when the body was
// last read, so a large file sent slowly is still answered; while the body
// comes the answer's deadline stays after the body's, as an HTTP/2 stream
// whose write deadline passes is ended whole. Answers recorded in memory,
// as some tests do, have no deadlines.
func (s *Server) paced(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		q := &pacer{p: *s.pace.Load(), rc: http.NewResponseController(w), start: now, heard: now}
		if r.Body == nil || r.Body == http.NoBody {
			_ = q.rc.SetReadDeadline(time.Time{})
			_ = q.rc.SetWriteDeadline(q.p.due(q.heard, q.p.writeGrace, 0))
		} else {
			q.reading(0)
			r.Body = &pacedBody{body: r.Body, q: q}
		}
		h.ServeHTTP(&pacedWriter{ResponseWriter: w, q: q}, r)
	})
}

// pacer keeps one request's deadlines.
type pacer struct {
	p  pace
	rc *http.ResponseController

	mu    sync.Mutex
	start time.Time
	// heard is when the body was last read, where the answer's clock starts.
	heard         time.Time
	read, written int64
}

// reading sets the deadlines for a read of up to k bytes.
func (q *pacer) reading(k int) {
	due := q.p.due(q.start, q.p.readGrace, q.read+int64(min(k, paceChunk)))
	_ = q.rc.SetReadDeadline(due)
	_ = q.rc.SetWriteDeadline(due.Add(q.p.writeGrace))
}

type pacedBody struct {
	body io.ReadCloser
	q    *pacer
}

func (b *pacedBody) Read(buf []byte) (int, error) {
	q := b.q
	q.mu.Lock()
	q.reading(len(buf))
	q.mu.Unlock()
	k, err := b.body.Read(buf)
	q.mu.Lock()
	defer q.mu.Unlock()
	q.read += int64(k)
	q.heard = time.Now()
	// Go's HTTP/1 server clears the read deadline too when a body ends; this
	// keeps a request read in full free of one whatever the server does.
	if err == io.EOF {
		_ = q.rc.SetReadDeadline(time.Time{})
	}
	if err != nil {
		_ = q.rc.SetWriteDeadline(q.p.due(q.heard, q.p.writeGrace, q.written))
	}
	return k, err
}

func (b *pacedBody) Close() error { return b.body.Close() }

type pacedWriter struct {
	http.ResponseWriter
	q *pacer
}

func (w *pacedWriter) Write(b []byte) (int, error) {
	q := w.q
	q.mu.Lock()
	_ = q.rc.SetWriteDeadline(q.p.due(q.heard, q.p.writeGrace, q.written+int64(len(b))))
	q.mu.Unlock()
	k, err := w.ResponseWriter.Write(b)
	q.mu.Lock()
	q.written += int64(k)
	q.mu.Unlock()
	return k, err
}

// Unwrap lets http.ResponseController reach the connection.
func (w *pacedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// tracked counts the requests being handled, so Wait can wait for them. One
// that comes once Wait began gets 503.
func (s *Server) tracked(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.reqMu.Lock()
		if s.reqClosed {
			s.reqMu.Unlock()
			w.Header().Set("Connection", "close")
			fail(w, http.StatusServiceUnavailable, "The server is stopping. Try again in a minute.")
			return
		}
		s.reqN++
		s.reqMu.Unlock()
		defer func() {
			s.reqMu.Lock()
			s.reqN--
			if s.reqN == 0 {
				s.reqIdle.Broadcast()
			}
			s.reqMu.Unlock()
		}()
		h.ServeHTTP(w, r)
	})
}

// Stop answers the inbox requests that wait, at once: mohurd is stopping.
func (s *Server) Stop() {
	s.stopOnce.Do(func() { close(s.stopping) })
}

// Wait waits, once the HTTP server stopped taking requests, for those still
// being handled, then for the partner reads and change notices they started
// (C82). Run waits for its own work.
func (s *Server) Wait() {
	s.reqMu.Lock()
	s.reqClosed = true
	for s.reqN > 0 {
		s.reqIdle.Wait()
	}
	s.reqMu.Unlock()
	s.dirWork.Wait()
	s.tellWork.Wait()
}

// MaxConnections is how many connections mohurd keeps open at once: a file
// each, with as many again for the files they move, inside the 8,192 the
// service may open (LimitNOFILE in scripts/install.sh).
const MaxConnections = 3072

// crowdedShare is how many connections a source (an IPv4 address or an IPv6
// /64) may open once half of the limit is open; while there is room it may
// open eight times as many, so an office behind one address keeps working.
// Once crowded, an IPv6 /48, one site's addresses, may open eight times the
// share too, so a site cannot get round the share with addresses of its
// own (S21).
const crowdedShare = 64

// LimitConnections counts the connections ln accepts, by source, and closes
// at once those past the limits.
func LimitConnections(ln net.Listener, log *slog.Logger) net.Listener {
	return limitConnections(ln, log, MaxConnections, crowdedShare)
}

func limitConnections(ln net.Listener, log *slog.Logger, most, share int) *connLimiter {
	return &connLimiter{Listener: ln, log: log, most: most, share: share, by: map[string]int{}}
}

type connLimiter struct {
	net.Listener
	log         *slog.Logger
	most, share int

	mu   sync.Mutex
	open int
	// by counts the connections of each source and of each IPv6 site.
	by map[string]int
	// said is when a refusal was last logged.
	said time.Time
}

func (l *connLimiter) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		src, site := connSource(c.RemoteAddr())
		if l.take(src, site) {
			return &limitedConn{Conn: c, l: l, src: src, site: site}, nil
		}
		_ = c.Close()
	}
}

// take counts a new connection from src, in site, unless it is past a limit.
func (l *connLimiter) take(src, site string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	crowded := 2*l.open >= l.most
	fromSource, fromSite := 8*l.share, l.most
	if crowded {
		fromSource, fromSite = l.share, 8*l.share
	}
	why := ""
	switch {
	case l.open >= l.most:
		why = "all are in use"
	case l.by[src] >= fromSource:
		why = "the source has its share"
	case site != "" && l.by[site] >= fromSite:
		why = "the source's site has its share"
	}
	if why != "" {
		if now := time.Now(); now.Sub(l.said) >= time.Minute {
			l.said = now
			l.log.Warn("connections refused: "+why, "open", l.open, "source", src, "fromSource", l.by[src])
		}
		return false
	}
	l.open++
	l.by[src]++
	if site != "" {
		l.by[site]++
	}
	return true
}

func (l *connLimiter) give(src, site string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open--
	for _, k := range []string{src, site} {
		if k == "" {
			continue
		}
		if l.by[k]--; l.by[k] <= 0 {
			delete(l.by, k)
		}
	}
}

type limitedConn struct {
	net.Conn
	l         *connLimiter
	src, site string
	once      sync.Once
}

func (c *limitedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { c.l.give(c.src, c.site) })
	return err
}

// connSource is who a connection counts against, as for the request limits,
// and for IPv6 also its /48.
func connSource(a net.Addr) (src, site string) {
	var host string
	if a != nil {
		host = a.String()
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
	}
	src = sourceKey(host)
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip = ip.Unmap().WithZone(""); ip.Is6() {
			site = netip.PrefixFrom(ip, 48).Masked().String()
		}
	}
	return src, site
}
