package server

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// Reads of partners' people in these tests wait at most a second for an
// answer, and a read gives up after three; a partner that "hangs" never
// answers, as one whose address drops packets.
const (
	testDirWait = time.Second
	testDirTry  = 3 * time.Second
	hang        = int64(time.Hour)
)

// partnersLab is Alpha connected with the given partners, each with Kamran,
// who may write with Aylin and Murad at Alpha. Every server reads one clock,
// which the test moves.
func partnersLab(t *testing.T, domains ...string) (l *lab, alpha *org, partners []*org, aylin, murad *device, clock *testClock) {
	t.Helper()
	l = newLab(t)
	alpha = l.start("alpha.e2e.test")
	for _, d := range domains {
		p := l.start(d)
		connect(t, alpha, p)
		partners = append(partners, p)
	}
	aylin = alpha.join(alpha.inviteFor("aylin", "Aylin", domains...), 200)
	murad = alpha.join(alpha.inviteFor("murad", "Murad", domains...), 200)
	for _, p := range partners {
		p.join(p.inviteFor("kamran", "Kamran", "alpha.e2e.test"), 200)
	}
	clock = &testClock{}
	clock.Set(time.Now())
	alpha.srv.SetClock(clock.Now)
	alpha.st.SetClock(clock.Now)
	for _, p := range partners {
		p.srv.SetClock(clock.Now)
	}
	alpha.srv.setDirTimes(testDirWait, testDirTry)
	// The notices the servers sent each other as people joined, and the
	// reads they started, end before the test begins.
	quiet(t, append([]*org{alpha}, partners...)...)
	// Alpha then starts with none of its partners' people read.
	for _, p := range partners {
		if err := alpha.st.DropDirectory(p.domain); err != nil {
			t.Fatal(err)
		}
		p.dirHits.Store(0)
	}
	// Reads still running when the test ends finish before its servers go.
	t.Cleanup(func() { waitReads(alpha.srv) })
	return l, alpha, partners, aylin, murad, clock
}

// quiet waits until the orgs have sent the change notices they owe each
// other and read each other again for them. Without it a notice may arrive at
// any point of what a test does next: it says that its sender runs this
// version, it fills a list the test has just emptied, a Refresh joins the
// older read it began, and a side whose connection has just ended is told so.
func quiet(t testing.TB, orgs ...*org) {
	t.Helper()
	for _, o := range orgs {
		o.srv.tellWork.Wait()
	}
	for _, o := range orgs {
		if !waitReads(o.srv) {
			t.Fatal("a read of a partner did not end")
		}
	}
}

// waitReads waits for the reads of partners that run, and reports whether
// they ended within testDirTry and a little more, as each must.
func waitReads(s *Server) bool {
	done := make(chan struct{})
	go func() {
		s.dirWork.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(testDirTry + 2*time.Second):
		return false
	}
}

// settle waits for the reads that run to end, and fails if one does not.
func settle(t *testing.T, s *Server) {
	t.Helper()
	if !waitReads(s) {
		t.Fatal("a read of a partner did not end")
	}
}

// kamrans is the Kamran of each partner, as Alpha's people see him.
func kamrans(partners []*org) []string {
	var out []string
	for _, p := range partners {
		out = append(out, "kamran@"+p.domain)
	}
	return out
}

// within reads d's contacts, fails when the answer took longer than most,
// and returns the people at partners in it.
func within(t *testing.T, d *device, fresh bool, most time.Duration) []string {
	t.Helper()
	start := time.Now()
	got, _ := d.contacts(fresh)
	if took := time.Since(start); took > most {
		t.Fatalf("contacts took %v, more than %v", took, most)
	}
	return atPartners(got)
}

// atPartners is the addresses not at Alpha, in order.
func atPartners(addresses []string) []string {
	var out []string
	for _, a := range addresses {
		if _, domain, _ := proto.Address(a); domain != "alpha.e2e.test" {
			out = append(out, a)
		}
	}
	slices.Sort(out)
	return out
}

// hits is how often each partner was asked for its people.
func hits(partners []*org) []int64 {
	var out []int64
	for _, p := range partners {
		out = append(out, p.dirHits.Load())
	}
	return out
}

func each(n int, v int64) []int64 {
	out := make([]int64, n)
	for i := range out {
		out[i] = v
	}
	return out
}

// C52, S53: partners that cannot be reached used to cost every contacts read
// ten seconds each, in turn, so three of them took longer than the app
// waits, and the app stopped reading its mail.
func TestContactsDoNotWaitForPartnersThatCannotBeReached(t *testing.T) {
	_, alpha, partners, aylin, murad, clock := partnersLab(t, "beta.e2e.test", "delta.e2e.test", "gamma.e2e.test")
	want := kamrans(partners)
	// A read that waits for a partner that hangs takes testDirWait at least,
	// so one that ends sooner waited for none.
	fast, ask := testDirWait, testDirWait+time.Second

	if got := within(t, aylin, false, ask); !slices.Equal(got, want) {
		t.Fatalf("first read: %v", got)
	}
	if got := hits(partners); !slices.Equal(got, each(3, 1)) {
		t.Fatalf("first read asked %v", got)
	}
	// Within a minute the cached lists answer.
	within(t, murad, false, fast)
	if got := hits(partners); !slices.Equal(got, each(3, 1)) {
		t.Fatalf("a read within the minute asked %v", got)
	}

	// All three stop answering. Everyone asking at once is answered within
	// the wait, with the lists kept, and each partner is read once for all.
	for _, p := range partners {
		p.dirSlow.Store(hang)
	}
	clock.Add(2 * time.Minute)
	var wg sync.WaitGroup
	seen := make([][]string, 6)
	took := make([]time.Duration, 6)
	for i := range seen {
		d := aylin
		if i%2 == 1 {
			d = murad
		}
		wg.Go(func() {
			start := time.Now()
			got, _ := d.contacts(false)
			took[i], seen[i] = time.Since(start), atPartners(got)
		})
	}
	wg.Wait()
	for i, got := range seen {
		if !slices.Equal(got, want) || took[i] > ask {
			t.Fatalf("read %d while the partners hang: %v in %v", i, got, took[i])
		}
	}
	if got := hits(partners); !slices.Equal(got, each(3, 2)) {
		t.Fatalf("six reads at once asked %v", got)
	}

	// The reads gave up. For a minute the partners are not asked again, then
	// they are, and after a second failure only after two minutes.
	settle(t, alpha.srv)
	for _, step := range []struct {
		wait time.Duration
		hits int64
	}{{time.Minute, 3}, {2 * time.Minute, 4}, {4 * time.Minute, 5}} {
		clock.Add(step.wait - time.Second)
		if got := within(t, aylin, false, fast); !slices.Equal(got, want) {
			t.Fatalf("read before %v: %v", step.wait, got)
		}
		if got := hits(partners); !slices.Equal(got, each(3, step.hits-1)) {
			t.Fatalf("a second before %v asked %v", step.wait, got)
		}
		clock.Add(time.Second)
		if got := within(t, aylin, false, ask); !slices.Equal(got, want) {
			t.Fatalf("read after %v: %v", step.wait, got)
		}
		if got := hits(partners); !slices.Equal(got, each(3, step.hits)) {
			t.Fatalf("after %v asked %v", step.wait, got)
		}
		settle(t, alpha.srv)
	}

	// Refresh asks at once, failed reads or not.
	within(t, aylin, true, ask)
	if got := hits(partners); !slices.Equal(got, each(3, 6)) {
		t.Fatalf("Refresh asked %v", got)
	}
	settle(t, alpha.srv)

	// The wait is ten minutes at most. Once they answer again, the next read
	// after it brings them back.
	for _, p := range partners {
		p.dirSlow.Store(0)
	}
	clock.Add(10*time.Minute - time.Second)
	within(t, aylin, false, fast)
	if got := hits(partners); !slices.Equal(got, each(3, 6)) {
		t.Fatalf("a second before ten minutes asked %v", got)
	}
	clock.Add(time.Second)
	within(t, aylin, false, ask)
	if got := hits(partners); !slices.Equal(got, each(3, 7)) {
		t.Fatalf("after they came back asked %v", got)
	}
	for _, p := range partners {
		if _, at, err := alpha.st.Directory(p.domain); err != nil || !at.Equal(clock.Now().Truncate(time.Second)) {
			t.Fatalf("%s's list read at %v (%v), want now", p.domain, at, err)
		}
	}

	// An answer forgets the failures: the next failed read is waited out for
	// a minute again.
	settle(t, alpha.srv)
	for _, p := range partners {
		p.dirSlow.Store(hang)
	}
	clock.Add(2 * time.Minute)
	within(t, aylin, false, ask)
	settle(t, alpha.srv)
	clock.Add(time.Minute)
	within(t, aylin, false, ask)
	if got := hits(partners); !slices.Equal(got, each(3, 9)) {
		t.Fatalf("a minute after a failure that followed an answer asked %v", got)
	}
	settle(t, alpha.srv)
}

// Partners are read at once, not in turn: one that hangs, with no list kept
// yet, holds up neither the answer nor the others.
func TestAPartnerThatHangsDoesNotHoldUpTheOthers(t *testing.T) {
	_, _, partners, aylin, _, _ := partnersLab(t, "beta.e2e.test", "delta.e2e.test", "gamma.e2e.test")
	partners[0].dirSlow.Store(hang)
	got := within(t, aylin, false, testDirWait+time.Second)
	if want := kamrans(partners[1:]); !slices.Equal(got, want) {
		t.Fatalf("with beta hanging and never read: %v, want %v", got, want)
	}
}

// A partner that answers after the wait still fills the cache: the read goes
// on after the answer, and the next contacts read has the new list.
func TestASlowPartnerFillsTheCacheForTheNextRead(t *testing.T) {
	_, alpha, partners, aylin, _, clock := partnersLab(t, "beta.e2e.test")
	beta := partners[0]
	within(t, aylin, false, testDirWait+time.Second)
	beta.dirSlow.Store(int64(2 * time.Second))
	now := clock.Add(2 * time.Minute)
	if got := within(t, aylin, false, testDirWait+time.Second); !slices.Equal(got, kamrans(partners)) {
		t.Fatalf("while beta is slow: %v", got)
	}
	settle(t, alpha.srv)
	if _, at, err := alpha.st.Directory(beta.domain); err != nil || !at.Equal(now.Truncate(time.Second)) {
		t.Fatalf("beta's list read at %v (%v), want %v", at, err, now)
	}
	within(t, aylin, false, 500*time.Millisecond)
	if n := beta.dirHits.Load(); n != 2 {
		t.Fatalf("beta asked %d times, want 2", n)
	}
}

// A read that ends after its partner was removed puts nothing back.
func TestAReadThatEndsAfterTheRemovalKeepsNothing(t *testing.T) {
	_, alpha, partners, aylin, _, clock := partnersLab(t, "beta.e2e.test")
	beta := partners[0]
	within(t, aylin, false, testDirWait+time.Second)
	beta.dirSlow.Store(int64(2 * time.Second))
	clock.Add(2 * time.Minute)
	within(t, aylin, false, testDirWait+time.Second)
	alpha.adminCall("partners/remove", map[string]any{"domain": beta.domain, "state": store.Connected}, nil, 200)
	settle(t, alpha.srv)
	if beta.dirHits.Load() != 2 {
		t.Fatal("beta was not read while it was removed")
	}
	if _, _, err := alpha.st.Directory(beta.domain); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a removed partner's list was kept: %v", err)
	}
}

// A partner whose read failed is read again at once when it says its people
// changed, when it is removed and connected again by either side, and when
// its new key is accepted.
func TestAPartnerIsReadAgainAtOnceWhenItsConnectionChanges(t *testing.T) {
	l, alpha, partners, aylin, _, clock := partnersLab(t, "beta.e2e.test")
	beta := partners[0]
	ask := testDirWait + time.Second
	// fail makes a read of p fail, so the next one waits.
	fail := func(p *org) {
		t.Helper()
		p.dirSlow.Store(hang)
		clock.Add(2 * time.Minute)
		within(t, aylin, false, ask)
		settle(t, alpha.srv)
		p.dirSlow.Store(0)
		n := p.dirHits.Load()
		within(t, aylin, false, ask)
		if p.dirHits.Load() != n {
			t.Fatal("a failed read was not waited out")
		}
	}
	// readNow reports whether the next contacts read asks p.
	readNow := func(p *org) bool {
		t.Helper()
		n := p.dirHits.Load()
		within(t, aylin, false, ask)
		settle(t, alpha.srv)
		return p.dirHits.Load() > n
	}
	// p chooses no one: its notice of that would have Alpha read it anyway.
	again := func(p *org) {
		t.Helper()
		connect(t, alpha, p)
		alpha.access(p.domain, []string{"aylin"}, 200)
	}

	// A notice reads beta itself, at once.
	fail(beta)
	n := beta.dirHits.Load()
	if s := fedRaw(t, beta, alpha, "POST", "/fed/v1/changed", []byte("{}"), nil); s != 200 {
		t.Fatalf("change notice: %d", s)
	}
	settle(t, alpha.srv)
	if beta.dirHits.Load() == n {
		t.Fatal("not read at once after beta said its people changed")
	}

	fail(beta)
	alpha.adminCall("partners/remove", map[string]any{"domain": beta.domain, "state": store.Connected}, nil, 200)
	again(beta)
	if !readNow(beta) {
		t.Fatal("not read at once after Alpha removed and connected beta again")
	}

	fail(beta)
	beta.adminCall("partners/remove", map[string]any{"domain": alpha.domain, "state": store.Connected}, nil, 200)
	again(beta)
	if !readNow(beta) {
		t.Fatal("not read at once after beta removed and connected Alpha again")
	}

	// beta rebuilds its server with a new key and asks again; Alpha's admin
	// accepts the key.
	fail(beta)
	rebuilt := l.start(beta.domain)
	rebuilt.srv.SetClock(clock.Now)
	rebuilt.adminCall("partners/connect", map[string]any{"domain": alpha.domain}, nil, 200)
	c, err := alpha.st.Connection(beta.domain)
	if err != nil || c.State != store.KeyChanged {
		t.Fatalf("after the rebuild: %v (%v)", c.State, err)
	}
	alpha.adminCall("partners/trust", map[string]any{"domain": beta.domain, "key": c.NewKey}, nil, 200)
	if !readNow(rebuilt) {
		t.Fatal("not read at once after beta's new key was accepted")
	}
}
