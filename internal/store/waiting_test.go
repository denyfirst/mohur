package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// queueLab is Aylin with two devices, and how mail for them is sent.
type queueLab struct {
	t        *testing.T
	s        *Store
	one, two uint32
	n        int
}

const toAylin = "aylin@alpha.e2e.test"

func newQueueLab(t *testing.T) *queueLab {
	t.Helper()
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	one := joinAs(t, s, "aylin", "Aylin").Devices[0].ID
	two, err := s.AddDevice("aylin", one, joinOther(2), func(*proto.DeviceCert) {})
	if err != nil {
		t.Fatal(err)
	}
	return &queueLab{t: t, s: s, one: one, two: two.ID}
}

// mail is n envelopes with a body each, from senders in turn.
func (l *queueLab) mail(device uint32, n int, body string, from ...string) []Mail {
	out := make([]Mail, n)
	for i := range out {
		l.n++
		out[i] = Mail{Env: proto.Envelope{ID: fmt.Sprintf("m%d", l.n), From: from[i%len(from)], To: toAylin, ToDevice: device, Type: 2, Body: body}, Sent: l.s.now()}
	}
	return out
}

// send enqueues mail as a partner's server sends it, and checks how many of
// the envelopes the device took.
func (l *queueLab) send(what string, want int, mail []Mail) {
	l.t.Helper()
	before := l.waits(mail[0].Env.ToDevice).all.n
	if _, _, err := l.s.EnqueueAll(mail, false); err != nil {
		l.t.Fatalf("%s: %v", what, err)
	}
	if got := l.waits(mail[0].Env.ToDevice).all.n - before; got != want {
		l.t.Fatalf("%s: the device took %d of %d, want %d", what, got, len(mail), want)
	}
}

func (l *queueLab) waits(device uint32) *waits {
	w := &waits{from: map[string]*tally{}}
	_ = l.s.db.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket(bucketQueue).Bucket([]byte("aylin")); b != nil {
			w = waitingFor(b, device)
		}
		return nil
	})
	return w
}

const body = "c2VhbGVk"

// No one sender takes all of what may wait for a device: a person here or at
// a partner stops at a quarter, and whoever else writes still gets through.
func TestNoSenderTakesAllThatMayWaitForADevice(t *testing.T) {
	l := newQueueLab(t)
	const kamran, samir, murad, leyla = "kamran@beta.e2e.test", "samir@beta.e2e.test", "murad@alpha.e2e.test", "leyla@alpha.e2e.test"
	const quarter = MaxQueued / 4
	// In one request and over several, the bound holds exactly.
	l.send("kamran's first", quarter-1, l.mail(l.one, quarter-1, body, kamran))
	l.send("kamran's last", 1, l.mail(l.one, 3, body, kamran))
	l.send("kamran past the bound", 0, l.mail(l.one, 1, body, kamran))
	// Everyone else still gets through, also in the same request, and Kamran
	// alone is left out of it: the person is named.
	l.send("samir", 1, l.mail(l.one, 1, body, samir))
	got, full, err := l.s.EnqueueAll(l.mail(l.one, 4, body, kamran, samir), false)
	if err != nil || !slices.Equal(got, []string{"aylin"}) || !slices.Equal(full, []string{toAylin}) {
		t.Fatalf("a request from both: %v %v %v", got, full, err)
	}
	if n := l.waits(l.one).of(samir).n; n != 3 {
		t.Fatalf("samir has %d waiting", n)
	}
	// A colleague has the same bound, and their app is told to wait.
	l.send("murad", quarter, l.mail(l.one, quarter+1, body, murad))
	if _, _, err := l.s.EnqueueAll(l.mail(l.one, 1, body, murad), true); !errors.Is(err, ErrFull) {
		t.Fatalf("murad past the bound: %v", err)
	}
	if err := l.s.Enqueue(l.mail(l.one, 1, body, murad)[0].Env, l.s.now()); !errors.Is(err, ErrFull) {
		t.Fatalf("murad past the bound, alone: %v", err)
	}
	if got, _, err := l.s.EnqueueAll(l.mail(l.one, 1, body, leyla), true); err != nil || len(got) != 1 {
		t.Fatalf("leyla: %v %v", got, err)
	}
	// The other device has its own count: a message for both reaches it.
	both := append(l.mail(l.one, 1, body, murad), l.mail(l.two, 1, body, murad)...)
	if got, _, err := l.s.EnqueueAll(both, true); err != nil || len(got) != 1 || l.waits(l.two).all.n != 1 {
		t.Fatalf("a message for both devices: %v %v", got, err)
	}
	// What the device takes makes room for as much again.
	envs, err := l.s.Inbox("aylin", l.one, 2, MaxQueuedBytes)
	if err != nil || len(envs) != 2 || envs[0].From != kamran {
		t.Fatalf("the inbox: %v, %v", envs, err)
	}
	if err := l.s.Ack("aylin", l.one, []string{envs[0].ID, envs[1].ID}); err != nil {
		t.Fatal(err)
	}
	l.send("kamran after the device took two", 2, l.mail(l.one, 3, body, kamran))
}

// A partner's people share a half, however many of them the partner names, so
// one that makes up senders leaves the other half to everyone else.
func TestAPartnersPeopleShareAHalfOfWhatMayWait(t *testing.T) {
	l := newQueueLab(t)
	made := make([]string, 200)
	for i := range made {
		made[i] = fmt.Sprintf("made-up%d@beta.e2e.test", i)
	}
	l.send("a partner's made-up people", MaxQueued/2, l.mail(l.one, MaxQueued/2+500, body, made...))
	l.send("one more it makes up", 0, l.mail(l.one, 1, body, "another@beta.e2e.test"))
	// Whoever they were for is named once, whatever the number of senders.
	if got, full, err := l.s.EnqueueAll(l.mail(l.one, 6, body, made...), false); err != nil || len(got) != 0 || !slices.Equal(full, []string{toAylin}) {
		t.Fatalf("from several past the bound: %v %v %v", got, full, err)
	}
	l.send("another partner", 1, l.mail(l.one, 1, body, "elvin@gamma.e2e.test"))
	// A domain that only ends like the partner's is not the partner.
	l.send("a domain that ends alike", 1, l.mail(l.one, 1, body, "elnur@x.beta.e2e.test"))
	// Our own people share no bound but the device's.
	ours := make([]string, 8)
	for i := range ours {
		ours[i] = fmt.Sprintf("colleague%d@alpha.e2e.test", i)
	}
	l.send("our own people", MaxQueued/2-2, l.mail(l.one, MaxQueued/2+10, body, ours...))
	l.send("anyone past the device's bound", 0, l.mail(l.one, 1, body, "elvin@gamma.e2e.test"))
}

// The copies of what a person sent from another device may take a half of
// what may wait for this one, and are only left out past it.
func TestOnesOwnCopiesTakeAtMostAHalf(t *testing.T) {
	l := newQueueLab(t)
	l.send("own copies", MaxQueued/2, l.mail(l.one, MaxQueued/2+1, body, toAylin))
	if got, full, err := l.s.EnqueueAll(l.mail(l.one, 1, body, toAylin), true); err != nil || len(got) != 0 || len(full) != 0 {
		t.Fatalf("a copy past the bound: %v %v %v", got, full, err)
	}
	l.send("a colleague after that", 1, l.mail(l.one, 1, body, "murad@alpha.e2e.test"))
}

// Bytes are bounded as the envelopes are, in the same shares, so large ones
// cannot fill the disk while they are few.
func TestTheBytesWaitingForADeviceAreBounded(t *testing.T) {
	l := newQueueLab(t)
	large := strings.Repeat("A", 1<<20)
	const kamran, samir = "kamran@beta.e2e.test", "samir@beta.e2e.test"
	// An envelope takes a little more than its body, so 15 of 1 MiB fit in
	// 16 MiB, and 31 in 32.
	l.send("kamran", 15, l.mail(l.one, 20, large, kamran))
	w := l.waits(l.one).of(kamran)
	left := MaxQueuedBytes/senderShare - int(w.bytes)
	// What is left takes one that fits it exactly, and no byte more.
	size := func(n int) int {
		m := l.mail(l.one, 1, strings.Repeat("A", n), kamran)
		before := l.waits(l.one).all.n
		if _, _, err := l.s.EnqueueAll(m, false); err != nil {
			t.Fatal(err)
		}
		return l.waits(l.one).all.n - before
	}
	over := int(w.bytes)/15 - 1<<20 // what an envelope takes besides its body
	if size(left-over+1+8) != 0 {
		t.Fatal("more than the sender's bytes were taken")
	}
	if size(left-over-8) != 1 {
		t.Fatal("an envelope that fits the sender's bytes was refused")
	}
	if n := l.waits(l.one).of(kamran).bytes; n > MaxQueuedBytes/senderShare || n < MaxQueuedBytes/senderShare-64 {
		t.Fatalf("kamran's mail takes %d bytes", n)
	}
	l.send("small mail past it", 0, l.mail(l.one, 1, strings.Repeat("A", 256), kamran))
	// The partner's half and the device's whole.
	l.send("samir", 15, l.mail(l.one, 20, large, samir))
	l.send("a third at the partner", 0, l.mail(l.one, 5, large, "nigar@beta.e2e.test"))
	l.send("others here", 32, l.mail(l.one, 40, large, "a@alpha.e2e.test", "b@alpha.e2e.test", "c@alpha.e2e.test"))
	if w := l.waits(l.one); w.all.bytes > MaxQueuedBytes {
		t.Fatalf("%d bytes wait for one device", w.all.bytes)
	}
	// Small mail from someone else still fits.
	l.send("a small one", 1, l.mail(l.one, 1, body, "d@alpha.e2e.test"))
}

// What is counted is what is kept: after mail came, was taken by the device
// and was dropped, the keys still say what each sender's envelopes take.
func TestTheCountIsOfWhatIsKept(t *testing.T) {
	l := newQueueLab(t)
	l.send("mail", 40, l.mail(l.one, 40, body, "kamran@beta.e2e.test", "murad@alpha.e2e.test", toAylin))
	l.send("for the other device", 5, l.mail(l.two, 5, body, "kamran@beta.e2e.test"))
	if err := l.s.Ack("aylin", l.one, []string{"m1", "m2", "m7", "m41"}); err != nil {
		t.Fatal(err)
	}
	want := map[string]*tally{}
	_ = l.s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketQueue).Bucket([]byte("aylin")).ForEach(func(k, v []byte) error {
			if len(k) >= queueKeyLen && slices.Equal(k[:4], devicePrefix(l.one)) {
				from := string(k[queueKeyLen:])
				if want[from] == nil {
					want[from] = new(tally)
				}
				want[from].add(len(v))
			}
			return nil
		})
	})
	w := l.waits(l.one)
	if w.all.n != 37 || w.of("kamran@beta.e2e.test").n != 12 || w.of("murad@alpha.e2e.test").n != 12 {
		t.Fatalf("counted %+v", w.all)
	}
	for from, x := range want {
		if *w.of(from) != *x {
			t.Fatalf("%s: counted %+v, kept %+v", from, *w.of(from), *x)
		}
	}
	if err := l.s.RemoveDevice("aylin", l.one, 0); err != nil {
		t.Fatal(err)
	}
	if n, m := l.waits(l.one).all.n, l.waits(l.two).all.n; n != 0 || m != 5 {
		t.Fatalf("after the device was removed: %d and %d", n, m)
	}
}

// An answer of the inbox holds no more bytes than it may, but always the
// oldest envelope, however large; and what is kept for a device is counted
// in bytes, for each device alone.
func TestTheInboxIsReadUpToAsManyBytes(t *testing.T) {
	l := newQueueLab(t)
	if n, err := l.s.Waiting("aylin", l.one); err != nil || n != 0 {
		t.Fatalf("nothing waits: %d, %v", n, err)
	}
	l.send("five", 5, l.mail(l.one, 5, strings.Repeat("a", 1000), "murad@alpha.e2e.test"))
	l.send("one for the other", 1, l.mail(l.two, 1, body, "murad@alpha.e2e.test"))
	all, err := l.s.Waiting("aylin", l.one)
	if other, _ := l.s.Waiting("aylin", l.two); err != nil || all < 5000 || all > 10000 || other <= 0 || other >= 1000 {
		t.Fatalf("%d bytes wait, and %d for the other, %v", all, other, err)
	}
	each := int(all / 5)
	for _, c := range []struct{ most, want int }{{MaxQueuedBytes, 5}, {5 * each, 5}, {5*each - 1, 4}, {2 * each, 2}, {each, 1}, {1, 1}, {0, 1}} {
		envs, err := l.s.Inbox("aylin", l.one, 100, c.most)
		if err != nil || len(envs) != c.want || envs[0].ID != "m1" {
			t.Errorf("at most %d bytes: %d envelopes, want %d, %v", c.most, len(envs), c.want, err)
		}
	}
	if n, err := l.s.Waiting("nobody", 1); err != nil || n != 0 {
		t.Fatalf("for nobody: %d, %v", n, err)
	}
}
