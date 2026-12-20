package store

import (
	"errors"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// A change about a device that could not be read or written fails as that. It
// is no refusal: the caller would tell the person that their code ran out, or
// that the device is not theirs (C46).
func TestAFailureIsNoRefusal(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	aylin := joinAs(t, s, "aylin", "Aylin")
	first := aylin.Devices[0].ID
	sign := func(c *proto.DeviceCert) { c.Sig = "signed" }
	second, err := s.AddDevice("aylin", first, joinOther(2), sign)
	if err != nil {
		t.Fatal(err)
	}
	link := func(asked bool) (string, Link) {
		t.Helper()
		code, l, err := s.NewLink("aylin", first)
		if err == nil && asked {
			_, err = s.AskLink(code, joinOther(3))
		}
		if err != nil {
			t.Fatal(err)
		}
		return code, l
	}
	invite, _, err := s.Invite("nigar", "Nigar")
	if err != nil {
		t.Fatal(err)
	}
	unasked, _ := link(false)
	// Each is done while something is wrong, so every one must fail, and must
	// not say it was refused or that something is missing.
	calls := func(code string, l Link) map[string]func() error {
		return map[string]func() error{
			"a code":                   func() error { _, _, err := s.NewLink("aylin", first); return err },
			"a code in a new computer": func() error { _, err := s.AskLink(code, joinOther(3)); return err },
			"approving a code":         func() error { _, err := s.ApproveLink("aylin", first, l.ID, sign); return err },
			"adding a device":          func() error { _, err := s.AddDevice("aylin", first, joinOther(4), sign); return err },
			"removing a device":        func() error { return s.RemoveDevice("aylin", second.ID, first) },
			"the admin removing one":   func() error { return s.RemoveDevice("aylin", second.ID, 0) },
			"a sign-in":                func() error { return s.DeviceSignedIn("aylin", first, "9.9.9") },
			"joining": func() error {
				_, _, err := s.Redeem(Join{Code: invite, Label: "x", IdentityKey: "i", AuthKey: "a"}, sign)
				return err
			},
			"what became of a computer": func() error { _, err := s.LinkResult(code, "auth-3"); return err },
		}
	}
	failed := func(when string, f func() error, name string) {
		t.Helper()
		if err := f(); err == nil || errors.Is(err, ErrRefused) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrMostDevices) || errors.Is(err, ErrLastDevice) {
			t.Fatalf("%s, %s: %v", name, when, err)
		}
	}

	// On a full disk nothing of a change stays.
	s.SetDiskFull(true)
	for name, f := range calls(unasked, Link{}) {
		if name != "approving a code" && name != "what became of a computer" {
			failed("on a full disk", f, name)
		}
	}
	s.SetDiskFull(false)
	code, l := link(true)
	s.SetDiskFull(true)
	failed("on a full disk", calls(code, l)["approving a code"], "approving a code")
	if _, err := s.ApproveLink("aylin", first, "another", sign); !errors.Is(err, ErrRefused) {
		t.Fatalf("what is refused on a full disk: %v", err)
	}
	s.SetDiskFull(false)
	if p, err := s.Person("aylin"); err != nil || len(p.Devices) != 2 || p.Devices[0].App != "" || len(p.Removed) != 0 {
		t.Fatalf("after changes on a full disk: %+v, %v", p, err)
	}
	if p, err := s.Person("nigar"); err != nil || p.State != Invited || len(p.Devices) != 0 {
		t.Fatalf("after joining on a full disk: %+v, %v", p, err)
	}

	// The person's record cannot be read. A code not asked with, one that is,
	// and one approved each come to the record.
	breakPeople := func(names ...string) func() {
		t.Helper()
		was := map[string][]byte{}
		err := s.db.Update(func(tx *bolt.Tx) error {
			b := tx.Bucket(bucketPeople)
			for _, n := range names {
				was[n] = append([]byte(nil), b.Get([]byte(n))...)
				if err := b.Put([]byte(n), []byte("{not json")); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return func() {
			if err := s.db.Update(func(tx *bolt.Tx) error {
				for n, v := range was {
					if err := tx.Bucket(bucketPeople).Put([]byte(n), v); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	mend := breakPeople("aylin", "nigar")
	for name, f := range calls(code, l) {
		if name != "a code in a new computer" && name != "what became of a computer" {
			failed("with a broken record", f, name)
		}
	}
	mend()
	if _, err := s.ApproveLink("aylin", first, l.ID, sign); err != nil {
		t.Fatal(err)
	}
	fresh, _ := link(false)
	mend = breakPeople("aylin")
	failed("with a broken record", calls(code, l)["what became of a computer"], "what became of a computer")
	failed("with a broken record", calls(fresh, l)["a code in a new computer"], "a code in a new computer")
	mend()

	// Someone who is not here is refused, as before.
	if err := s.DeviceSignedIn("nobody", 1, "0.2.0"); !errors.Is(err, ErrRefused) {
		t.Fatalf("a sign-in for no one: %v", err)
	}
	if err := s.RemoveDevice("nobody", 1, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removing a device of no one: %v", err)
	}
}

// A sign-in is recorded in two looks at the record, so it costs no write when
// nothing changed. Neither takes a failure for a device that is gone.
func TestASignInThatChangesNothingNeedsNoRoom(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	at := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return at })
	aylin := joinAs(t, s, "aylin", "Aylin")
	id := aylin.Devices[0].ID
	if err := s.DeviceSignedIn("aylin", id, "0.2.0"); err != nil {
		t.Fatal(err)
	}
	s.SetDiskFull(true)
	if err := s.DeviceSignedIn("aylin", id, "0.2.0"); err != nil {
		t.Fatalf("the same day, the same app, on a full disk: %v", err)
	}
	at = at.Add(24 * time.Hour)
	if err := s.DeviceSignedIn("aylin", id, "0.2.0"); err == nil || errors.Is(err, ErrRefused) {
		t.Fatalf("the next day on a full disk: %v", err)
	}
}
