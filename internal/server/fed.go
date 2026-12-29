package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/denyfirst/mohur/internal/discover"
	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// Federation requests carry these headers; the signature covers the method,
// path, both organizations, time, nonce and a hash of the body.
const (
	hFrom  = "Mohur-From"
	hTo    = "Mohur-To"
	hTime  = "Mohur-Time"
	hNonce = "Mohur-Nonce"
	hSig   = "Mohur-Signature"
)

// hFed is on every federation answer of a server that signs under
// proto.ContextFed (v2, several devices per person), and hFedMin names the
// oldest signing it takes, so a later release can say it no longer takes
// ours. A refusal without hFed, in the words every release before 0.2.0
// refuses with, comes from an older server, which cannot check our
// signatures: its admin must update Mohur, and our mail for it waits until
// then.
const (
	hFed       = "Mohur-Fed"
	hFedMin    = "Mohur-Fed-Min"
	fedVersion = "2"
	fedMin     = "2"
)

// fedRoute marks a federation answer as this version's, with this server's
// time as the request came, so a partner whose clock is off can tell.
func (s *Server) fedRoute(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(hFed, fedVersion)
		w.Header().Set(hFedMin, fedMin)
		w.Header().Set(hTime, strconv.FormatInt(s.now().Unix(), 10))
		h(w, r)
	}
}

func fedFields(method, path, from, to, at, nonce string, bodyHash []byte) []string {
	return []string{method, path, from, to, at, nonce, proto.B64(bodyHash)}
}

func (s *Server) signRequest(req *http.Request, to string, bodyHash []byte) error {
	o, key, ok := s.org()
	if !ok {
		return errors.New("not set up")
	}
	at := strconv.FormatInt(s.now().Unix(), 10)
	nonce := randomID()
	req.Header.Set(hFrom, o.Domain)
	req.Header.Set(hTo, to)
	req.Header.Set(hTime, at)
	req.Header.Set(hNonce, nonce)
	req.Header.Set(hBody, proto.B64(bodyHash))
	req.Header.Set(hSig, proto.Sign(key, proto.ContextFed, fedFields(req.Method, req.URL.RequestURI(), o.Domain, to, at, nonce, bodyHash)...))
	return nil
}

// fedError is a partner's answer other than 200. A 404 means the partner has
// no one at that address whom we may reach; trying again will not help.
type fedError struct {
	partner string
	status  int
	msg     string
	// older is set when the partner refused us as Mohur from before
	// several devices does; newer when it said it no longer takes our
	// signing. ended is set when it has no connection with us (endedThere).
	older bool
	newer bool
	ended bool
	// add is set when the partner cannot check us from a request, as our
	// server is not at a public address on port 443 (addFirst).
	add bool
	// clock is set when the partner refused us while its clock and ours
	// differ by more than proto.FedClockSkew.
	clock bool
}

func (e *fedError) Error() string {
	return fmt.Sprintf("%s answered %d: %s", e.partner, e.status, e.msg)
}

func unreachablePerson(err error) bool {
	var fe *fedError
	return errors.As(err, &fe) && fe.status == http.StatusNotFound
}

// partnerOlder reports whether a partner refused us because it runs an older
// Mohur. Such a refusal is waitable: the mail goes once its admin updates.
func partnerOlder(err error) bool {
	var fe *fedError
	return errors.As(err, &fe) && fe.older
}

// partnerNewer reports whether a partner refused us because it no longer
// takes requests signed as this version signs them: this server's admin must
// update. The mail waits as for an older partner.
func partnerNewer(err error) bool {
	var fe *fedError
	return errors.As(err, &fe) && fe.newer
}

// clockOff reports whether a partner refused us because its clock and ours
// differ too much. The mail waits until an admin puts one right.
func clockOff(err error) bool {
	var fe *fedError
	return errors.As(err, &fe) && fe.clock
}

// requestsFull reports whether a partner refused our connection request
// because too many requests wait there.
func requestsFull(err error) bool {
	var fe *fedError
	return errors.As(err, &fe) && fe.status == http.StatusTooManyRequests
}

// answered reads a partner's answer: what it shows of the partner's Mohur is
// kept for the Partners page, and anything but 200 comes back as a fedError.
// msg names the refusal when its body does not.
func (s *Server) answered(c store.Connection, resp *http.Response, msg string) error {
	var body []byte
	if resp.StatusCode != http.StatusOK {
		body, _ = io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	}
	version, certain := answerVersion(resp, body)
	if certain {
		s.setVersion(c.Domain, version)
	}
	off, seen := s.clockSeen(c.Domain, resp)
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	if msg == "" {
		var p Problem
		_ = json.Unmarshal(body, &p)
		msg = p.Error
	}
	fe := &fedError{partner: c.Domain, status: resp.StatusCode, msg: msg, older: version == store.VersionOlder,
		newer: version == store.VersionNewer, ended: endedAnswer(resp), add: addAnswer(resp),
		clock: seen && resp.StatusCode == http.StatusForbidden && time.Duration(abs(off))*time.Second > proto.FedClockSkew}
	if fe.ended {
		s.endHere(c)
	}
	return fe
}

// answerVersion says what an answer shows of the partner's Mohur, and
// whether that is certain. An answer from this version or a later one says
// so in hFed; a later one that no longer takes our signing says so in
// hFedMin. An older Mohur refuses a signature it cannot check with 403 and
// exactly {"error":"Refused."}, and has no hFed. Anything else, such as a
// proxy's or a firewall's answer, shows nothing certain (C61, C155).
func answerVersion(resp *http.Response, body []byte) (string, bool) {
	if fromMohur(resp) {
		least, err := strconv.Atoi(resp.Header.Get(hFedMin))
		if ours, _ := strconv.Atoi(fedVersion); err == nil && least > ours {
			return store.VersionNewer, true
		}
		return "", true
	}
	if resp.StatusCode != http.StatusForbidden || len(resp.Header.Values(hFed)) > 0 {
		return "", false
	}
	if mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return "", false
	}
	var p struct {
		Error string `json:"error"`
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil || p.Error != "Refused." || d.More() {
		return "", false
	}
	return store.VersionOlder, true
}

// fromMohur reports whether an answer comes from this version of Mohur or a
// later one, whatever number a later one gives (C155).
func fromMohur(resp *http.Response) bool {
	v, err := strconv.Atoi(resp.Header.Get(hFed))
	ours, _ := strconv.Atoi(fedVersion)
	return err == nil && v >= ours
}

// clockSeen keeps how far a partner's clock is from ours, as its answer
// shows: its time as our request came, minus the time we signed in it, give
// or take the trip. A minute or more is kept, and less forgets it; an answer
// that is not Mohur's, or has no time (0.2.0), changes nothing. Times are
// Unix seconds, so time zones never count; only a clock that is wrong does.
func (s *Server) clockSeen(domain string, resp *http.Response) (int64, bool) {
	if !fromMohur(resp) || resp.Request == nil {
		return 0, false
	}
	theirs, err := strconv.ParseInt(resp.Header.Get(hTime), 10, 64)
	ours, err2 := strconv.ParseInt(resp.Request.Header.Get(hTime), 10, 64)
	if err != nil || err2 != nil || theirs <= 0 || ours <= 0 {
		return 0, false
	}
	off := theirs - ours
	s.mu.Lock()
	was, had := s.clocks[domain]
	keep := abs(off) >= 60
	if keep {
		s.clocks[domain] = off
	} else {
		delete(s.clocks, domain)
	}
	s.mu.Unlock()
	switch {
	case keep && (!had || minutes(was) != minutes(off)):
		s.log.Warn("partner's clock differs from this server's", "partner", domain, "seconds", off,
			"refused", time.Duration(abs(off))*time.Second > proto.FedClockSkew)
	case !keep && had:
		s.log.Info("partner's clock agrees with this server's again", "partner", domain)
	}
	return off, true
}

// clockOffBy reports how far a partner's clock was from ours at its last
// answer, when that was a minute or more.
func (s *Server) clockOffBy(domain string) (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	off, ok := s.clocks[domain]
	return off, ok
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// minutes rounds seconds to whole minutes, for the journal.
func minutes(seconds int64) int64 {
	if seconds < 0 {
		return -minutes(-seconds)
	}
	return (seconds + 30) / 60
}

// setVersion keeps what a partner's Mohur is, and says so in the journal when
// that changes.
func (s *Server) setVersion(domain, version string) {
	changed, err := s.st.SetVersion(domain, version)
	switch {
	case err != nil:
		s.log.Warn("partner version not kept", "partner", domain, "err", err)
	case !changed:
	case version == store.VersionOlder:
		s.log.Warn("partner runs an older Mohur: its admin must update", "partner", domain)
	case version == store.VersionNewer:
		s.log.Warn("partner runs a newer Mohur that no longer takes this server's requests: update Mohur here", "partner", domain)
	default:
		s.log.Info("partner takes this server's requests", "partner", domain)
	}
}

// mustUpdate reports whether a partner's last certain answer, or a request
// it signed, came from an older Mohur.
func (s *Server) mustUpdate(domain string) bool {
	c, err := s.st.Connection(domain)
	return err == nil && c.Version == store.VersionOlder
}

// localError is a failure on this server before anything reached the partner,
// such as a file that is no longer here. Trying again will not help.
type localError struct{ err error }

func (e localError) Error() string { return e.err.Error() }
func (e localError) Unwrap() error { return e.err }

// waitable reports whether mail a partner did not take may go later: the
// partner could not be reached, failed or was busy, or refused our signature,
// which its admin may accept again or a clock put right may mend. Every other
// answer is final.
func waitable(err error) bool {
	if errors.As(err, new(localError)) {
		return false
	}
	var fe *fedError
	if !errors.As(err, &fe) {
		return true
	}
	switch fe.status {
	case http.StatusForbidden, http.StatusRequestTimeout, http.StatusTooManyRequests:
		return true
	}
	return fe.status >= 500
}

// refusedForGood reports whether a partner refused a request as malformed or
// too large, which no later try changes.
func refusedForGood(err error) bool {
	var fe *fedError
	return errors.As(err, &fe) && (fe.status == http.StatusBadRequest || fe.status == http.StatusRequestEntityTooLarge)
}

// cause is what went wrong with a request, without the address it was for.
func cause(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}

// noAnswer is why a request to a partner got no answer that can be read. It
// goes into the log, and the request's address names who sent a file to whom
// or whose keys were asked for. So it says the method, the partner's server
// and the cause, and none of what the cause quotes: Go quotes what the
// partner sent, such as a redirect that repeats the address (C133).
type noAnswer struct {
	req *http.Request
	err error
}

var quoted = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

func (e noAnswer) Error() string {
	return e.req.Method + " " + e.req.URL.Host + ": " + quoted.ReplaceAllString(cause(e.err).Error(), "(left out)")
}
func (e noAnswer) Unwrap() error { return e.err }

// refusalOf is what the log calls a partner's refusal of a request that is
// about people, in place of the partner's own words, which could name them.
// It is empty for a request between organizations, whose words help an admin.
func refusalOf(path string) string {
	switch p, _, _ := strings.Cut(path, "?"); p {
	case "/fed/v1/keys":
		return "the request for keys was refused"
	case "/fed/v1/deliver":
		return "the mail was refused"
	}
	return ""
}

// fedCall sends a signed JSON request to a partner and decodes its answer.
func (s *Server) fedCall(ctx context.Context, c store.Connection, method, path string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return localError{err}
		}
	}
	// The partner's server was verified by discovery: a name under its domain,
	// over HTTPS, and the dialer refuses private addresses unless the operator
	// allowed them. The path is always one of ours.
	req, err := http.NewRequestWithContext(ctx, method, "https://"+c.Server+path, bytes.NewReader(body)) // #nosec G704 -- verified partner server, see above
	if err != nil {
		return localError{cause(err)}
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	h := sha256.Sum256(body)
	if err := s.signRequest(req, c.Domain, h[:]); err != nil {
		return localError{err}
	}
	resp, err := s.disc.Client().Do(req) // #nosec G704 -- verified partner server
	if err != nil {
		return noAnswer{req, err}
	}
	defer resp.Body.Close()
	if err := s.answered(c, resp, refusalOf(path)); err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, answerLimit(path))).Decode(out); err != nil {
		return noAnswer{req, err}
	}
	return nil
}

// forward sends envelopes and their files to a partner, files first. Every
// envelope of a message names the same files, and each goes once. Whoever
// calls it frees the files once the envelopes are delivered.
func (s *Server) forward(ctx context.Context, c store.Connection, envs []proto.Envelope) error {
	files := blobsOf(envs)
	if len(files) > 0 {
		if err := s.takesFiles(ctx, c); err != nil {
			return err
		}
	}
	for _, id := range files {
		if err := s.putBlob(ctx, c, id, nil); err != nil {
			return err
		}
	}
	err := s.deliver(ctx, c, envs)
	if err != nil && len(files) > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		// The files took the time of this try: that says nothing of the partner.
		return fileWaits{err}
	}
	return err
}

// takesFiles asks a partner that ran an older Mohur something small before a
// file goes to it: an older Mohur takes a whole file before it refuses it, so
// a file goes once the partner answers as this version does.
func (s *Server) takesFiles(ctx context.Context, c store.Connection) error {
	if !s.mustUpdate(c.Domain) {
		return nil
	}
	return s.fedCall(ctx, c, "GET", "/fed/v1/directory", nil, nil)
}

// deliver sends envelopes to a partner that has their files.
func (s *Server) deliver(ctx context.Context, c store.Connection, envs []proto.Envelope) error {
	return s.fedCall(ctx, c, "POST", "/fed/v1/deliver", map[string]any{"envelopes": envs}, nil)
}

// blobsOf lists the files envelopes name, each once, in order.
func blobsOf(envs []proto.Envelope) []string {
	var out []string
	seen := map[string]bool{}
	for _, e := range envs {
		for _, id := range e.Blobs {
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

// fileWaits is a file a partner did not take now, though its server answers:
// it has no room for that file, or the file did not go in the time of the try.
// What names it waits, with what was sent after it in the same conversation;
// everything else for the partner goes (F3).
type fileWaits struct{ error }

func (e fileWaits) Unwrap() error { return e.error }

func onlyFile(err error) bool { return errors.As(err, new(fileWaits)) }

// A file goes to a partner for as long as it moves: one that did not for
// fileQuiet is given up for now. A partner takes a file no slower than its pace
// allows (defaultPace), 54 minutes for the largest, so none goes for longer.
const (
	fileQuiet = time.Minute
	fileMost  = 55 * time.Minute
)

// moving reads a file as it is sent, and puts off its end each time it moved.
type moving struct {
	r     io.Reader
	end   *time.Timer
	quiet time.Duration
}

func (m moving) Read(b []byte) (int, error) {
	m.end.Reset(m.quiet)
	return m.r.Read(b)
}

// putBlob sends a partner one file. It asks first (Expect), so a partner that
// has the file already, or has no room for it, says so before any of it goes.
// takes, when set, is called once the partner asks for the file.
func (s *Server) putBlob(ctx context.Context, c store.Connection, id string, takes func()) error {
	b, err := s.st.Blob(id)
	if err != nil {
		return localError{err}
	}
	f, err := s.st.OpenBlob(id)
	if err != nil {
		return localError{err}
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return localError{err}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return localError{err}
	}
	try, stop := context.WithTimeout(ctx, fileMost)
	defer stop()
	quiet := time.Duration(s.fileQuiet.Load())
	end := time.AfterFunc(quiet, stop)
	defer end.Stop()
	if takes != nil {
		try = httptrace.WithClientTrace(try, &httptrace.ClientTrace{Got100Continue: takes})
	}
	path := "/fed/v1/blobs/" + id + "?from=" + b.From + "&to=" + b.To
	req, err := http.NewRequestWithContext(try, "PUT", "https://"+c.Server+path, moving{f, end, quiet})
	if err != nil {
		return localError{cause(err)}
	}
	req.ContentLength = b.Size
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Expect", "100-continue")
	if err := s.signRequest(req, c.Domain, h.Sum(nil)); err != nil {
		return localError{err}
	}
	// The client's own time is for requests that take minutes at most.
	client := *s.disc.Client()
	client.Timeout = 0
	resp, err := client.Do(req) // #nosec G704 -- verified partner server, as in fedCall
	if err != nil {
		err = noAnswer{req, err}
		if try.Err() != nil {
			return fileWaits{err}
		}
		return err
	}
	defer resp.Body.Close()
	err = s.answered(c, resp, "a file was refused")
	if resp.StatusCode == http.StatusServiceUnavailable && fromMohur(resp) && !partnerNewer(err) {
		return fileWaits{err}
	}
	return err
}

// fedRequest is what a federation request's headers say. sum is the SHA-256
// of its body: the one the sender named in Mohur-Body, or, from a sender
// older than this release, the one its body was read for.
type fedRequest struct {
	from, path, at, nonce, sig string
	sum                        []byte
}

// Why fedHeaders refused a request.
var (
	errFedHeaders = errors.New("refused")
	errFedClock   = errors.New("clocks differ")
)

// fedHeaders checks the parts of a federation request that need no key: it
// is addressed to us, it is recent, its nonce is shaped as one and a body
// hash it names is a SHA-256.
func (s *Server) fedHeaders(r *http.Request) (fedRequest, error) {
	o, _, ok := s.org()
	if !ok {
		return fedRequest{}, errFedHeaders
	}
	f := fedRequest{from: r.Header.Get(hFrom), path: r.URL.RequestURI(), at: r.Header.Get(hTime), nonce: r.Header.Get(hNonce), sig: r.Header.Get(hSig)}
	if d, err := proto.Domain(f.from); err != nil || d != f.from || f.from == o.Domain || r.Header.Get(hTo) != o.Domain || !proto.ID(f.nonce) {
		return fedRequest{}, errFedHeaders
	}
	sum, err := bodySum(r)
	if err != nil {
		return fedRequest{}, errFedHeaders
	}
	f.sum = sum
	at, err := strconv.ParseInt(f.at, 10, 64)
	if err != nil {
		return fedRequest{}, errFedHeaders
	}
	if s.now().Sub(time.Unix(at, 0)).Abs() > proto.FedClockSkew {
		return fedRequest{}, errFedClock
	}
	return f, nil
}

// refuseHeaders answers a request fedHeaders refused. One whose time is too
// far from ours is told why, as its server's clock or ours is wrong; the
// answer's Mohur-Time shows by how much (C162). Anything else is refused.
func refuseHeaders(w http.ResponseWriter, err error) {
	if errors.Is(err, errFedClock) {
		fail(w, http.StatusForbidden, "Refused: the clocks of this server and yours differ by more than five minutes.")
		return
	}
	fail(w, http.StatusForbidden, "Refused.")
}

// fedSigned checks a request's signature over the body hash f names, and
// that its nonce is new. A request signed the way servers before several
// devices sign is not taken; older reports it, so the sender can be told to
// update instead of only refused.
func (s *Server) fedSigned(r *http.Request, f fedRequest, key ed25519.PublicKey) (ok, older bool) {
	o, _, _ := s.org()
	fields := fedFields(r.Method, f.path, f.from, o.Domain, f.at, f.nonce, f.sum)
	if proto.Verify(key, f.sig, proto.ContextFed, fields...) {
		return s.st.FreshNonce(f.nonce), false
	}
	return false, proto.Verify(key, f.sig, proto.ContextFedV1, fields...)
}

// signedBody reads the body of a request whose signature checked over the
// hash it named, at most limit bytes, and refuses it unless it is that body:
// the signature does not cover any other.
func signedBody(w http.ResponseWriter, r *http.Request, f fedRequest, limit int64) ([]byte, bool) {
	body, status := readFedBody(r, limit)
	if status != 0 {
		fail(w, status, "Refused.")
		return nil, false
	}
	if !bytes.Equal(sum256(body), f.sum) {
		fail(w, http.StatusForbidden, "Refused.")
		return nil, false
	}
	return body, true
}

// refuseSigned answers a request whose signature did not check. An older
// server hears 503, so it keeps its mail and tries again, with words for its
// admin; anyone else is refused.
func (s *Server) refuseSigned(w http.ResponseWriter, older bool) {
	if older {
		fail(w, http.StatusServiceUnavailable, s.updateWords())
		return
	}
	fail(w, http.StatusForbidden, "Refused.")
}

// updateWords ask an older partner's admin to update. Its server writes them
// in its journal only, so the Partners page here gives them to our admin to
// pass on (C151); they read right in either place.
func (s *Server) updateWords() string {
	o, _, _ := s.org()
	return o.Name + " (" + o.Domain + ") runs a newer version of Mohur. Update Mohur on your server to the latest release to keep writing with them. Until then, messages between your people and theirs wait at most 30 days."
}

// fedConnect receives a connection request. The sender is not yet known, so
// it is verified from its domain the same way our admin verifies partners.
func (s *Server) fedConnect(w http.ResponseWriter, r *http.Request) {
	f, err := s.fedHeaders(r)
	if err != nil {
		refuseHeaders(w, err)
		return
	}
	if !s.allow(r, "fed-connect", 30) {
		fail(w, http.StatusForbidden, "Refused.")
		return
	}
	named := f.sum != nil
	if !named {
		body, status := readFedBody(r, fedNotice)
		if status != 0 {
			fail(w, status, "Refused.")
			return
		}
		f.sum = sum256(body)
	}
	doc, err := s.lookupAsker(r, f)
	switch {
	case errors.Is(err, discover.ErrBusy):
		// Nothing of it shows on our Partners page, so the journal says it.
		s.mu.Lock()
		now := s.limits.take("log|strangers", s.now(), 1, s.log)
		s.mu.Unlock()
		if now {
			s.log.Warn("connection request put off: too many organizations are looked up now; it is sent again", "partner", f.from)
		}
		fail(w, http.StatusServiceUnavailable, "Try again later.")
		return
	case errors.Is(err, discover.ErrNotPublic):
		o, _, _ := s.org()
		w.Header().Set(hConnection, connectionAdd)
		fail(w, http.StatusForbidden, o.Domain+" cannot check your organization from a request: your server is not at a public address on port 443. Ask its admin to add your organization on their Partners page.")
		return
	case err != nil:
		fail(w, http.StatusForbidden, "Your organization could not be verified: "+discoverMessage(err))
		return
	}
	key, _ := proto.PublicKey(doc.Key)
	// A request an older server signed with the key its domain shows is
	// kept, so our admin sees it, and that server is told to update (C150).
	ok, older := s.fedSigned(r, f, key)
	if !ok && (!older || !s.st.FreshNonce(f.nonce)) {
		s.refuseSigned(w, older)
		return
	}
	if named {
		if _, ok := signedBody(w, r, f, fedNotice); !ok {
			return
		}
	}
	c, err := s.st.Asked(doc)
	if errors.Is(err, store.ErrTooMany) {
		s.log.Info("connection request refused: too many waiting", "partner", f.from)
		fail(w, http.StatusTooManyRequests, "Too many connection requests are waiting here.")
		return
	}
	if err != nil {
		fail(w, http.StatusConflict, "Refused.")
		return
	}
	switch c.State {
	case store.Connected:
		// The answer says so, and an accept follows for an asker that does
		// not read answers (Mohur 0.2.0) (C47).
		s.owe(c, store.OweAccept, false)
		s.retryDone(c.Domain)
		s.changed()
	case store.KeyChanged:
		// It asks with another key: it set up its server again. Paused
		// until our admin accepts the key; it keeps its request (C49).
		s.changed()
		s.log.Warn("partner asked with a new key; connection paused", "partner", f.from)
	}
	switch {
	case older:
		s.setVersion(c.Domain, store.VersionOlder)
	case c.Version == store.VersionOlder:
		// It signed as this version does: it updated.
		s.setVersion(c.Domain, "")
	}
	if older {
		s.log.Info("connection request from an older Mohur kept", "partner", f.from, "state", c.State)
		o, _, _ := s.org()
		fail(w, http.StatusServiceUnavailable, o.Name+" ("+o.Domain+") runs a newer version of Mohur and has your request. Update Mohur on this server to connect with them.")
		return
	}
	s.log.Info("connection request received", "partner", f.from, "state", c.State)
	writeJSON(w, http.StatusOK, map[string]any{"state": c.State})
}

// lookupAsker verifies the organization asking to connect from its domain.
// Anyone can ask, so the lookup is a stranger's: it reaches only a public
// address on port 443, a few at a time and one for each source (S10, S54,
// F23). A partner our admin added asking with the key we know it by is looked
// up as our admin's own lookups are, as it may be on the same private
// network. The key is checked first, so no one else learns whom our admin
// added.
func (s *Server) lookupAsker(r *http.Request, f fedRequest) (proto.OrgDoc, error) {
	if c, err := s.st.Connection(f.from); err == nil && c.State != store.Incoming && s.signedBy(r, f, c.Key) {
		return s.disc.Lookup(r.Context(), f.from)
	}
	return s.disc.Stranger(r.Context(), lookupSource(r), f.from)
}

// signedBy reports whether a request is signed with key, as this version or
// an older one signs, without taking its nonce.
func (s *Server) signedBy(r *http.Request, f fedRequest, key string) bool {
	k, err := proto.PublicKey(key)
	if err != nil {
		return false
	}
	o, _, _ := s.org()
	fields := fedFields(r.Method, f.path, f.from, o.Domain, f.at, f.nonce, f.sum)
	return proto.Verify(k, f.sig, proto.ContextFed, fields...) || proto.Verify(k, f.sig, proto.ContextFedV1, fields...)
}

// fed wraps handlers for partners we already know: the signature must verify
// with the pinned key, and the connection must be in a state the path allows.
// The body, at most limit bytes, is read once the signature checks over the
// hash its sender named. A sender older than this release names none: its
// body is read first, before anything depends on whether a connection
// exists, so every refusal before the signature reads alike (S3).
func (s *Server) fed(limit int64, h func(http.ResponseWriter, *http.Request, store.Connection, []byte)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, err := s.fedHeaders(r)
		if err != nil {
			refuseHeaders(w, err)
			return
		}
		named := f.sum != nil
		var body []byte
		if !named {
			done, err := s.olderRead(f.from, limit)
			if err != nil {
				fail(w, http.StatusServiceUnavailable, "Try again later.")
				return
			}
			defer done()
			var status int
			if body, status = readFedBody(r, limit); status != 0 {
				fail(w, status, "Refused.")
				return
			}
			f.sum = sum256(body)
		}
		c, err := s.st.Connection(f.from)
		if errors.Is(err, store.ErrNotFound) {
			s.noConnection(w, r, f)
			return
		}
		if err != nil {
			fail(w, http.StatusForbidden, "Refused.")
			return
		}
		key, err := proto.PublicKey(c.Key)
		if err != nil {
			fail(w, http.StatusForbidden, "Refused.")
			return
		}
		if ok, older := s.fedSigned(r, f, key); !ok {
			if older && s.st.FreshNonce(f.nonce) {
				s.setVersion(c.Domain, store.VersionOlder)
			}
			s.refuseSigned(w, older)
			return
		}
		if !allowedState(r.URL.Path, c.State) {
			fail(w, http.StatusForbidden, "Refused.")
			return
		}
		// It signed as this version does: it updated.
		if c.Version == store.VersionOlder {
			s.setVersion(c.Domain, "")
		}
		if named {
			// Mail is read only once there is room for it. An older sender's
			// was read already, a few at a time (olderRead).
			if limit > fedNotice {
				give, ok := s.fedMail.take(r.Context(), c.Domain, bodySize(r), s.log)
				if !ok {
					fail(w, http.StatusServiceUnavailable, "Try again later.")
					return
				}
				defer give()
			}
			var ok bool
			if body, ok = signedBody(w, r, f, limit); !ok {
				return
			}
		}
		h(w, r, c, body)
	}
}

func allowedState(path, state string) bool {
	switch path {
	case "/fed/v1/accept":
		return state == store.Outgoing || state == store.Connected
	case "/fed/v1/disconnect":
		return state != store.KeyChanged
	default:
		return state == store.Connected
	}
}

func (s *Server) fedAccept(w http.ResponseWriter, _ *http.Request, c store.Connection, _ []byte) {
	if _, err := s.st.Accepted(c.Domain); err != nil {
		fail(w, http.StatusConflict, "Refused.")
		return
	}
	s.changed()
	s.log.Info("connection accepted by partner", "partner", c.Domain)
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *Server) fedDisconnect(w http.ResponseWriter, _ *http.Request, c store.Connection, _ []byte) {
	_ = s.st.Disconnect(c.Domain)
	s.retryDone(c.Domain)
	s.readAgain(c.Domain)
	s.changed()
	s.log.Info("connection removed by partner", "partner", c.Domain)
	writeJSON(w, http.StatusOK, map[string]any{})
}

// fedChanged is a partner telling us its people changed. Its cached list is
// marked old but kept, for when the partner cannot be read, and read again;
// our apps are woken once that read ends (refreshPartner).
func (s *Server) fedChanged(w http.ResponseWriter, r *http.Request, c store.Connection, _ []byte) {
	if !s.allow(r, "fed-changed", 60) {
		fail(w, http.StatusTooManyRequests, "Refused.")
		return
	}
	_ = s.st.StaleDirectory(c.Domain)
	s.refreshPartner(c)
	writeJSON(w, http.StatusOK, map[string]any{})
}

// fedDirectory gives a partner only the people here who may write with it,
// and those who could when they left, with a signed departure each.
func (s *Server) fedDirectory(w http.ResponseWriter, _ *http.Request, c store.Connection, _ []byte) {
	people := s.localPeopleFor(c)
	for _, d := range s.departuresFor(c.Domain) {
		people = append(people, proto.Person{Address: d.Address, Name: d.Name, Devices: []proto.DeviceCert{}, Left: &d})
	}
	writeJSON(w, http.StatusOK, people)
}

func (s *Server) fedKeys(w http.ResponseWriter, r *http.Request, c store.Connection, _ []byte) {
	user := r.URL.Query().Get("user")
	named, ok := namedDevices(r.URL.Query())
	if !proto.Username(user) || !ok {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	if !c.Allows(user) {
		if s.leftFor(user, c) {
			fail(w, http.StatusGone, "Refused.")
			return
		}
		fail(w, http.StatusNotFound, "Refused.")
		return
	}
	b, err := s.takeKeys(user, wanted(named, 0), "partner|"+c.Domain, keysPerPartner)
	if err != nil {
		fail(w, http.StatusNotFound, "Refused.")
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (s *Server) fedDeliver(w http.ResponseWriter, _ *http.Request, c store.Connection, body []byte) {
	var in struct {
		Envelopes envelopeList `json:"envelopes"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || len(in.Envelopes) == 0 || len(in.Envelopes) > proto.MaxEnvelopesSend {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	o, _, _ := s.org()
	key, _ := proto.PublicKey(c.Key)
	for _, e := range in.Envelopes {
		_, fromDomain, ferr := proto.Address(e.From)
		_, toDomain, _ := proto.Address(e.To)
		if e.CheckShape() != nil || ferr != nil || fromDomain != c.Domain || toDomain != o.Domain || !proto.ID(e.ID) ||
			e.FromCert.Check(key, c.Domain) != nil || e.FromCert.Address != e.From || e.FromCert.Device != e.FromDevice {
			fail(w, http.StatusBadRequest, "Refused.")
			return
		}
		if toUser, _, _ := proto.Address(e.To); !c.Allows(toUser) {
			if s.leftFor(toUser, c) {
				fail(w, http.StatusGone, "Refused.")
				return
			}
			fail(w, http.StatusNotFound, "Refused.")
			return
		}
		for _, id := range e.Blobs {
			b, err := s.st.Blob(id)
			if err != nil || b.From != e.From || b.To != e.To {
				fail(w, http.StatusBadRequest, "Refused.")
				return
			}
		}
	}
	// The partner says when its server took the message. Mail that waited
	// there for us to be reachable waits here only for the rest of its 30
	// days, and mail whose time is over is taken and dropped. So is mail for
	// a device that was removed, or for a person between devices: the
	// partner cannot know yet, and its next directory read leaves the device
	// out. All of it is stored or none, so a partner that tries again sends
	// nothing twice.
	mail := make([]store.Mail, len(in.Envelopes))
	for i, e := range in.Envelopes {
		sent := time.Unix(e.Time, 0)
		e.Time = s.now().Unix()
		mail[i] = store.Mail{Env: e, Sent: sent}
	}
	got, full, err := s.st.EnqueueAll(mail, false)
	if err != nil {
		// This server failing, such as a full disk, passes: the partner keeps
		// its mail and tries again.
		s.log.Warn("mail from a partner could not be stored", "partner", c.Domain, "err", err)
		fail(w, http.StatusServiceUnavailable, "Try again later.")
		return
	}
	if len(full) > 0 {
		// No device of someone here has room for more from this sender: none of
		// them is being opened, or the sender or the partner floods them. The
		// log names the partner and not the person, as both would say who
		// writes with whom.
		s.mu.Lock()
		now := s.limits.take("log|mail|"+c.Domain, s.now(), 1, s.log)
		s.mu.Unlock()
		if now {
			s.log.Warn("mail from a partner left out: every device of a person here has too much waiting, in all or from that sender or partner", "partner", c.Domain)
		}
	}
	for _, user := range got {
		s.notify(user)
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// errAnswered is a file whose sender was refused, and told so.
var errAnswered = errors.New("answered")

// fedBlob receives an encrypted file from a partner. Its signature is checked
// over the hash the sender named before a byte of the file is read, and the
// file is recorded only if it is the one that hash names. A sender older than
// 0.3.0 names none: its file is read whole to learn that hash, as one of
// olderReads, and recorded only once the signature covers it and the partner
// may send it. Until then every refusal is the same, whomever the file is for
// and whatever waits here (F2).
func (s *Server) fedBlob(w http.ResponseWriter, r *http.Request) {
	f, err := s.fedHeaders(r)
	if err != nil {
		refuseHeaders(w, err)
		return
	}
	o, _, _ := s.org()
	id, from, to := r.PathValue("id"), r.URL.Query().Get("from"), r.URL.Query().Get("to")
	_, fromDomain, ferr := proto.Address(from)
	toUser, toDomain, terr := proto.Address(to)
	if !proto.ID(id) || ferr != nil || terr != nil || fromDomain != f.from || toDomain != o.Domain || r.ContentLength > proto.MaxBlob {
		fail(w, http.StatusForbidden, "Refused.")
		return
	}
	take := func(sum []byte) error {
		f.sum = sum
		if !s.fedBlobFrom(w, r, f, toUser) {
			return errAnswered
		}
		return nil
	}
	if f.sum != nil {
		if take(f.sum) != nil {
			return
		}
		if _, err := s.st.Blob(id); err == nil {
			// A retry of a file we already have. A sender that waits to be asked
			// for the file is answered at once, and sends none of it again. One
			// that does not, on HTTP/1, is read to the end, or the answer could
			// be lost as the connection closes on what it still sends.
			if r.ProtoMajor < 2 && r.Header.Get("Expect") == "" {
				_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, proto.MaxBlob))
			}
			s.sameBlob(w, id, from, to)
			return
		}
		_, err = s.st.PutBlobSum(id, from, to, r.ContentLength, http.MaxBytesReader(w, r.Body, proto.MaxBlob), f.sum)
	} else {
		done, busy := s.olderRead(f.from, proto.MaxBlob)
		if busy != nil {
			fail(w, http.StatusServiceUnavailable, "Try again later.")
			return
		}
		defer done()
		err = s.olderBlob(id, from, to, r.ContentLength, http.MaxBytesReader(w, r.Body, proto.MaxBlob), take)
	}
	switch {
	case errors.Is(err, errAnswered):
	case errors.Is(err, store.ErrExists):
		// It was here, or another try of the same file was stored while this
		// one came.
		s.sameBlob(w, id, from, to)
	case errors.Is(err, store.ErrHash):
		// The signature does not cover this file.
		fail(w, http.StatusForbidden, "Refused.")
	case errors.Is(err, store.ErrNotHere):
		// The person it is for left while it came.
		fail(w, http.StatusNotFound, "Refused.")
	case filesFull(err):
		// The partner, whose signature was checked, keeps the file and tries
		// again, once files here went.
		s.fileRefused(err, f.from)
		fail(w, http.StatusServiceUnavailable, "Try again later.")
	case errors.Is(err, store.ErrStorage):
		// This server failing passes: the partner keeps the file and tries
		// again. It is not named, as its signature may not be checked yet.
		s.log.Warn("a file from a partner could not be stored", "err", err)
		fail(w, http.StatusServiceUnavailable, "Try again later.")
	case err != nil:
		fail(w, http.StatusBadRequest, "Refused.")
	default:
		writeJSON(w, http.StatusOK, map[string]any{})
	}
}

// fedBlobFrom checks who sends a file, over the body hash f names, and that
// they may send one to the person here named to. It answers the request itself
// when they may not.
func (s *Server) fedBlobFrom(w http.ResponseWriter, r *http.Request, f fedRequest, to string) bool {
	c, err := s.st.Connection(f.from)
	if errors.Is(err, store.ErrNotFound) {
		s.noConnection(w, r, f)
		return false
	}
	key, kerr := proto.PublicKey(c.Key)
	if err != nil || kerr != nil {
		fail(w, http.StatusForbidden, "Refused.")
		return false
	}
	if ok, older := s.fedSigned(r, f, key); !ok {
		s.refuseSigned(w, older)
		return false
	}
	if c.State != store.Connected {
		fail(w, http.StatusForbidden, "Refused.")
		return false
	}
	if p, err := s.st.Person(to); err != nil || p.State != store.Active || !c.Allows(to) {
		fail(w, http.StatusNotFound, "Refused.")
		return false
	}
	return true
}

// olderBlob stores the file of a sender that named no hash. take is given the
// file's hash once it was read whole, and before anything is recorded or told.
func (s *Server) olderBlob(id, from, to string, size int64, body io.Reader, take func(sum []byte) error) error {
	if _, err := s.st.Blob(id); err != nil {
		_, err := s.st.PutBlobChecked(id, from, to, size, body, take)
		return err
	}
	// A retry of a file we already have.
	h := sha256.New()
	if _, err := io.Copy(h, body); err != nil {
		return store.ErrRefused
	}
	if err := take(h.Sum(nil)); err != nil {
		return err
	}
	return store.ErrExists
}

// filesFull reports whether a file was refused for one of the bounds on
// files; the sender may try again once files here went.
func filesFull(err error) bool {
	return errors.Is(err, store.ErrSenderFiles) || errors.Is(err, store.ErrPartnerFiles) || errors.Is(err, store.ErrNoRoom)
}

// sameBlob answers a partner sending a file we already have: taken when it
// is the same one, refused otherwise.
func (s *Server) sameBlob(w http.ResponseWriter, id, from, to string) {
	if b, err := s.st.Blob(id); err == nil && b.From == from && b.To == to {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	fail(w, http.StatusConflict, "Refused.")
}
