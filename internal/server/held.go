package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// Mail for a partner that cannot be reached waits on this server and is tried
// again: after 30 seconds, then after twice as long each time, at most every
// ten minutes. It leaves in the order it was sent, and only while its sender
// may still write to that partner. It waits at most 30 days from when this
// server took it, counted again by the partner, so a message never waits on
// servers longer than it would have waited for one of their own people.
const (
	directTry  = 20 * time.Second // the try the app waits for
	laterTry   = 10 * time.Minute // a later try, a 100 MB file included
	retryFirst = 30 * time.Second
	retryMost  = 10 * time.Minute
	holdTick   = 5 * time.Second // how often the hold loop looks for mail that is due
	heldBatch  = 32
)

// retry is when a partner's held mail is next tried, and how long the wait
// before that was.
type retry struct {
	next time.Time
	wait time.Duration
}

// hold keeps envelopes for a partner that could not take them now. When the
// partner already has too much waiting, the app is told to try again later
// and keeps the message itself.
func (s *Server) hold(w http.ResponseWriter, conn store.Connection, envs []proto.Envelope) bool {
	if err := s.st.Hold(conn.Domain, envs); err != nil {
		s.log.Warn("mail for a partner could not be held", "partner", conn.Domain, "err", err)
		fail(w, http.StatusServiceUnavailable, conn.Domain+" could not be reached, and too much is already waiting for it. Mohur will try again.")
		return false
	}
	return true
}

// retrySoon sets the first wait for a partner whose mail was just held,
// unless its held mail already waits for a later try.
func (s *Server) retrySoon(domain string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.retries[domain]; !ok {
		s.retries[domain] = retry{next: s.now().Add(retryFirst), wait: retryFirst}
	}
}

func (s *Server) retryDue(domain string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.retries[domain]
	return !ok || !s.now().Before(r.next)
}

func (s *Server) retryLater(domain string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wait := min(max(retryFirst, 2*s.retries[domain].wait), retryMost)
	s.retries[domain] = retry{next: s.now().Add(wait), wait: wait}
}

func (s *Server) retryDone(domain string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.retries, domain)
}

func (s *Server) holdLoop(ctx context.Context) {
	t := time.NewTicker(holdTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.deliverHeld(ctx)
		}
	}
}

// deliverHeld tries the held mail of every partner that is due. Only the
// hold loop calls it, so held mail leaves in the order it was sent.
func (s *Server) deliverHeld(ctx context.Context) {
	domains, err := s.st.HeldDomains()
	if err != nil {
		s.log.Warn("held mail could not be read", "err", err)
		return
	}
	for _, domain := range domains {
		if ctx.Err() != nil {
			return
		}
		if !s.retryDue(domain) {
			continue
		}
		if s.deliverHeldTo(ctx, domain) {
			s.retryDone(domain)
		} else {
			s.retryLater(domain)
		}
	}
}

// deliverHeldTo sends a partner its held mail, oldest first, and reports
// whether nothing is left to wait for.
func (s *Server) deliverHeldTo(ctx context.Context, domain string) bool {
	conn, err := s.st.Connection(domain)
	if errors.Is(err, store.ErrNotFound) {
		// Disconnecting drops a partner's mail; this is what was held
		// while that happened.
		return s.st.DropHeld(domain) == nil
	}
	if err != nil || conn.State != store.Connected {
		// Paused until our admin accepts the partner's new key.
		return false
	}
	for {
		batch, err := s.st.HeldFor(domain, heldBatch)
		if err != nil {
			return false
		}
		if len(batch) == 0 {
			return true
		}
		for _, h := range batch {
			if !s.mayStillGo(conn, h.Env) {
				if !s.dropHeld(domain, h, "the sender may no longer write to this partner") {
					return false
				}
				continue
			}
			tctx, cancel := context.WithTimeout(ctx, laterTry)
			err := s.forward(tctx, conn, []proto.Envelope{h.Env})
			cancel()
			if err != nil && waitable(err) {
				s.log.Info("partner still cannot be reached", "partner", domain, "err", err)
				return false
			}
			if err != nil {
				if !s.dropHeld(domain, h, err.Error()) {
					return false
				}
				continue
			}
			if s.st.Release(domain, h.Key) != nil {
				return false
			}
		}
	}
}

// mayStillGo reports whether the sender of held mail is still chosen to
// write to the partner. Taking someone off the partner's list, as removing
// them does too, stops what they sent before from leaving.
func (s *Server) mayStillGo(conn store.Connection, e proto.Envelope) bool {
	user, _, err := proto.Address(e.From)
	return err == nil && conn.Allows(user)
}

// dropHeld deletes held mail that will never go, with its files, and reports
// whether it is gone.
func (s *Server) dropHeld(domain string, h store.Held, why string) bool {
	s.log.Warn("held mail dropped", "partner", domain, "why", why)
	for _, id := range h.Env.Blobs {
		_ = s.st.ReleaseBlob(id)
	}
	return s.st.Release(domain, h.Key) == nil
}
