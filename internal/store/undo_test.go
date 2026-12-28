package store

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// The database a copy replaces may be the older of the two: a restore is
// undone, or a newer copy is put back after an older one. What that database
// never knew was not taken away (F1).

// day is a time on the nth day of these tests.
func day(n int) time.Time { return time.Date(2026, 12, n, 10, 0, 0, 0, time.UTC) }

// onDay sets the store's clock to the nth day.
func onDay(s *Store, n int) { s.SetClock(func() time.Time { return day(n) }) }

// copyOn writes a copy made on the nth day.
func copyOn(t *testing.T, s *Store, n int) string {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := s.MakeCopy(root, CopyName(day(n)), day(n)); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, CopyName(day(n)))
}

func linkDevice(t *testing.T, s *Store, user string, by uint32, n int) uint32 {
	t.Helper()
	d, err := s.AddDevice(user, by, joinOther(n), func(*proto.DeviceCert) {})
	if err != nil {
		t.Fatal(err)
	}
	return d.ID
}

func removeDevice(t *testing.T, s *Store, user string, id uint32) {
	t.Helper()
	if err := s.RemoveDevice(user, id, 0); err != nil {
		t.Fatal(err)
	}
}

// lose removes the database, as on a new server.
func lose(t *testing.T, s *Store, keyFile string) {
	t.Helper()
	_ = s.Close()
	if err := os.Remove(filepath.Join(filepath.Dir(keyFile), "mohur.db")); err != nil {
		t.Fatal(err)
	}
}

func wantDevices(t *testing.T, s *Store, user string, want ...uint32) Person {
	t.Helper()
	p := mustPerson(t, s, user)
	if got := p.DeviceIDs(); !slices.Equal(got, want) {
		t.Fatalf("%s has devices %v, want %v: %+v", user, got, want, p)
	}
	return p
}

// setUpBefore is an organization on day 1: aylin and samir with one device,
// kamran with two, and gamma connected with aylin.
func setUpBefore(t *testing.T) (*Store, string) {
	t.Helper()
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	onDay(s, 1)
	joinAs(t, s, "aylin", "Aylin")
	joinAs(t, s, "samir", "Samir")
	joinAs(t, s, "kamran", "Kamran")
	linkDevice(t, s, "kamran", 1, 12)
	connectedWith(t, s, "gamma.e2e.test", Connected, "aylin")
	return s, keyFile
}

// addSince adds, on day 3: a device for aylin and one for kamran, another of
// aylin's that is removed again; murad with two devices, whose second is
// removed; nigar, who is only invited; beta, connected with aylin and murad;
// and murad's place at gamma.
func addSince(t *testing.T, s *Store) {
	t.Helper()
	onDay(s, 3)
	linkDevice(t, s, "aylin", 1, 2)
	linkDevice(t, s, "aylin", 1, 3)
	removeDevice(t, s, "aylin", 3)
	linkDevice(t, s, "kamran", 1, 13)
	joinAs(t, s, "murad", "Murad")
	linkDevice(t, s, "murad", 1, 22)
	removeDevice(t, s, "murad", 2)
	if _, _, err := s.Invite("nigar", "Nigar"); err != nil {
		t.Fatal(err)
	}
	connectedWith(t, s, "beta.e2e.test", Connected, "aylin", "murad")
	if _, _, err := s.SetAccess("gamma.e2e.test", mustConnection(t, s, "gamma.e2e.test").People, []string{"aylin", "murad"}); err != nil {
		t.Fatal(err)
	}
}

func TestUndoingARestoreKeepsWhatWasAddedSinceTheCopy(t *testing.T) {
	s, keyFile := setUpBefore(t)
	older := copyOn(t, s, 2)
	addSince(t, s)
	first, s := restoreOver(t, s, keyFile, older, day(5))
	if len(first.Back) != 0 || first.DevicesBack != 0 || !slices.Equal(first.ConnectedSince, []string{"beta.e2e.test"}) {
		t.Fatalf("the restore: %+v", first)
	}
	onDay(s, 6)
	joinAs(t, s, "leyla", "Leyla")

	r, back := restoreOver(t, s, keyFile, first.Before, day(7))
	if !r.Kept || r.Blind || !slices.Equal(r.Back, []string{"murad", "nigar"}) || r.DevicesBack != 2 ||
		len(r.LeftSince) != 0 || len(r.Withdrawn) != 0 || r.DevicesRemoved != 0 || !slices.Equal(r.Invited, []string{"nigar"}) {
		t.Fatalf("the restore undone: %+v", r)
	}
	wantDevices(t, back, "aylin", 1, 2)
	wantDevices(t, back, "samir", 1)
	wantDevices(t, back, "kamran", 1, 2, 3)
	if p := wantDevices(t, back, "murad", 1); p.State != Active || p.Gone(2) == nil || p.NextDevice != 3 {
		t.Fatalf("murad: %+v", p)
	}
	if p := wantDevices(t, back, "nigar"); p.State != Invited || p.HadDevice() {
		t.Fatalf("nigar: %+v", p)
	}
	for _, u := range []string{"aylin", "samir", "kamran", "murad", "nigar"} {
		if _, err := back.Departure(u); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s counts as having left: %v", u, err)
		}
	}
	if a := mustPerson(t, back, "aylin"); a.Gone(3) == nil || a.Gone(3).Removed != day(3).Unix() || a.Gone(2) != nil {
		t.Fatalf("aylin's removed devices: %+v", a.Removed)
	}
	// murad may write with gamma as before. beta was told that the
	// connection ended, so it stays ended, and restore names it.
	if c := mustConnection(t, back, "gamma.e2e.test"); c.State != Connected || !slices.Equal(c.People, []string{"aylin", "murad"}) {
		t.Fatalf("gamma: %+v", c)
	}
	if _, err := back.Connection("beta.e2e.test"); !errors.Is(err, ErrNotFound) || !slices.Equal(r.EndedBefore, []string{"beta.e2e.test"}) || len(r.Disconnected) != 0 {
		t.Fatalf("beta: %v, %+v", err, r)
	}
	if owedAt(t, back)["beta.e2e.test"].What != OweDisconnect {
		t.Fatal("beta is no longer told that the connection ended")
	}
	// leyla joined after the first restore, so this copy does not know her.
	if _, err := back.Person("leyla"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("leyla: %v", err)
	}

	// That second restore can be undone too: leyla comes back, and murad,
	// whom that database never knew, is there again after a third.
	again, s := restoreOver(t, back, keyFile, r.Before, day(9))
	if !slices.Equal(again.Back, []string{"leyla"}) || len(again.LeftSince) != 0 || again.DevicesRemoved != 0 {
		t.Fatalf("the undoing undone: %+v", again)
	}
	wantDevices(t, s, "leyla", 1)
	last, s := restoreOver(t, s, keyFile, again.Before, day(10))
	if !slices.Equal(last.Back, []string{"murad", "nigar"}) || last.DevicesBack != 2 || len(last.LeftSince) != 0 || last.DevicesRemoved != 0 {
		t.Fatalf("undone a third time: %+v", last)
	}
	wantDevices(t, s, "murad", 1)
	wantDevices(t, s, "aylin", 1, 2)
}

// What was taken away while the older database ran stays away when the
// restore is undone.
func TestWhatWasTakenAwayAfterARestoreStaysAwayWhenItIsUndone(t *testing.T) {
	s, keyFile := setUpBefore(t)
	older := copyOn(t, s, 2)
	addSince(t, s)
	linkDevice(t, s, "samir", 1, 32)
	first, s := restoreOver(t, s, keyFile, older, day(5))
	onDay(s, 6)
	// aylin gets a New device and joins with it; one device of kamran's is
	// removed; samir leaves; murad is invited again, joins and leaves.
	code, _, err := s.ResetDevice("aylin")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Redeem(Join{Code: code, Label: "new", IdentityKey: "i", AuthKey: "a"}, func(*proto.DeviceCert) {}); err != nil {
		t.Fatal(err)
	}
	removeDevice(t, s, "kamran", 2)
	joinAs(t, s, "murad", "Murad")
	for _, u := range []string{"samir", "murad"} {
		if _, _, err := s.Remove(u, "admin", false); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Disconnect("gamma.e2e.test"); err != nil {
		t.Fatal(err)
	}

	r, back := restoreOver(t, s, keyFile, first.Before, day(7))
	if !slices.Equal(r.LeftSince, []string{"murad", "samir"}) || !slices.Equal(r.Back, []string{"nigar"}) || r.DevicesBack != 1 || r.DevicesRemoved != 3 ||
		!slices.Equal(r.Disconnected, []string{"gamma.e2e.test"}) {
		t.Fatalf("the restore undone: %+v", r)
	}
	// All of aylin's devices went, the one the database did not know too.
	if a := wantDevices(t, back, "aylin"); a.State != Invited || a.Gone(1) == nil || a.Gone(2) == nil {
		t.Fatalf("aylin: %+v", a)
	}
	if k := wantDevices(t, back, "kamran", 1, 3); k.Gone(2) == nil {
		t.Fatalf("kamran: %+v", k)
	}
	for _, u := range []string{"samir", "murad"} {
		if _, err := back.Person(u); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s is back: %v", u, err)
		}
		if _, err := back.Departure(u); err != nil {
			t.Fatalf("%s: %v", u, err)
		}
	}
}

// A person who replaced their own computer after the restore did not mean the
// ones it took out: only a New device takes them all.
func TestReplacingOnesOwnComputerIsNoNewDevice(t *testing.T) {
	s, keyFile := setUpBefore(t)
	older := copyOn(t, s, 2)
	addSince(t, s)
	first, s := restoreOver(t, s, keyFile, older, day(5))
	onDay(s, 6)
	n := linkDevice(t, s, "aylin", 1, 5)
	if err := s.RemoveDevice("aylin", 1, n); err != nil {
		t.Fatal(err)
	}
	r, back := restoreOver(t, s, keyFile, first.Before, day(7))
	if r.DevicesRemoved != 1 {
		t.Fatalf("the restore undone: %+v", r)
	}
	wantDevices(t, back, "aylin", 2)
}

// Nor does a New device from before the restore: the one that joined with it
// comes back.
func TestARemovalBeforeTheRestoreIsNoNewDevice(t *testing.T) {
	s, keyFile := setUpBefore(t)
	older := copyOn(t, s, 2)
	onDay(s, 3)
	code, _, err := s.ResetDevice("aylin")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Redeem(Join{Code: code, Label: "new", IdentityKey: "i", AuthKey: "a"}, func(*proto.DeviceCert) {}); err != nil {
		t.Fatal(err)
	}
	first, s := restoreOver(t, s, keyFile, older, day(5))
	wantDevices(t, s, "aylin")
	r, back := restoreOver(t, s, keyFile, first.Before, day(7))
	if r.DevicesBack != 1 || r.DevicesRemoved != 0 {
		t.Fatalf("the restore undone: %+v", r)
	}
	if p := wantDevices(t, back, "aylin", 2); p.State != Active || p.Gone(1) == nil {
		t.Fatalf("aylin: %+v", p)
	}
}

// A device removed before the older copy was put back stays removed when a
// copy from before its removal follows, also of someone the older copy does
// not know, invited again meanwhile or not.
func TestADeviceRemovedInTheTimeARestoreTookOutStaysRemoved(t *testing.T) {
	for _, invited := range []bool{false, true} {
		s, keyFile := setUpBefore(t)
		older := copyOn(t, s, 2)
		onDay(s, 3)
		joinAs(t, s, "murad", "Murad")
		linkDevice(t, s, "murad", 1, 22)
		linkDevice(t, s, "murad", 1, 23)
		linkDevice(t, s, "aylin", 1, 2)
		between := copyOn(t, s, 3)
		onDay(s, 4)
		removeDevice(t, s, "murad", 2)
		removeDevice(t, s, "aylin", 2)
		_, s = restoreOver(t, s, keyFile, older, day(5))
		if invited {
			onDay(s, 6)
			if p := joinAs(t, s, "murad", "Murad"); p.Devices[0].ID != 4 {
				t.Fatalf("murad joins again as %+v", p)
			}
		}
		// Twice, so what is known of someone taken out twice is kept too.
		_, s = restoreOver(t, s, keyFile, older, day(7))
		_, back := restoreOver(t, s, keyFile, between, day(8))
		p := wantDevices(t, back, "murad", 1, 3)
		if g := p.Gone(2); g == nil || g.Removed != day(4).Unix() {
			t.Fatalf("invited again %v: murad's removed devices: %+v", invited, p.Removed)
		}
		if invited && p.NextDevice != 5 || !invited && p.NextDevice != 4 {
			t.Fatalf("invited again %v: murad's next number: %d", invited, p.NextDevice)
		}
		wantDevices(t, back, "aylin", 1)
	}
}

// On a new server the older copy is put back first and the newer after:
// nothing the newer holds was removed, numbers go on past those the lost
// server may have given, and a partner the older did not know is told.
func TestANewerCopyAfterAnOlderOnANewServerKeepsEveryone(t *testing.T) {
	s, keyFile := setUpBefore(t)
	older := copyOn(t, s, 2)
	addSince(t, s)
	newer := copyOn(t, s, 4)
	lose(t, s, keyFile)
	first, s := restoreOver(t, s, keyFile, older, day(10))
	if first.Kept {
		t.Fatalf("the first restore: %+v", first)
	}
	r, back := restoreOver(t, s, keyFile, newer, day(11))
	if !r.Kept || !r.Blind || !slices.Equal(r.Back, []string{"murad", "nigar"}) || r.DevicesBack != 2 || len(r.LeftSince) != 0 || r.DevicesRemoved != 0 ||
		!slices.Equal(r.EndedBefore, []string{"beta.e2e.test"}) {
		t.Fatalf("the newer copy: %+v", r)
	}
	if p := wantDevices(t, back, "murad", 1); p.NextDevice != 1+RestoreGap || p.Gone(2) == nil {
		t.Fatalf("murad: %+v", p)
	}
	if p := wantDevices(t, back, "aylin", 1, 2); p.NextDevice != 2+RestoreGap {
		t.Fatalf("aylin: %+v", p)
	}
	if p := mustPerson(t, back, "nigar"); p.NextDevice != 1+RestoreGap || !p.HadDevice() {
		t.Fatalf("nigar may have joined on the lost server: %+v", p)
	}
	o := owedAt(t, back)["beta.e2e.test"]
	if keys, err := back.EndedKeys("beta.e2e.test"); err != nil || !slices.Equal(keys, []string{"k"}) || o.What != OweDisconnect || o.Conn.Server != "mohur.beta.e2e.test" {
		t.Fatalf("beta is not told: %+v, %v, %v", o, keys, err)
	}
}

// A partner that was told of the end is not told again, and one that only
// asked us, and whose request is gone, has no connection to end.
func TestAPartnerToldIsNotToldAgain(t *testing.T) {
	s, keyFile := setUpBefore(t)
	if _, err := s.Asked(requestDoc("asking.e2e.test")); err != nil {
		t.Fatal(err)
	}
	copyPath := copyOn(t, s, 2)
	onDay(s, 3)
	if err := s.Disconnect("gamma.e2e.test"); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketConnections).Delete([]byte("asking.e2e.test"))
	}); err != nil {
		t.Fatal(err)
	}
	r, back := restoreOver(t, s, keyFile, copyPath, day(5))
	if !slices.Equal(r.Disconnected, []string{"asking.e2e.test", "gamma.e2e.test"}) || len(r.EndedBefore) != 0 {
		t.Fatalf("restored %+v", r)
	}
	if got := owedAt(t, back); len(got) != 0 {
		t.Fatalf("owed after the restore: %+v", got)
	}
	if keys, err := back.EndedKeys("asking.e2e.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the partner that only asked: %v, %v", keys, err)
	}
	if keys, err := back.EndedKeys("gamma.e2e.test"); err != nil || len(keys) != 1 {
		t.Fatalf("the partner disconnected: %v, %v", keys, err)
	}
}

// The end of an earlier connection with a partner is not the end of the one
// it has since: that one is told.
func TestAPartnerConnectedAgainInTheTimeTakenOutIsTold(t *testing.T) {
	s, keyFile := setUpBefore(t)
	if err := s.Disconnect("gamma.e2e.test"); err != nil {
		t.Fatal(err)
	}
	older := copyOn(t, s, 2)
	onDay(s, 3)
	connectedWith(t, s, "gamma.e2e.test", Connected, "aylin")
	newer := copyOn(t, s, 4)
	lose(t, s, keyFile)
	_, s = restoreOver(t, s, keyFile, older, day(5))
	r, back := restoreOver(t, s, keyFile, newer, day(6))
	if o := owedAt(t, back)["gamma.e2e.test"]; o.What != OweDisconnect || !slices.Equal(r.EndedBefore, []string{"gamma.e2e.test"}) {
		t.Fatalf("gamma is owed %+v: %+v", o, r)
	}
}

// Someone who comes back may write with the partners they could, but not
// with one that was disconnected and asked again meanwhile: the admin chooses
// for that one anew.
func TestWhoComesBackIsNotChosenForANewRequest(t *testing.T) {
	s, keyFile := setUpBefore(t)
	older := copyOn(t, s, 2)
	addSince(t, s)
	first, s := restoreOver(t, s, keyFile, older, day(5))
	onDay(s, 6)
	if err := s.Disconnect("gamma.e2e.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(requestDoc("gamma.e2e.test")); err != nil {
		t.Fatal(err)
	}
	r, back := restoreOver(t, s, keyFile, first.Before, day(7))
	if c := mustConnection(t, back, "gamma.e2e.test"); c.State != Outgoing || len(c.People) != 0 || !slices.Equal(r.Asked, []string{"gamma.e2e.test"}) {
		t.Fatalf("gamma: %+v, %+v", c, r)
	}
}

// Only what joined in a time a restore took out comes back. Anything older
// that is missing without a record counts as removed, and so does everything
// of someone whose oldest records of removed devices are gone.
func TestWhatIsMissingFromBeforeTheTimeTakenOutCountsAsRemoved(t *testing.T) {
	s, keyFile := setUpBefore(t)
	older := copyOn(t, s, 2)
	addSince(t, s)
	first, s := restoreOver(t, s, keyFile, older, day(5))
	if err := s.db.Update(func(tx *bolt.Tx) error {
		if err := tx.Bucket(bucketPeople).Delete([]byte("samir")); err != nil {
			return err
		}
		k, err := get[Person](tx, bucketPeople, "kamran")
		if err != nil {
			return err
		}
		k.Devices = k.Devices[:1]
		if err := put(tx, bucketPeople, "kamran", k); err != nil {
			return err
		}
		a, err := get[Person](tx, bucketPeople, "aylin")
		if err != nil {
			return err
		}
		for i := range MaxRemoved {
			a.Removed = append(a.Removed, GoneDevice{ID: uint32(i + 10), AuthKey: "k", Removed: day(6).Unix(), By: 1}) // #nosec G115 -- small
		}
		return put(tx, bucketPeople, "aylin", a)
	}); err != nil {
		t.Fatal(err)
	}
	r, back := restoreOver(t, s, keyFile, first.Before, day(7))
	if !slices.Equal(r.LeftSince, []string{"samir"}) || r.DevicesBack != 1 || r.DevicesRemoved != 2 {
		t.Fatalf("the restore undone: %+v", r)
	}
	wantDevices(t, back, "kamran", 1, 3)
	wantDevices(t, back, "aylin", 1)
}

// An invite withdrawn after a restore leaves no record, and stays withdrawn:
// it was made after the time the restore took out.
func TestAnInviteWithdrawnAfterARestoreStaysWithdrawn(t *testing.T) {
	s, keyFile := setUpBefore(t)
	_, s = restoreOver(t, s, keyFile, copyOn(t, s, 2), day(5))
	onDay(s, 6)
	if _, _, err := s.Invite("nigar", "Nigar"); err != nil {
		t.Fatal(err)
	}
	withNigar := copyOn(t, s, 6)
	if err := s.WithdrawInvite("nigar"); err != nil {
		t.Fatal(err)
	}
	r, back := restoreOver(t, s, keyFile, withNigar, day(7))
	if !slices.Equal(r.Withdrawn, []string{"nigar"}) || len(r.Back) != 0 {
		t.Fatalf("restored %+v", r)
	}
	if _, err := back.Person("nigar"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nigar: %v", err)
	}
}

// A restore can be undone whatever the clock said when the copy was made, or
// says when it is put back.
func TestARestoreIsUndoneWithAWrongClock(t *testing.T) {
	for _, c := range []struct {
		name             string
		made, first, too int
	}{{"ahead when the copy was made", 28, 5, 6}, {"behind when it was put back", 2, 1, 2}, {"ahead when it was put back", 2, 28, 7}} {
		t.Run(c.name, func(t *testing.T) {
			s, keyFile := setUpBefore(t)
			older := copyOn(t, s, c.made)
			addSince(t, s)
			first, s := restoreOver(t, s, keyFile, older, day(c.first))
			r, back := restoreOver(t, s, keyFile, first.Before, day(c.too))
			if !slices.Equal(r.Back, []string{"murad", "nigar"}) || r.DevicesBack != 2 || len(r.LeftSince) != 0 || r.DevicesRemoved != 0 {
				t.Fatalf("the restore undone: %+v", r)
			}
			wantDevices(t, back, "murad", 1)
			wantDevices(t, back, "aylin", 1, 2)

			// The same with only an invite, and only a device, added since.
			for user, add := range map[string]func(*Store){
				"nigar": func(s *Store) { mustInvite(t, s, "nigar") },
				"aylin": func(s *Store) { linkDevice(t, s, "aylin", 1, 2) },
			} {
				s, keyFile := setUpBefore(t)
				older := copyOn(t, s, c.made)
				onDay(s, 3)
				add(s)
				first, s := restoreOver(t, s, keyFile, older, day(c.first))
				r, _ := restoreOver(t, s, keyFile, first.Before, day(c.too))
				if len(r.Back)+r.DevicesBack != 1 || len(r.LeftSince)+len(r.Withdrawn)+r.DevicesRemoved != 0 {
					t.Fatalf("only %s's added: %+v", user, r)
				}
			}
		})
	}
}

// After a restore with nothing to compare, everyone new starts past the
// numbers it moved on. That alone does not say they had a device: a mistyped
// invite is withdrawn or renamed as ever, and leaves no trace (F9).
func TestSomeoneNewAfterARestoreHadNoDeviceYet(t *testing.T) {
	s, keyFile := setUpBefore(t)
	onDay(s, 1)
	if _, _, err := s.Invite("rasim", "Rasim"); err != nil {
		t.Fatal(err)
	}
	older := copyOn(t, s, 2)
	joinAs(t, s, "murad", "Murad")
	// murad joined since, so a first restore knows his number.
	_, s = restoreOver(t, s, keyFile, older, day(3))
	older = copyOn(t, s, 4)
	lose(t, s, keyFile)
	_, s = restoreOver(t, s, keyFile, older, day(5))

	_, p, err := s.Invite("nigra", "Nigra")
	if err != nil || p.NextDevice != 1+RestoreGap || p.HadDevice() {
		t.Fatalf("nigra invited: %+v, %v", p, err)
	}
	if _, p, _, err = s.RenewInvite("nigra", "Nigar", p.Created, nil, nil); err != nil || p.Name != "Nigar" {
		t.Fatalf("nigra renamed: %+v, %v", p, err)
	}
	if err := s.WithdrawInvite("nigra"); err != nil {
		t.Fatalf("nigra withdrawn: %v", err)
	}
	if _, err := s.Departure("nigra"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nigra left a trace: %v", err)
	}
	if _, left, err := s.Remove(mustInvite(t, s, "nigra"), "admin", true); err != nil || left {
		t.Fatalf("nigra removed: left %v, %v", left, err)
	}

	// Someone who joins had one, and so may those a restore found: invited
	// in the copy, or with a number it knew.
	joined := joinAs(t, s, "nigra", "Nigra")
	if joined.Devices[0].ID != 1+RestoreGap || !joined.HadDevice() {
		t.Fatalf("nigra joined: %+v", joined)
	}
	if p := mustPerson(t, s, "rasim"); !p.HadDevice() {
		t.Fatalf("rasim may have joined since: %+v", p)
	}
	if _, p, err := s.Invite("murad", "Murad"); err != nil || !p.HadDevice() {
		t.Fatalf("murad invited again: %+v, %v", p, err)
	}
	if err := s.WithdrawInvite("murad"); !errors.Is(err, ErrJoined) {
		t.Fatalf("murad withdrawn: %v", err)
	}

	// Someone invited since the first restore stays new over one that
	// compares, and may have joined over one that does not.
	if _, _, err := s.Invite("elvin", "Elvin"); err != nil {
		t.Fatal(err)
	}
	latest := copyOn(t, s, 6)
	_, s = restoreOver(t, s, keyFile, latest, day(7))
	if p := mustPerson(t, s, "elvin"); p.HadDevice() || p.NextDevice != 1+RestoreGap {
		t.Fatalf("elvin after a restore: %+v", p)
	}
	lose(t, s, keyFile)
	_, s = restoreOver(t, s, keyFile, latest, day(8))
	if p := mustPerson(t, s, "elvin"); !p.HadDevice() || p.NextDevice != 1+2*RestoreGap {
		t.Fatalf("elvin after a restore with nothing to compare: %+v", p)
	}
}

func mustInvite(t *testing.T, s *Store, user string) string {
	t.Helper()
	if _, _, err := s.Invite(user, user); err != nil {
		t.Fatal(err)
	}
	return user
}

// A partner may have accepted our request, or missed our acceptance, since
// the copy was made. Both are sent again, whatever was compared, and restore
// names the partners asked (C57).
func TestARestoreAsksPartnersAgain(t *testing.T) {
	for _, compared := range []bool{true, false} {
		s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
		for _, d := range []string{"asked.example.com", "taken.example.com", "connected.example.com"} {
			if _, err := s.Ask(requestDoc(d)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.Accepted("connected.example.com"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Asked(requestDoc("asking.example.com")); err != nil {
			t.Fatal(err)
		}
		copyPath := writeCopy(t, s)
		if _, err := s.Accepted("asked.example.com"); err != nil {
			t.Fatal(err)
		}
		want := []string{"asked.example.com", "taken.example.com"}
		if compared {
			if err := s.Disconnect("taken.example.com"); err != nil {
				t.Fatal(err)
			}
			want = want[:1]
		} else {
			lose(t, s, keyFile)
		}
		at := time.Now().Add(time.Hour)
		r, back := restoreOver(t, s, keyFile, copyPath, at)
		if !slices.Equal(r.Asked, want) {
			t.Fatalf("compared %v: asked again %v, want %v", compared, r.Asked, want)
		}
		owed := owedAt(t, back)
		for _, d := range want {
			if o := owed[d]; o.What != OweConnect || o.Since != at.Unix() || o.Conn.Server != "mohur."+d {
				t.Fatalf("compared %v: %s is owed %+v", compared, d, o)
			}
		}
		if o := owed["connected.example.com"]; o.What != OweAccept {
			t.Fatalf("compared %v: the connected partner is owed %+v", compared, o)
		}
		if _, ok := owed["asking.example.com"]; ok || len(owed) != len(want)+1 {
			t.Fatalf("compared %v: owed %+v", compared, owed)
		}
	}
}

// With a device or an invite alone back after a restore with nothing to
// compare, restore says too that what was removed since the copy is not
// known.
func TestOnlyADeviceBackIsBlindToo(t *testing.T) {
	for _, device := range []bool{true, false} {
		s, keyFile := setUpBefore(t)
		older := copyOn(t, s, 2)
		onDay(s, 3)
		if device {
			linkDevice(t, s, "aylin", 1, 2)
		} else {
			mustInvite(t, s, "nigar")
		}
		newer := copyOn(t, s, 4)
		lose(t, s, keyFile)
		_, s = restoreOver(t, s, keyFile, older, day(5))
		if r, _ := restoreOver(t, s, keyFile, newer, day(6)); !r.Blind || len(r.Back)+r.DevicesBack != 1 {
			t.Fatalf("a device %v: the newer copy: %+v", device, r)
		}
	}
}

// A copy made after a restore knows what that restore took out: once it is
// put back, the replaced database from before can still be.
func TestACopyKeepsTheTimesTakenOutBeforeIt(t *testing.T) {
	s, keyFile := setUpBefore(t)
	older := copyOn(t, s, 2)
	addSince(t, s)
	first, s := restoreOver(t, s, keyFile, older, day(5))
	_, s = restoreOver(t, s, keyFile, copyOn(t, s, 6), day(7))
	r, back := restoreOver(t, s, keyFile, first.Before, day(8))
	if !slices.Equal(r.Back, []string{"murad", "nigar"}) || r.DevicesBack != 2 || len(r.LeftSince) != 0 || r.DevicesRemoved != 0 {
		t.Fatalf("the restore undone: %+v", r)
	}
	wantDevices(t, back, "murad", 1)
}
