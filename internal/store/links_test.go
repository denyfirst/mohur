package store

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// rawLinks returns every stored link record as it is on disk, by key.
func rawLinks(t *testing.T, s *Store) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketLinks).ForEach(func(k, v []byte) error {
			out[string(k)] = append([]byte(nil), v...)
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A link code adds one device: the new device asks with it, the device that
// showed it approves, and the new device takes its certificate. The code is
// kept only as a hash and is taken once.
func TestALinkCodeAddsOneDevice(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	at := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return at })
	aylin := joinAs(t, s, "aylin", "Aylin")
	first := aylin.Devices[0].ID
	other, err := s.AddDevice("aylin", first, joinOther(9), func(*proto.DeviceCert) {})
	if err != nil {
		t.Fatal(err)
	}
	issued := 0

	code, l, err := s.NewLink("aylin", first)
	if err != nil || len(code) != 24 || l.By != first || l.ID == "" || l.Expires != at.Add(LinkLifetime).Unix() || l.Asked != nil {
		t.Fatalf("new link %q %+v, %v", code, l, err)
	}
	for k, v := range rawLinks(t, s) {
		if k == code || bytes.Contains(v, []byte(code)) {
			t.Fatal("the code itself is stored")
		}
	}
	if w, err := s.WaitingLink("aylin", first); err != nil || w.ID != l.ID || w.Asked != nil {
		t.Fatalf("waiting %+v, %v", w, err)
	}
	// Nothing is approved before the new device asks.
	if _, err := s.ApproveLink("aylin", first, l.ID, signAs(&issued)); !errors.Is(err, ErrRefused) {
		t.Fatalf("approved before anyone asked: %v", err)
	}

	j := joinOther(2)
	j.Code = code
	asked, err := s.AskLink(NormalizeCode(" "+code[:4]+"-"+code[4:]+" "), j)
	if err != nil || asked.Asked == nil || asked.Asked.AuthKey != "auth-2" || asked.Asked.Code != "" {
		t.Fatalf("asked %+v, %v", asked, err)
	}
	for _, v := range rawLinks(t, s) {
		if bytes.Contains(v, []byte(code)) {
			t.Fatal("the code was stored with what the device sent")
		}
	}
	// Taken once, by whoever comes first.
	if _, err := s.AskLink(code, joinOther(3)); !errors.Is(err, ErrRefused) {
		t.Fatalf("a code taken twice: %v", err)
	}
	if cert, err := s.LinkResult(code, "auth-2"); err != nil || cert.Sig != "" {
		t.Fatalf("before the approval: %+v, %v", cert, err)
	}
	if _, err := s.LinkResult(code, "auth-3"); !errors.Is(err, ErrRefused) {
		t.Fatalf("another key read the result: %v", err)
	}
	if w, err := s.WaitingLink("aylin", first); err != nil || w.Asked == nil || w.Asked.Label != "laptop 2" || w.Asked.IdentityKey != "identity-2" {
		t.Fatalf("what the approving device sees: %+v, %v", w, err)
	}

	// Only the device that showed it sees it and approves, and only this
	// link.
	if _, err := s.WaitingLink("aylin", other.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another device of hers sees the code: %v", err)
	}
	if _, err := s.ApproveLink("aylin", other.ID, l.ID, signAs(&issued)); !errors.Is(err, ErrRefused) {
		t.Fatalf("approved by another device: %v", err)
	}
	if _, err := s.ApproveLink("aylin", first, "another", signAs(&issued)); !errors.Is(err, ErrRefused) {
		t.Fatalf("approved under another id: %v", err)
	}
	if _, err := s.ApproveLink("murad", first, l.ID, signAs(&issued)); !errors.Is(err, ErrRefused) {
		t.Fatalf("approved for another person: %v", err)
	}
	if issued != 0 {
		t.Fatalf("signed %d certificates before the approval", issued)
	}
	later := at.Add(5 * time.Minute)
	s.SetClock(func() time.Time { return later })
	d, err := s.ApproveLink("aylin", first, l.ID, signAs(&issued))
	if err != nil || d.ID != other.ID+1 || d.AddedBy != first || d.Cert.AuthKey != "auth-2" || len(d.PreKeys) != 2 || issued != 1 {
		t.Fatalf("approved %+v, %v", d, err)
	}
	if _, err := s.ApproveLink("aylin", first, l.ID, signAs(&issued)); !errors.Is(err, ErrRefused) || issued != 1 {
		t.Fatalf("approved twice: %v", err)
	}
	if _, err := s.WaitingLink("aylin", first); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an approved link still waits: %v", err)
	}
	if cert, err := s.LinkResult(code, "auth-2"); err != nil || cert.Device != d.ID || cert.Sig != "signed" {
		t.Fatalf("the new device's certificate: %+v, %v", cert, err)
	}
	// Cancel comes too late for it.
	if err := s.CancelLink("aylin", first); err != nil {
		t.Fatal(err)
	}
	if cert, err := s.LinkResult(code, "auth-2"); err != nil || cert.Device != d.ID {
		t.Fatalf("after a late cancel: %+v, %v", cert, err)
	}
	// It may take it whenever it comes back, and a new code, which runs out
	// meanwhile, does not take it away.
	if _, _, err := s.NewLink("aylin", first); err != nil {
		t.Fatal(err)
	}
	s.SetClock(func() time.Time { return later.Add(90 * 24 * time.Hour) })
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if n := len(rawLinks(t, s)); n != 1 {
		t.Fatalf("%d links are left, not only the approved one", n)
	}
	if cert, err := s.LinkResult(code, "auth-2"); err != nil || cert.Device != d.ID {
		t.Fatalf("long after the approval: %+v, %v", cert, err)
	}
	if _, err := s.LinkResult(code, "auth-3"); !errors.Is(err, ErrRefused) {
		t.Fatalf("another key read the result long after: %v", err)
	}

	// A device removed before it took its certificate does not get it.
	code, l, _ = s.NewLink("aylin", first)
	if _, err := s.AskLink(code, joinOther(3)); err != nil {
		t.Fatal(err)
	}
	third, err := s.ApproveLink("aylin", first, l.ID, signAs(&issued))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveDevice("aylin", third.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LinkResult(code, "auth-3"); !errors.Is(err, ErrRefused) {
		t.Fatalf("a removed device took its certificate: %v", err)
	}
}

// A code works for LinkLifetime, until a newer one replaces it or it is
// cancelled, and never for keys the person has or had, or past MaxDevices.
func TestALinkCodeStopsWorking(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	at := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return at })
	aylin := joinAs(t, s, "aylin", "Aylin")
	joinAs(t, s, "murad", "Murad")
	if _, _, err := s.Invite("nigar", "Nigar"); err != nil {
		t.Fatal(err)
	}
	first := aylin.Devices[0].ID
	ask := func(code string, j Join) error {
		_, err := s.AskLink(code, j)
		return err
	}

	// Out of time.
	code, _, _ := s.NewLink("aylin", first)
	s.SetClock(func() time.Time { return at.Add(LinkLifetime) })
	if err := ask(code, joinOther(2)); !errors.Is(err, ErrRefused) {
		t.Fatalf("an old code: %v", err)
	}
	if _, err := s.WaitingLink("aylin", first); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an old code waits: %v", err)
	}
	// Asked in time, approved too late.
	s.SetClock(func() time.Time { return at })
	late, lateLink, _ := s.NewLink("aylin", first)
	if err := ask(late, joinOther(2)); err != nil {
		t.Fatal(err)
	}
	s.SetClock(func() time.Time { return at.Add(LinkLifetime) })
	if _, err := s.ApproveLink("aylin", first, lateLink.ID, func(*proto.DeviceCert) {}); !errors.Is(err, ErrRefused) {
		t.Fatalf("approved after its time: %v", err)
	}
	s.SetClock(func() time.Time { return at })

	// Replaced by a newer one; a code nobody made.
	old, _, _ := s.NewLink("aylin", first)
	code, _, _ = s.NewLink("aylin", first)
	if err := ask(old, joinOther(2)); !errors.Is(err, ErrRefused) {
		t.Fatalf("a replaced code: %v", err)
	}
	if err := ask(RandomCode(15), joinOther(2)); !errors.Is(err, ErrRefused) {
		t.Fatalf("a made-up code: %v", err)
	}

	// Keys of a device the person has.
	if err := ask(code, Join{Label: "x", IdentityKey: "fresh", AuthKey: "auth-of-aylin"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("a known sign-in key: %v", err)
	}

	// Cancelled, also after the new device asked; the asker hears no.
	if err := ask(code, joinOther(2)); err != nil {
		t.Fatal(err)
	}
	if err := s.CancelLink("aylin", first); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LinkResult(code, "auth-2"); !errors.Is(err, ErrRefused) {
		t.Fatalf("a cancelled code: %v", err)
	}
	if _, err := s.WaitingLink("aylin", first); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a cancelled code waits: %v", err)
	}

	// Only an active person's own device shows codes.
	for name, try := range map[string]struct {
		user string
		by   uint32
	}{
		"by a device that is not theirs": {"aylin", 99},
		"by someone only invited":        {"nigar", 0},
		"for no one":                     {"nobody", 1},
	} {
		if _, _, err := s.NewLink(try.user, try.by); !errors.Is(err, ErrRefused) {
			t.Fatalf("%s: %v", name, err)
		}
	}

	// At MaxDevices no code is made, and a code made before cannot add one.
	code, _, _ = s.NewLink("aylin", first)
	for n := 2; n <= proto.MaxDevices; n++ {
		if _, err := s.AddDevice("aylin", first, joinOther(n), func(*proto.DeviceCert) {}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ask(code, joinOther(9)); !errors.Is(err, ErrRefused) {
		t.Fatalf("a sixth device asked: %v", err)
	}
	if _, _, err := s.NewLink("aylin", first); !errors.Is(err, ErrMostDevices) {
		t.Fatalf("a code with five devices: %v", err)
	}

	// Asked with room, approved without: nothing is added.
	if err := s.RemoveDevice("aylin", first+4, 0); err != nil {
		t.Fatal(err)
	}
	code, l, _ := s.NewLink("aylin", first)
	if err := ask(code, joinOther(9)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddDevice("aylin", first, joinOther(10), func(*proto.DeviceCert) {}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApproveLink("aylin", first, l.ID, func(*proto.DeviceCert) {}); !errors.Is(err, ErrRefused) {
		t.Fatalf("approved a sixth device: %v", err)
	}
	if p, _ := s.Person("aylin"); len(p.Devices) != proto.MaxDevices {
		t.Fatalf("aylin has %d devices", len(p.Devices))
	}

	// The keys of a removed device never come back.
	if err := s.RemoveDevice("aylin", first+3, 0); err != nil {
		t.Fatal(err)
	}
	code, _, _ = s.NewLink("aylin", first+1)
	if err := ask(code, Join{Label: "x", IdentityKey: "fresh", AuthKey: "auth-4"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("a removed device's key: %v", err)
	}
}

// Only a code that still works says that it belongs on the other screen, and
// saying so changes nothing (C11).
func TestACodeForTheOtherWayIsToldApart(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	at := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return at })
	aylin := joinAs(t, s, "aylin", "Aylin")
	invited, _, err := s.Invite("murad", "Murad")
	if err != nil {
		t.Fatal(err)
	}
	link, _, err := s.NewLink("aylin", aylin.Devices[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	redeem := func(code string) error {
		_, _, err := redeemWith(s, code, "identity-x", "auth-x")
		return err
	}
	ask := func(code string) error {
		_, err := s.AskLink(code, joinOther(2))
		return err
	}
	is := func(when string, got, want error) {
		t.Helper()
		if !errors.Is(got, want) {
			t.Fatalf("%s: %v, want %v", when, got, want)
		}
	}
	is("a link code redeemed", redeem(link), ErrIsLink)
	is("an invite asked with", ask(invited), ErrIsInvite)
	is("a made-up code redeemed", redeem(RandomCode(15)), ErrRefused)
	is("a made-up code asked with", ask(RandomCode(15)), ErrRefused)

	// Out of time, both are only refused.
	start := at
	at = start.Add(LinkLifetime)
	is("a link code past its time redeemed", redeem(link), ErrRefused)
	at = start.Add(InviteLifetime)
	is("an invite past its time asked with", ask(invited), ErrRefused)
	at = start

	// Both still work where they belong, and once used are only refused.
	is("the link code asked with", ask(link), nil)
	is("the invite redeemed", redeem(invited), nil)
	is("a spent link code redeemed", redeem(link), ErrRefused)
	is("a spent invite asked with", ask(invited), ErrRefused)
}

// One device goes: it is recorded as removed, its own mail and the code it
// showed go with it, and its number is never given again. The last device
// stays; New device takes them all.
func TestRemovingOneDevice(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	at := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return at })
	aylin := joinAs(t, s, "aylin", "Aylin")
	joinAs(t, s, "murad", "Murad")
	first := aylin.Devices[0].ID
	laptop, err := s.AddDevice("aylin", first, joinOther(2), func(*proto.DeviceCert) {})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []proto.Envelope{{ID: "for-first", ToDevice: first}, {ID: "for-laptop", ToDevice: laptop.ID}} {
		e.To = "aylin@alpha.e2e.test"
		if err := s.Enqueue(e, at); err != nil {
			t.Fatal(err)
		}
	}
	shown, _, _ := s.NewLink("aylin", laptop.ID)

	for name, try := range map[string]struct {
		user string
		id   uint32
	}{
		"a device that is not theirs": {"aylin", 99},
		"another person's device":     {"murad", laptop.ID},
		"no one's":                    {"nobody", 1},
	} {
		if err := s.RemoveDevice(try.user, try.id, 0); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: %v", name, err)
		}
	}

	s.SetClock(func() time.Time { return at.Add(time.Hour) })
	if err := s.RemoveDevice("aylin", laptop.ID, 0); err != nil {
		t.Fatal(err)
	}
	p, _ := s.Person("aylin")
	g := p.Gone(laptop.ID)
	if len(p.Devices) != 1 || p.Device(laptop.ID) != nil || g == nil || g.AuthKey != "auth-2" || g.Removed != at.Add(time.Hour).Unix() || p.Gone(first) != nil {
		t.Fatalf("after removing the laptop: %+v", p)
	}
	if got, _ := s.Inbox("aylin", first, 10, MaxQueuedBytes); len(got) != 1 || got[0].ID != "for-first" {
		t.Fatalf("the first device's mail: %+v", got)
	}
	if got, _ := s.Inbox("aylin", laptop.ID, 10, MaxQueuedBytes); len(got) != 0 {
		t.Fatalf("the removed laptop's mail stayed: %+v", got)
	}
	if _, err := s.AskLink(shown, joinOther(3)); !errors.Is(err, ErrRefused) {
		t.Fatalf("the removed laptop's code still works: %v", err)
	}
	if n := len(rawLinks(t, s)); n != 0 {
		t.Fatalf("the removed laptop's code is still kept: %d", n)
	}
	if err := s.RemoveDevice("aylin", laptop.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed twice: %v", err)
	}

	// The last one stays.
	if err := s.RemoveDevice("aylin", first, 0); !errors.Is(err, ErrLastDevice) {
		t.Fatalf("the last device: %v", err)
	}
	// The number is not given again.
	next, err := s.AddDevice("aylin", first, joinOther(3), func(*proto.DeviceCert) {})
	if err != nil || next.ID <= laptop.ID {
		t.Fatalf("the next device: %+v, %v", next, err)
	}

	// New device records each device it takes, and drops the person's codes.
	_, _, _ = s.NewLink("aylin", first)
	code, _, err := s.ResetDevice("aylin")
	if err != nil {
		t.Fatal(err)
	}
	p, _ = s.Person("aylin")
	if len(p.Devices) != 0 || len(p.Removed) != 3 || p.Gone(first) == nil || p.Gone(next.ID) == nil || p.Gone(laptop.ID).Removed != at.Add(time.Hour).Unix() {
		t.Fatalf("after New device: %+v", p)
	}
	if n := len(rawLinks(t, s)); n != 0 {
		t.Fatalf("%d codes outlived New device", n)
	}

	// Joining again keeps them; leaving takes them into the departure, where
	// each stays one removed before.
	if _, _, err := s.Redeem(Join{Code: code, Label: "new", IdentityKey: "identity-new", AuthKey: "auth-new"}, func(*proto.DeviceCert) {}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.NewLink("aylin", next.ID+1); err != nil {
		t.Fatal(err)
	}
	d, left, err := s.Remove("aylin", "admin", false)
	if err != nil || !left || len(d.Devices) != 4 {
		t.Fatalf("departure %+v, %v", d, err)
	}
	if n := len(rawLinks(t, s)); n != 0 {
		t.Fatalf("%d codes outlived their person", n)
	}
	for _, id := range []uint32{first, laptop.ID, next.ID} {
		if g := d.GoneDevice(id); g == nil || g.Removed == 0 {
			t.Fatalf("device %d in the departure: %+v", id, g)
		}
	}
	if g := d.GoneDevice(next.ID + 1); g == nil || g.Removed != 0 || g.AuthKey != "auth-new" {
		t.Fatalf("the device they left with: %+v", g)
	}
}

// A person keeps the most recent MaxRemoved removed devices.
func TestRemovedDevicesAreBounded(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	aylin := joinAs(t, s, "aylin", "Aylin")
	first := aylin.Devices[0].ID
	var last uint32
	now := time.Now()
	s.SetClock(func() time.Time { return now })
	for n := range MaxRemoved + 1 {
		now = now.Add(24 * time.Hour / AddsPerDay)
		d, err := s.AddDevice("aylin", first, joinOther(n+2), func(*proto.DeviceCert) {})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.RemoveDevice("aylin", d.ID, 0); err != nil {
			t.Fatal(err)
		}
		last = d.ID
	}
	p, _ := s.Person("aylin")
	if len(p.Removed) != MaxRemoved || p.Gone(first+1) != nil || p.Gone(first+2) == nil || p.Removed[MaxRemoved-1].ID != last {
		t.Fatalf("kept %d removed devices, from %d to %d", len(p.Removed), p.Removed[0].ID, p.Removed[len(p.Removed)-1].ID)
	}
}

// A person adds at most AddsPerDay computers in a day, removed ones counted, so
// whoever holds one that was left unlocked cannot use up every number in
// minutes. No code is made then either, a New device from the admin starts
// anew, and nobody else is held up (F32).
func TestAPersonAddsSoManyComputersInADay(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	now := time.Now()
	s.SetClock(func() time.Time { return now })
	first := joinAs(t, s, "aylin", "Aylin").Devices[0].ID
	murad := joinAs(t, s, "murad", "Murad").Devices[0].ID
	n := 0
	add := func() error {
		t.Helper()
		n++
		d, err := s.AddDevice("aylin", first, joinOther(n), func(*proto.DeviceCert) {})
		if err == nil {
			err = s.RemoveDevice("aylin", d.ID, first)
		}
		return err
	}
	began := now
	for i := range AddsPerDay {
		if err := add(); err != nil {
			t.Fatalf("computer %d of the day: %v", i+1, err)
		}
		now = now.Add(time.Minute)
	}
	// A code made just before cannot be approved past them either.
	if err := add(); !errors.Is(err, ErrManyAdded) {
		t.Fatalf("one more: %v", err)
	}
	if _, _, err := s.NewLink("aylin", first); !errors.Is(err, ErrManyAdded) || len(rawLinks(t, s)) != 0 {
		t.Fatalf("a code that could add nothing: %v", err)
	}
	if _, _, err := s.NewLink("murad", murad); err != nil {
		t.Fatalf("someone else: %v", err)
	}
	// Set back, a clock neither ends the bound nor holds it for longer.
	now = began.Add(-time.Hour)
	if err := add(); !errors.Is(err, ErrManyAdded) {
		t.Fatalf("with the clock an hour back: %v", err)
	}
	now = began.Add(-25 * time.Hour)
	if _, _, err := s.NewLink("aylin", first); err != nil {
		t.Fatalf("with the clock more than a day back: %v", err)
	}

	now = began.Add(24*time.Hour - time.Second)
	if err := add(); !errors.Is(err, ErrManyAdded) {
		t.Fatalf("a second before the first is a day old: %v", err)
	}
	now = began.Add(24 * time.Hour)
	if err := add(); err != nil {
		t.Fatalf("once the first is a day old: %v", err)
	}
	if err := add(); !errors.Is(err, ErrManyAdded) {
		t.Fatalf("the second is not a day old: %v", err)
	}
	if p, _ := s.Person("aylin"); len(p.Added) != AddsPerDay || len(p.Devices) != 1 {
		t.Fatalf("%d times kept, %d devices", len(p.Added), len(p.Devices))
	}
	if _, p, err := s.ResetDevice("aylin"); err != nil || len(p.Added) != 0 {
		t.Fatalf("New device: %v, %d times kept", err, len(p.Added))
	}
}

// No code is made for someone who has no number left: the new computer would
// send its keys and show its number, and only then hear that it cannot be
// added (F31).
func TestNoCodeForSomeoneWithoutANumber(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	first := joinAs(t, s, "aylin", "Aylin").Devices[0].ID
	setNextDevice(t, s, "aylin", proto.MaxDeviceID)
	if _, _, err := s.NewLink("aylin", first); err != nil {
		t.Fatalf("with the last number left: %v", err)
	}
	before := rawLinks(t, s)
	setNextDevice(t, s, "aylin", proto.MaxDeviceID+1)
	if _, _, err := s.NewLink("aylin", first); !errors.Is(err, ErrNoNumbers) || len(rawLinks(t, s)) != len(before) {
		t.Fatalf("with none left: %v", err)
	}
}

// A code is told by its name whether it still works or not; one never made
// here has none (S17).
func TestACodeHasANameOnceMade(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	first := joinAs(t, s, "aylin", "Aylin").Devices[0].ID
	invite, _, err := s.Invite("murad", "Murad")
	if err != nil {
		t.Fatal(err)
	}
	link, _, err := s.NewLink("aylin", first)
	if err != nil {
		t.Fatal(err)
	}
	a, b := s.CodeName(invite), s.CodeName(link)
	if a == "" || b == "" || a == b || a == invite || b == link {
		t.Fatalf("an invite is %q, a link code %q", a, b)
	}
	if s.CodeName(" "+strings.ToLower(invite[:8])+"-"+invite[8:]) != a {
		t.Fatal("the same code typed another way is another")
	}
	for _, none := range []string{"", RandomCode(15), a, invite[1:]} {
		if got := s.CodeName(none); got != "" {
			t.Fatalf("%q is %q", none, got)
		}
	}
	if _, _, err := s.Redeem(Join{Code: invite, Label: "laptop", IdentityKey: "i", AuthKey: "a"}, func(*proto.DeviceCert) {}); err != nil {
		t.Fatal(err)
	}
	if s.CodeName(invite) != a {
		t.Fatal("a spent invite, which its app may send again, has lost its name")
	}
}

// A copy put back holds no link codes: one may have been used since.
func TestRestoreDropsLinkCodes(t *testing.T) {
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	aylin := joinAs(t, s, "aylin", "Aylin")
	code, _, err := s.NewLink("aylin", aylin.Devices[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	copyPath := writeCopy(t, s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(keyFile)
	if _, err := Restore(copyPath, dir, keyFile, time.Now()); err != nil {
		t.Fatal(err)
	}
	back, err := Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	defer back.Close()
	if _, err := back.AskLink(code, joinOther(2)); !errors.Is(err, ErrRefused) {
		t.Fatalf("a code from the copy works: %v", err)
	}
	if n := len(rawLinks(t, back)); n != 0 {
		t.Fatalf("the copy brought %d codes back", n)
	}
}
