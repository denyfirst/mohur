package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

const heldPartner = "beta.e2e.test"

// heldLab is two connected organizations whose people may write to each
// other. Both servers read one clock, which the test moves, so their signed
// requests stay within each other's five minutes. The change notices the
// setup sent have ended.
func heldLab(t *testing.T) (alpha, beta *org, aylin, kamran *device, clock *testClock) {
	t.Helper()
	l := newLab(t)
	alpha, beta = l.start("alpha.e2e.test"), l.start(heldPartner)
	aylin = alpha.join(alpha.invite("aylin", "Aylin"), 200)
	kamran = beta.join(beta.invite("kamran", "Kamran"), 200)
	connect(t, alpha, beta)
	alpha.access(heldPartner, []string{"aylin"}, 200)
	beta.access("alpha.e2e.test", []string{"kamran"}, 200)
	quiet(t, alpha, beta)
	clock = &testClock{}
	clock.Set(time.Now())
	alpha.srv.SetClock(clock.Now)
	beta.srv.SetClock(clock.Now)
	return alpha, beta, aylin, kamran, clock
}

// say sends one envelope with the given body and files.
func (d *device) say(to *device, body string, want int, blobs ...string) {
	d.org.lab.t.Helper()
	env := map[string]any{"to": to.address, "toDevice": to.id, "type": 2, "body": body}
	if len(blobs) > 0 {
		env["blobs"] = blobs
	}
	d.call("POST", "/api/v1/send", map[string]any{"envelopes": []map[string]any{env}}, nil, want)
}

// heldBodies is what waits on o for a partner, oldest first.
func heldBodies(t *testing.T, o *org, domain string) []string {
	t.Helper()
	held, err := heldFor(o.st, domain, store.MaxHeld)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, h := range held {
		out = append(out, h.Env.Body)
	}
	return out
}

// inboxBodies is what waits for d on its own server, read from the store so
// that it works while the server lets no one in.
func inboxBodies(t *testing.T, d *device) []string {
	t.Helper()
	user, _, _ := proto.Address(d.address)
	envs, err := d.org.st.Inbox(user, d.id, 100, store.MaxQueuedBytes)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range envs {
		out = append(out, e.Body)
	}
	return out
}

// A partner that cannot be reached, or is busy, gets its mail later: the
// sender's server keeps it, tries again less and less often, and then sends
// it, its file and what was sent meanwhile in the order they were sent.
func TestMailWaitsForAPartnerThatCannotBeReached(t *testing.T) {
	alpha, beta, aylin, kamran, clock := heldLab(t)
	ctx := context.Background()

	beta.gate.Store(gateCut)
	file := []byte(strings.Repeat("sealed file ", 1000))
	blob := aylin.upload(kamran.address, file)
	first, second, third, fourth := randomB64(64, 0), randomB64(64, 0), randomB64(64, 0), randomB64(64, 0)
	aylin.say(kamran, first, 200, blob)
	hits := beta.mailHits.Load()
	if hits == 0 {
		t.Fatal("the first message was not tried at once")
	}
	// Mail already waits for beta, so this one is not tried ahead of it.
	aylin.say(kamran, second, 200)
	if beta.mailHits.Load() != hits {
		t.Fatal("a message went ahead of the one waiting")
	}
	if got := heldBodies(t, alpha, heldPartner); !slices.Equal(got, []string{first, second}) {
		t.Fatalf("held = %v", got)
	}
	if got := inboxBodies(t, kamran); len(got) != 0 {
		t.Fatalf("beta took %v while cut off", got)
	}

	// Tries come 30 seconds after the first, then after twice as long each
	// time, at most ten minutes apart. A partner that is busy, or does not
	// take our signature, is waited for in the same way.
	for _, step := range []struct {
		wait time.Duration
		gate int32
	}{
		{30 * time.Second, gateCut}, {time.Minute, gateCut}, {2 * time.Minute, gateCut}, {4 * time.Minute, gateBusy},
		{8 * time.Minute, gateRefuse}, {10 * time.Minute, gateCut}, {10 * time.Minute, gateBusy},
	} {
		beta.gate.Store(step.gate)
		clock.Add(step.wait - time.Second)
		alpha.srv.deliverHeld(ctx)
		if beta.mailHits.Load() != hits {
			t.Fatalf("tried a second before %v", step.wait)
		}
		clock.Add(time.Second)
		alpha.srv.deliverHeld(ctx)
		if beta.mailHits.Load() == hits {
			t.Fatalf("not tried after %v", step.wait)
		}
		hits = beta.mailHits.Load()
		if got := heldBodies(t, alpha, heldPartner); len(got) != 2 {
			t.Fatalf("held after %v = %v", step.wait, got)
		}
	}

	// Beta is back. A message sent now still goes behind the two waiting.
	beta.gate.Store(gateOpen)
	aylin.say(kamran, third, 200)
	if got := inboxBodies(t, kamran); len(got) != 0 {
		t.Fatalf("went ahead of the waiting mail: %v", got)
	}
	clock.Add(10 * time.Minute)
	alpha.srv.deliverHeld(ctx)
	got := kamran.inbox()
	var bodies []string
	for _, e := range got {
		bodies = append(bodies, e.Body)
	}
	if !slices.Equal(bodies, []string{first, second, third}) {
		t.Fatalf("beta got %v", bodies)
	}
	if got[0].From != aylin.address || got[0].FromCert.Check(alpha.key, "alpha.e2e.test") != nil || len(got[0].Blobs) != 1 {
		t.Fatalf("first = %+v", got[0])
	}
	if data, status := kamran.download(got[0].Blobs[0]); status != 200 || string(data) != string(file) {
		t.Fatalf("file: %d, %d bytes", status, len(data))
	}
	if _, err := alpha.st.Blob(blob); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("alpha kept its copy of the delivered file: %v", err)
	}
	if domains, _ := alpha.st.HeldDomains(); alpha.st.Holds(heldPartner) || len(domains) != 0 {
		t.Fatalf("still held for %v", domains)
	}
	if !alpha.srv.retryDue(heldPartner) {
		t.Fatal("the wait outlived the mail")
	}

	// With nothing waiting, the next message goes at once.
	aylin.say(kamran, fourth, 200)
	if got := inboxBodies(t, kamran); !slices.Equal(got, []string{first, second, third, fourth}) {
		t.Fatalf("beta has %v", got)
	}
}

// Held mail leaves only while its sender may still write to the partner and
// the partner takes it. Mail that will never go is dropped with its files and
// stops nothing behind it; a paused connection keeps it; removing the partner
// drops it.
func TestHeldMailGoesOnlyWhileItMay(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	ctx := context.Background()
	due := func() {
		t.Helper()
		alpha.srv.retryDone(heldPartner)
		alpha.srv.deliverHeld(ctx)
	}
	gone := func(blob string) {
		t.Helper()
		if _, err := alpha.st.Blob(blob); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("the file of dropped mail is kept: %v", err)
		}
	}

	// Our admin takes Aylin off beta's list: what she sent before stays here.
	beta.gate.Store(gateCut)
	blob := aylin.upload(kamran.address, []byte("sealed"))
	aylin.say(kamran, randomB64(64, 0), 200, blob)
	aylin.say(kamran, randomB64(64, 0), 200)
	alpha.access(heldPartner, []string{}, 200)
	beta.gate.Store(gateOpen)
	hits := beta.mailHits.Load()
	due()
	if beta.mailHits.Load() != hits || len(heldBodies(t, alpha, heldPartner)) != 0 || len(inboxBodies(t, kamran)) != 0 {
		t.Fatal("mail from someone no longer chosen left or stayed")
	}
	gone(blob)

	// Beta's admin no longer lets Kamran hear from alpha: beta refuses, and
	// the mail is dropped.
	alpha.access(heldPartner, []string{"aylin"}, 200)
	beta.gate.Store(gateCut)
	aylin.say(kamran, randomB64(64, 0), 200)
	beta.gate.Store(gateOpen)
	beta.access("alpha.e2e.test", []string{}, 200)
	hits = beta.mailHits.Load()
	due()
	if beta.mailHits.Load() == hits || len(heldBodies(t, alpha, heldPartner)) != 0 || len(inboxBodies(t, kamran)) != 0 {
		t.Fatal("mail the partner refuses was not tried once and dropped")
	}

	// Two messages name one file, as when the app sent one again. Both take
	// it along, and the file goes once the last of them has gone.
	beta.access("alpha.e2e.test", []string{"kamran"}, 200)
	beta.gate.Store(gateCut)
	blob = aylin.upload(kamran.address, []byte("sealed again"))
	a, b, c := randomB64(64, 0), randomB64(64, 0), randomB64(64, 0)
	aylin.say(kamran, a, 200, blob)
	aylin.say(kamran, b, 200, blob)
	aylin.say(kamran, c, 200)
	beta.gate.Store(gateOpen)
	due()
	if got := inboxBodies(t, kamran); !slices.Equal(got, []string{a, b, c}) {
		t.Fatalf("beta has %v", got)
	}
	if alpha.st.Holds(heldPartner) {
		t.Fatal("still held")
	}
	gone(blob)

	// Beta shows another key, so the connection is paused until our admin
	// decides: the mail waits. Removing beta drops it and its file.
	beta.gate.Store(gateCut)
	blob = aylin.upload(kamran.address, []byte("one more"))
	aylin.say(kamran, randomB64(64, 0), 200, blob)
	beta.gate.Store(gateOpen)
	otherKey, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := alpha.st.KeyMismatch(proto.OrgDoc{Domain: heldPartner, Name: "Beta LLC", Server: beta.server, Key: proto.B64(otherKey)}); err != nil {
		t.Fatal(err)
	}
	hits = beta.mailHits.Load()
	due()
	if beta.mailHits.Load() != hits || len(heldBodies(t, alpha, heldPartner)) != 1 {
		t.Fatal("a paused connection sent or dropped its mail")
	}
	alpha.adminCall("partners/remove", map[string]any{"domain": heldPartner, "state": store.KeyChanged}, nil, 200)
	if alpha.st.Holds(heldPartner) {
		t.Fatal("mail for a removed partner is kept")
	}
	gone(blob)
}

// A partner already has as much mail waiting as a server keeps: the app is
// told to try again later and keeps the message itself.
func TestHeldMailIsBounded(t *testing.T) {
	alpha, _, aylin, kamran, _ := heldLab(t)
	envs := make([]proto.Envelope, store.MaxHeld)
	for i := range envs {
		envs[i] = proto.Envelope{ID: randomID(), From: aylin.address, FromDevice: aylin.id, FromCert: aylin.cert, To: kamran.address,
			ToDevice: kamran.id, Type: 2, Body: randomB64(64, 0), Time: time.Now().Unix()}
	}
	if err := alpha.st.Hold(heldPartner, envs); err != nil {
		t.Fatal(err)
	}
	msg := aylin.toldToWait("POST", "/api/v1/send", map[string]any{"envelopes": []map[string]any{{"to": kamran.address, "toDevice": kamran.id, "type": 2, "body": randomB64(64, 0)}}})
	if !strings.Contains(msg, "too much is already waiting") {
		t.Fatalf("send: %q", msg)
	}
	if n := len(heldBodies(t, alpha, heldPartner)); n != store.MaxHeld {
		t.Fatalf("held %d", n)
	}
}

// An answer no release gives leaves the message with its app, which hears why.
func TestAnOddAnswerLeavesTheMessageWithItsApp(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	beta.gate.Store(gateOdd)
	code, a := aylin.answer("POST", "/api/v1/send", map[string]any{"envelopes": []map[string]any{envTo(kamran, randomB64(64, 0))}})
	if code != http.StatusBadGateway || !a.Waits || a.Error != beta.domain+" could not be reached. Mohur will try again." {
		t.Fatalf("send: %d %+v", code, a)
	}
	if n := len(heldBodies(t, alpha, beta.domain)); n != 0 {
		t.Fatalf("held %d as well", n)
	}
}

// Every refusal that says a message waits, or is tried again, is marked as one
// the app shows with that message (C156), those no test can bring about too.
func TestWordsForAMessageThatWaitsAreMarked(t *testing.T) {
	marked := 0
	for _, file := range []string{"api.go", "devices.go", "fed.go", "held.go"} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if !strings.Contains(line, "Mohur will try again.\"") && !strings.Contains(line, "Your message waits until") {
				continue
			}
			if marked++; !strings.Contains(line, "failWaits(w, ") {
				t.Errorf("%s:%d says so without the mark: %s", file, i+1, strings.TrimSpace(line))
			}
		}
	}
	if marked != 8 {
		t.Errorf("found %d such refusals, not 8: the search or the words changed", marked)
	}
}

// The server's own background work sends held mail once it is due.
func TestRunSendsHeldMail(t *testing.T) {
	t.Parallel()
	alpha, beta, aylin, kamran, clock := heldLab(t)
	beta.gate.Store(gateCut)
	body := randomB64(64, 0)
	aylin.say(kamran, body, 200)
	beta.gate.Store(gateOpen)
	clock.Add(retryFirst)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go alpha.srv.Run(ctx)
	for end := time.Now().Add(3 * holdTick); !slices.Equal(inboxBodies(t, kamran), []string{body}); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("held mail was not sent")
		}
	}
}

// A message waits on servers at most 30 days in all, from when its sender's
// server took it: the partner keeps mail that waited there only for what is
// left, and takes but drops mail whose time is over. A clock ahead gives no
// extra time.
func TestMailWaitsThirtyDaysInAll(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	const day = 24 * time.Hour
	now := time.Now()
	deliver := func(sent time.Time) string {
		t.Helper()
		env := proto.Envelope{ID: randomID(), From: aylin.address, FromDevice: aylin.id, FromCert: aylin.cert, To: kamran.address,
			ToDevice: kamran.id, Type: 2, Body: randomB64(64, 0), Time: sent.Unix()}
		body, _ := json.Marshal(map[string]any{"envelopes": []proto.Envelope{env}})
		if s := fedRaw(t, alpha, beta, "POST", "/fed/v1/deliver", body, nil); s != 200 {
			t.Fatalf("deliver: %d", s)
		}
		return env.Body
	}
	waited := deliver(now.Add(-29 * day))
	_ = deliver(now.Add(-30*day - time.Minute))
	ahead := deliver(now.Add(time.Hour))
	at := func(d time.Duration) []string {
		t.Helper()
		beta.st.SetClock(func() time.Time { return now.Add(d) })
		return inboxBodies(t, kamran)
	}
	for _, step := range []struct {
		after time.Duration
		want  []string
	}{
		{0, []string{waited, ahead}},
		{day - time.Minute, []string{waited, ahead}},
		{day + time.Minute, []string{ahead}},
		{30*day - time.Minute, []string{ahead}},
		{30*day + time.Minute, nil},
	} {
		if got := at(step.after); !slices.Equal(got, step.want) {
			t.Fatalf("%v later: %v, want %v", step.after, got, step.want)
		}
	}
}

// A person writing first to someone at a partner that cannot give keys now,
// because it cannot be reached, is busy, does not take our signature or runs
// an older Mohur, is told to wait, as for mail: the app keeps the message and
// tries again. A partner that answers there is no one to write to is final.
func TestKeysWaitForAPartnerThatCannotGiveThemNow(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	keys := "/api/v1/keys?address=" + kamran.address
	for _, c := range []struct {
		gate int32
		says string
	}{
		{gateCut, "could not be reached. Mohur will try again."},
		{gateBusy, "could not be reached. Mohur will try again."},
		{gateRefuse, "could not be reached. Mohur will try again."},
		{gateOld, "runs an older version of Mohur. Your message waits until its admin updates Mohur."},
	} {
		beta.gate.Store(c.gate)
		if msg := aylin.toldToWait("GET", keys, nil); !strings.HasSuffix(msg, c.says) || !strings.Contains(msg, beta.domain) {
			t.Fatalf("gate %d: %q", c.gate, msg)
		}
	}
	beta.gate.Store(gateOpen)
	var got struct {
		Bundles []proto.Bundle `json:"bundles"`
	}
	aylin.call("GET", keys, nil, &got, 200)
	if len(got.Bundles) != 1 || got.Bundles[0].Cert.Address != kamran.address {
		t.Fatalf("keys once beta answers: %+v", got)
	}
	// No such person there, or one its admin has not chosen: nothing to wait
	// for, and the same words as a message to them gets (C165).
	const notChosen = "That person at Beta LLC cannot receive messages from you. Their admin chooses who can."
	if code, msg := aylin.raw("GET", "/api/v1/keys?address=nobody@"+beta.domain, nil); code != http.StatusForbidden || msg != notChosen {
		t.Fatalf("someone not there: %d %q", code, msg)
	}
	beta.access(alpha.domain, []string{}, 200)
	if code, msg := aylin.raw("GET", keys, nil); code != http.StatusForbidden || msg != notChosen {
		t.Fatalf("someone beta has not chosen: %d %q", code, msg)
	}
}

// deliverHeld sends the held mail that is due and waits until it is done.
func (s *Server) deliverHeld(ctx context.Context) {
	s.startHeld(ctx)
	s.heldWork.Wait()
}

// heldFor is up to limit envelopes waiting for a partner, oldest first.
func heldFor(s *store.Store, domain string, limit int) ([]store.Held, error) {
	var out []store.Held
	err := s.EachHeld(domain, func(h store.Held) bool {
		if len(out) < limit {
			out = append(out, h)
		}
		return len(out) < limit
	})
	return out, err
}
