package server

import (
	"sync"
	"testing"
	"time"
)

// A partner's notice that its people changed: its cached list is kept, read
// again once and only then are the apps here woken; notices that keep
// coming read and wake no more than twice a gap; and an answer that was on
// its way while the list changed is not kept.

// eventually waits up to five seconds for ok.
func eventually(t *testing.T, ok func() bool, what string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

// held makes o's people answer only when the returned function is called,
// which the test's end also does.
func held(t *testing.T, o *org) func() {
	hold := make(chan struct{})
	o.dirHold.Store(&hold)
	var once sync.Once
	release := func() {
		once.Do(func() {
			o.dirHold.Store(nil)
			close(hold)
		})
	}
	t.Cleanup(release)
	return release
}

// C43: the notice deleted the cached list, so a read that then failed left
// the partner's people out of every app here.
func TestAChangeNoticeKeepsAPartnersPeopleWhenTheReadAfterFails(t *testing.T) {
	_, alpha, partners, aylin, _, _ := partnersLab(t, "beta.e2e.test")
	beta := partners[0]
	ask := testDirWait + time.Second
	if got := within(t, aylin, false, ask); len(got) != 1 || got[0] != "kamran@beta.e2e.test" {
		t.Fatalf("before: %v", got)
	}
	beta.dirSlow.Store(hang)
	if s := fedRaw(t, beta, alpha, "POST", "/fed/v1/changed", []byte("{}"), nil); s != 200 {
		t.Fatalf("change notice: %d", s)
	}
	settle(t, alpha.srv)
	if got := within(t, aylin, false, ask); len(got) != 1 || got[0] != "kamran@beta.e2e.test" {
		t.Fatalf("Beta's people went when it could not be read: %v", got)
	}
}

// C62: every app here was woken at once and each asked for the partner's
// list; now the list is read once, and the apps are woken after.
func TestAChangeNoticeReadsThePartnerOnceAndThenWakesTheApps(t *testing.T) {
	_, alpha, partners, aylin, _, _ := partnersLab(t, "beta.e2e.test")
	beta := partners[0]
	within(t, aylin, false, testDirWait+time.Second)
	settle(t, alpha.srv)
	hits, version := beta.dirHits.Load(), alpha.srv.directoryVersion()
	release := held(t, beta)
	if s := fedRaw(t, beta, alpha, "POST", "/fed/v1/changed", []byte("{}"), nil); s != 200 {
		t.Fatalf("change notice: %d", s)
	}
	eventually(t, func() bool { return beta.dirHits.Load() > hits }, "Beta was not read after its notice")
	if alpha.srv.directoryVersion() != version {
		t.Fatal("the apps were woken before Beta's new list was read")
	}
	release()
	settle(t, alpha.srv)
	if n := beta.dirHits.Load() - hits; n != 1 {
		t.Fatalf("Beta was read %d times", n)
	}
	if alpha.srv.directoryVersion() == version {
		t.Fatal("the apps were not woken")
	}
	// What is kept of it goes once the gap is over.
	time.Sleep(100 * time.Millisecond)
	alpha.srv.expireSessions()
	alpha.srv.mu.Lock()
	left := len(alpha.srv.refreshes)
	alpha.srv.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d refreshes kept after the gap", left)
	}
}

// S52: each notice woke every app here, so a partner that kept sending them
// kept this server and every app reading.
func TestChangeNoticesThatKeepComingReadAndWakeAtMostTwice(t *testing.T) {
	_, alpha, partners, aylin, _, _ := partnersLab(t, "beta.e2e.test")
	beta := partners[0]
	const gap = time.Second
	alpha.srv.setChangedGap(gap)
	within(t, aylin, false, testDirWait+time.Second)
	settle(t, alpha.srv)
	hits, version := beta.dirHits.Load(), alpha.srv.directoryVersion()
	began := time.Now()
	for range 10 {
		if s := fedRaw(t, beta, alpha, "POST", "/fed/v1/changed", []byte("{}"), nil); s != 200 {
			t.Fatalf("change notice: %d", s)
		}
		time.Sleep(30 * time.Millisecond)
	}
	// One read at once, then at most one a gap while notices keep coming:
	// two, unless this machine took longer than a gap to send ten.
	most := 2 + int64(time.Since(began)/gap)
	settle(t, alpha.srv)
	reads, wakes := beta.dirHits.Load()-hits, alpha.srv.directoryVersion()-version
	// A notice that comes while a read runs has it run again, twice at most.
	if reads < 1 || reads > 3*most || wakes < 1 || wakes > most {
		t.Fatalf("ten notices gave %d reads and %d wakes, at most %d and %d", reads, wakes, 3*most, most)
	}
}

// C175: a read that was on its way when the partner said its people changed
// put the old list back, which then stood for a minute.
func TestAnAnswerFromBeforeAChangeIsNotKept(t *testing.T) {
	_, alpha, partners, aylin, _, _ := partnersLab(t, "beta.e2e.test")
	beta := partners[0]
	ask := testDirWait + time.Second
	if got := within(t, aylin, false, ask); len(got) != 1 {
		t.Fatalf("before: %v", got)
	}
	// The refresh Beta's notice starts joins the read on its way at once.
	alpha.srv.setChangedGap(0)
	hits := beta.dirHits.Load()
	release := held(t, beta)
	// A fresh read begins; Beta's answer, still naming Kamran, is on its way.
	asked := make(chan struct{})
	go func() {
		defer close(asked)
		_, _ = aylin.contacts(true)
	}()
	eventually(t, func() bool { return beta.dirHits.Load() > hits }, "the read did not begin")
	// Beta no longer lets Kamran write with Alpha, and tells Alpha so.
	beta.access(alpha.domain, []string{}, 200)
	beta.srv.tellWork.Wait()
	release()
	<-asked
	settle(t, alpha.srv)
	// The read ran again, so the list is new, not only marked old.
	if people, fetched, err := alpha.st.Directory(beta.domain); err != nil || len(people) != 0 || fetched.Unix() == 0 {
		t.Fatalf("after the change: %v, read at %v (%v)", people, fetched, err)
	}
	hits = beta.dirHits.Load()
	if got := within(t, aylin, false, ask); len(got) != 0 {
		t.Fatalf("the answer from before the change was kept: %v", got)
	}
	if beta.dirHits.Load() != hits {
		t.Fatal("the new list was not ready")
	}
}

// A partner removed while its next refresh waits out the gap is not read
// again, nor are the apps woken for it.
func TestAPartnerRemovedBeforeItsRefreshIsNotRead(t *testing.T) {
	_, alpha, partners, aylin, _, _ := partnersLab(t, "beta.e2e.test")
	beta := partners[0]
	within(t, aylin, false, testDirWait+time.Second)
	settle(t, alpha.srv)
	notice := func() {
		t.Helper()
		if s := fedRaw(t, beta, alpha, "POST", "/fed/v1/changed", []byte("{}"), nil); s != 200 {
			t.Fatalf("change notice: %d", s)
		}
	}
	// The first refresh runs at once and ends.
	alpha.srv.setChangedGap(0)
	hits := beta.dirHits.Load()
	notice()
	settle(t, alpha.srv)
	if beta.dirHits.Load() == hits {
		t.Fatal("Beta was not read after its notice")
	}
	// The next waits for longer than the removal takes.
	alpha.srv.setChangedGap(2 * time.Second)
	hits = beta.dirHits.Load()
	notice()
	alpha.adminCall("partners/remove", map[string]any{"domain": beta.domain, "state": "connected"}, nil, 200)
	version := alpha.srv.directoryVersion()
	settle(t, alpha.srv)
	if beta.dirHits.Load() != hits {
		t.Fatal("a removed partner was read again")
	}
	if alpha.srv.directoryVersion() != version {
		t.Fatal("the apps were woken for a removed partner")
	}
}
