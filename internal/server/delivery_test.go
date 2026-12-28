package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// bodiesOf is the bodies of envelopes, in order.
func bodiesOf(envs []proto.Envelope) []string {
	var out []string
	for _, e := range envs {
		out = append(out, e.Body)
	}
	return out
}

// countFiles counts the files a partner's server is sent.
func countFiles(o *org) *atomic.Int64 {
	n := new(atomic.Int64)
	f := func(p string) {
		if strings.HasPrefix(p, "/fed/v1/blobs/") {
			n.Add(1)
		}
	}
	o.onMail.Store(&f)
	return n
}

// fill gives d's device as much waiting mail as a device keeps, from people
// at two partners, as no one of them may send it all.
func fill(t *testing.T, d *device) {
	t.Helper()
	flood(t, d, store.MaxQueued-waiting(t, d), "one@elsewhere.test", "two@elsewhere.test", "one@somewhere.test", "two@somewhere.test")
}

// flood leaves n envelopes waiting for d's device, from senders in turn.
func flood(t *testing.T, d *device, n int, from ...string) {
	t.Helper()
	before := waiting(t, d)
	mail := make([]store.Mail, n)
	for i := range mail {
		mail[i] = store.Mail{Env: proto.Envelope{ID: randomID(), From: from[i%len(from)], To: d.address, ToDevice: d.id, Type: 2, Body: "c2VhbGVk"}, Sent: time.Now()}
	}
	if _, _, err := d.org.st.EnqueueAll(mail, false); err != nil {
		t.Fatal(err)
	}
	if got := waiting(t, d) - before; got != n {
		t.Fatalf("%d of %d envelopes wait", got, n)
	}
}

// waiting is how many envelopes wait for d's device.
func waiting(t *testing.T, d *device) int {
	t.Helper()
	user, _, _ := proto.Address(d.address)
	envs, err := d.org.st.Inbox(user, d.id, 2*store.MaxQueued, store.MaxQueuedBytes)
	if err != nil {
		t.Fatal(err)
	}
	return len(envs)
}

// A file for someone with two devices reaches both, whether it goes at once
// or waits for the partner: it goes to the partner once per try, and stays
// here until the last envelope that names it has gone.
func TestAFileReachesEveryDeviceAndGoesOnce(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	ctx := context.Background()
	laptop := kamran.addDevice()
	files := countFiles(beta)
	data := []byte(strings.Repeat("sealed file ", 1000))
	check := func(blob, body string) {
		t.Helper()
		for _, d := range []*device{kamran, laptop} {
			got := d.inbox()
			i := slices.Index(bodiesOf(got), body)
			if i < 0 || !slices.Equal(got[i].Blobs, []string{blob}) {
				t.Fatalf("device %d has %v", d.id, bodiesOf(got))
			}
			if b, status := d.download(blob); status != 200 || string(b) != string(data) {
				t.Fatalf("device %d file: %d", d.id, status)
			}
		}
		if _, err := alpha.st.Blob(blob); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("alpha kept the delivered file: %v", err)
		}
	}

	blob := aylin.upload(kamran.address, data)
	body := randomB64(64, 0)
	aylin.sendAll(200, envTo(kamran, body, blob), envTo(laptop, body, blob))
	if n := files.Load(); n != 1 {
		t.Fatalf("the file went %d times", n)
	}
	check(blob, body)

	beta.gate.Store(gateCut)
	blob = aylin.upload(kamran.address, data)
	body = randomB64(64, 0)
	aylin.sendAll(200, envTo(kamran, body, blob), envTo(laptop, body, blob))
	if got := heldBodies(t, alpha, heldPartner); len(got) != 2 {
		t.Fatalf("held %v", got)
	}
	if f, err := alpha.st.Blob(blob); err != nil || f.Held != 2 {
		t.Fatalf("held file %+v, %v", f, err)
	}
	beta.gate.Store(gateOpen)
	files.Store(0)
	alpha.srv.retryDone(heldPartner)
	alpha.srv.deliverHeld(ctx)
	if n := files.Load(); n != 1 {
		t.Fatalf("the held file went %d times", n)
	}
	if alpha.st.Holds(heldPartner) {
		t.Fatal("still held")
	}
	check(blob, body)
}

// A device nobody opens fills only its own waiting mail: the person's other
// devices still get theirs, and a message reaches them as sent. Only when
// every device of the recipient is full is the sender's app told to wait.
func TestADeviceWithTooMuchWaitingHoldsUpNoOther(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	laptop := kamran.addDevice()
	aylinLaptop := aylin.addDevice()
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)

	// From a partner.
	fill(t, laptop)
	body := randomB64(64, 0)
	aylin.sendAll(200, envTo(kamran, body), envTo(laptop, body))
	if got := bodiesOf(kamran.inbox()); !slices.Contains(got, body) {
		t.Fatalf("kamran's desktop has %v", got)
	}
	if n := waiting(t, laptop); n != store.MaxQueued {
		t.Fatalf("the full laptop has %d waiting", n)
	}

	// From a colleague.
	fill(t, aylinLaptop)
	body = randomB64(64, 0)
	murad.sendAll(200, envTo(aylin, body), envTo(aylinLaptop, body))
	if got := bodiesOf(aylin.inbox()); !slices.Contains(got, body) {
		t.Fatalf("aylin's desktop has %v", got)
	}

	// A copy for one's own full laptop is left out, and the message is sent.
	body = randomB64(64, 0)
	aylin.sendAll(200, envTo(kamran, body), envTo(laptop, body), envTo(aylinLaptop, body))
	if got := bodiesOf(kamran.inbox()); !slices.Contains(got, body) {
		t.Fatalf("kamran has %v", got)
	}

	// Every device of Aylin is full: Murad's app is told to wait and keeps the
	// message, and nothing of it is stored, not the copy for Murad's laptop.
	fill(t, aylin)
	muradLaptop := murad.addDevice()
	msg := murad.toldToWait("POST", "/api/v1/send", map[string]any{"envelopes": []map[string]any{
		envTo(aylin, body), envTo(aylinLaptop, body), envTo(muradLaptop, body)}})
	if !strings.Contains(msg, "Too much is waiting") {
		t.Fatalf("send to someone whose devices are all full: %q", msg)
	}
	if n := waiting(t, muradLaptop); n != 0 {
		t.Fatalf("murad's laptop got %d copies of a message that was not sent", n)
	}

	// From a partner, a person whose devices are all full is left out, and
	// the others in the same request get their mail.
	fill(t, kamran)
	nigar := beta.join(beta.invite("nigar", "Nigar"), 200)
	beta.access("alpha.e2e.test", []string{"kamran", "nigar"}, 200)
	body = randomB64(64, 0)
	aylin.sendAll(200, envTo(kamran, body), envTo(laptop, body), envTo(nigar, body))
	if got := bodiesOf(nigar.inbox()); !slices.Equal(got, []string{body}) {
		t.Fatalf("nigar has %v", got)
	}
	if waiting(t, kamran) != store.MaxQueued || waiting(t, laptop) != store.MaxQueued {
		t.Fatal("a full device took more")
	}
}

// A partner that cannot store a file now answers so that the sender keeps
// it and tries again, and a file cut off when the partner stopped does not
// stand in the way of the next try.
func TestAPartnerThatCannotStoreAFileNowGetsItLater(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	ctx := context.Background()
	betaFiles := filepath.Join(filepath.Dir(beta.keyFile), "blobs")
	data := []byte("sealed file")
	blob := aylin.upload(kamran.address, data)
	// Named as servers up to 0.2.0 name a file being received.
	if err := os.WriteFile(filepath.Join(betaFiles, blob+".part"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Something in the way of the file stands for a disk that fails.
	inTheWay := filepath.Join(betaFiles, blob)
	if err := os.MkdirAll(filepath.Join(inTheWay, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	body := randomB64(64, 0)
	aylin.say(kamran, body, 200, blob)
	if got := heldBodies(t, alpha, heldPartner); !slices.Equal(got, []string{body}) {
		t.Fatalf("held %v", got)
	}
	alpha.srv.retryDone(heldPartner)
	alpha.srv.deliverHeld(ctx)
	if got := heldBodies(t, alpha, heldPartner); !slices.Equal(got, []string{body}) {
		t.Fatalf("held after a try while beta still cannot store it: %v", got)
	}
	if err := os.RemoveAll(inTheWay); err != nil {
		t.Fatal(err)
	}
	alpha.srv.retryDone(heldPartner)
	alpha.srv.deliverHeld(ctx)
	if got := bodiesOf(kamran.inbox()); !slices.Equal(got, []string{body}) {
		t.Fatalf("kamran has %v", got)
	}
	if b, status := kamran.download(blob); status != 200 || string(b) != string(data) {
		t.Fatalf("file: %d %q", status, b)
	}
}

// A partner that refuses a message as malformed will refuse it again: the
// app is told it was refused, and nothing waits. Held mail the partner
// refuses for one person goes no further, and the rest of its batch goes.
func TestARefusalGoesNoFurtherThanItsMessage(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	ctx := context.Background()
	beta.gate.Store(gateBad)
	code, msg := aylin.raw("POST", "/api/v1/send", map[string]any{"envelopes": []map[string]any{envTo(kamran, randomB64(64, 0))}})
	if code != 422 || !strings.Contains(msg, "refused this message") {
		t.Fatalf("send: %d %q", code, msg)
	}
	if alpha.st.Holds(heldPartner) {
		t.Fatal("a refused message waits")
	}

	nigar := beta.join(beta.invite("nigar", "Nigar"), 200)
	beta.access("alpha.e2e.test", []string{"kamran", "nigar"}, 200)
	beta.gate.Store(gateCut)
	toKamran, toNigar := randomB64(64, 0), randomB64(64, 0)
	aylin.say(kamran, toKamran, 200)
	aylin.say(nigar, toNigar, 200)
	if _, _, err := beta.st.SetAccess("alpha.e2e.test", []string{"kamran", "nigar"}, []string{"nigar"}); err != nil {
		t.Fatal(err)
	}
	beta.gate.Store(gateOpen)
	alpha.srv.retryDone(heldPartner)
	alpha.srv.deliverHeld(ctx)
	if got := bodiesOf(nigar.inbox()); !slices.Equal(got, []string{toNigar}) {
		t.Fatalf("nigar has %v", got)
	}
	if got := inboxBodies(t, kamran); len(got) != 0 {
		t.Fatalf("kamran has %v", got)
	}
	if alpha.st.Holds(heldPartner) {
		t.Fatal("still held")
	}
}

// Held mail is checked against the connection before each batch, so taking
// its sender off the partner's list stops what has not left yet, even while
// the held mail is being sent.
func TestHeldMailStopsAsSoonAsItsSenderMayNoLonger(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	ctx := context.Background()
	beta.gate.Store(gateCut)
	for range heldBatch + 8 {
		aylin.say(kamran, randomB64(64, 0), 200)
	}
	beta.gate.Store(gateOpen)
	var once atomic.Bool
	f := func(p string) {
		if p == "/fed/v1/deliver" && once.CompareAndSwap(false, true) {
			if _, _, err := alpha.st.SetAccess(heldPartner, []string{"aylin"}, nil); err != nil {
				panic(err)
			}
		}
	}
	beta.onMail.Store(&f)
	alpha.srv.retryDone(heldPartner)
	alpha.srv.deliverHeld(ctx)
	if n := len(inboxBodies(t, kamran)); n != heldBatch {
		t.Fatalf("kamran got %d", n)
	}
	if alpha.st.Holds(heldPartner) {
		t.Fatal("the rest is still held")
	}
}

// Each partner's held mail is sent on its own: one that takes its mail
// slowly holds up no other, and is never served twice at once.
func TestASlowPartnerHoldsUpNoOther(t *testing.T) {
	l := newLab(t)
	alpha, beta, gamma := l.start("alpha.e2e.test"), l.start(heldPartner), l.start("gamma.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	kamran := beta.join(beta.invite("kamran", "Kamran"), 200)
	leyla := gamma.join(gamma.invite("leyla", "Leyla"), 200)
	connect(t, alpha, beta)
	connect(t, alpha, gamma)
	alpha.access(heldPartner, []string{"aylin"}, 200)
	alpha.access("gamma.e2e.test", []string{"aylin"}, 200)
	beta.access("alpha.e2e.test", []string{"kamran"}, 200)
	gamma.access("alpha.e2e.test", []string{"leyla"}, 200)
	beta.gate.Store(gateCut)
	gamma.gate.Store(gateCut)
	toKamran, toLeyla := randomB64(64, 0), randomB64(64, 0)
	aylin.say(kamran, toKamran, 200)
	aylin.say(leyla, toLeyla, 200)
	beta.gate.Store(gateOpen)
	gamma.gate.Store(gateOpen)
	alpha.srv.retryDone(heldPartner)
	alpha.srv.retryDone("gamma.e2e.test")

	release := make(chan struct{})
	slow := func(p string) {
		if p == "/fed/v1/deliver" {
			<-release
		}
	}
	beta.onMail.Store(&slow)
	hits := beta.mailHits.Load()
	ctx := context.Background()
	alpha.srv.startHeld(ctx)
	for end := time.Now().Add(10 * time.Second); !slices.Equal(inboxBodies(t, leyla), []string{toLeyla}); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			close(release)
			t.Fatal("gamma waited for beta")
		}
	}
	alpha.srv.startHeld(ctx)
	if n := beta.mailHits.Load() - hits; n != 1 {
		close(release)
		t.Fatalf("beta was tried %d times at once", n)
	}
	close(release)
	alpha.srv.heldWork.Wait()
	if got := inboxBodies(t, kamran); !slices.Equal(got, []string{toKamran}) {
		t.Fatalf("kamran has %v", got)
	}
}

// A message that names a file waits no longer than the file, here and at the
// partner, so neither outlives the other: one sent long after its file came
// goes when the file goes.
func TestAMessageWaitsNoLongerThanItsFile(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	const day = 24 * time.Hour
	now := time.Now()
	at := func(d time.Duration) { alpha.st.SetClock(func() time.Time { return now.Add(d) }) }

	// Uploaded 20 days ago, as by an app that was offline since.
	at(-20 * day)
	blob := aylin.upload(kamran.address, []byte("sealed"))
	local := murad.upload(aylin.address, []byte("sealed too"))
	at(0)
	beta.gate.Store(gateCut)
	aylin.say(kamran, randomB64(64, 0), 200, blob)
	held, err := heldFor(alpha.st, heldPartner, 10)
	if err != nil || len(held) != 1 {
		t.Fatalf("held %v, %v", held, err)
	}
	if f, _ := alpha.st.Blob(blob); held[0].Env.Time != f.Created {
		t.Fatalf("the message waits from %d, its file came at %d", held[0].Env.Time, f.Created)
	}
	body := randomB64(64, 0)
	murad.say(aylin, body, 200, local)

	at(10*day - time.Minute)
	if err := alpha.st.Sweep(); err != nil {
		t.Fatal(err)
	}
	if !alpha.st.Holds(heldPartner) || !slices.Equal(inboxBodies(t, aylin), []string{body}) {
		t.Fatal("gone before the file's time")
	}
	at(10*day + time.Minute)
	if err := alpha.st.Sweep(); err != nil {
		t.Fatal(err)
	}
	if alpha.st.Holds(heldPartner) || len(inboxBodies(t, aylin)) != 0 {
		t.Fatal("a message outlived its file")
	}
	for _, id := range []string{blob, local} {
		if _, err := alpha.st.Blob(id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("a file outlived its time: %v", err)
		}
	}
}

// A partner's wait is forgotten with the partner, and with its held mail, so
// its next held mail starts again from the first wait.
func TestAPartnersWaitGoesWithIt(t *testing.T) {
	alpha, beta, aylin, kamran, clock := heldLab(t)
	ctx := context.Background()
	waits := func(domain string) bool {
		alpha.srv.mu.Lock()
		defer alpha.srv.mu.Unlock()
		_, ok := alpha.srv.retries[domain]
		return ok
	}
	beta.gate.Store(gateCut)
	aylin.say(kamran, randomB64(64, 0), 200)
	for range 5 {
		clock.Add(retryMost)
		alpha.srv.deliverHeld(ctx)
	}
	if !waits(heldPartner) {
		t.Fatal("no wait")
	}
	alpha.adminCall("partners/remove", map[string]any{"domain": heldPartner, "state": store.Connected}, nil, 200)
	if waits(heldPartner) {
		t.Fatal("the wait outlived the partner")
	}

	alpha.srv.retryLater("gone.e2e.test", nil)
	alpha.srv.deliverHeld(ctx)
	if waits("gone.e2e.test") {
		t.Fatal("the wait outlived the held mail")
	}
}

// A partner that runs an older Mohur takes a whole file before it refuses
// it, so while it has not updated, a held file goes only once it answers as
// this version does.
func TestAnOlderPartnerGetsNoFileUntilItUpdates(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	ctx := context.Background()
	files := countFiles(beta)
	beta.gate.Store(gateOld)
	blob := aylin.upload(kamran.address, []byte("sealed"))
	body := randomB64(64, 0)
	aylin.say(kamran, body, 200, blob)
	if !alpha.srv.mustUpdate(heldPartner) || !alpha.st.Holds(heldPartner) {
		t.Fatal("not held for an older partner")
	}
	files.Store(0)
	alpha.srv.retryDone(heldPartner)
	alpha.srv.deliverHeld(ctx)
	if n := files.Load(); n != 0 || !alpha.st.Holds(heldPartner) {
		t.Fatalf("an older partner was sent the file %d times", n)
	}
	beta.gate.Store(gateOpen)
	alpha.srv.retryDone(heldPartner)
	alpha.srv.deliverHeld(ctx)
	if n := files.Load(); n != 1 || alpha.st.Holds(heldPartner) {
		t.Fatalf("the file went %d times", n)
	}
	if got := bodiesOf(kamran.inbox()); !slices.Equal(got, []string{body}) {
		t.Fatalf("kamran has %v", got)
	}
}
