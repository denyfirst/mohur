package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/denyfirst/mohur/internal/store"
)

// What we owe a partner that could not be reached (store.Owed) is sent again
// from the hold loop: after 30 seconds, then after twice as long each time,
// at most every ten minutes, for 30 days. A notice goes only while it still
// fits our state, so one that something newer made moot is dropped unsent.
const (
	owedFirst = 30 * time.Second
	owedMost  = 10 * time.Minute
	tellTry   = 10 * time.Second // how long a notice may take
)

// noticeRefused reports whether a partner's Mohur refused a notice for
// good: it will not take it however often it is sent.
func noticeRefused(err error) bool {
	var fe *fedError
	return errors.As(err, &fe) && fe.status == http.StatusConflict
}

// askPartner sends our request to connect and reads the answer: a partner
// that had asked us too answers connected, and so are we then. It returns
// the connection as it stands after, and the partner's state: key-changed
// when it knew us by another key and waits for its admin to accept ours.
func (s *Server) askPartner(ctx context.Context, c store.Connection) (now store.Connection, theirs string, err error) {
	var ans struct {
		State string `json:"state"`
	}
	err = s.fedCall(ctx, c, "POST", "/fed/v1/connect", struct{}{}, &ans)
	if addFirst(err) {
		if c.State == store.Connected {
			c = s.withdrawn(c)
		}
		if err := s.st.RequestNeedsAdd(c); err != nil {
			s.log.Warn("request not marked", "partner", c.Domain, "err", err)
		}
		return c, "", err
	}
	if err != nil {
		return c, "", err
	}
	switch ans.State {
	case store.Connected:
		now, err := s.st.Accepted(c.Domain)
		if err != nil {
			return c, ans.State, nil
		}
		s.retryDone(c.Domain)
		s.changed()
		s.log.Info("connection made: the partner had asked too", "partner", c.Domain)
		return now, ans.State, nil
	case store.Incoming, store.KeyChanged:
		if c.State == store.Connected {
			if c = s.withdrawn(c); c.State == store.Connected {
				return c, ans.State, nil
			}
			// An acceptance of the partner's that came while we stood
			// connected changed nothing here. Asked once more, a partner
			// that accepted meanwhile answers connected.
			again, state, err := s.askPartner(ctx, c)
			if err != nil {
				s.owe(c, store.OweConnect, true)
				return c, ans.State, nil
			}
			return again, state, nil
		}
		if err := s.st.RequestTaken(c); err != nil {
			s.log.Warn("request not marked", "partner", c.Domain, "err", err)
		}
	}
	return c, ans.State, nil
}

// withdrawn follows a partner that had withdrawn the request on which we
// stand connected (store.Ask), and returns the connection as it is then.
func (s *Server) withdrawn(c store.Connection) store.Connection {
	now, err := s.st.RequestWithdrawn(c)
	if err != nil {
		return c
	}
	s.changed()
	s.log.Info("the partner had withdrawn its request: ours waits for its admin", "partner", c.Domain)
	return now
}

// sendNotice sends a partner the notice what about connection c.
func (s *Server) sendNotice(ctx context.Context, c store.Connection, what string) error {
	switch what {
	case store.OweConnect:
		_, _, err := s.askPartner(ctx, c)
		return err
	case store.OweAccept:
		return s.fedCall(ctx, c, "POST", "/fed/v1/accept", struct{}{}, nil)
	default:
		return s.fedCall(ctx, c, "POST", "/fed/v1/disconnect", struct{}{}, nil)
	}
}

// tell sends a partner an acceptance or the end of a connection now, and
// reports whether it arrived, or the partner has no connection with us to
// tell. Otherwise it is owed and sent again. A Mohur takes both from any
// partner it knows, so none is refused for good.
//
// The end of a request the partner no longer has, as it went unanswered for
// as long as it is kept or was never kept, is sent this once: it would refuse
// that as it refuses anyone it does not know, however often it came.
func (s *Server) tell(ctx context.Context, c store.Connection, what string) bool {
	ctx, cancel := context.WithTimeout(ctx, tellTry)
	err := s.sendNotice(ctx, c, what)
	cancel()
	if err == nil || endedThere(err) {
		// Arrived, or the partner has no connection left to tell.
		return true
	}
	if what == store.OweDisconnect && c.State == store.Outgoing && (c.AddUs || c.Unanswered(s.now())) {
		return true
	}
	s.log.Warn("notice not delivered; it is sent again", "partner", c.Domain, "notice", what, "err", err)
	s.owe(c, what, true)
	return false
}

// owe records a notice owed to c's partner. later waits the first while
// before the next try, as after a try that just failed.
func (s *Server) owe(c store.Connection, what string, later bool) {
	if err := s.st.Owe(c, what); err != nil {
		s.log.Warn("owed notice could not be saved", "partner", c.Domain, "notice", what, "err", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if later {
		s.owedNext[c.Domain] = retry{next: s.now().Add(owedFirst), wait: owedFirst}
	} else {
		delete(s.owedNext, c.Domain)
	}
}

// startOwed starts sending every owed notice that is due, one try at a time
// per partner.
func (s *Server) startOwed(ctx context.Context) {
	all, err := s.st.OwedAll()
	if err != nil {
		s.log.Warn("owed notices could not be read", "err", err)
		return
	}
	listed := map[string]bool{}
	for _, o := range all {
		listed[o.Conn.Domain] = true
	}
	s.mu.Lock()
	for d := range s.owedNext {
		if !listed[d] && !s.paying[d] {
			delete(s.owedNext, d) // settled or made moot
		}
	}
	s.mu.Unlock()
	for _, o := range all {
		if ctx.Err() != nil {
			return
		}
		d := o.Conn.Domain
		if !s.owedDue(d) {
			continue
		}
		s.owedWork.Add(1)
		go func() {
			defer s.owedWork.Done()
			defer s.donePaying(d)
			settled := s.pay(ctx, o)
			s.mu.Lock()
			defer s.mu.Unlock()
			if settled {
				delete(s.owedNext, d)
				return
			}
			wait := min(max(owedFirst, 2*s.owedNext[d].wait), owedMost)
			s.owedNext[d] = retry{next: s.now().Add(wait), wait: wait}
		}()
	}
}

// owedDue reports whether a partner's owed notice is due, and marks it as
// being sent if so.
func (s *Server) owedDue(domain string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paying[domain] {
		return false
	}
	if r, ok := s.owedNext[domain]; ok && s.now().Before(r.next) {
		return false
	}
	s.paying[domain] = true
	return true
}

func (s *Server) donePaying(domain string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.paying, domain)
}

// pay sends an owed notice and reports whether it is settled: it arrived,
// was refused for good, no longer fits our state, or is too old.
func (s *Server) pay(ctx context.Context, o store.Owed) bool {
	d := o.Conn.Domain
	if s.now().Sub(time.Unix(o.Since, 0)) >= store.OwedKeep {
		s.log.Warn("owed notice given up", "partner", d, "notice", o.What)
		return s.st.Paid(o) == nil
	}
	c, err := s.st.Connection(d)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return false
	}
	var fits bool
	switch o.What {
	case store.OweConnect:
		fits = err == nil && c.State == store.Outgoing
	case store.OweAccept:
		fits = err == nil && c.State == store.Connected
	case store.OweDisconnect:
		fits, c = errors.Is(err, store.ErrNotFound), o.Conn
	}
	if !fits {
		return s.st.Paid(o) == nil
	}
	tctx, cancel := context.WithTimeout(ctx, tellTry)
	err = s.sendNotice(tctx, c, o.What)
	cancel()
	switch {
	case err == nil:
		s.log.Info("owed notice delivered", "partner", d, "notice", o.What)
	case endedThere(err):
		s.log.Info("owed notice settled: the partner has no connection with us", "partner", d, "notice", o.What)
	case addFirst(err):
		// Our request stays; the partner's admin adding us connects both.
		s.log.Info("owed request settled: the partner's admin adds us", "partner", d)
	case noticeRefused(err):
		s.log.Info("partner refused an owed notice", "partner", d, "notice", o.What, "err", err)
		if o.What == store.OweConnect {
			s.dropRequest(d)
		}
	default:
		return false
	}
	return s.st.Paid(o) == nil
}

// dropRequest removes our request to a partner that refused it for good: it
// waits for nothing.
func (s *Server) dropRequest(domain string) {
	if _, err := s.st.DisconnectIf(domain, func(c store.Connection) bool { return c.State == store.Outgoing }); err != nil {
		return
	}
	s.retryDone(domain)
	s.readAgain(domain)
	s.changed()
	s.log.Info("connection request removed: the partner refused it", "partner", domain)
}
