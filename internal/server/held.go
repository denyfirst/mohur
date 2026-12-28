package server

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// Mail for a partner that cannot be reached waits on this server and is tried
// again: after 30 seconds, then after twice as long each time, at most every
// ten minutes. The mail of each conversation leaves in the order it was sent,
// and only while its sender may still write to that partner. A message with
// files waits, with what was sent after it in its conversation, until they
// went; it holds up nobody else's. Mail waits at most 30 days from when this
// server took it, counted again by the partner, so a message never waits on
// servers longer than it would have waited for one of their own people.
const (
	directTry  = 20 * time.Second // the try the app waits for
	laterTry   = 10 * time.Minute // a later try of mail; a file has its own (fileMost)
	retryFirst = 30 * time.Second
	retryMost  = 10 * time.Minute
	holdTick   = 5 * time.Second // how often the hold loop looks for mail that is due
	heldBatch  = proto.MaxEnvelopesSend
)

// conversation is one device writing to another. Its mail keeps its order: a
// message that comes after six later exchanges, or 2,000 later messages, no
// longer opens (libsignal).
type conversation struct {
	from, to             string
	fromDevice, toDevice uint32
}

func conversationOf(e proto.Envelope) conversation {
	return conversation{e.From, e.To, e.FromDevice, e.ToDevice}
}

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
		failWaits(w, http.StatusServiceUnavailable, conn.Domain+" cannot take this now, and too much is already waiting for it. Mohur will try again.")
		return false
	}
	s.heldBehind(conn.Domain, envs)
	return true
}

// retrySoon sets the first wait for a partner that did not take mail just now.
// Mail that already waits for a later try keeps its time, unless the partner
// answered then and only files waited: now everything does.
func (s *Server) retrySoon(domain string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.retries[domain]; !ok || s.behind[domain] != nil {
		s.retries[domain] = retry{next: s.now().Add(retryFirst), wait: retryFirst}
	}
	delete(s.behind, domain)
}

// waitsBehind reports whether mail for a partner must wait behind what is held
// for it: all of it while the partner cannot be reached, or was not tried yet,
// and only what follows a file in its conversation while it takes mail.
func (s *Server) waitsBehind(domain string, envs []proto.Envelope) bool {
	if !s.st.Holds(domain) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	behind := s.behind[domain]
	return behind == nil || slices.ContainsFunc(envs, func(e proto.Envelope) bool { return behind[conversationOf(e)] })
}

// heldBehind notes mail that was just held. While the partner takes mail and
// only files wait, its conversations wait from now on too, and one that did not
// before is tried soon. Otherwise all of the partner's mail waits together:
// until its time, or for the next look when it has none.
func (s *Server) heldBehind(domain string, envs []proto.Envelope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	behind, since := s.behind[domain], s.since[domain]
	for _, e := range envs {
		c := conversationOf(e)
		if since != nil {
			since[c] = true
		}
		if behind == nil || behind[c] {
			continue
		}
		behind[c] = true
		if r, soon := s.retries[domain], s.now().Add(retryFirst); r.next.After(soon) {
			s.retries[domain] = retry{next: soon, wait: r.wait}
		}
	}
}

// looking begins a read of a partner's held mail: what is held from here on
// may be missing from it, and is noted in since.
func (s *Server) looking(domain string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.since[domain] = map[conversation]bool{}
}

// onlyBehind notes that the partner takes mail, and that only what is in these
// conversations, as last read, or was held since must wait.
func (s *Server) onlyBehind(domain string, behind map[conversation]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setBehind(domain, behind)
}

// setBehind is onlyBehind with s.mu held. It reports whether mail was held
// since in a conversation that did not wait before.
func (s *Server) setBehind(domain string, behind map[conversation]bool) (more bool) {
	all := maps.Clone(behind)
	maps.Copy(all, s.since[domain])
	s.behind[domain] = all
	return len(all) > len(behind)
}

// onlyFilesWait reports whether a partner takes mail while files for it wait.
func (s *Server) onlyFilesWait(domain string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.behind[domain] != nil
}

func (s *Server) retryDue(domain string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.retries[domain]
	return !ok || !s.now().Before(r.next)
}

// retryLater ends a round that left mail waiting, and sets the partner's next
// try. behind is the conversations that wait behind files when the partner took
// the rest, and nil when all of its mail waits.
func (s *Server) retryLater(domain string, behind map[conversation]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wait := min(max(retryFirst, 2*s.retries[domain].wait), retryMost)
	next := wait
	if behind == nil {
		delete(s.behind, domain)
	} else if s.setBehind(domain, behind) {
		next = retryFirst
	}
	delete(s.since, domain)
	s.retries[domain] = retry{next: s.now().Add(next), wait: wait}
}

// retryDone forgets a partner's wait: nothing waits for it any more, or it
// is no longer a partner, so its next held mail starts from the first wait.
func (s *Server) retryDone(domain string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.retries, domain)
	delete(s.behind, domain)
	delete(s.since, domain)
}

// retryOnly forgets the waits of partners that no mail waits for.
func (s *Server) retryOnly(domains []string) {
	keep := map[string]bool{}
	for _, d := range domains {
		keep[d] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for d := range s.retries {
		if !keep[d] && !s.serving[d] {
			delete(s.retries, d)
			delete(s.behind, d)
			delete(s.since, d)
		}
	}
}

// serve marks a partner's held mail as being sent, and reports whether it
// was not already.
func (s *Server) serve(domain string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.serving[domain] {
		return false
	}
	s.serving[domain] = true
	return true
}

func (s *Server) served(domain string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.serving, domain)
}

func (s *Server) holdLoop(ctx context.Context) {
	t := time.NewTicker(holdTick)
	defer t.Stop()
	defer s.heldWork.Wait()
	defer s.owedWork.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.startHeld(ctx)
			s.startOwed(ctx)
		}
	}
}

// startHeld starts sending the held mail of every partner that is due. Each
// partner is served on its own, one try at a time, so its mail keeps its
// order, and a partner that is slow or keeps getting new mail holds up no
// other.
func (s *Server) startHeld(ctx context.Context) {
	domains, err := s.st.HeldDomains()
	if err != nil {
		s.log.Warn("held mail could not be read", "err", err)
		return
	}
	s.retryOnly(domains)
	for _, domain := range domains {
		if ctx.Err() != nil {
			return
		}
		if !s.retryDue(domain) || !s.serve(domain) {
			continue
		}
		s.heldWork.Add(1)
		go func() {
			defer s.heldWork.Done()
			defer s.served(domain)
			s.deliverHeldTo(ctx, domain)
		}()
	}
}

// deliverHeldTo sends a partner its held mail, and sets when what is left is
// tried again. Mail behind no file goes first, oldest first. Then the files go,
// one message at a time, and while one does, new mail for the partner that
// follows none of them goes at once. A message whose file the partner has no
// room for is set aside for this round, with the rest of its conversation (F3).
func (s *Server) deliverHeldTo(ctx context.Context, domain string) {
	aside := map[conversation]bool{}
	for ctx.Err() == nil {
		s.looking(domain)
		next, behind, err := s.nextHeld(domain, aside)
		if err != nil {
			s.retryLater(domain, nil)
			return
		}
		if len(next) == 0 {
			if len(behind) == 0 {
				s.retryDone(domain)
				return
			}
			s.log.Info("files wait for a partner that did not take them now", "partner", domain, "conversations", len(behind))
			s.retryLater(domain, behind)
			return
		}
		switch s.sendHeld(ctx, domain, next, func() { s.onlyBehind(domain, behind) }) {
		case heldWent:
		case heldNoRoom:
			for _, h := range next {
				aside[conversationOf(h.Env)] = true
			}
		case heldTooSlow:
			// No other file is tried on this line now.
			maps.Copy(aside, behind)
		case heldEnded:
			// Disconnecting drops a partner's mail; this is what was held while
			// that happened.
			if s.st.DropHeld(domain) != nil {
				s.retryLater(domain, nil)
				return
			}
			s.retryDone(domain)
			return
		default:
			s.retryLater(domain, nil)
			return
		}
	}
}

// nextHeld picks what goes to a partner next: the oldest mail that waits
// behind no file, or, once there is none, the oldest message with files that is
// not set aside, for each device it is for. behind is then every conversation
// with mail that waits: all of them behind a file.
func (s *Server) nextHeld(domain string, aside map[conversation]bool) (next []store.Held, behind map[conversation]bool, err error) {
	var files []store.Held
	behind = map[conversation]bool{}
	err = s.st.EachHeld(domain, func(h store.Held) bool {
		c := conversationOf(h.Env)
		switch {
		case behind[c]:
		case aside[c]:
			behind[c] = true
		case len(h.Env.Blobs) == 0:
			next = append(next, h)
		default:
			behind[c] = true
			if len(files) == 0 || len(files) < heldBatch && slices.Equal(files[0].Env.Blobs, h.Env.Blobs) {
				files = append(files, h)
			}
		}
		return len(next) < heldBatch
	})
	if len(next) == 0 {
		next = files
	}
	return next, behind, err
}

// heldTry is how a try to send held mail ended.
type heldTry int

const (
	heldWent    heldTry = iota // the partner took it, or it will never go and was dropped
	heldNoRoom                 // the partner has no room for a file of it now
	heldTooSlow                // a file of it did not go in its time
	heldDown                   // nothing goes to the partner now
	heldEnded                  // there is no connection with the partner any more
)

// sendHeld sends held envelopes that name the same files, or none: each file
// once, then the envelopes in one request. When the partner refuses that
// request, each envelope is tried alone, so the one it refuses is dropped and
// the others go. Who may still write to the partner is read again before each
// request (C55). takes is called when the partner asks for a file.
func (s *Server) sendHeld(ctx context.Context, domain string, hs []store.Held, takes func()) heldTry {
	files := hs[0].Env.Blobs
	for i, id := range files {
		conn, end := s.stillGoing(domain, &hs)
		if end != heldWent || len(hs) == 0 {
			return end
		}
		if i == 0 {
			if err := s.takesFiles(ctx, conn); err != nil {
				return s.notNow(conn, err)
			}
		}
		err := s.putBlob(ctx, conn, id, takes)
		switch {
		case err == nil:
		case onlyFile(err):
			if _, ok := errors.AsType[*fedError](err); ok {
				return heldNoRoom
			}
			return heldTooSlow
		case waitable(err) || endedThere(err):
			return s.notNow(conn, err)
		default:
			// Each of them names this file.
			return s.dropHeld(domain, err.Error(), hs...)
		}
	}
	conn, end := s.stillGoing(domain, &hs)
	if end != heldWent || len(hs) == 0 {
		return end
	}
	envs := make([]proto.Envelope, len(hs))
	for i, h := range hs {
		envs[i] = h.Env
	}
	tctx, cancel := context.WithTimeout(ctx, laterTry)
	err := s.deliver(tctx, conn, envs)
	cancel()
	switch {
	case err == nil:
		if s.st.Release(domain, hs...) != nil {
			return heldDown
		}
		return heldWent
	case waitable(err) || endedThere(err):
		return s.notNow(conn, err)
	case len(hs) == 1:
		return s.dropHeld(domain, err.Error(), hs...)
	}
	for _, h := range hs {
		if end := s.sendHeld(ctx, domain, []store.Held{h}, takes); end != heldWent {
			return end
		}
	}
	return heldWent
}

// notNow is a request that ends this round for the partner: it could not be
// reached or does not take mail now, or it has no connection with us, which
// ended ours with its held mail (endHere).
func (s *Server) notNow(conn store.Connection, err error) heldTry {
	if !endedThere(err) {
		s.log.Info("partner still cannot be reached", "partner", conn.Domain, "err", err)
	}
	return heldDown
}

// stillGoing reads the connection again, and leaves in hs only the mail whose
// sender may still write to the partner; the rest is dropped. It is heldWent
// when that mail may go now.
func (s *Server) stillGoing(domain string, hs *[]store.Held) (store.Connection, heldTry) {
	conn, err := s.st.Connection(domain)
	if errors.Is(err, store.ErrNotFound) {
		return conn, heldEnded
	}
	if err != nil || conn.State != store.Connected {
		// Paused until our admin accepts the partner's new key.
		return conn, heldDown
	}
	var going, not []store.Held
	for _, h := range *hs {
		if s.mayStillGo(conn, h.Env) {
			going = append(going, h)
		} else {
			not = append(not, h)
		}
	}
	*hs = going
	if len(not) > 0 {
		return conn, s.dropHeld(domain, "the sender may no longer write to this partner", not...)
	}
	return conn, heldWent
}

// mayStillGo reports whether the sender of held mail is still chosen to
// write to the partner. Taking someone off the partner's list, as removing
// them does too, stops what they sent before from leaving.
func (s *Server) mayStillGo(conn store.Connection, e proto.Envelope) bool {
	user, _, err := proto.Address(e.From)
	return err == nil && conn.Allows(user)
}

// dropHeld deletes held mail that will never go, with the files no other
// held mail names. It is heldDown when it could not be deleted.
func (s *Server) dropHeld(domain, why string, hs ...store.Held) heldTry {
	s.log.Warn("held mail dropped", "partner", domain, "messages", len(hs), "why", why)
	if s.st.Release(domain, hs...) != nil {
		return heldDown
	}
	return heldWent
}
