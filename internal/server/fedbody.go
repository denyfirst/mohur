package server

import (
	"crypto/sha256"
	"errors"
	"io"
	"net/http"

	"github.com/denyfirst/mohur/internal/proto"
)

// hBody carries the SHA-256 of a federation request's body, the hash its
// signature already covers. A receiver checks the signature from it before it
// reads a byte of the body, so a sender that cannot sign costs nothing but
// its headers (S1, S2). Releases before this one do not send it, and take
// requests that carry it as before.
const hBody = "Mohur-Body"

// The most a federation request's body may hold on each path: nothing for a
// read, an empty object for a notice, up to proto.MaxEnvelopesSend envelopes
// for a delivery (maxFedBody) and one file for a blob (proto.MaxBlob).
const (
	fedNoBody  = 0
	fedNotice  = 64
	maxFedBody = 2 * proto.MaxEnvelopesSend * proto.MaxBody
)

// readFedBody reads a request's body, at most limit bytes. Too large is 413;
// a body cut off is 400.
func readFedBody(r *http.Request, limit int64) ([]byte, int) {
	if r.ContentLength > limit {
		return nil, http.StatusRequestEntityTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	switch {
	case err != nil:
		return nil, http.StatusBadRequest
	case int64(len(body)) > limit:
		return nil, http.StatusRequestEntityTooLarge
	}
	return body, 0
}

func sum256(b []byte) []byte {
	h := sha256.Sum256(b)
	return h[:]
}

// bodySum reads Mohur-Body: nil when the sender left it out, as releases
// before this one do, and an error when it is not a SHA-256.
func bodySum(r *http.Request) ([]byte, error) {
	v := r.Header.Values(hBody)
	if len(v) == 0 {
		return nil, nil
	}
	b, err := proto.UnB64(v[0])
	if len(v) > 1 || err != nil || len(b) != sha256.Size {
		return nil, errFedHeaders
	}
	return b, nil
}

// olderReads is how many requests that leave Mohur-Body out may have a large
// body read at once. Such a body is read before its signature can be checked,
// so deliveries and files from an older sender are read one at a time for each
// partner it claims to be and olderReads at a time in all: whoever claims to
// be a partner holds at most that much memory and disk. Every other body is a
// few bytes.
const olderReads = 2

// errOlderBusy is an older sender's large body arriving while olderReads are
// being read. It is answered 503, which every release waits on and tries
// again.
var errOlderBusy = errors.New("busy")

// olderRead takes one of the olderReads for a request from a sender that left
// Mohur-Body out, claiming to be from; done gives it back.
func (s *Server) olderRead(from string, limit int64) (done func(), err error) {
	if limit <= fedNotice {
		return func() {}, nil
	}
	s.olderMu.Lock()
	defer s.olderMu.Unlock()
	if len(s.olderBy) >= olderReads || s.olderBy[from] {
		return nil, errOlderBusy
	}
	s.olderBy[from] = true
	return func() {
		s.olderMu.Lock()
		delete(s.olderBy, from)
		s.olderMu.Unlock()
	}, nil
}
