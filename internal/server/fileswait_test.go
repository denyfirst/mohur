package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// line is the way to an organization's server for its partners: it counts what
// goes there, no faster than rate bytes a second when that is set, and stops
// passing anything on for a connection that brought more than most.
type line struct {
	sent, rate, most atomic.Int64
}

// through puts a line between from and o's server. Partners find it at another
// address of this machine, on the same port; o's own people do not use it.
func through(t *testing.T, from, o *org) *line {
	t.Helper()
	host, port, _ := net.SplitHostPort(o.server)
	ln, err := net.Listen("tcp", "127.0.0.2:"+port)
	if err != nil {
		t.Fatal(err)
	}
	l := &line{}
	var mu sync.Mutex
	var open []net.Conn
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range open {
			_ = c.Close()
		}
	})
	go func() {
		for {
			from, err := ln.Accept()
			if err != nil {
				return
			}
			to, err := net.Dial("tcp", "127.0.0.1:"+port)
			if err != nil {
				_ = from.Close()
				continue
			}
			mu.Lock()
			open = append(open, from, to)
			mu.Unlock()
			go func() {
				_, _ = io.Copy(from, to)
				_ = from.Close()
			}()
			go func() {
				defer to.Close()
				buf := make([]byte, 16<<10)
				for n := int64(0); ; {
					k, err := from.Read(buf)
					if err != nil {
						return
					}
					n += int64(k)
					for most := l.most.Load(); most > 0 && n > most; most = l.most.Load() {
						time.Sleep(10 * time.Millisecond)
					}
					if rate := l.rate.Load(); rate > 0 {
						time.Sleep(time.Duration(int64(k) * int64(time.Second) / rate))
					}
					l.sent.Add(int64(k))
					if _, err := to.Write(buf[:k]); err != nil {
						return
					}
				}
			}()
		}
	}()
	o.lab.dns.SetA(host, net.IPv4(127, 0, 0, 2))
	from.srv.disc.Client().CloseIdleConnections()
	return l
}

// filesLab is heldLab where beta's files are bounded at alpha: Kamran's first
// file there takes the room for the second. Samir is at beta too, and Murad at
// alpha, and all may write to each other.
func filesLab(t *testing.T) (alpha, beta *org, aylin, murad, kamran, samir *device, clock *testClock) {
	t.Helper()
	alpha, beta, aylin, kamran, clock = heldLab(t)
	murad = alpha.join(alpha.invite("murad", "Murad"), 200)
	samir = beta.join(beta.invite("samir", "Samir"), 200)
	alpha.access(beta.domain, []string{"aylin", "murad"}, 200)
	beta.access(alpha.domain, []string{"kamran", "samir"}, 200)
	quiet(t, alpha, beta)
	return alpha, beta, aylin, murad, kamran, samir, clock
}

// taken is what waits for d, which it takes.
func taken(t *testing.T, d *device) []string {
	t.Helper()
	d.signIn(200)
	envs := d.inbox()
	ids := make([]string, len(envs))
	for i, e := range envs {
		ids[i] = e.ID
	}
	d.call("POST", "/api/v1/inbox/ack", map[string]any{"ids": ids}, nil, 200)
	return bodiesOf(envs)
}

func roomFor(o *org, sender int64) {
	o.st.SetFileLimits(store.FileLimits{Sender: sender, Partner: 1 << 40, Reserve: 0, Free: roomUnknown})
}

// A file the partner has no room for waits, with what its sender wrote after
// it in that conversation, as that would no longer open once it overtook the
// file. Everything else goes, at once, and the file is not sent again and again
// only to be refused. Once there is room it goes, and all of it in order (F3).
func TestAFileThatHasNoRoomHoldsUpOnlyItsConversation(t *testing.T) {
	alpha, beta, aylin, murad, kamran, samir, clock := filesLab(t)
	ctx := context.Background()
	way := through(t, beta, alpha)
	roomFor(alpha, 3<<19)
	mb := bytes.Repeat([]byte("s"), 1<<20)
	fits, waits, after, toMurad, bySamir := randomB64(64, 0), randomB64(64, 0), randomB64(64, 0), randomB64(64, 0), randomB64(64, 0)
	kamran.say(aylin, fits, 200, kamran.upload(aylin.address, mb))
	blob := kamran.upload(aylin.address, mb)
	kamran.say(aylin, waits, 200, blob)
	kamran.say(aylin, after, 200)
	kamran.say(murad, toMurad, 200)
	samir.say(aylin, bySamir, 200)
	sent := way.sent.Load()
	if sent < 1<<20 {
		t.Fatalf("%d bytes went to alpha; the line does not count", sent)
	}

	// The next look, seconds later: only that conversation stays.
	beta.srv.deliverHeld(ctx)
	if got := heldBodies(t, beta, alpha.domain); !slices.Equal(got, []string{waits, after}) {
		t.Fatalf("held: %d", len(got))
	}
	if got := inboxBodies(t, aylin); !slices.Equal(got, []string{fits, bySamir}) {
		t.Fatalf("aylin has %d", len(got))
	}
	if got := inboxBodies(t, murad); !slices.Equal(got, []string{toMurad}) {
		t.Fatalf("murad has %d", len(got))
	}
	// From then on the others' mail does not wait at all, and that
	// conversation's does.
	more, still := randomB64(64, 0), randomB64(64, 0)
	samir.say(aylin, more, 200)
	kamran.say(murad, more, 200)
	kamran.say(aylin, still, 200)
	if a, m := inboxBodies(t, aylin), inboxBodies(t, murad); !slices.Equal(a, []string{fits, bySamir, more}) || !slices.Equal(m, []string{toMurad, more}) {
		t.Fatalf("aylin has %d, murad %d", len(a), len(m))
	}
	if got := heldBodies(t, beta, alpha.domain); !slices.Equal(got, []string{waits, after, still}) {
		t.Fatalf("held: %d", len(got))
	}
	for range 20 {
		clock.Add(retryMost)
		beta.srv.deliverHeld(ctx)
	}
	if n := way.sent.Load() - sent; n > 200<<10 {
		t.Fatalf("%d bytes went to alpha while it had no room", n)
	}

	roomFor(alpha, 1<<40)
	clock.Add(retryMost)
	beta.srv.deliverHeld(ctx)
	if got := inboxBodies(t, aylin); !slices.Equal(got, []string{fits, bySamir, more, waits, after, still}) || beta.st.Holds(alpha.domain) {
		t.Fatalf("once there is room: %d, still held %v", len(got), beta.st.Holds(alpha.domain))
	}
	aylin.signIn(200)
	kamran.signIn(200)
	if b, status := aylin.download(blob); status != 200 || !bytes.Equal(b, mb) {
		t.Fatalf("the file: %d, %d bytes", status, len(b))
	}
	last := randomB64(64, 0)
	kamran.say(aylin, last, 200)
	if got := inboxBodies(t, aylin); got[len(got)-1] != last {
		t.Fatal("the conversation still waits")
	}
}

// Each bound a partner has on files says the same, and a partner that fails is
// told apart: then everything waits, in its order.
func TestOnlyAFileRefusedForRoomIsSetAside(t *testing.T) {
	alpha, beta, aylin, _, kamran, samir, clock := filesLab(t)
	ctx := context.Background()
	for name, l := range map[string]store.FileLimits{
		"the sender's":  {Sender: 5, Partner: 1 << 40, Free: roomUnknown},
		"the partner's": {Sender: 1 << 40, Partner: 5, Free: roomUnknown},
		"the disk's":    {Sender: 1 << 40, Partner: 1 << 40, Reserve: 1 << 20, Free: func() (uint64, bool) { return 1 << 20, true }},
	} {
		alpha.st.SetFileLimits(l)
		file, text := randomB64(64, 0), randomB64(64, 0)
		kamran.say(aylin, file, 200, kamran.upload(aylin.address, []byte("sealed")))
		beta.srv.deliverHeld(ctx)
		samir.say(aylin, text, 200)
		if got := taken(t, aylin); !slices.Equal(got, []string{text}) {
			t.Fatalf("%s bound: aylin has %d", name, len(got))
		}
		roomFor(alpha, 1<<40)
		clock.Add(retryMost)
		beta.srv.deliverHeld(ctx)
		if got := taken(t, aylin); !slices.Equal(got, []string{file}) {
			t.Fatalf("%s bound, once there is room: %d", name, len(got))
		}
	}
	// A server in front of alpha that is down says 503 too, and nothing of
	// files. Nobody's mail is tried on its own then.
	alpha.gate.Store(gateBusy)
	file, text := randomB64(64, 0), randomB64(64, 0)
	kamran.say(aylin, file, 200, kamran.upload(aylin.address, []byte("sealed")))
	beta.srv.deliverHeld(ctx)
	clock.Add(retryMost)
	beta.srv.deliverHeld(ctx)
	hits := alpha.mailHits.Load()
	samir.say(aylin, text, 200)
	if alpha.mailHits.Load() != hits || len(heldBodies(t, beta, alpha.domain)) != 2 {
		t.Fatal("mail was tried while the partner is down")
	}
	alpha.gate.Store(gateOpen)
	clock.Add(retryMost)
	beta.srv.deliverHeld(ctx)
	if got := taken(t, aylin); !slices.Equal(got, []string{text, file}) {
		t.Fatalf("once it is up: %d", len(got))
	}
}

// While files wait and the partner then goes down, its mail waits as for any
// partner that is down, from the first wait again.
func TestAPartnerThatGoesDownWhileFilesWait(t *testing.T) {
	alpha, beta, aylin, murad, kamran, samir, clock := filesLab(t)
	ctx := context.Background()
	roomFor(alpha, 5)
	kamran.say(aylin, randomB64(64, 0), 200, kamran.upload(aylin.address, []byte("sealed")))
	for range 8 {
		clock.Add(retryMost)
		beta.srv.deliverHeld(ctx)
	}
	alpha.gate.Store(gateCut)
	samir.signIn(200)
	first, second := randomB64(64, 0), randomB64(64, 0)
	samir.say(aylin, first, 200)
	beta.srv.mu.Lock()
	r := beta.srv.retries[alpha.domain]
	beta.srv.mu.Unlock()
	if !r.next.Equal(clock.Now().Add(retryFirst)) || r.wait != retryFirst {
		t.Fatalf("tried again after %v, and then after twice %v", r.next.Sub(clock.Now()), r.wait)
	}
	// Another conversation, which followed no file, waits as well.
	hits := alpha.mailHits.Load()
	samir.say(murad, second, 200)
	if alpha.mailHits.Load() != hits {
		t.Fatal("tried again at once while the partner is down")
	}
	alpha.gate.Store(gateOpen)
	clock.Add(retryFirst)
	beta.srv.deliverHeld(ctx)
	if a, m := inboxBodies(t, aylin), inboxBodies(t, murad); !slices.Equal(a, []string{first}) || !slices.Equal(m, []string{second}) {
		t.Fatalf("after the first wait: aylin has %d, murad %d", len(a), len(m))
	}
}

// Files go to a partner for as long as they move, however many wait and
// however slow the line: each has a time of its own. Mail that follows none of
// them goes before them, and what is written meanwhile at once (F4).
func TestFilesGoForAsLongAsTheyMove(t *testing.T) {
	alpha, beta, aylin, murad, kamran, samir, clock := filesLab(t)
	const size, files = 6 << 20, 3
	way := through(t, beta, alpha)
	beta.srv.fileQuiet.Store(int64(2 * time.Second))
	alpha.gate.Store(gateCut)
	var toAylin []string
	for i := range files {
		toAylin = append(toAylin, randomB64(64, 0))
		kamran.say(aylin, toAylin[i], 200, kamran.upload(aylin.address, bytes.Repeat([]byte{byte(i)}, size)))
	}
	early := randomB64(64, 0)
	samir.say(murad, early, 200)
	alpha.gate.Store(gateOpen)

	way.rate.Store(5 << 19) // 2.4 seconds for each file: longer than one may stand still
	clock.Add(retryMost)
	round := make(chan struct{})
	go func() { defer close(round); beta.srv.deliverHeld(context.Background()) }()
	eventually(t, func() bool { return len(inboxBodies(t, murad)) == 1 }, "mail that follows no file waited for the files")
	eventually(t, func() bool { return beta.srv.onlyFilesWait(alpha.domain) }, "the partner did not ask for a file")
	now := randomB64(64, 0)
	samir.say(murad, now, 200)
	if got := inboxBodies(t, murad); !slices.Equal(got, []string{early, now}) {
		t.Fatalf("murad has %d", len(got))
	}
	if n := len(inboxBodies(t, aylin)); n == files {
		t.Fatal("the files went before anyone could write; the line is not slow")
	}
	<-round
	if got := inboxBodies(t, aylin); !slices.Equal(got, toAylin) || beta.st.Holds(alpha.domain) {
		t.Fatalf("aylin has %d of %d after one round", len(got), files)
	}
	if n := way.sent.Load(); n > files*size+size/2 {
		t.Fatalf("%d bytes went for %d files of %d", n, files, size)
	}
}

// A file that stands still is given up for now, and holds up nobody: the
// others' mail is not taken for a partner that is down.
func TestAFileThatStandsStillIsGivenUp(t *testing.T) {
	alpha, beta, aylin, murad, kamran, samir, clock := filesLab(t)
	ctx := context.Background()
	way := through(t, beta, alpha)
	beta.srv.fileQuiet.Store(int64(300 * time.Millisecond))
	alpha.gate.Store(gateCut)
	first, second := randomB64(64, 0), randomB64(64, 0)
	big := bytes.Repeat([]byte("s"), 8<<20)
	kamran.say(aylin, first, 200, kamran.upload(aylin.address, big))
	kamran.say(murad, second, 200, kamran.upload(murad.address, big))
	alpha.gate.Store(gateOpen)
	way.most.Store(1 << 20)
	clock.Add(retryMost)
	start := time.Now()
	beta.srv.deliverHeld(ctx)
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("given up after %v", took)
	}
	if got := heldBodies(t, beta, alpha.domain); !slices.Equal(got, []string{first, second}) || !beta.srv.onlyFilesWait(alpha.domain) {
		t.Fatalf("held %d, only files %v", len(got), beta.srv.onlyFilesWait(alpha.domain))
	}
	way.most.Store(0)
	text := randomB64(64, 0)
	samir.say(murad, text, 200)
	if got := inboxBodies(t, murad); !slices.Equal(got, []string{text}) {
		t.Fatalf("murad has %d", len(got))
	}
	// They go now, in the time a server gives them: a busy computer may take
	// longer than the time above to put one on its disk and say so.
	beta.srv.fileQuiet.Store(int64(fileQuiet))
	clock.Add(retryMost)
	beta.srv.deliverHeld(ctx)
	if a, m := inboxBodies(t, aylin), inboxBodies(t, murad); !slices.Equal(a, []string{first}) || !slices.Equal(m, []string{text, second}) {
		t.Fatalf("once it moves: aylin has %d, murad %d", len(a), len(m))
	}
}

// After a file that did not go in its time, no other is tried until the next
// round.
func TestOneFileThatDoesNotGoEndsTheFilesOfARound(t *testing.T) {
	alpha, beta, aylin, murad, kamran, _, clock := filesLab(t)
	beta.srv.fileQuiet.Store(int64(2 * time.Second))
	alpha.gate.Store(gateCut)
	kamran.say(aylin, randomB64(64, 0), 200, kamran.upload(aylin.address, []byte("one")))
	kamran.say(murad, randomB64(64, 0), 200, kamran.upload(murad.address, []byte("two")))
	alpha.gate.Store(gateOpen)
	var asked atomic.Int64
	stood := make(chan time.Duration, 2)
	silent := func(_ http.ResponseWriter, r *http.Request) bool {
		if strings.HasPrefix(r.URL.Path, "/fed/v1/blobs/") {
			asked.Add(1)
			start := time.Now()
			<-r.Context().Done()
			stood <- time.Since(start)
			return true
		}
		return false
	}
	alpha.answer.Store(&silent)
	clock.Add(retryMost)
	beta.srv.deliverHeld(context.Background())
	if n := asked.Load(); n != 1 || !beta.srv.onlyFilesWait(alpha.domain) {
		t.Fatalf("%d files were tried, only files wait: %v", n, beta.srv.onlyFilesWait(alpha.domain))
	}
	// Given up before any of it was sent, which is after five seconds when the
	// partner does not ask for it.
	if d := <-stood; d > 4*time.Second {
		t.Fatalf("a file the partner says nothing about stood for %v", d)
	}
	alpha.answer.Store(nil)
	beta.srv.fileQuiet.Store(int64(fileQuiet))
	clock.Add(retryMost)
	beta.srv.deliverHeld(context.Background())
	if a, m := len(inboxBodies(t, aylin)), len(inboxBodies(t, murad)); a != 1 || m != 1 {
		t.Fatalf("the next round: %d and %d", a, m)
	}
}

// A message with files that runs out of the app's short try waits alone; one
// without says that the partner does not answer.
func TestAShortTryOfAFileSaysNothingOfThePartner(t *testing.T) {
	alpha, beta, aylin, _, kamran, _, _ := filesLab(t)
	conn, err := beta.st.Connection(alpha.domain)
	if err != nil {
		t.Fatal(err)
	}
	try := func(slow string, blobs ...string) error {
		t.Helper()
		silent := func(_ http.ResponseWriter, r *http.Request) bool {
			if strings.HasPrefix(r.URL.Path, slow) {
				<-r.Context().Done()
				return true
			}
			return false
		}
		alpha.answer.Store(&silent)
		defer alpha.answer.Store(nil)
		ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
		defer cancel()
		return beta.srv.forward(ctx, conn, []proto.Envelope{{ID: randomID(), From: kamran.address, To: aylin.address, ToDevice: aylin.id, Blobs: blobs}})
	}
	blob := kamran.upload(aylin.address, []byte("sealed"))
	if err := try("/fed/v1/blobs/", blob); !onlyFile(err) {
		t.Errorf("a file that did not go in time: %v", err)
	}
	if err := try("/fed/v1/deliver", blob); !onlyFile(err) {
		t.Errorf("a message whose file took the time: %v", err)
	}
	if err := try("/fed/v1/deliver"); err == nil || onlyFile(err) || !waitable(err) {
		t.Errorf("a message without files: %v", err)
	}
}

// Mail held while a round reads what waits is not in what it read. It keeps
// its place all the same: later mail of its conversation goes behind it, and
// it is tried soon.
func TestWhatIsHeldDuringARoundKeepsItsPlace(t *testing.T) {
	alpha, beta, aylin, murad, kamran, samir, clock := filesLab(t)
	b, d := beta.srv, alpha.domain
	from := func(x, y *device) []proto.Envelope {
		return []proto.Envelope{{ID: randomID(), From: x.address, FromDevice: x.id, To: y.address, ToDevice: y.id, Time: clock.Now().Unix(), Body: "c2VhbGVk"}}
	}
	file, during, other := from(kamran, aylin), from(samir, aylin), from(samir, murad)
	if err := beta.st.Hold(d, file); err != nil {
		t.Fatal(err)
	}
	only := map[conversation]bool{conversationOf(file[0]): true}
	due := func(in time.Duration) bool {
		t.Helper()
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.retries[d].next.Equal(clock.Now().Add(in))
	}
	// Before anything is known of the partner, everything waits.
	if !b.waitsBehind(d, other) {
		t.Fatal("mail goes ahead of what was not tried yet")
	}
	// As the partner asks for a file, and as the round ends.
	for name, end := range map[string]func(){
		"a file goes":    func() { b.onlyBehind(d, only) },
		"the round ends": func() { b.retryLater(d, only) },
	} {
		// The wait before this round was the longest.
		b.retryDone(d)
		for range 6 {
			b.looking(d)
			b.retryLater(d, only)
		}
		b.onlyBehind(d, only)
		b.looking(d)
		b.heldBehind(d, during)
		end()
		if !b.waitsBehind(d, during) || !b.waitsBehind(d, file) || b.waitsBehind(d, other) {
			t.Errorf("%s: what was held meanwhile waits %v, the file's conversation %v, another %v", name, b.waitsBehind(d, during), b.waitsBehind(d, file), b.waitsBehind(d, other))
		}
	}
	b.looking(d)
	b.retryLater(d, only)
	if !due(retryMost) {
		t.Error("a round that nothing was held in is not followed by the longest wait")
	}
	b.looking(d)
	b.heldBehind(d, during)
	b.retryLater(d, only)
	if !due(retryFirst) {
		t.Error("what was held during the round is not tried soon")
	}
	// Between rounds, a conversation that begins to wait is tried soon, and one
	// that waits already changes nothing.
	b.retryDone(d)
	for range 6 {
		b.looking(d)
		b.retryLater(d, only)
	}
	b.heldBehind(d, file)
	if !due(retryMost) {
		t.Error("more behind the same file brings the next try forward")
	}
	b.heldBehind(d, during)
	if !due(retryFirst) || !b.waitsBehind(d, during) {
		t.Error("a conversation that begins to wait is not tried soon")
	}
	// A round that finds the partner down makes everything wait.
	b.retryLater(d, nil)
	if !b.waitsBehind(d, other) || b.onlyFilesWait(d) {
		t.Error("mail goes past a partner that is down")
	}
}

// A partner that has a file already is not sent it again: after a delivery
// that did not get through, the next try sends the envelopes alone.
func TestAFileThePartnerHasIsNotSentAgain(t *testing.T) {
	alpha, beta, aylin, _, kamran, _, clock := filesLab(t)
	ctx := context.Background()
	way := through(t, beta, alpha)
	refuse := func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/fed/v1/deliver" {
			panic(http.ErrAbortHandler)
		}
		return false
	}
	alpha.answer.Store(&refuse)
	body := randomB64(64, 0)
	kamran.say(aylin, body, 200, kamran.upload(aylin.address, bytes.Repeat([]byte("s"), 1<<20)))
	if n := way.sent.Load(); n < 1<<20 {
		t.Fatalf("%d bytes went; the file did not", n)
	}
	before := way.sent.Load()
	for range 3 {
		clock.Add(retryMost)
		beta.srv.deliverHeld(ctx)
	}
	alpha.answer.Store(nil)
	clock.Add(retryMost)
	beta.srv.deliverHeld(ctx)
	if got := inboxBodies(t, aylin); !slices.Equal(got, []string{body}) {
		t.Fatalf("aylin has %d", len(got))
	}
	if n := way.sent.Load() - before; n > 100<<10 {
		t.Fatalf("%d bytes went for a file the partner had", n)
	}
}

// A server before this release sends a file without asking first. On HTTP/1
// its retry is read to the end before it is answered, or it could miss the
// answer; one that asks is answered before it sends any of it.
func TestARetryIsAnsweredTheWayItsSenderReads(t *testing.T) {
	alpha, beta, _, aylin, kamran := fedLab(t)
	id, sealed := randomID(), bytes.Repeat([]byte{7}, 1<<20)
	path := filePath(id, aylin.address, kamran.address)
	if s := fedRaw(t, alpha, beta, "PUT", path, sealed, nil); s != http.StatusOK {
		t.Fatalf("a file: %d", s)
	}
	c := openFed(t, alpha, beta, "PUT", path, sealed, len(sealed), nil)
	if got := c.answer(300 * time.Millisecond); got.status != 0 {
		t.Fatalf("answered %d while the sender still sends", got.status)
	}
	c.send(len(sealed))
	if got := c.answer(5 * time.Second); got.status != http.StatusOK {
		t.Fatalf("a retry: %d", got.status)
	}
	c = openFed(t, alpha, beta, "PUT", path, sealed, len(sealed), func(h http.Header) { h.Set("Expect", "100-continue") })
	if got := c.answer(5 * time.Second); got.status != http.StatusOK || got.took > 2*time.Second {
		t.Fatalf("a retry that asks first: %d after %v", got.status, got.took)
	}
}

// Who may write to a partner is read again before each request: also when a
// batch was refused and its messages go one by one, and between a message's
// files and the message (C55).
func TestWhoMayWriteIsReadBeforeEachRequest(t *testing.T) {
	alpha, beta, aylin, kamran, clock := heldLab(t)
	ctx := context.Background()
	nigar := beta.join(beta.invite("nigar", "Nigar"), 200)
	beta.access(alpha.domain, []string{"kamran", "nigar"}, 200)
	beta.gate.Store(gateCut)
	aylin.say(nigar, randomB64(64, 0), 200)
	for range 10 {
		aylin.say(kamran, randomB64(64, 0), 200)
	}
	if _, _, err := beta.st.SetAccess(alpha.domain, []string{"kamran", "nigar"}, []string{"kamran"}); err != nil {
		t.Fatal(err)
	}
	beta.gate.Store(gateOpen)
	// offAt takes Aylin off beta's list as the request that counts n comes.
	offAt := func(n int64) *atomic.Int64 {
		seen := new(atomic.Int64)
		f := func(string) {
			if seen.Add(1) == n {
				if _, _, err := alpha.st.SetAccess(heldPartner, []string{"aylin"}, nil); err != nil {
					panic(err)
				}
			}
		}
		beta.onMail.Store(&f)
		return seen
	}
	// The batch, then the one to Nigar, which is refused again, then three of
	// Kamran's: she is taken off during the third.
	seen := offAt(5)
	clock.Add(retryMost)
	alpha.srv.deliverHeld(ctx)
	if n := len(inboxBodies(t, kamran)); n != 3 || seen.Load() != 5 || alpha.st.Holds(heldPartner) {
		t.Fatalf("kamran got %d in %d requests, held %v", n, seen.Load(), alpha.st.Holds(heldPartner))
	}

	alpha.access(heldPartner, []string{"aylin"}, 200)
	quiet(t, alpha, beta)
	beta.gate.Store(gateCut)
	aylin.say(kamran, randomB64(64, 0), 200, aylin.upload(kamran.address, []byte("one")), aylin.upload(kamran.address, []byte("two")))
	beta.gate.Store(gateOpen)
	seen = offAt(1)
	clock.Add(retryMost)
	alpha.srv.deliverHeld(ctx)
	if n := len(inboxBodies(t, kamran)); n != 3 || seen.Load() != 1 || alpha.st.Holds(heldPartner) {
		t.Fatalf("taken off while her first file went: kamran has %d, %d requests, held %v", n, seen.Load(), alpha.st.Holds(heldPartner))
	}
}

// The Partners page says when what waits is files alone.
func TestThePartnersPageSaysWhenOnlyFilesWait(t *testing.T) {
	alpha, beta, aylin, _, kamran, _, clock := filesLab(t)
	ctx := context.Background()
	page := func() (since int64, files bool) {
		t.Helper()
		var list []partnerView
		beta.adminCall("partners", nil, &list, 200)
		return list[0].HeldSince, list[0].HeldFiles
	}
	alpha.gate.Store(gateCut)
	at := clock.Now().Unix()
	kamran.say(aylin, randomB64(64, 0), 200, kamran.upload(aylin.address, []byte("sealed")))
	if since, files := page(); since != at || files {
		t.Fatalf("while alpha is down: %d %v", since, files)
	}
	alpha.gate.Store(gateOpen)
	roomFor(alpha, 5)
	clock.Add(retryMost)
	beta.srv.deliverHeld(ctx)
	if since, files := page(); since != at || !files {
		t.Fatalf("while alpha has no room: %d %v", since, files)
	}
	// A partner that no longer takes our requests at all takes no mail either.
	alpha.gate.Store(gateNewer)
	clock.Add(retryMost)
	beta.srv.deliverHeld(ctx)
	if since, files := page(); since != at || files {
		t.Fatalf("while alpha takes nothing from this version: %d %v", since, files)
	}
	alpha.gate.Store(gateOpen)
	roomFor(alpha, 1<<40)
	clock.Add(retryMost)
	beta.srv.deliverHeld(ctx)
	if since, files := page(); since != 0 || files {
		t.Fatalf("once it went: %d %v", since, files)
	}
}

// Whatever comes and goes at the partner, each conversation's mail arrives
// whole, once and in order.
func TestEachConversationKeepsItsOrder(t *testing.T) {
	alpha, beta, aylin, murad, kamran, samir, clock := filesLab(t)
	ctx, stop := context.WithCancel(context.Background())
	var rounds sync.WaitGroup
	rounds.Go(func() {
		for ctx.Err() == nil {
			now := clock.Add(time.Second)
			// On a slow machine the clock passes the hour that the writers
			// stay signed in.
			beta.srv.mu.Lock()
			for k, v := range beta.srv.clients {
				v.expires = now.Add(ClientLifetime)
				beta.srv.clients[k] = v
			}
			beta.srv.mu.Unlock()
			// Not ctx: a request cut off after alpha stored its mail is sent
			// again, and the app drops what it opened already.
			beta.srv.startHeld(context.Background())
			time.Sleep(2 * time.Millisecond)
		}
	})
	rounds.Go(func() {
		for ctx.Err() == nil {
			switch rand.IntN(4) {
			case 0:
				alpha.gate.Store(gateCut)
			case 1:
				roomFor(alpha, 5)
			default:
				alpha.gate.Store(gateOpen)
				roomFor(alpha, 1<<40)
			}
			time.Sleep(time.Duration(1+rand.IntN(15)) * time.Millisecond)
		}
	})
	const each = 60
	// Bodies say who wrote them, and which they are, in the letters a sealed
	// body has.
	name := func(from, to, i int) string {
		return strings.TrimRight(fmt.Sprintf("%s%d%d%04d", strings.Repeat("A", 56), from, to, i), "=") + "AA"
	}
	from, to := []*device{kamran, samir}, []*device{aylin, murad}
	var writers sync.WaitGroup
	for f := range from {
		for d := range to {
			writers.Go(func() {
				for i := range each {
					var blobs []string
					if rand.IntN(3) == 0 {
						blobs = append(blobs, from[f].upload(to[d].address, []byte("sealed "+name(f, d, i))))
					}
					from[f].say(to[d], name(f, d, i), 200, blobs...)
				}
			})
		}
	}
	writers.Wait()
	stop()
	rounds.Wait()
	alpha.gate.Store(gateOpen)
	roomFor(alpha, 1<<40)
	beta.srv.heldWork.Wait()
	for range 3 {
		clock.Add(retryMost)
		beta.srv.deliverHeld(context.Background())
	}
	if beta.st.Holds(alpha.domain) {
		t.Fatal("mail still waits")
	}
	for d := range to {
		got := map[int][]string{}
		user := strings.TrimSuffix(to[d].address, "@"+alpha.domain)
		envs, err := alpha.st.Inbox(user, to[d].id, 1000, store.MaxQueuedBytes)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range envs {
			f := slices.IndexFunc(from, func(x *device) bool { return x.address == e.From })
			got[f] = append(got[f], e.Body)
		}
		for f := range from {
			var want []string
			for i := range each {
				want = append(want, name(f, d, i))
			}
			if !slices.Equal(got[f], want) {
				t.Errorf("conversation %d to %d: %d of %d, in order %v", f, d, len(got[f]), each, slices.IsSorted(got[f]))
			}
		}
	}
}
