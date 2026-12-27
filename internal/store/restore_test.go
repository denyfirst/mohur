package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// restoreOver closes s, puts the copy back over its database and opens it
// again.
func restoreOver(t *testing.T, s *Store, keyFile, copyPath string, now time.Time) (Restored, *Store) {
	t.Helper()
	dir := filepath.Dir(keyFile)
	_ = s.Close()
	r, err := Restore(copyPath, dir, keyFile, now)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = back.Close() })
	return r, back
}

// setNextDevice puts a person's next device number straight into the
// database.
func setNextDevice(t *testing.T, s *Store, username string, next uint32) {
	t.Helper()
	err := s.db.Update(func(tx *bolt.Tx) error {
		p, err := get[Person](tx, bucketPeople, username)
		if err != nil {
			return err
		}
		p.NextDevice = next
		return put(tx, bucketPeople, username, p)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// What was taken away after a copy was made stays away when the copy is put
// back over the database that knows it: people who left, devices removed,
// invites withdrawn, a New device. Device numbers go on from the larger.
func TestARestoreKeepsWhoAndWhatWasRemovedSince(t *testing.T) {
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	aylin := joinAs(t, s, "aylin", "Aylin")
	if _, err := s.AddDevice("aylin", aylin.Devices[0].ID, joinOther(2), func(*proto.DeviceCert) {}); err != nil {
		t.Fatal(err)
	}
	joinAs(t, s, "rauf", "Rauf")
	joinAs(t, s, "leyla", "Leyla")
	if _, _, err := s.Invite("samir", "Samir"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, to := range []struct {
		user   string
		device uint32
	}{{"rauf", 1}, {"aylin", 2}, {"aylin", 1}} {
		e := proto.Envelope{ID: proto.B64([]byte(fmtID(to.user + "-" + string(rune('0'+to.device))))), To: to.user + "@alpha.e2e.test", ToDevice: to.device, From: "leyla@alpha.e2e.test", FromDevice: 1, Time: now.Unix()}
		if err := s.Enqueue(e, now); err != nil {
			t.Fatal(err)
		}
	}
	copyPath := writeCopy(t, s)

	// Since the copy: aylin's second device is removed, a third is added and
	// removed, and a fourth added; rauf leaves; leyla gets a New device;
	// samir's invite is withdrawn; murad joins.
	since := time.Date(2026, 12, 3, 9, 30, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return since })
	if err := s.RemoveDevice("aylin", 2, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddDevice("aylin", 1, joinOther(3), func(*proto.DeviceCert) {}); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveDevice("aylin", 3, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddDevice("aylin", 1, joinOther(5), func(*proto.DeviceCert) {}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Remove("rauf", "admin", false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ResetDevice("leyla"); err != nil {
		t.Fatal(err)
	}
	if err := s.WithdrawInvite("samir"); err != nil {
		t.Fatal(err)
	}
	murad := joinAs(t, s, "murad", "Murad")
	if _, err := s.AddDevice("murad", 1, joinOther(4), func(*proto.DeviceCert) {}); err != nil {
		t.Fatal(err)
	}

	r, back := restoreOver(t, s, keyFile, copyPath, since.Add(time.Hour))
	if !r.Kept || r.Unread != "" || !slices.Equal(r.LeftSince, []string{"rauf"}) || !slices.Equal(r.Withdrawn, []string{"samir"}) || r.DevicesRemoved != 2 {
		t.Fatalf("restored %+v", r)
	}
	a, err := back.Person("aylin")
	if err != nil || len(a.Devices) != 1 || a.Devices[0].ID != 1 || a.NextDevice != 5 {
		t.Fatalf("aylin after the restore: %+v, %v", a, err)
	}
	if g := a.Gone(2); g == nil || g.Removed != since.Unix() {
		t.Fatalf("aylin's second device after the restore: %+v", g)
	}
	if a.Gone(3) == nil {
		t.Fatalf("a device added and removed since is not told it was removed: %+v", a.Removed)
	}
	if env, _ := back.Inbox("aylin", 2, 10, MaxQueuedBytes); len(env) != 0 {
		t.Fatalf("mail for a removed device stayed: %+v", env)
	}
	if env, _ := back.Inbox("aylin", 1, 10, MaxQueuedBytes); len(env) != 1 {
		t.Fatalf("mail for aylin's kept device: %+v", env)
	}
	if _, err := back.Person("rauf"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rauf left since, yet: %v", err)
	}
	if d, err := back.Departure("rauf"); err != nil || d.GoneDevice(1) == nil {
		t.Fatalf("rauf's departure: %+v, %v", d, err)
	}
	if env, _ := back.Inbox("rauf", 1, 10, MaxQueuedBytes); len(env) != 0 {
		t.Fatalf("mail for rauf stayed: %+v", env)
	}
	if _, _, err := back.Invite("rauf", "Someone Else"); !errors.Is(err, ErrLeft) {
		t.Fatalf("rauf's user name was given again: %v", err)
	}
	l, err := back.Person("leyla")
	if err != nil || l.State != Invited || len(l.Devices) != 0 || l.Gone(1) == nil || l.NextDevice != 2 {
		t.Fatalf("leyla after the restore: %+v, %v", l, err)
	}
	if _, err := back.Person("samir"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("samir's invite was withdrawn since, yet: %v", err)
	}
	if !slices.Equal(r.Invited, []string{"leyla"}) {
		t.Fatalf("invited after the restore: %v", r.Invited)
	}
	// murad joined since: invited again, he starts past the numbers he had.
	if _, err := back.Person("murad"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("murad joined after the copy, yet: %v", err)
	}
	_, p, err := back.Invite("murad", "Murad")
	if err != nil || p.NextDevice != murad.NextDevice+1 {
		t.Fatalf("murad invited again: %+v, %v", p, err)
	}
	// An unchanged admin signs in as before.
	if _, err := back.SignIn(context.Background(), "admin", "a long enough admin password", "000000"); !errors.Is(err, ErrRefused) {
		t.Fatalf("an unchanged admin after the restore: %v", err)
	}
}

// What only a damaged or edited database shows is still handled the safe way:
// a person it lost without a departure leaves, a device whose key it does not
// know is removed, removed devices stay within the bound, the first numbers
// it kept stay, and an admin it asked to reset still resets.
func TestARestoreHandlesWhatOnlyAnEditedDatabaseShows(t *testing.T) {
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	joinAs(t, s, "rauf", "Rauf")
	joinAs(t, s, "aylin", "Aylin")
	joinAs(t, s, "nigar", "Nigar")
	copyPath := writeCopy(t, s)
	err := s.db.Update(func(tx *bolt.Tx) error {
		if err := tx.Bucket(bucketPeople).Delete([]byte("rauf")); err != nil {
			return err
		}
		a, _ := get[Person](tx, bucketPeople, "aylin")
		a.Devices[0].Cert.AuthKey = "another key"
		if err := put(tx, bucketPeople, "aylin", a); err != nil {
			return err
		}
		n, _ := get[Person](tx, bucketPeople, "nigar")
		n.Devices = nil
		for i := range MaxRemoved {
			n.Removed = append(n.Removed, GoneDevice{ID: uint32(i + 2), AuthKey: "k", Removed: int64(i + 1)}) // #nosec G115 -- small
		}
		if err := put(tx, bucketPeople, "nigar", n); err != nil {
			return err
		}
		if err := putDeviceFloors(tx, 20, map[string]uint32{"kamal": 50}); err != nil {
			return err
		}
		admin, _ := get[Admin](tx, bucketAdmins, "admin")
		admin.MustReset = true
		return put(tx, bucketAdmins, "admin", admin)
	})
	if err != nil {
		t.Fatal(err)
	}
	r, back := restoreOver(t, s, keyFile, copyPath, time.Now())
	if !slices.Equal(r.LeftSince, []string{"rauf"}) || !r.AdminReset {
		t.Fatalf("restored %+v", r)
	}
	if d, err := back.Departure("rauf"); err != nil || d.GoneDevice(1) == nil {
		t.Fatalf("rauf's departure: %+v, %v", d, err)
	}
	if _, err := back.Person("rauf"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rauf: %v", err)
	}
	if a := mustPerson(t, back, "aylin"); len(a.Devices) != 0 || a.Gone(1) == nil || a.State != Invited {
		t.Fatalf("aylin, whose device's key the replaced database does not know: %+v", a)
	}
	if n := mustPerson(t, back, "nigar"); len(n.Removed) != MaxRemoved || n.Gone(1) == nil || n.Gone(2) != nil {
		t.Fatalf("nigar keeps %d removed devices, the newest %v, the oldest %v", len(n.Removed), n.Gone(1) != nil, n.Gone(2) != nil)
	}
	for user, want := range map[string]uint32{"someone": 20, "kamal": 50} {
		if _, p, err := back.Invite(user, "Someone"); err != nil || p.NextDevice != want {
			t.Fatalf("%s invited after the restore: %+v, %v", user, p, err)
		}
	}
}

// No partner is more trusted after a restore than either database shows it.
func TestARestoreTrustsNoPartnerMoreThanEitherDatabase(t *testing.T) {
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	joinAs(t, s, "aylin", "Aylin")
	joinAs(t, s, "murad", "Murad")
	for _, d := range []string{"beta.e2e.test", "gamma.e2e.test", "delta.e2e.test", "omega.e2e.test", "sigma.e2e.test"} {
		connectedWith(t, s, d, Connected, "aylin", "murad")
	}
	copyPath := writeCopy(t, s)

	// beta is disconnected; gamma's key changes and is not yet accepted;
	// delta's new key is accepted; omega is disconnected and asked again;
	// sigma no longer has murad chosen; zeta connects.
	if err := s.Disconnect("beta.e2e.test"); err != nil {
		t.Fatal(err)
	}
	if err := s.KeyMismatch(proto.OrgDoc{Domain: "gamma.e2e.test", Name: "gamma", Server: "mohur.gamma.e2e.test", Key: "new-gamma"}); err != nil {
		t.Fatal(err)
	}
	if err := s.KeyMismatch(proto.OrgDoc{Domain: "delta.e2e.test", Name: "delta", Server: "mohur.delta.e2e.test", Key: "new-delta"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TrustNewKey("delta.e2e.test", "new-delta"); err != nil {
		t.Fatal(err)
	}
	if err := s.Disconnect("omega.e2e.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(proto.OrgDoc{Domain: "omega.e2e.test", Name: "omega", Server: "mohur.omega.e2e.test", Key: "k"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SetAccess("sigma.e2e.test", mustConnection(t, s, "sigma.e2e.test").People, []string{"aylin"}); err != nil {
		t.Fatal(err)
	}
	connectedWith(t, s, "zeta.e2e.test", Connected, "aylin")

	r, back := restoreOver(t, s, keyFile, copyPath, time.Now())
	if !slices.Equal(r.Disconnected, []string{"beta.e2e.test", "omega.e2e.test"}) && !slices.Equal(r.Disconnected, []string{"omega.e2e.test", "beta.e2e.test"}) {
		t.Fatalf("disconnected: %v", r.Disconnected)
	}
	if _, err := back.Connection("beta.e2e.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("beta was disconnected since, yet: %v", err)
	}
	if c, _ := back.Connection("gamma.e2e.test"); c.State != KeyChanged || c.NewKey != "new-gamma" || c.Key != "k" {
		t.Fatalf("gamma: %+v", c)
	}
	if c, _ := back.Connection("delta.e2e.test"); c.State != KeyChanged || c.NewKey != "new-delta" || c.Key != "k" {
		t.Fatalf("delta: %+v", c)
	}
	if c, _ := back.Connection("omega.e2e.test"); c.State != Outgoing || len(c.People) != 0 {
		t.Fatalf("omega: %+v", c)
	}
	if c, _ := back.Connection("sigma.e2e.test"); c.State != Connected || !slices.Equal(c.People, []string{"aylin"}) {
		t.Fatalf("sigma: %+v", c)
	}
	if _, err := back.Connection("zeta.e2e.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("zeta connected after the copy, yet: %v", err)
	}
	if len(r.Paused) != 2 {
		t.Fatalf("paused: %v", r.Paused)
	}
}

// Admin credentials changed since the copy, or spent, never work again after
// it: the admin resets, with a code made after the restore.
func TestARestoreAsksTheAdminToResetWhenCredentialsChangedSince(t *testing.T) {
	const oldPassword, newPassword = "the password in the copy", "the password set since"
	s, keyFile, recovery := setUpAdmin(t, oldPassword)
	copyPath := writeCopy(t, s)
	at := time.Now().Truncate(time.Minute)
	spent, err := ResetCode(keyFile, at)
	if err != nil {
		t.Fatal(err)
	}
	seed := NewSeed()
	s.SetClock(func() time.Time { return at })
	if _, err := s.ResetAdmin(Reset{Code: spent, Username: "admin", Password: newPassword, Seed: seed, TOTP: TOTP(seed, at)}); err != nil {
		t.Fatal(err)
	}

	// Put back in the same minute the code was made: only its being spent
	// keeps it from working.
	r, back := restoreOver(t, s, keyFile, copyPath, at.Add(30*time.Second))
	if !r.Kept || !r.AdminReset {
		t.Fatalf("restored %+v", r)
	}
	later := at.Add(time.Minute)
	back.SetClock(func() time.Time { return later })
	for _, try := range [][2]string{{oldPassword, recovery[0]}, {newPassword, TOTP(seed, later)}} {
		if _, err := back.SignIn(context.Background(), "admin", try[0], try[1]); !errors.Is(err, ErrMustReset) {
			t.Fatalf("a sign-in after the restore: %v", err)
		}
	}
	if _, err := back.SignIn(context.Background(), "nobody", "x", "y"); !errors.Is(err, ErrMustReset) {
		t.Fatalf("any name after the restore: %v", err)
	}
	// The code spent since, and one made in an earlier minute, stay refused.
	before, err := ResetCode(keyFile, at.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	seed2 := NewSeed()
	for _, code := range []string{spent, before} {
		if back.CheckResetCode(code) {
			t.Fatalf("a reset code from before the restore works: %s", code)
		}
		if _, err := back.ResetAdmin(Reset{Code: code, Username: "admin", Password: newPassword, Seed: seed2, TOTP: TOTP(seed2, later)}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("a reset with a code from before the restore: %v", err)
		}
	}
	code, err := ResetCode(keyFile, later)
	if err != nil {
		t.Fatal(err)
	}
	if !back.CheckResetCode(code) {
		t.Fatal("a reset code made after the restore does not work")
	}
	if _, err := back.ResetAdmin(Reset{Code: code, Username: "admin", Password: newPassword, Seed: seed2, TOTP: TOTP(seed2, later)}); err != nil {
		t.Fatal(err)
	}
	if _, err := back.SignIn(context.Background(), "admin", newPassword, TOTP(seed2, later.Add(30*time.Second))); err != nil {
		t.Fatalf("after the reset: %v", err)
	}
}

// Recovery codes spent since the copy stay spent, and nothing else changes.
func TestARestoreKeepsRecoveryCodesSpentSince(t *testing.T) {
	const password = "a long enough admin password"
	s, keyFile, recovery := setUpAdmin(t, password)
	copyPath := writeCopy(t, s)
	if _, err := s.SignIn(context.Background(), "admin", password, recovery[0]); err != nil {
		t.Fatal(err)
	}
	r, back := restoreOver(t, s, keyFile, copyPath, time.Now())
	if r.AdminReset {
		t.Fatalf("restored %+v", r)
	}
	if _, err := back.SignIn(context.Background(), "admin", password, recovery[0]); !errors.Is(err, ErrRefused) {
		t.Fatalf("a recovery code spent since works again: %v", err)
	}
	if _, err := back.SignIn(context.Background(), "admin", password, recovery[1]); err != nil {
		t.Fatalf("an unspent recovery code: %v", err)
	}
}

// With nothing to tell what happened since, every device number moves on by
// RestoreGap, for everyone in the copy and anyone new, never past the last
// number; the admin resets.
func TestARestoreWithNothingToCompareMovesNumbersOn(t *testing.T) {
	// another makes a database of its own in a new folder, with keyFile, and
	// puts it in place of live.
	another := func(t *testing.T, live, keyFile, domain string) {
		t.Helper()
		dir := t.TempDir()
		o, err := Open(dir, keyFile)
		if err != nil {
			t.Fatal(err)
		}
		if domain != "" {
			code, err := o.NewSetupCode()
			if err != nil {
				t.Fatal(err)
			}
			seed := NewSeed()
			if _, err := o.FinishSetup(Setup{Code: code, OrgName: "Other", Domain: domain, Server: "mohur." + domain,
				Username: "admin", Password: "a long enough admin password", Seed: seed, TOTP: TOTP(seed, time.Now().Add(-30*time.Second))}); err != nil {
				t.Fatal(err)
			}
		}
		if err := o.Close(); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dir, "mohur.db"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(live, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, why string
		replace   func(t *testing.T, live, keyFile string)
	}{
		{"none", "there was none", func(t *testing.T, live, _ string) {
			if err := os.Remove(live); err != nil {
				t.Fatal(err)
			}
		}},
		{"damaged", "it is damaged", func(t *testing.T, live, _ string) {
			if err := os.WriteFile(live, []byte("damaged beyond opening"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"new", "it holds no organization yet", func(t *testing.T, live, keyFile string) { another(t, live, keyFile, "") }},
		{"other organization", "it is another organization's, other.e2e.test", func(t *testing.T, live, keyFile string) {
			another(t, live, keyFile, "other.e2e.test")
		}},
		{"other key", "it opens only with another instance key", func(t *testing.T, live, _ string) {
			another(t, live, filepath.Join(t.TempDir(), "other.key"), "alpha.e2e.test")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
			joinAs(t, s, "aylin", "Aylin")
			joinAs(t, s, "elvin", "Elvin")
			setNextDevice(t, s, "elvin", 120)
			if _, _, err := s.Invite("samir", "Samir"); err != nil {
				t.Fatal(err)
			}
			if err := s.db.Update(func(tx *bolt.Tx) error { return putDeviceFloors(tx, 0, map[string]uint32{"rasim": 5}) }); err != nil {
				t.Fatal(err)
			}
			connectedWith(t, s, "beta.e2e.test", Connected, "aylin")
			copyPath := writeCopy(t, s)
			_ = s.Close()
			c.replace(t, filepath.Join(filepath.Dir(keyFile), "mohur.db"), keyFile)

			r, back := restoreOver(t, s, keyFile, copyPath, time.Now())
			if r.Kept || r.Unread != c.why || r.People != 3 || r.Devices != 2 || !slices.Equal(r.Partners, []string{"beta.e2e.test"}) || !r.AdminReset {
				t.Fatalf("restored %+v", r)
			}
			for user, want := range map[string]uint32{"aylin": 2 + RestoreGap, "elvin": proto.MaxDeviceID + 1, "samir": 1 + RestoreGap} {
				if p, _ := back.Person(user); p.NextDevice != want {
					t.Fatalf("%s's next device: %d, want %d", user, p.NextDevice, want)
				}
			}
			for user, want := range map[string]uint32{"murad": 1 + RestoreGap, "rasim": 5 + RestoreGap} {
				if _, p, err := back.Invite(user, "Someone"); err != nil || p.NextDevice != want {
					t.Fatalf("%s, new: %+v, %v", user, p, err)
				}
			}
			if _, err := back.SignIn(context.Background(), "admin", "a long enough admin password", "000000"); !errors.Is(err, ErrMustReset) {
				t.Fatalf("the admin after the restore: %v", err)
			}
			// elvin has no number left: no device joins for him.
			if _, err := back.AddDevice("elvin", 1, joinOther(2), func(*proto.DeviceCert) {}); !errors.Is(err, ErrNoNumbers) {
				t.Fatalf("a device past the last number: %v", err)
			}
		})
	}
}

// Restores without anything to compare move the first number of new people
// on, but never so far that a new person has fewer than RestoreGap numbers.
func TestTheFirstDeviceNumberStopsShortOfTheLast(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	for range 6 {
		if err := s.db.Update(func(tx *bolt.Tx) error { return moveNumbersOn(tx, &Restored{}) }); err != nil {
			t.Fatal(err)
		}
	}
	_, p, err := s.Invite("murad", "Murad")
	if err != nil || p.NextDevice != maxFloor || proto.MaxDeviceID-p.NextDevice+1 != RestoreGap {
		t.Fatalf("someone new after many restores: %+v, %v", p, err)
	}
}

// Every invite in a copy stops: one spent since, by someone not in the copy,
// would make a device for them again.
func TestARestoreStopsEveryInvite(t *testing.T) {
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	spentSince, _, err := s.Invite("aylin", "Aylin")
	if err != nil {
		t.Fatal(err)
	}
	unspent, _, err := s.Invite("samir", "Samir")
	if err != nil {
		t.Fatal(err)
	}
	copyPath := writeCopy(t, s)
	if _, _, err := s.Redeem(Join{Code: spentSince, Label: "laptop", IdentityKey: "i", AuthKey: "a"}, func(*proto.DeviceCert) {}); err != nil {
		t.Fatal(err)
	}
	r, back := restoreOver(t, s, keyFile, copyPath, time.Now())
	if !slices.Equal(r.Invited, []string{"aylin", "samir"}) {
		t.Fatalf("invited: %v", r.Invited)
	}
	for _, code := range []string{spentSince, unspent} {
		if _, _, err := back.Redeem(Join{Code: code, Label: "thief", IdentityKey: "x", AuthKey: "y"}, func(*proto.DeviceCert) {}); !errors.Is(err, ErrRefused) {
			t.Fatalf("an invite from the copy works: %v", err)
		}
	}
	if p, _ := back.Person("samir"); p.InviteExpires != 0 {
		t.Fatalf("samir still shows an invite: %+v", p)
	}
	// aylin joined since: her new invite starts past the number she had.
	code, p, _, err := back.RenewInvite("aylin", "Aylin", mustPerson(t, back, "aylin").Created, nil, nil)
	if err != nil || code == "" || p.NextDevice != 2 {
		t.Fatalf("aylin's new invite: %+v, %v", p, err)
	}
}

func mustPerson(t *testing.T, s *Store, username string) Person {
	t.Helper()
	p, err := s.Person(username)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// The data directory belongs to the server's account and restore runs as
// root: a link where the database, the files' folder or the copies' folder
// should be is refused, even one that stays in the folder, and nothing it
// points to is touched.
func TestRestoreRefusesALinkInTheDataDirectory(t *testing.T) {
	for _, c := range []struct{ name, link string }{{"blobs", "blobs"}, {"blobs within", "blobs"}, {"database", "mohur.db"}, {"copies", "backups"}} {
		t.Run(c.name, func(t *testing.T) {
			s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
			dir := filepath.Dir(keyFile)
			copyPath := writeCopy(t, s)
			_ = s.Close()
			elsewhere := t.TempDir()
			if c.name == "blobs within" {
				elsewhere = filepath.Join(dir, "backups")
				if err := os.MkdirAll(elsewhere, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			victim := filepath.Join(elsewhere, "precious")
			if err := os.WriteFile(victim, []byte("not the server's"), 0o600); err != nil {
				t.Fatal(err)
			}
			target := elsewhere
			if c.link == "mohur.db" {
				target = victim
			}
			if err := os.RemoveAll(filepath.Join(dir, c.link)); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(dir, c.link)); err != nil {
				t.Skipf("links cannot be made here: %v", err)
			}
			if _, err := Restore(copyPath, dir, keyFile, time.Now()); err == nil || !strings.Contains(err.Error(), c.link+" in "+dir+" is a link") {
				t.Fatalf("a restore over a link: %v", err)
			}
			if b, err := os.ReadFile(victim); err != nil || string(b) != "not the server's" {
				t.Fatalf("what the link points to changed: %q, %v", b, err)
			}
			if info, err := os.Lstat(filepath.Join(dir, c.link)); err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("the link was replaced: %v", err)
			}
			assertNoTemporaryFiles(t, dir)
		})
	}
}

// Device numbers stop at the last one the apps' Signal library takes: no
// invite, renewal, New device or link code gives a number past it.
func TestNoDeviceGetsANumberPastTheLast(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	joinAs(t, s, "aylin", "Aylin")
	setNextDevice(t, s, "aylin", proto.MaxDeviceID)
	d, err := s.AddDevice("aylin", 1, joinOther(2), func(*proto.DeviceCert) {})
	if err != nil || d.ID != proto.MaxDeviceID {
		t.Fatalf("the last number: %+v, %v", d, err)
	}
	if err := s.RemoveDevice("aylin", proto.MaxDeviceID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddDevice("aylin", 1, joinOther(3), func(*proto.DeviceCert) {}); !errors.Is(err, ErrNoNumbers) {
		t.Fatalf("a device past the last number: %v", err)
	}
	if _, _, err := s.ResetDevice("aylin"); !errors.Is(err, ErrNoNumbers) {
		t.Fatalf("New device with no number left: %v", err)
	}
	if p, _ := s.Person("aylin"); p.State != Active || len(p.Devices) != 1 {
		t.Fatalf("a refused New device changed aylin: %+v", p)
	}

	code, invited, err := s.Invite("samir", "Samir")
	if err != nil {
		t.Fatal(err)
	}
	setNextDevice(t, s, "samir", proto.MaxDeviceID+1)
	if _, _, err := s.Redeem(Join{Code: code, Label: "laptop", IdentityKey: "i", AuthKey: "a"}, func(*proto.DeviceCert) {}); !errors.Is(err, ErrNoNumbers) {
		t.Fatalf("joining with no number left: %v", err)
	}
	if _, _, _, err := s.RenewInvite("samir", "Samir", invited.Created, nil, nil); !errors.Is(err, ErrNoNumbers) {
		t.Fatalf("a renewal with no number left: %v", err)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error {
		return putDeviceFloors(tx, 1, map[string]uint32{"nigar": proto.MaxDeviceID + 1})
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Invite("nigar", "Nigar"); !errors.Is(err, ErrNoNumbers) {
		t.Fatalf("a new person with no number left: %v", err)
	}
	cert := proto.DeviceCert{Address: "aylin@alpha.e2e.test", Name: "Aylin", Device: proto.MaxDeviceID + 1, IdentityKey: "i", AuthKey: "a", Issued: 1}
	if cert.Check(nil, "alpha.e2e.test") == nil {
		t.Fatal("a certificate past the last number checks out")
	}
}
