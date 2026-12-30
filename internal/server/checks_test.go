package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// Checking a partner's list of people costs one signature for each device in
// it, and the partner chooses what is in it and says when it changed (S52).

// listed makes n people at beta.e2e.test with so many devices each, signed
// with key.
func listed(n, devices int, key ed25519.PrivateKey) []proto.Person {
	auth := proto.B64(key.Public().(ed25519.PublicKey))
	out := make([]proto.Person, n)
	for i := range out {
		p := proto.Person{Address: fmt.Sprintf("p%d@beta.e2e.test", i), Name: "Someone"}
		for d := range devices {
			c := proto.DeviceCert{Address: p.Address, Name: "Someone", Device: uint32(d + 1), IdentityKey: randomB64(33, 5), AuthKey: auth, Issued: 1}
			proto.SignDevice(&c, key)
			p.Devices = append(p.Devices, c)
		}
		out[i] = p
	}
	return out
}

// What a list keeps from the one before is not checked again; anything that
// differs in any field is.
func TestWhatAListKeepsIsNotCheckedAgain(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	c := store.Connection{Domain: "beta.e2e.test", Key: proto.B64(pub)}
	// These were never signed, so only a list that holds them already can
	// keep them: that is how the test tells a check that was left out.
	kept := listed(2, 2, key)
	for i := range kept {
		for j := range kept[i].Devices {
			kept[i].Devices[j].Sig = proto.B64(make([]byte, ed25519.SignatureSize))
		}
	}
	left := proto.Departure{Address: "gone@beta.e2e.test", Name: "Gone", Left: 1764750000, Sig: "unsigned"}
	kept = append(kept, proto.Person{Address: left.Address, Name: left.Name, Devices: []proto.DeviceCert{}, Left: &left})
	if got := checkDirectory(c, kept, nil); len(got) != 0 {
		t.Fatalf("kept without a check: %d", len(got))
	}
	again := left
	got := []proto.Person{kept[0], kept[1], {Address: left.Address, Left: &again}}
	if people := checkDirectory(c, got, kept); len(people) != 3 || people[2].Name != "Gone" {
		t.Fatalf("of three that come again, kept %+v", people)
	}

	for name, change := range map[string]func(p *proto.Person){
		"another name":         func(p *proto.Person) { p.Devices[1].Name = "Someone Else" },
		"another number":       func(p *proto.Person) { p.Devices[1].Device = 3 },
		"another identity key": func(p *proto.Person) { p.Devices[1].IdentityKey = randomB64(33, 5) },
		"another sign-in key":  func(p *proto.Person) { p.Devices[1].AuthKey = kept[0].Devices[0].Sig[:43] },
		"another date":         func(p *proto.Person) { p.Devices[1].Issued = 2 },
		"another signature":    func(p *proto.Person) { p.Devices[1].Sig = strings.Repeat("B", len(p.Devices[1].Sig)) },
		"someone else's":       func(p *proto.Person) { p.Devices[1] = kept[1].Devices[1] },
		"one device twice":     func(p *proto.Person) { p.Devices[1] = p.Devices[0] },
		"no device":            func(p *proto.Person) { p.Devices = nil },
	} {
		p := kept[0]
		p.Devices = append([]proto.DeviceCert(nil), p.Devices...)
		change(&p)
		if people := checkDirectory(c, []proto.Person{p}, kept); len(people) != 0 {
			t.Errorf("%s: kept %+v", name, people)
		}
	}
	for name, d := range map[string]proto.Departure{
		"another name": {Address: left.Address, Name: "Someone", Left: left.Left, Sig: left.Sig},
		"another day":  {Address: left.Address, Name: left.Name, Left: left.Left + 1, Sig: left.Sig},
	} {
		if people := checkDirectory(c, []proto.Person{{Address: left.Address, Left: &d}}, kept); len(people) != 0 {
			t.Errorf("a departure with %s: kept %+v", name, people)
		}
	}

	// Another key's list says nothing of this one: the store gives none.
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	connect(t, alpha, beta)
	conn, _ := alpha.st.Connection(beta.domain)
	if err := alpha.st.SetDirectory(beta.domain, conn.Key, alpha.st.DirectoryGen(beta.domain), kept); err != nil {
		t.Fatal(err)
	}
	if n := len(alpha.st.CheckedPeople(beta.domain, conn.Key)); n != 3 {
		t.Fatalf("kept for its key: %d", n)
	}
	for _, k := range []string{c.Key, ""} {
		if n := len(alpha.st.CheckedPeople(beta.domain, k)); n != 0 {
			t.Fatalf("kept for the key %q: %d", k, n)
		}
	}
}

// One bad device ends the check of its person, so nothing after it is
// checked: people whose first device is bad cost what they would with that
// device alone. The cost is counted in allocations, which each check of a
// certificate makes and which, unlike its time, a busy computer does not
// change.
func TestABadDeviceEndsTheCheckOfItsPerson(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	c := store.Connection{Domain: "beta.e2e.test", Key: proto.B64(pub)}
	// cost is what 100 people cost with so many devices, of which one is bad.
	cost := func(devices, bad int) float64 {
		list := listed(100, devices, key)
		for i := range list {
			list[i].Devices[bad].Issued = 2
		}
		return testing.AllocsPerRun(5, func() {
			if got := checkDirectory(c, list, nil); len(got) != 0 {
				t.Fatalf("%d kept", len(got))
			}
		})
	}
	alone, first, last := cost(1, 0), cost(proto.MaxDevices, 0), cost(proto.MaxDevices, proto.MaxDevices-1)
	// Whatever else runs in this process may add a little.
	if first > 1.5*alone || last < 3*alone {
		t.Fatalf("a bad device cost %v alone, %v before four others, %v after them", alone, first, last)
	}
}

func TestAListThatTakesLongToCheckRests(t *testing.T) {
	for took, want := range map[time.Duration]time.Duration{
		0:                      0,
		499 * time.Millisecond: 0,
		500 * time.Millisecond: 10 * time.Second,
		3 * time.Second:        time.Minute,
		time.Minute:            10 * time.Minute,
	} {
		if got := restAfter(took); got != want {
			t.Errorf("after %v: %v, want %v", took, got, want)
		}
	}
}

// A partner whose lists take long to check is read only so often, whoever
// asks: its own notices, an app's Refresh or the Partners page. The last
// notice is still acted on, and nothing says meanwhile that the partner does
// not answer.
func TestAPartnerWhoseListsRestIsReadOnlySoOften(t *testing.T) {
	_, alpha, partners, aylin, _, clock := partnersLab(t, "beta.e2e.test")
	beta := partners[0]
	const rest = 700 * time.Millisecond
	alpha.srv.setChangedGap(0)
	alpha.srv.setRestTime(func(time.Duration) time.Duration { return rest })
	ask := testDirWait + time.Second
	if got := within(t, aylin, false, ask); len(got) != 1 {
		t.Fatalf("before: %v", got)
	}
	settle(t, alpha.srv)
	conn, err := alpha.st.Connection(beta.domain)
	if err != nil {
		t.Fatal(err)
	}
	hits, version, began := beta.dirHits.Load(), alpha.srv.directoryVersion(), time.Now()
	// Beta takes Kamran off, and says so; then it keeps saying so.
	beta.access(alpha.domain, []string{}, 200)
	beta.srv.tellWork.Wait()
	for time.Since(began) < 3*rest {
		if s := fedRaw(t, beta, alpha, "POST", "/fed/v1/changed", []byte("{}"), nil); s != 200 {
			t.Fatalf("change notice: %d", s)
		}
		// Refresh, as often as if the limit for one person were not there.
		alpha.srv.partnerPeople(t.Context(), conn, true)
		time.Sleep(40 * time.Millisecond)
	}
	settle(t, alpha.srv)
	took := time.Since(began)
	reads := beta.dirHits.Load() - hits
	// A read during which the list was marked old runs again, twice at most,
	// and all of them count toward the one rest after.
	if most := 3 * (int64(took/rest) + 1); reads < 2 || reads > most {
		t.Fatalf("%d reads in %v, at most %d", reads, took, most)
	}
	if got := atPartners(first(aylin.contacts(false))); len(got) != 0 || alpha.srv.directoryVersion() == version {
		t.Fatalf("the change was lost: %v, version %d", got, alpha.srv.directoryVersion()-version)
	}

	// Two minutes on, while the lists rest, the page counts them as they are.
	alpha.srv.setRestTime(func(time.Duration) time.Duration { return time.Hour })
	eventually(t, func() bool { return alpha.srv.resting(beta.domain) <= 0 }, "the rest does not end")
	within(t, aylin, true, ask)
	settle(t, alpha.srv)
	hits = beta.dirHits.Load()
	clock.Set(clock.Now().Add(2 * time.Minute))
	if p := rowAt(t, alpha, beta.domain); p.TheirsOld || p.Theirs == nil || *p.Theirs != 0 {
		t.Fatalf("the page while the lists rest: %+v", p)
	}
	within(t, aylin, true, ask)
	if n := beta.dirHits.Load() - hits; n != 0 {
		t.Fatalf("read %d times while the lists rest", n)
	}
	// What is kept of a rest goes once it is over.
	alpha.srv.expireSessions()
	alpha.srv.mu.Lock()
	kept := len(alpha.srv.rests)
	alpha.srv.rests[beta.domain] = time.Now().Add(-time.Second)
	alpha.srv.mu.Unlock()
	alpha.srv.expireSessions()
	alpha.srv.mu.Lock()
	over := len(alpha.srv.rests)
	alpha.srv.mu.Unlock()
	if kept != 1 || over != 0 {
		t.Fatalf("%d rests kept while one runs, %d after", kept, over)
	}
	if p := rowAt(t, alpha, beta.domain); p.TheirsOld {
		t.Fatalf("the page once it is read again: %+v", p)
	}
}

// A notice that comes while a partner's lists rest is acted on once they do
// not, with no one asking: the list is read then, and our apps are woken after.
func TestANoticeDuringARestIsActedOnWhenItEnds(t *testing.T) {
	_, alpha, partners, aylin, _, _ := partnersLab(t, "beta.e2e.test")
	beta := partners[0]
	alpha.srv.setChangedGap(0)
	alpha.srv.setRestTime(func(time.Duration) time.Duration { return 1500 * time.Millisecond })
	within(t, aylin, false, testDirWait+time.Second)
	settle(t, alpha.srv)
	hits, version, rest := beta.dirHits.Load(), alpha.srv.directoryVersion(), alpha.srv.resting(beta.domain)
	beta.access(alpha.domain, []string{}, 200)
	beta.srv.tellWork.Wait()
	if n := beta.dirHits.Load() - hits; rest <= 0 || n != 0 {
		t.Fatalf("%d reads with %v of the rest to go", n, rest)
	}
	settle(t, alpha.srv)
	people, _, err := alpha.st.Directory(beta.domain)
	if n := beta.dirHits.Load() - hits; err != nil || n != 1 || len(people) != 0 || alpha.srv.directoryVersion() == version {
		t.Fatalf("after the rest: %d reads, %d people (%v)", n, len(people), err)
	}
}

// A refresh that waits out a long rest does not hold up a server that stops.
func TestAStopDoesNotWaitForARest(t *testing.T) {
	_, alpha, partners, aylin, _, _ := partnersLab(t, "beta.e2e.test")
	beta := partners[0]
	alpha.srv.setRestTime(func(time.Duration) time.Duration { return time.Hour })
	within(t, aylin, false, testDirWait+time.Second)
	settle(t, alpha.srv)
	if s := fedRaw(t, beta, alpha, "POST", "/fed/v1/changed", []byte("{}"), nil); s != 200 {
		t.Fatalf("change notice: %d", s)
	}
	alpha.srv.Stop()
	done := make(chan struct{})
	go func() {
		alpha.srv.dirWork.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the stop waits for the rest")
	}
	if _, fetched, err := alpha.st.Directory(beta.domain); err != nil || fetched.Unix() != 0 {
		t.Fatalf("the list is not marked old for the next start: read at %v (%v)", fetched, err)
	}
}

func first[T, U any](a T, _ U) T { return a }
