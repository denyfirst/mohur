package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// removal is what an app signs to remove a device of d's person from d.
func (d *device) removal(id uint32) string {
	return proto.Sign(d.auth, proto.ContextRemove, d.address, strconv.Itoa(int(d.id)), strconv.Itoa(int(id)))
}

// remove removes a device of d's person from d, as their app does.
func (d *device) remove(id uint32, want int) {
	d.org.lab.t.Helper()
	if code, why := d.removeWith(id, d.removal(id)); code != want {
		d.org.lab.t.Fatalf("removing device %d from %d: status %d, want %d: %s", id, d.id, code, want, why)
	}
}

// removeWith asks to remove a device with the signatures given, none or more.
func (d *device) removeWith(id uint32, sigs ...string) (int, string) {
	d.org.lab.t.Helper()
	req, _ := http.NewRequest("POST", d.org.url("/api/v1/devices/remove"), strings.NewReader(`{"device":`+strconv.Itoa(int(id))+`}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+d.token)
	for _, sig := range sigs {
		req.Header.Add(hSig, sig)
	}
	resp, err := d.http.Do(req)
	if err != nil {
		d.org.lab.t.Error(err)
		return 0, ""
	}
	defer resp.Body.Close()
	var p Problem
	_ = json.NewDecoder(resp.Body).Decode(&p)
	return resp.StatusCode, p.Error
}

// Removing a device takes the sign-in key of the one that does it: someone
// who only got hold of its session removes nothing, and a signature counts
// for one device, one person and this alone (S14).
func TestASessionAloneRemovesNoDevice(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	laptop, desk := aylin.addDevice(), aylin.addDevice()
	nigar := alpha.join(alpha.invite("nigar", "Nigar"), 200)

	me, it := strconv.Itoa(int(aylin.id)), strconv.Itoa(int(laptop.id))
	sign := func(context string, fields ...string) string { return proto.Sign(aylin.auth, context, fields...) }
	if code, why := aylin.removeWith(laptop.id); code != 403 || !strings.Contains(why, "Update Mohur") {
		t.Fatalf("an app that signs nothing: %d %s", code, why)
	}
	for name, sigs := range map[string][]string{
		"an empty signature":           {""},
		"not a signature":              {"AAAA"},
		"two signatures":               {aylin.removal(laptop.id), aylin.removal(laptop.id)},
		"another device's key":         {laptop.removal(laptop.id)},
		"another person's key":         {proto.Sign(nigar.auth, proto.ContextRemove, aylin.address, me, it)},
		"a signature for another one":  {aylin.removal(desk.id)},
		"a signature from another one": {sign(proto.ContextRemove, aylin.address, strconv.Itoa(int(desk.id)), it)},
		"another person's address":     {sign(proto.ContextRemove, nigar.address, me, it)},
		"a signature for a sign-in":    {sign(proto.ContextSession, aylin.address, me, it)},
	} {
		if code, why := aylin.removeWith(laptop.id, sigs...); code != 403 || why != "Refused." {
			t.Fatalf("%s: %d %s", name, code, why)
		}
	}
	if got := aylin.devices(); len(got.Devices) != 3 {
		t.Fatalf("a device went: %+v", got)
	}

	aylin.remove(laptop.id, 200)
	// Removed, it removes no other, with its key and the session it had.
	if code, _ := laptop.removeWith(desk.id, laptop.removal(desk.id)); code != 401 {
		t.Fatalf("a removed device removing another: %d", code)
	}
	if got := aylin.devices(); len(got.Devices) != 2 {
		t.Fatalf("the devices left: %+v", got)
	}
}

// A device that another of its person's devices removed hears which one did
// and holds the conversations for a while, as the other may be the stolen
// one. One that the admin removed, alone or with New device, or that removed
// itself, deletes them at once. The admin sees what a device did to another.
func TestADeviceAnotherRemovedHoldsItsConversations(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	clock := &testClock{t: time.Now()}
	alpha.srv.SetClock(clock.Now)
	alpha.st.SetClock(clock.Now)
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	laptop, desk, spare := aylin.addDevice(), aylin.addDevice(), aylin.addDevice()
	first := aylin.devices().Devices[0].Label
	person := func() personView {
		t.Helper()
		var people []personView
		alpha.adminCall("people", nil, &people, 200)
		return people[0]
	}

	laptop.remove(aylin.id, 200)
	at := clock.Now()
	status, a := aylin.signInAnswer()
	want := "This computer was removed from your Mohur account on " + day(at.Unix()) + ", from another of your computers, Second laptop. "
	if status != 410 || !a.Erase || a.Held == nil || a.Held.Days != 7 || !strings.HasPrefix(a.Held.Text, want) || !strings.Contains(a.Held.Text, "tell your admin") {
		t.Fatalf("removed by another: %d %+v %+v", status, a, a.Held)
	}
	if !strings.HasSuffix(a.Error, "it deleted your conversations from this computer.") {
		t.Fatalf("an older app hears %q", a.Error)
	}
	if got := person().Removed; len(got) != 1 || got[0] != (removedView{Label: first, By: "Second laptop", At: at.Unix()}) {
		t.Fatalf("the People page shows %+v", got)
	}

	desk.remove(desk.id, 200)
	alpha.adminCall("people/devices/remove", map[string]any{"username": "aylin", "device": spare.id}, nil, 200)
	for name, d := range map[string]*device{"one that removed itself": desk, "one the admin removed": spare} {
		if status, a := d.signInAnswer(); status != 410 || !a.Erase || a.Held != nil {
			t.Fatalf("%s: %d %+v", name, status, a)
		}
	}
	if got := person().Removed; len(got) != 1 {
		t.Fatalf("the People page shows more than one device did to another: %+v", got)
	}
	// New device takes the laptop at once; what it had removed is held on.
	alpha.adminCall("people/reset", map[string]any{"username": "aylin"}, nil, 200)
	if got := person().Removed; len(got) != 1 || !got[0].ByGone {
		t.Fatalf("after New device the People page shows %+v", got)
	}
	if status, a := laptop.signInAnswer(); status != 410 || !a.Erase || a.Held != nil {
		t.Fatalf("one that New device removed: %d %+v", status, a)
	}
	if _, a := aylin.signInAnswer(); a.Held == nil {
		t.Fatal("New device ended what the first computer holds")
	}

	// The page shows it for thirty days.
	p, err := alpha.st.Person("aylin")
	if err != nil {
		t.Fatal(err)
	}
	if got := removedLately(p, at.Truncate(time.Second).Add(30*24*time.Hour)); len(got) != 1 {
		t.Fatalf("after thirty days: %+v", got)
	}
	if got := removedLately(p, at.Add(30*24*time.Hour+time.Second)); got == nil || len(got) != 0 {
		t.Fatalf("after more than thirty days: %+v", got)
	}

	// Once the person left, the names of their devices are gone.
	alpha.adminCall("people/remove", map[string]any{"username": "aylin", "erase": false}, nil, 200)
	if status, a := aylin.signInAnswer(); status != 410 || a.Held == nil || !strings.Contains(a.Held.Text, ", from another of your computers. ") {
		t.Fatalf("after its person left: %d %+v", status, a.Held)
	}
}

// The People page shows at most five such devices, the newest first.
func TestThePeoplePageShowsTheNewestRemovals(t *testing.T) {
	now := time.Now()
	var p store.Person
	for i := range 9 {
		p.Removed = append(p.Removed, store.GoneDevice{ID: uint32(i + 1), By: 20, Label: "PC" + strconv.Itoa(i), ByLabel: "X", Removed: now.Unix() - 100 + int64(i)}) // #nosec G115 -- small
	}
	got := removedLately(p, now)
	if len(got) != removedMost || got[0].Label != "PC8" || got[len(got)-1].Label != "PC4" {
		t.Fatalf("%+v", got)
	}
}

// Two devices that remove each other at once leave exactly one, so a person
// never ends with none.
func TestTwoDevicesRemovingEachOtherLeaveOne(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	for round := range 12 {
		if round == store.AddsPerDay {
			// Later on the next day, when more can be added.
			alpha.st.SetClock(func() time.Time { return time.Now().Add(25 * time.Hour) })
		}
		other := aylin.addDevice()
		ds := []*device{aylin, other}
		codes := make([]int, 2)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i, d := range ds {
			target := ds[1-i].id
			sig := d.removal(target)
			wg.Go(func() {
				<-start
				codes[i], _ = d.removeWith(target, sig)
			})
		}
		close(start)
		wg.Wait()
		if (codes[0] == 200) == (codes[1] == 200) {
			t.Fatalf("the answers: %v", codes)
		}
		p, err := alpha.st.Person("aylin")
		if err != nil || len(p.Devices) != 1 {
			t.Fatalf("left with %d devices, %v", len(p.Devices), err)
		}
		if codes[1] == 200 {
			aylin = other
		}
	}
}
