package server

import (
	"testing"
	"time"
)

// A computer that was approved while its network was down takes its
// certificate days later, and only it does. The person would otherwise hear
// that it was not added, and have a device no one uses (C19).
func TestAnApprovedComputerMayComeBackLate(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	clock := &testClock{t: time.Now()}
	alpha.srv.SetClock(clock.Now)
	alpha.st.SetClock(clock.Now)
	defer alpha.srv.SetClock(time.Now)
	defer alpha.st.SetClock(time.Now)
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)

	code, link := aylin.showCode(200)
	pc := newComputer(alpha, "DESKTOP-7Q2")
	pc.ask(code, 200)
	id := aylin.approve(link, aylin.approval(link, pc), 200)

	clock.Add(3 * 24 * time.Hour)
	if err := alpha.st.Sweep(); err != nil {
		t.Fatal(err)
	}
	newComputer(alpha, "Other").result(code, 403)
	newComputer(alpha, "Other").ask(code, 403)
	// The answer may be lost again, as often as it likes.
	for range 2 {
		if state, cert := pc.result(code, 200); state != "added" || cert.Device != id || cert.Check(alpha.key, alpha.domain) != nil {
			t.Fatalf("days after the approval: %q %+v", state, cert)
		}
	}
	_, cert := pc.result(code, 200)
	desktop := pc.signedIn(cert)
	// It holds its certificate now, so the code says nothing more, to it or to
	// anyone who finds it.
	pc.result(code, 403)
	pc.ask(code, 403)
	if list := desktop.devices(); len(list.Devices) != 2 {
		t.Fatalf("aylin's devices %+v", list)
	}

	// One removed meanwhile is not added after all.
	aylin.signIn(200)
	code, link = aylin.showCode(200)
	gone := newComputer(alpha, "Gone")
	gone.ask(code, 200)
	id = aylin.approve(link, aylin.approval(link, gone), 200)
	aylin.remove(id, 200)
	gone.result(code, 403)
	gone.ask(code, 403)
}

// A computer whose first answer was lost sends its keys again, and is added
// once, under the name the person saw (C161).
func TestAComputerMayAskAgainWithItsKeys(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	code, link := aylin.showCode(200)
	pc := newComputer(alpha, "DESKTOP-7Q2")
	pc.ask(code, 200)
	was := aylin.waiting(200)
	pc.ask(code, 200)
	pc.ask(code, 200, func(in map[string]any) { in["label"] = "Another name" })
	// Half of its keys are not its keys, and what is out of shape is not read.
	pc.ask(code, 403, func(in map[string]any) { in["identityKey"] = randomB64(33, 5) })
	pc.ask(code, 403, func(in map[string]any) { in["authKey"] = randomB64(32, 0) })
	pc.ask(code, 400, func(in map[string]any) { in["authKey"] = randomB64(31, 0) })
	if w := aylin.waiting(200); was.Asked == nil || w.Asked == nil || *w.Asked != *was.Asked || w.Expires != was.Expires {
		t.Fatalf("asking again changed what aylin is asked: %+v, then %+v", was, w)
	}
	id := aylin.approve(link, aylin.approval(link, pc), 200)
	pc.ask(code, 200)
	if state, cert := pc.result(code, 200); state != "added" || cert.Device != id {
		t.Fatalf("after asking again: %q %+v", state, cert)
	}
	if list := aylin.devices(); len(list.Devices) != 2 || list.Devices[1].Label != "DESKTOP-7Q2" {
		t.Fatalf("aylin's devices %+v", list)
	}
}
