package server

import (
	"errors"
	"net/http"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// A partner whose connection ended here, without hearing it, would be refused
// like anyone unknown, which reads the same as a clock off by minutes: it
// would hold mail for 30 days and stay connected. A request it signs with the
// key it had is answered that there is no connection, with hConnection on
// the 403 an older Mohur expects; anyone without that key is refused as
// before, so no one else learns whom we were connected with.
const (
	hConnection    = "Mohur-Connection"
	connectionNone = "none"
)

// A request to connect is checked from the asker's domain before anything
// else, and a stranger's server is reached only at a public address on port
// 443 (discover.Stranger). An asker elsewhere, as on a private network, is
// told so with hConnection on the 403: its request stays, and the partner's
// admin adding it connects both.
const connectionAdd = "add"

// addAnswer reports whether a partner's answer says it cannot check us from
// a request, and its admin adds us instead.
func addAnswer(resp *http.Response) bool {
	return resp.StatusCode == http.StatusForbidden && fromMohur(resp) && resp.Header.Get(hConnection) == connectionAdd
}

// addFirst reports whether a partner answered our request so. Sending it
// again does not help: the partner's admin adds us.
func addFirst(err error) bool {
	var fe *fedError
	return errors.As(err, &fe) && fe.add
}

// noConnection answers a federation request from a domain we have no
// connection with, over the body hash f names: its body is never read here.
func (s *Server) noConnection(w http.ResponseWriter, r *http.Request, f fedRequest) {
	keys, err := s.st.EndedKeys(f.from)
	if err != nil {
		fail(w, http.StatusForbidden, "Refused.")
		return
	}
	older := false
	for _, k := range keys {
		key, err := proto.PublicKey(k)
		if err != nil {
			continue
		}
		ok, old := s.fedSigned(r, f, key)
		if ok {
			o, _, _ := s.org()
			s.log.Info("told a former partner there is no connection", "partner", f.from)
			w.Header().Set(hConnection, connectionNone)
			fail(w, http.StatusForbidden, "There is no connection between "+o.Domain+" and "+f.from+".")
			return
		}
		older = older || old
	}
	s.refuseSigned(w, older)
}

// endedAnswer reports whether a partner's answer says it has no connection
// with us. A later release says so as this one does.
func endedAnswer(resp *http.Response) bool {
	return resp.StatusCode == http.StatusForbidden && fromMohur(resp) && resp.Header.Get(hConnection) == connectionNone
}

// endedThere reports whether a partner answered that it has no connection
// with us: the end of the connection never reached us. It is final.
func endedThere(err error) bool {
	var fe *fedError
	return errors.As(err, &fe) && fe.ended
}

// endHere ends our side of a connection the partner no longer has, as its
// notice would have, while it is still the connection the request went for.
func (s *Server) endHere(c store.Connection) {
	now, err := s.st.Connection(c.Domain)
	if err != nil || now.State != store.Connected || now.Created != c.Created || now.Key != c.Key {
		return
	}
	if err := s.st.Disconnect(c.Domain); err != nil {
		return
	}
	s.retryDone(c.Domain)
	s.readAgain(c.Domain)
	s.changed()
	s.log.Warn("connection removed: the partner has no connection with us", "partner", c.Domain)
}
