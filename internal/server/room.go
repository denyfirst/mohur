package server

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"sync"
	"time"
)

// The connection and rate limits bound how many requests come; these bound
// what the requests being handled hold in memory together, so mohurd stays
// inside what the service may use (MemoryMax in scripts/install.sh) however
// many large ones come at the same time.
const (
	// maxMailBody is the most one request with mail may carry, from an app
	// or a partner: proto.MaxEnvelopesSend envelopes, each with a body of
	// proto.MaxBody in base64, take 11 MiB. While it is read, checked and
	// stored, such a request takes about six times as much memory.
	maxMailBody = 12 << 20
	// maxInboxBytes is the most mail one answer of the inbox carries, and
	// at least one envelope. The app asks again until nothing waits.
	maxInboxBytes = 4 << 20
	// mailMost is what the mail in all requests and answers of apps that
	// are being handled may take together, and as much again that of
	// partners, so no partner can hold up this server's own people.
	// mailShare is one person's or one partner's part of it.
	mailMost  = 4 * maxMailBody
	mailShare = maxMailBody
	// personRequests is how many requests of one person are handled at once,
	// from all their computers. An app keeps at most eight connections and
	// asks one thing on each.
	personRequests = 64
	// roomWait is how long a request waits for room before it is told to try
	// again. A message may wait twice here, for its person's turn and for
	// room, before its partner is tried for directTry, all inside the 30
	// seconds the app waits; a partner's delivery waits once, inside its
	// server's directTry.
	roomWait = 4 * time.Second
)

// busyWords are for the app; it keeps what it asked for and tries again.
const busyWords = "Your server is busy. Mohur will try again."

// room is an amount that requests take a part of while they are handled:
// most in all, and share for each person or partner, so none of them can
// take it from everyone else.
type room struct {
	most, share int64
	// full is what the log says, once a minute, when a request found none.
	full string

	mu   sync.Mutex
	wait time.Duration
	used int64
	by   map[string]int64
	// freed closes when a part is given back, for those who wait.
	freed chan struct{}
	said  time.Time
}

func newRoom(most, share int64, full string) *room {
	return &room{most: most, share: share, wait: roomWait, full: full, by: map[string]int64{}, freed: make(chan struct{})}
}

func mailRoom(of string) *room {
	return newRoom(mailMost, mailShare, "requests told to try again: the room for mail of "+of+" is taken")
}

func personRoom() *room {
	return newRoom(math.MaxInt64, personRequests, "requests told to try again: one person has too many at once")
}

// take takes n for who, waiting for it at most as long as the room says. On
// true, give gives it back; it may be called more than once.
func (m *room) take(ctx context.Context, who string, n int64, log *slog.Logger) (give func(), ok bool) {
	var late <-chan time.Time
	for {
		m.mu.Lock()
		if m.used+n <= m.most && m.by[who]+n <= m.share {
			m.used += n
			m.by[who] += n
			m.mu.Unlock()
			return sync.OnceFunc(func() { m.give(who, n) }), true
		}
		freed, wait := m.freed, m.wait
		m.mu.Unlock()
		if late == nil {
			t := time.NewTimer(wait)
			defer t.Stop()
			late = t.C
		}
		select {
		case <-freed:
		case <-ctx.Done():
			return nil, false
		case <-late:
			m.refused(log)
			return nil, false
		}
	}
}

func (m *room) give(who string, n int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.used -= n
	if m.by[who] -= n; m.by[who] <= 0 {
		delete(m.by, who)
	}
	close(m.freed)
	m.freed = make(chan struct{})
}

func (m *room) refused(log *slog.Logger) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now := time.Now(); now.Sub(m.said) >= time.Minute {
		m.said = now
		log.Warn(m.full, "used", m.used)
	}
}

// bodySize is the room the body of a request with mail takes: what it says
// it carries, or the most it may when it does not say.
func bodySize(r *http.Request) int64 {
	if r.ContentLength < 0 || r.ContentLength > maxMailBody {
		return maxMailBody
	}
	return r.ContentLength
}
