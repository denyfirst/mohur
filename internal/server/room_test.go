package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// setWait makes requests wait for room at most d.
func (m *room) setWait(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.wait = d
}

// taken is how much of the room is taken, in all.
func (m *room) taken() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.used
}

// fill takes n of the room for who until the returned function is called.
func (m *room) fill(t *testing.T, who string, n int64) (give func()) {
	t.Helper()
	give, ok := m.take(context.Background(), who, n, slog.New(slog.DiscardHandler))
	if !ok {
		t.Fatalf("no room for %d of %s", n, who)
	}
	return give
}

// fillAll takes all of the room, for people or partners who are not there.
func (m *room) fillAll(t *testing.T) (give func()) {
	t.Helper()
	var gives []func()
	for i := range m.most / m.share {
		gives = append(gives, m.fill(t, "made-up"+string(rune('a'+i)), m.share))
	}
	return func() {
		for _, g := range gives {
			g()
		}
	}
}

func TestRoomIsSharedAndGivenBack(t *testing.T) {
	var logs logBuffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	ctx := context.Background()
	m := newRoom(10, 6, "no room")
	m.setWait(20 * time.Millisecond)
	take := func(who string, n int64, want bool) func() {
		t.Helper()
		give, ok := m.take(ctx, who, n, log)
		if ok != want {
			t.Fatalf("%d for %s: %v, with %d taken", n, who, ok, m.taken())
		}
		return give
	}
	a := take("aylin", 6, true)
	take("aylin", 1, false) // past her share
	k := take("kamran", 4, true)
	take("murad", 1, false) // past what there is
	take("murad", 0, true)()
	if n := strings.Count(logs.String(), "no room"); n != 1 || strings.Contains(logs.String(), "aylin") || strings.Contains(logs.String(), "murad") {
		t.Fatalf("logged %d times:\n%s", n, logs.String())
	}
	a()
	a() // a second time gives nothing more back
	if m.taken() != 4 {
		t.Fatalf("%d taken once aylin's was given back", m.taken())
	}
	k()
	m.mu.Lock()
	left := len(m.by)
	m.mu.Unlock()
	if m.taken() != 0 || left != 0 {
		t.Fatalf("%d taken by %d", m.taken(), left)
	}

	// One that waits gets the room as soon as it is given back.
	m.setWait(5 * time.Second)
	a = take("aylin", 6, true)
	k = take("kamran", 4, true)
	got := make(chan func())
	start := time.Now()
	go func() {
		give, _ := m.take(ctx, "murad", 6, log)
		got <- give
	}()
	k() // not enough yet
	select {
	case <-got:
		t.Fatal("murad got more than there was")
	case <-time.After(50 * time.Millisecond):
	}
	a()
	if give := <-got; give == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("murad waited %v", time.Since(start))
	} else {
		give()
	}

	// One whose connection ended waits no longer.
	a = take("aylin", 6, true)
	gone, cancel := context.WithCancel(ctx)
	cancel()
	start = time.Now()
	if _, ok := m.take(gone, "aylin", 1, log); ok || time.Since(start) > 2*time.Second {
		t.Fatalf("%v after %v", ok, time.Since(start))
	}
	a()
	if m.taken() != 0 {
		t.Fatalf("%d taken at the end", m.taken())
	}
}

// The room is what the documentation says, and the largest mail there can be
// fits in one request, from an app and from a partner.
func TestTheRoomIsAsDocumented(t *testing.T) {
	if maxMailBody != 12<<20 || mailShare != 12<<20 || mailMost != 48<<20 || maxInboxBytes != 4<<20 || personRequests != 64 || roomWait != 4*time.Second {
		t.Fatal("docs/ARCHITECTURE.md, Connections, gives other numbers")
	}
	// The app waits 30 seconds for its message to be taken (net.mjs).
	if 2*roomWait+directTry >= 30*time.Second || roomWait >= directTry {
		t.Fatal("whoever asks gives up before it is told to wait")
	}
	address := strings.Repeat("a", 64) + "@" + strings.Repeat(strings.Repeat("b", 62)+".", 3) + "example.test"
	e := proto.Envelope{ID: randomID(), From: address, FromDevice: proto.MaxDeviceID, To: address, ToDevice: proto.MaxDeviceID, Type: 2, Body: randomB64(proto.MaxBody, 0), Time: time.Now().Unix()}
	e.FromCert = proto.DeviceCert{Address: address, Name: strings.Repeat("ə", 200), Device: proto.MaxDeviceID, IdentityKey: randomB64(64, 0), AuthKey: randomB64(64, 0), Sig: randomB64(64, 0)}
	for range proto.MaxBlobsPerEnv {
		e.Blobs = append(e.Blobs, randomID())
	}
	one, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if most := (len(one) + 1) * proto.MaxEnvelopesSend; most+1<<10 > maxMailBody {
		t.Fatalf("the largest mail is %d bytes, past %d", most, maxMailBody)
	}
}

// stalled starts a request of d's to send mail that says it carries n bytes
// and sends only the first; the returned function cuts it off.
func (d *device) stalled(t *testing.T, n int64) (cut func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r, w := io.Pipe()
	req, _ := http.NewRequestWithContext(ctx, "POST", d.org.url("/api/v1/send"), r)
	req.ContentLength = n
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+d.token)
	go func() {
		if resp, err := d.http.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
	go func() { _, _ = w.Write([]byte(`{"envelopes":[`)) }()
	t.Cleanup(cancel)
	return cancel
}

// What the apps send is read only while there is room for it: one person
// takes no more than their share, whoever is past it is told that the
// message waits, and a request cut off gives its room back.
func TestLargeMailFromAppsIsReadOnlyWhileThereIsRoom(t *testing.T) {
	alpha := newLab(t).start("alpha.e2e.test")
	aylin, murad := alpha.join(alpha.invite("aylin", "Aylin"), 200), alpha.join(alpha.invite("murad", "Murad"), 200)
	m := alpha.srv.appMail
	m.setWait(100 * time.Millisecond)
	message := func(to *device) map[string]any {
		return map[string]any{"envelopes": []map[string]any{{"to": to.address, "toDevice": to.id, "type": 2, "body": randomB64(64, 0)}}}
	}

	cut := aylin.stalled(t, maxMailBody)
	eventually(t, func() bool { return m.taken() == mailShare }, "aylin's request being read")
	if why := aylin.toldToWait("POST", "/api/v1/send", message(murad)); why != busyWords {
		t.Fatalf("aylin was told %q", why)
	}
	murad.call("POST", "/api/v1/send", message(aylin), nil, 200)
	cut()
	eventually(t, func() bool { return m.taken() == 0 }, "aylin's room given back")
	aylin.call("POST", "/api/v1/send", message(murad), nil, 200)

	// One that does not say how much it carries takes a whole share.
	cut = murad.stalled(t, -1)
	eventually(t, func() bool { return m.taken() == mailShare }, "murad's request being read")
	cut()
	eventually(t, func() bool { return m.taken() == 0 }, "murad's room given back")

	// Everyone waits when others hold all of it, and goes on after.
	give := m.fillAll(t)
	aylin.toldToWait("POST", "/api/v1/send", message(murad))
	m.setWait(5 * time.Second)
	go func() {
		time.Sleep(50 * time.Millisecond)
		give()
	}()
	aylin.call("POST", "/api/v1/send", message(murad), nil, 200)

	// More than any mail is refused with nothing read.
	if code, _ := aylin.raw("POST", "/api/v1/send", map[string]any{"envelopes": strings.Repeat("a", maxMailBody)}); code != http.StatusBadRequest {
		t.Fatalf("too large: %d", code)
	}
	eventually(t, func() bool { return m.taken() == 0 }, "all of it given back")
}

// A partner's mail has its own room, which holds up nobody here: it is told
// to try again before a byte is read, keeps its mail, and sends it after.
func TestLargeMailFromPartnersHasItsOwnRoom(t *testing.T) {
	alpha, beta, gamma, aylin, kamran := fedLab(t)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	m := alpha.srv.fedMail
	m.setWait(100 * time.Millisecond)
	// Large enough that a refusal does not wait for it to come.
	body := make([]byte, 1<<20)

	first := openFed(t, beta, alpha, "POST", "/fed/v1/deliver", body, maxMailBody, nil)
	eventually(t, func() bool { return m.taken() == mailShare }, "beta's delivery being read")
	got := openFed(t, beta, alpha, "POST", "/fed/v1/deliver", body, len(body), nil).answer(5 * time.Second)
	if got.status != http.StatusServiceUnavailable || got.msg != "Try again later." {
		t.Fatalf("past beta's share: %d %q", got.status, got.msg)
	}
	// Its notices need no room, and a stranger takes none.
	if s := fedRaw(t, beta, alpha, "POST", "/fed/v1/changed", []byte("{}"), nil); s != http.StatusOK {
		t.Fatalf("beta's notice: %d", s)
	}
	_ = first.conn.Close()
	eventually(t, func() bool { return m.taken() == 0 }, "beta's room given back")
	if got := openFed(t, gamma, alpha, "POST", "/fed/v1/deliver", body, maxMailBody, nil).answer(5 * time.Second); got.status != http.StatusForbidden || m.taken() != 0 {
		t.Fatalf("a stranger: %d, %d taken", got.status, m.taken())
	}

	// With all of it taken, people here still write to each other and to the
	// partner, whose server keeps what its people send and brings it once
	// there is room.
	give := m.fillAll(t)
	waits, here, out := randomB64(64, 0), randomB64(64, 0), randomB64(64, 0)
	kamran.say(aylin, waits, 200)
	if held := heldBodies(t, beta, alpha.domain); len(held) != 1 || held[0] != waits {
		t.Fatalf("beta keeps %d messages", len(held))
	}
	murad.say(aylin, here, 200)
	aylin.say(kamran, out, 200)
	give()
	beta.srv.SetClock(func() time.Time { return time.Now().Add(retryFirst + time.Second) })
	beta.srv.deliverHeld(context.Background())
	if got := bodiesOf(aylin.inbox()); len(got) != 2 || got[0] != here || got[1] != waits {
		t.Fatalf("aylin has %d messages", len(got))
	}
	if got := bodiesOf(kamran.inbox()); len(got) != 1 || got[0] != out {
		t.Fatalf("kamran has %d messages", len(got))
	}
}

// An answer of the inbox carries a few megabytes at most, always at least
// one message, and the app gets the rest by asking again. With no room it is
// told to wait; an inbox with nothing in it needs none.
func TestAnAnswerOfTheInboxIsBounded(t *testing.T) {
	alpha := newLab(t).start("alpha.e2e.test")
	aylin, murad := alpha.join(alpha.invite("aylin", "Aylin"), 200), alpha.join(alpha.invite("murad", "Murad"), 200)
	const n = 30
	large := randomB64(proto.MaxBody, 0)
	mail := make([]store.Mail, n)
	for i := range mail {
		mail[i] = store.Mail{Env: proto.Envelope{ID: randomID(), From: murad.address, To: aylin.address, ToDevice: aylin.id, Type: 2, Body: large}, Sent: time.Now()}
	}
	if _, _, err := alpha.st.EnqueueAll(mail, false); err != nil {
		t.Fatal(err)
	}
	m := alpha.srv.appMail
	m.setWait(100 * time.Millisecond)
	var ids []string
	for rounds := 0; len(ids) < n; rounds++ {
		envs := aylin.inbox()
		if size := len(envs) * len(large); len(envs) == 0 || size > maxInboxBytes || (len(ids)+len(envs) < n && size < maxInboxBytes/2) {
			t.Fatalf("round %d: %d messages", rounds, len(envs))
		}
		var these []string
		for _, e := range envs {
			these = append(these, e.ID)
		}
		aylin.call("POST", "/api/v1/inbox/ack", map[string]any{"ids": these}, nil, 200)
		ids = append(ids, these...)
	}
	for i, id := range ids {
		if id != mail[i].Env.ID {
			t.Fatalf("message %d came out of its order", i)
		}
	}
	eventually(t, func() bool { return m.taken() == 0 }, "the room given back")

	give := m.fillAll(t)
	if got := aylin.inbox(); len(got) != 0 {
		t.Fatalf("%d messages in an empty inbox", len(got))
	}
	one := store.Mail{Env: proto.Envelope{ID: randomID(), From: murad.address, To: aylin.address, ToDevice: aylin.id, Type: 2, Body: randomB64(64, 0)}, Sent: time.Now()}
	if _, _, err := alpha.st.EnqueueAll([]store.Mail{one}, false); err != nil {
		t.Fatal(err)
	}
	if why := aylin.toldToWait("GET", "/api/v1/inbox", nil); why != busyWords {
		t.Fatalf("aylin was told %q", why)
	}
	give()
	if got := aylin.inbox(); len(got) != 1 {
		t.Fatalf("%d messages once there was room", len(got))
	}
	// Mail that comes while the app waits for it takes room as well, and
	// gives it back.
	aylin.call("POST", "/api/v1/inbox/ack", map[string]any{"ids": []string{aylin.inbox()[0].ID}}, nil, 200)
	came := make(chan int, 1)
	go func() {
		var res struct {
			Envelopes []proto.Envelope `json:"envelopes"`
		}
		aylin.call("GET", "/api/v1/inbox?wait=1", nil, &res, 200)
		came <- len(res.Envelopes)
	}()
	time.Sleep(50 * time.Millisecond)
	murad.say(aylin, randomB64(64, 0), 200)
	if got := <-came; got != 1 {
		t.Fatalf("%d messages came to an app that waited", got)
	}
	eventually(t, func() bool { return m.taken() == 0 }, "the room given back after a wait")
}

// One person's requests are handled so many at once, from all their
// computers; past that they are told to wait, and nobody else is.
func TestOnePersonsRequestsAreHandledSoManyAtOnce(t *testing.T) {
	alpha := newLab(t).start("alpha.e2e.test")
	aylin, murad := alpha.join(alpha.invite("aylin", "Aylin"), 200), alpha.join(alpha.invite("murad", "Murad"), 200)
	asks := alpha.srv.asks
	asks.setWait(100 * time.Millisecond)
	give := asks.fill(t, "aylin", personRequests)
	if why := aylin.toldToWait("GET", "/api/v1/inbox", nil); why != busyWords {
		t.Fatalf("aylin was told %q", why)
	}
	murad.inbox()
	give()
	aylin.inbox()
	eventually(t, func() bool { return asks.taken() == 0 }, "every request counted out")
}
