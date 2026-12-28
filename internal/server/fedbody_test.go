package server

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// A federation request names its body's hash in Mohur-Body, which its
// signature covers. The receiver checks the signature before it reads a byte
// of the body, and answers every refusal before it alike (S1, S2, S3). A
// sender older than this release names no hash and still works: its body is
// read first, bounded by the path, and large ones a few at a time.

// fedConn is a federation request sent by hand over a connection of its own,
// so a test chooses how much of the body goes, and when.
type fedConn struct {
	t    *testing.T
	conn *tls.Conn
	br   *bufio.Reader
	req  *http.Request
	body []byte
	sent int
}

// openFed sends target the headers of a request o signs for body, saying the
// body is length bytes long, and none of the body yet. mutate changes the
// headers before they go.
func openFed(t *testing.T, o, target *org, method, path string, body []byte, length int, mutate func(http.Header)) *fedConn {
	t.Helper()
	req, _ := http.NewRequest(method, target.url(path), nil)
	if err := o.srv.signRequest(req, target.domain, sha256Sum(body)); err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(req.Header)
	}
	l := target.lab
	host, _, _ := net.SplitHostPort(target.server)
	l.mu.Lock()
	addr := l.addrs[host]
	l.mu.Unlock()
	pool := x509.NewCertPool()
	pool.AddCert(l.ca)
	conn, err := tls.Dial("tcp", addr, &tls.Config{RootCAs: pool, ServerName: host, NextProtos: []string{"http/1.1"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	var head bytes.Buffer
	fmt.Fprintf(&head, "%s %s HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n", method, req.URL.RequestURI(), target.server, length)
	_ = req.Header.Write(&head)
	head.WriteString("\r\n")
	if _, err := conn.Write(head.Bytes()); err != nil {
		t.Fatal(err)
	}
	return &fedConn{t: t, conn: conn, br: bufio.NewReader(conn), req: req, body: body}
}

// send sends the next n bytes of the body.
func (c *fedConn) send(n int) {
	c.t.Helper()
	if _, err := c.conn.Write(c.body[c.sent : c.sent+n]); err != nil {
		c.t.Fatal(err)
	}
	c.sent += n
}

type fedReply struct {
	status int
	msg    string
	header http.Header
	took   time.Duration
}

// answer reads the answer, waiting at most within: status 0 when none came.
func (c *fedConn) answer(within time.Duration) fedReply {
	c.t.Helper()
	start := time.Now()
	_ = c.conn.SetReadDeadline(start.Add(within))
	resp, err := http.ReadResponse(c.br, c.req)
	if err != nil {
		return fedReply{took: time.Since(start)}
	}
	defer resp.Body.Close()
	var p Problem
	_ = json.NewDecoder(resp.Body).Decode(&p)
	return fedReply{status: resp.StatusCode, msg: p.Error, header: resp.Header, took: time.Since(start)}
}

// fedLab is alpha and beta, connected, with Aylin and Kamran chosen for each
// other, and gamma, whom beta never knew.
func fedLab(t *testing.T) (alpha, beta, gamma *org, aylin, kamran *device) {
	t.Helper()
	l := newLab(t)
	alpha, beta, gamma = l.start("alpha.e2e.test"), l.start("beta.e2e.test"), l.start("gamma.e2e.test")
	aylin = alpha.join(alpha.invite("aylin", "Aylin"), 200)
	kamran = beta.join(beta.invite("kamran", "Kamran"), 200)
	beta.invite("ceo", "Chief")
	connect(t, alpha, beta)
	alpha.access(beta.domain, []string{"aylin"}, 200)
	beta.access(alpha.domain, []string{"kamran"}, 200)
	quiet(t, alpha, beta)
	return alpha, beta, gamma, aylin, kamran
}

// blobsOn lists the files o keeps, finished or not.
func blobsOn(t *testing.T, o *org) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(filepath.Dir(o.keyFile), "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func nopBody(b []byte) io.ReadCloser { return io.NopCloser(bytes.NewReader(b)) }

func filePath(id, from, to string) string {
	return "/fed/v1/blobs/" + id + "?from=" + url.QueryEscape(from) + "&to=" + url.QueryEscape(to)
}

func TestAFederationRequestIsRefusedAlikeBeforeItsBodyIsRead(t *testing.T) {
	alpha, beta, gamma, aylin, kamran := fedLab(t)
	unsigned := func(h http.Header) { h.Set(hSig, randomB64(64, 0)) }
	asAlpha := func(h http.Header) { h.Set(hFrom, alpha.domain) }
	// Each says its body is 50 MiB and sends none of it: answered at once,
	// nothing was read. Each is refused in the same words, whether beta is
	// connected with the sender and whoever the file is for.
	for _, c := range []struct {
		name         string
		from         *org
		method, path string
		mutate       func(http.Header)
	}{
		{"a stranger's delivery", gamma, "POST", "/fed/v1/deliver", nil},
		{"a partner's delivery that is not signed", alpha, "POST", "/fed/v1/deliver", unsigned},
		{"a delivery by another in a partner's name", gamma, "POST", "/fed/v1/deliver", asAlpha},
		{"a file for someone chosen, not signed", alpha, "PUT", filePath(randomID(), aylin.address, kamran.address), unsigned},
		{"a file for someone not chosen, not signed", alpha, "PUT", filePath(randomID(), aylin.address, "ceo@"+beta.domain), unsigned},
		{"a file for no one, not signed", alpha, "PUT", filePath(randomID(), aylin.address, "nobody@"+beta.domain), unsigned},
		{"a file by another in a partner's name", gamma, "PUT", filePath(randomID(), aylin.address, kamran.address), asAlpha},
		{"a stranger's file", gamma, "PUT", filePath(randomID(), "leyla@"+gamma.domain, kamran.address), nil},
		{"a partner's notice that is not signed", alpha, "POST", "/fed/v1/disconnect", unsigned},
		{"a stranger's notice", gamma, "POST", "/fed/v1/disconnect", nil},
	} {
		got := openFed(t, c.from, beta, c.method, c.path, nil, 50<<20, c.mutate).answer(5 * time.Second)
		if got.status != http.StatusForbidden || got.msg != "Refused." || got.took > 2*time.Second {
			t.Errorf("%s: %d %q after %v; want 403 Refused. at once", c.name, got.status, got.msg, got.took)
		}
	}
	if left := blobsOn(t, beta); len(left) != 0 {
		t.Fatalf("files on disk: %v", left)
	}
	if c, err := beta.st.Connection(alpha.domain); err != nil || c.State != store.Connected {
		t.Fatalf("an unsigned notice changed the connection: %+v, %v", c, err)
	}

	// Signed, a file for someone not chosen is refused as such, still unread.
	got := openFed(t, alpha, beta, "PUT", filePath(randomID(), aylin.address, "ceo@"+beta.domain), nil, 50<<20, nil).answer(5 * time.Second)
	if got.status != http.StatusNotFound || got.took > 2*time.Second {
		t.Fatalf("a signed file for someone not chosen: %d after %v", got.status, got.took)
	}
	// A signed delivery larger than any is refused as too large, unread.
	got = openFed(t, alpha, beta, "POST", "/fed/v1/deliver", nil, maxMailBody+1, nil).answer(5 * time.Second)
	if got.status != http.StatusRequestEntityTooLarge || got.took > 2*time.Second {
		t.Fatalf("a signed delivery too large: %d after %v", got.status, got.took)
	}
	if len(kamran.inbox()) != 0 || len(blobsOn(t, beta)) != 0 {
		t.Fatal("something was kept")
	}
}

func TestASignedRequestIsTakenOnlyWithTheBodyItNamed(t *testing.T) {
	alpha, beta, gamma, aylin, kamran := fedLab(t)
	env := proto.Envelope{ID: randomID(), From: aylin.address, FromDevice: aylin.id, FromCert: aylin.cert, To: kamran.address, ToDevice: kamran.id, Type: 2,
		Body: randomB64(64, 0), Time: time.Now().Unix()}
	good, _ := json.Marshal(map[string]any{"envelopes": []proto.Envelope{env}})
	other := bytes.Replace(good, []byte(env.Body), []byte(randomB64(64, 0)), 1)

	// The hash named is not the body's: the signature covers another body.
	sentOther := func(r *http.Request) {
		r.Body, r.ContentLength = nopBody(other), int64(len(other))
	}
	if s := fedRaw(t, alpha, beta, "POST", "/fed/v1/deliver", good, sentOther); s != http.StatusForbidden {
		t.Fatalf("another body: %d", s)
	}
	// Naming the body sent instead breaks the signature.
	if s := fedRaw(t, alpha, beta, "POST", "/fed/v1/deliver", good, func(r *http.Request) {
		sentOther(r)
		r.Header.Set(hBody, proto.B64(sha256Sum(other)))
	}); s != http.StatusForbidden {
		t.Fatalf("another body, named: %d", s)
	}
	// A Mohur-Body that is not a SHA-256 in the one spelling is refused.
	sum := sha256Sum(good)
	for name, set := range map[string]func(http.Header){
		"not base64": func(h http.Header) { h.Set(hBody, "!!") },
		"too short":  func(h http.Header) { h.Set(hBody, proto.B64(sum[:16])) },
		"padded":     func(h http.Header) { h.Set(hBody, base64.URLEncoding.EncodeToString(sum)) },
		"standard base64": func(h http.Header) {
			h.Set(hBody, base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{0xff}, 32)))
		},
		"named twice": func(h http.Header) { h.Add(hBody, proto.B64(sum)) },
		"empty":       func(h http.Header) { h[hBody] = []string{""} },
	} {
		if s := fedRaw(t, alpha, beta, "POST", "/fed/v1/deliver", good, func(r *http.Request) { set(r.Header) }); s != http.StatusForbidden {
			t.Errorf("Mohur-Body %s: %d", name, s)
		}
	}
	if n := len(kamran.inbox()); n != 0 {
		t.Fatalf("kamran has %d envelopes", n)
	}
	// A request to connect sent with another body is not kept.
	if s := fedRaw(t, gamma, beta, "POST", "/fed/v1/connect", []byte("{}"), func(r *http.Request) {
		r.Body, r.ContentLength = nopBody([]byte("[]")), 2
	}); s != http.StatusForbidden {
		t.Fatalf("a request to connect with another body: %d", s)
	}
	if _, err := beta.st.Connection(gamma.domain); err == nil {
		t.Fatal("the request to connect was kept")
	}

	// A file signed for some bytes and sent with others is not kept.
	id, sealed := randomID(), bytes.Repeat([]byte{7}, 1<<20)
	swapped := bytes.Repeat([]byte{8}, 1<<20)
	if s := fedRaw(t, alpha, beta, "PUT", filePath(id, aylin.address, kamran.address), sealed, func(r *http.Request) {
		r.Body, r.ContentLength = nopBody(swapped), int64(len(swapped))
	}); s != http.StatusForbidden {
		t.Fatalf("a swapped file: %d", s)
	}
	if _, err := beta.st.Blob(id); err == nil || len(blobsOn(t, beta)) != 0 {
		t.Fatalf("a swapped file was kept: %v %v", err, blobsOn(t, beta))
	}
	// A signed file in the name of another organization's person is not.
	if s := fedRaw(t, alpha, beta, "PUT", filePath(id, "leyla@"+gamma.domain, kamran.address), sealed, nil); s != http.StatusForbidden {
		t.Fatalf("a file in another organization's name: %d", s)
	}
	if _, err := beta.st.Blob(id); err == nil {
		t.Fatal("a file in another organization's name was kept")
	}

	// Each path takes only the body it needs.
	for _, c := range []struct {
		method, path string
		body         []byte
	}{
		{"POST", "/fed/v1/changed", bytes.Repeat([]byte(" "), fedNotice+1)},
		{"POST", "/fed/v1/accept", bytes.Repeat([]byte(" "), fedNotice+1)},
		{"GET", "/fed/v1/directory", []byte("{}")},
	} {
		if s := fedRaw(t, alpha, beta, c.method, c.path, c.body, nil); s != http.StatusRequestEntityTooLarge {
			t.Errorf("%s %s with %d bytes: %d", c.method, c.path, len(c.body), s)
		}
		// Sent in chunks, its length is known only as it is read.
		if s := fedRaw(t, alpha, beta, c.method, c.path, c.body, func(r *http.Request) { r.ContentLength = -1 }); s != http.StatusRequestEntityTooLarge {
			t.Errorf("%s %s with %d bytes in chunks: %d", c.method, c.path, len(c.body), s)
		}
	}

	// The right ones still go.
	if s := fedRaw(t, alpha, beta, "PUT", filePath(id, aylin.address, kamran.address), sealed, nil); s != http.StatusOK {
		t.Fatalf("the file: %d", s)
	}
	if s := fedRaw(t, alpha, beta, "POST", "/fed/v1/deliver", good, nil); s != http.StatusOK {
		t.Fatalf("the delivery: %d", s)
	}
	if s := fedRaw(t, alpha, beta, "POST", "/fed/v1/changed", []byte("{}"), nil); s != http.StatusOK {
		t.Fatalf("a notice: %d", s)
	}
	if n := len(kamran.inbox()); n != 1 {
		t.Fatalf("kamran has %d envelopes", n)
	}
}

// older sends a request as Mohur 0.2.0 does: signed as this release signs,
// without Mohur-Body.
func older(r *http.Request) { r.Header.Del(hBody) }

func TestAnOlderSenderStillWorks(t *testing.T) {
	alpha, beta, _, aylin, kamran := fedLab(t)
	id, sealed := randomID(), bytes.Repeat([]byte{7}, 1<<20)
	if s := fedRaw(t, alpha, beta, "PUT", filePath(id, aylin.address, kamran.address), sealed, older); s != http.StatusOK {
		t.Fatalf("a file: %d", s)
	}
	env := proto.Envelope{ID: randomID(), From: aylin.address, FromDevice: aylin.id, FromCert: aylin.cert, To: kamran.address, ToDevice: kamran.id, Type: 2,
		Body: randomB64(64, 0), Time: time.Now().Unix(), Blobs: []string{id}}
	good, _ := json.Marshal(map[string]any{"envelopes": []proto.Envelope{env}})
	if s := fedRaw(t, alpha, beta, "POST", "/fed/v1/deliver", good, older); s != http.StatusOK {
		t.Fatalf("a delivery: %d", s)
	}
	if s := fedRaw(t, alpha, beta, "POST", "/fed/v1/changed", []byte("{}"), older); s != http.StatusOK {
		t.Fatalf("a notice: %d", s)
	}
	if s := fedRaw(t, alpha, beta, "GET", "/fed/v1/directory", nil, older); s != http.StatusOK {
		t.Fatalf("a read: %d", s)
	}
	if n := len(kamran.inbox()); n != 1 {
		t.Fatalf("kamran has %d envelopes", n)
	}

	// Its file is kept only once its signature checks and the person may
	// have it.
	for name, c := range map[string]struct {
		to     string
		mutate func(*http.Request)
		want   int
	}{
		"not signed":           {kamran.address, func(r *http.Request) { older(r); r.Header.Set(hSig, randomB64(64, 0)) }, http.StatusForbidden},
		"for someone unchosen": {"ceo@" + beta.domain, older, http.StatusNotFound},
	} {
		other := randomID()
		if s := fedRaw(t, alpha, beta, "PUT", filePath(other, aylin.address, c.to), sealed, c.mutate); s != c.want {
			t.Errorf("a file %s: %d", name, s)
		}
		if _, err := beta.st.Blob(other); err == nil {
			t.Errorf("a file %s was kept", name)
		}
	}
	if left := blobsOn(t, beta); len(left) != 1 || left[0] != id {
		t.Fatalf("files on disk: %v", left)
	}
	// Its bodies are bounded too.
	if s := fedRaw(t, alpha, beta, "POST", "/fed/v1/changed", bytes.Repeat([]byte(" "), fedNotice+1), older); s != http.StatusRequestEntityTooLarge {
		t.Fatalf("a long notice: %d", s)
	}
	// It is read before anything depends on a connection: one in a partner's
	// name and one in a stranger's wait alike for their bodies.
	for from, want := range map[string]int{alpha.domain: http.StatusOK, "delta.e2e.test": http.StatusForbidden} {
		c := openFed(t, alpha, beta, "POST", "/fed/v1/changed", []byte("{}"), 2, func(h http.Header) { h.Del(hBody); h.Set(hFrom, from) })
		if got := c.answer(300 * time.Millisecond); got.status != 0 {
			t.Fatalf("%s: answered %d before its body", from, got.status)
		}
		c.send(2)
		if got := c.answer(5 * time.Second); got.status != want {
			t.Fatalf("%s: %d, want %d", from, got.status, want)
		}
	}
}

// A file that names no hash is refused alike until its signature checks:
// whomever it is for, whoever it says it is from, whatever waits here from
// them, and whether the file is here already. Signed, it hears why (F2).
func TestNobodyLearnsWhoIsHereFromAFile(t *testing.T) {
	alpha, beta, gamma, aylin, kamran := fedLab(t)
	beta.join(beta.invite("hr", "Not Chosen"), 200)
	beta.join(beta.invite("left", "Left"), 200)
	beta.access(alpha.domain, []string{"kamran", "left"}, 200)
	beta.adminCall("people/remove", map[string]any{"username": "left", "erase": false}, nil, 200)
	quiet(t, alpha, beta)
	here := randomID()
	if s := fedRaw(t, alpha, beta, "PUT", filePath(here, aylin.address, kamran.address), []byte("here"), older); s != http.StatusOK {
		t.Fatalf("a file: %d", s)
	}
	ask := func(from *org, path string, body []byte, mutate func(http.Header)) fedReply {
		t.Helper()
		c := openFed(t, from, beta, "PUT", path, body, len(body), func(h http.Header) {
			h.Del(hBody)
			if mutate != nil {
				mutate(h)
			}
		})
		c.send(len(body))
		return c.answer(10 * time.Second)
	}
	unsigned := func(h http.Header) { h.Set(hSig, randomB64(64, 0)) }
	asAlpha := func(h http.Header) { h.Set(hFrom, alpha.domain) }
	sealed := bytes.Repeat([]byte{7}, 1000)
	small := store.FileLimits{Sender: 100, Partner: 1 << 40, Free: roomUnknown}
	full := store.FileLimits{Sender: 1 << 40, Partner: 100, Free: roomUnknown}
	short := store.FileLimits{Sender: 1 << 40, Partner: 1 << 40, Reserve: 1 << 20, Free: func() (uint64, bool) { return 1 << 20, true }}
	open := beta.st.FileLimits()
	logged := beta.logs.String()
	for limits, l := range map[string]store.FileLimits{"": open, ", past its sender's bound": small, ", past its partner's bound": full, ", with no room on the disk": short} {
		beta.st.SetFileLimits(l)
		for name, c := range map[string]struct {
			from   *org
			path   string
			mutate func(http.Header)
		}{
			"for someone chosen":                  {alpha, filePath(randomID(), aylin.address, kamran.address), unsigned},
			"for someone only invited":            {alpha, filePath(randomID(), aylin.address, "ceo@"+beta.domain), unsigned},
			"for someone here and not chosen":     {alpha, filePath(randomID(), aylin.address, "hr@"+beta.domain), unsigned},
			"for someone who left":                {alpha, filePath(randomID(), aylin.address, "left@"+beta.domain), unsigned},
			"for no one":                          {alpha, filePath(randomID(), aylin.address, "nobody@"+beta.domain), unsigned},
			"that is here":                        {alpha, filePath(here, aylin.address, kamran.address), unsigned},
			"by another in a partner's name":      {gamma, filePath(randomID(), aylin.address, kamran.address), asAlpha},
			"by another, for no one":              {gamma, filePath(randomID(), aylin.address, "nobody@"+beta.domain), asAlpha},
			"by an organization we do not know":   {gamma, filePath(randomID(), "leyla@"+gamma.domain, kamran.address), nil},
			"by a stranger, signed, for no one":   {gamma, filePath(randomID(), "leyla@"+gamma.domain, "nobody@"+beta.domain), nil},
			"signed for another file, for no one": {alpha, filePath(randomID(), aylin.address, "nobody@"+beta.domain), func(h http.Header) { h.Set(hNonce, randomID()) }},
		} {
			got := ask(c.from, c.path, sealed, c.mutate)
			if got.status != http.StatusForbidden || got.msg != "Refused." || got.header.Get(hConnection) != "" {
				t.Errorf("a file %s%s: %d %q", name, limits, got.status, got.msg)
			}
		}
	}
	if left := blobsOn(t, beta); len(left) != 1 || left[0] != here {
		t.Fatalf("files on disk: %v", left)
	}
	if said := strings.TrimPrefix(beta.logs.String(), logged); strings.Contains(said, alpha.domain) {
		t.Fatalf("a partner nobody checked was logged: %s", said)
	}

	// Signed, the partner hears what is so, and only then.
	for name, c := range map[string]struct {
		limits store.FileLimits
		to     string
		want   int
	}{
		"for someone chosen":              {open, kamran.address, http.StatusOK},
		"for someone here and not chosen": {open, "hr@" + beta.domain, http.StatusNotFound},
		"for someone only invited":        {open, "ceo@" + beta.domain, http.StatusNotFound},
		"for no one":                      {open, "nobody@" + beta.domain, http.StatusNotFound},
		"for no one, with no room":        {small, "nobody@" + beta.domain, http.StatusNotFound},
		"past its sender's bound":         {small, kamran.address, http.StatusServiceUnavailable},
		"past its partner's bound":        {full, kamran.address, http.StatusServiceUnavailable},
		"with no room on the disk":        {short, kamran.address, http.StatusServiceUnavailable},
	} {
		beta.st.SetFileLimits(c.limits)
		if got := ask(alpha, filePath(randomID(), aylin.address, c.to), sealed, nil); got.status != c.want {
			t.Errorf("a signed file %s: %d, want %d", name, got.status, c.want)
		}
	}
	// The same file again is taken as here, also when there is room for no
	// other.
	beta.st.SetFileLimits(small)
	if got := ask(alpha, filePath(here, aylin.address, kamran.address), []byte("here"), nil); got.status != http.StatusOK {
		t.Fatalf("a retry of a file that is here: %d", got.status)
	}
}

// olderReading counts the large bodies of older senders being read on o.
func olderReading(o *org) int {
	o.srv.olderMu.Lock()
	defer o.srv.olderMu.Unlock()
	return len(o.srv.olderBy)
}

func TestAnOlderSendersLargeBodiesAreReadAFewAtATime(t *testing.T) {
	alpha, beta, _, aylin, kamran := fedLab(t)
	stalled := bytes.Repeat([]byte{1}, 1<<20)
	// Each is signed by alpha, so only alpha's own may check.
	asOlder := func(from string) func(http.Header) {
		return func(h http.Header) { h.Del(hBody); h.Set(hFrom, from); h.Set(hSig, randomB64(64, 0)) }
	}
	busy := func(name, method, path, from string) {
		t.Helper()
		got := openFed(t, alpha, beta, method, path, stalled, len(stalled), asOlder(from)).answer(5 * time.Second)
		if got.status != http.StatusServiceUnavailable || got.msg != "Try again later." || got.took > 2*time.Second {
			t.Errorf("%s: %d %q after %v", name, got.status, got.msg, got.took)
		}
	}
	// A delivery that never finishes, in alpha's name, is the one read in
	// that name.
	first := openFed(t, alpha, beta, "POST", "/fed/v1/deliver", stalled, len(stalled), asOlder(alpha.domain))
	eventually(t, func() bool { return olderReading(beta) == 1 }, "the first body being read")
	busy("alpha again", "POST", "/fed/v1/deliver", alpha.domain)
	busy("alpha's file", "PUT", filePath(randomID(), aylin.address, kamran.address), alpha.domain)
	// With a file in a stranger's name, every read there is is taken.
	second := openFed(t, alpha, beta, "PUT", filePath(randomID(), "x@delta.e2e.test", kamran.address), stalled, len(stalled), asOlder("delta.e2e.test"))
	eventually(t, func() bool { return olderReading(beta) == olderReads }, "both bodies being read")
	for _, c := range []struct {
		name, method, path, from string
	}{
		{"a third sender", "POST", "/fed/v1/deliver", "epsilon.e2e.test"},
		{"a third sender's file", "PUT", filePath(randomID(), "x@epsilon.e2e.test", kamran.address), "epsilon.e2e.test"},
	} {
		busy(c.name, c.method, c.path, c.from)
	}
	// Small bodies are not held behind them.
	if s := fedRaw(t, alpha, beta, "POST", "/fed/v1/changed", []byte("{}"), older); s != http.StatusOK {
		t.Fatalf("an older sender's notice: %d", s)
	}
	// Nor is a sender that names its bodies: a message with a file goes.
	file := aylin.upload(kamran.address, bytes.Repeat([]byte{5}, 64<<10))
	aylin.sendFile(kamran, file, 200)
	eventually(t, func() bool { return len(kamran.inbox()) == 1 }, "the message with its file")
	if _, err := beta.st.Blob(file); err != nil {
		t.Fatalf("the file: %v", err)
	}

	// A body read in full gives its read back, and so does one cut off.
	first.send(len(stalled))
	if got := first.answer(5 * time.Second); got.status != http.StatusForbidden {
		t.Fatalf("the first, once read: %d", got.status)
	}
	_ = second.conn.Close()
	eventually(t, func() bool { return olderReading(beta) == 0 }, "every read given back")
	if left := blobsOn(t, beta); len(left) != 1 {
		t.Fatalf("files on disk: %v", left)
	}
	env := proto.Envelope{ID: randomID(), From: aylin.address, FromDevice: aylin.id, FromCert: aylin.cert, To: kamran.address, ToDevice: kamran.id, Type: 2,
		Body: randomB64(64, 0), Time: time.Now().Unix()}
	good, _ := json.Marshal(map[string]any{"envelopes": []proto.Envelope{env}})
	if s := fedRaw(t, alpha, beta, "POST", "/fed/v1/deliver", good, older); s != http.StatusOK {
		t.Fatalf("alpha's delivery once read again: %d", s)
	}
}

// A partner whose connection ended is told so over the hash it named, its
// body unread.
func TestAnEndedPartnerIsToldBeforeItsBodyIsRead(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	endQuietly(t, beta, alpha)
	for _, p := range []struct{ method, path string }{
		{"POST", "/fed/v1/deliver"},
		{"PUT", filePath(randomID(), aylin.address, kamran.address)},
	} {
		got := openFed(t, alpha, beta, p.method, p.path, nil, 50<<20, nil).answer(5 * time.Second)
		if got.status != http.StatusForbidden || got.header.Get(hConnection) != connectionNone || got.took > 2*time.Second {
			t.Errorf("%s: %d %q after %v", p.path, got.status, got.header.Get(hConnection), got.took)
		}
	}
	if left := blobsOn(t, beta); len(left) != 0 {
		t.Fatalf("files on disk: %v", left)
	}
}

// The sender names every body it signs.
func TestASignedRequestNamesItsBody(t *testing.T) {
	alpha := newLab(t).start("alpha.e2e.test")
	body := []byte(`{"envelopes":[]}`)
	req, _ := http.NewRequest("POST", "https://mohur.beta.e2e.test/fed/v1/deliver", bytes.NewReader(body))
	if err := alpha.srv.signRequest(req, "beta.e2e.test", sha256Sum(body)); err != nil {
		t.Fatal(err)
	}
	if got := req.Header.Values(hBody); len(got) != 1 || got[0] != proto.B64(sha256Sum(body)) {
		t.Fatalf("Mohur-Body %q", got)
	}
}
