package store

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// The link of an approved device stays until that device signs in, or is
// removed: not when another of the person's does, the one that approved it
// goes, or someone else's device of the same number signs in (C19).
func TestAnApprovedLinkWaitsForItsDevice(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	at := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return at })
	first := joinAs(t, s, "aylin", "Aylin").Devices[0].ID
	murads := joinAs(t, s, "murad", "Murad").Devices[0].ID
	sign := func(c *proto.DeviceCert) { c.Sig = "signed" }
	approver, err := s.AddDevice("aylin", first, joinOther(8), sign)
	if err != nil {
		t.Fatal(err)
	}
	add := func(by uint32, n int) (string, Device) {
		t.Helper()
		code, l, err := s.NewLink("aylin", by)
		if err == nil {
			_, err = s.AskLink(code, joinOther(n))
		}
		if err != nil {
			t.Fatal(err)
		}
		d, err := s.ApproveLink("aylin", by, l.ID, sign)
		if err != nil {
			t.Fatal(err)
		}
		return code, d
	}
	signIn := func(user string, device uint32) {
		t.Helper()
		if err := s.DeviceSignedIn(user, device, "0.2.0"); err != nil {
			t.Fatalf("%s's device %d: %v", user, device, err)
		}
	}
	code, d := add(approver.ID, 3)
	added := func(when string) {
		t.Helper()
		if cert, err := s.LinkResult(code, "auth-3"); err != nil || cert.Device != d.ID || cert.Sig != "signed" {
			t.Fatalf("%s: %+v, %v", when, cert, err)
		}
	}
	for {
		x, err := s.AddDevice("murad", murads, joinOther(5+int(murads)), sign)
		if err != nil {
			t.Fatal(err)
		}
		if murads = x.ID; murads == d.ID {
			break
		}
	}

	s.SetClock(func() time.Time { return at.Add(24 * time.Hour) })
	signIn("murad", d.ID)
	added("after Murad's device of the same number signed in")
	signIn("aylin", first)
	signIn("aylin", approver.ID)
	added("after her other devices signed in")
	if err := s.RemoveDevice("aylin", approver.ID, first); err != nil {
		t.Fatal(err)
	}
	added("after the device that approved it went")

	other, o := add(first, 4)
	signIn("aylin", d.ID)
	if _, err := s.LinkResult(code, "auth-3"); !errors.Is(err, ErrRefused) {
		t.Fatalf("after it signed in: %v", err)
	}
	// A sign-in that could not be recorded leaves the link too.
	s.SetDiskFull(true)
	if err := s.DeviceSignedIn("aylin", o.ID, "0.2.0"); err == nil {
		t.Fatal("a sign-in was recorded on a full disk")
	}
	s.SetDiskFull(false)
	if cert, err := s.LinkResult(other, "auth-4"); err != nil || cert.Device != o.ID || len(rawLinks(t, s)) != 1 {
		t.Fatalf("another computer's link: %+v, %v, %d links", cert, err, len(rawLinks(t, s)))
	}
	if err := s.RemoveDevice("aylin", o.ID, 0); err != nil {
		t.Fatal(err)
	}
	if n := len(rawLinks(t, s)); n != 0 {
		t.Fatalf("%d links outlived their devices", n)
	}

	// Mohur 0.2.0 kept the link of a device removed in its first minutes. It
	// adds nothing, also after the upgrade.
	kept := joinOther(4)
	err = s.db.Update(func(tx *bolt.Tx) error {
		return put(tx, bucketLinks, inviteKey(other), Link{Username: "aylin", By: first, ID: "kept", Expires: at.Unix(), Asked: &kept, Device: o.ID})
	})
	if err != nil {
		t.Fatal(err)
	}
	if cert, err := s.LinkResult(other, "auth-4"); !errors.Is(err, ErrRefused) {
		t.Fatalf("what became of a removed device: %+v, %v", cert, err)
	}
	if _, err := s.AskLink(other, joinOther(4)); !errors.Is(err, ErrRefused) {
		t.Fatalf("a removed device asked again: %v", err)
	}
}

// The same device may send its keys again after an answer was lost, before
// and after the approval: it changes nothing. Other keys, also half other,
// never count for a spent code (C161).
func TestAskingAgainWithTheSameKeys(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	now := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return now })
	first := joinAs(t, s, "aylin", "Aylin").Devices[0].ID
	var code string
	var l Link
	show := func() {
		t.Helper()
		var err error
		if code, l, err = s.NewLink("aylin", first); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(when string, want error, j Join) {
		t.Helper()
		got, err := s.AskLink(code, j)
		if !errors.Is(err, want) || err == nil && (got.Username != "aylin" || got.ID != l.ID) {
			t.Fatalf("%s: %+v, %v", when, got, err)
		}
	}
	renamed, halfIdentity, halfAuth := joinOther(2), joinOther(2), joinOther(2)
	renamed.Label, halfIdentity.IdentityKey, halfAuth.AuthKey = "another name", "identity-9", "auth-9"
	again := func(when string) {
		t.Helper()
		before := rawLinks(t, s)
		ask("other keys "+when, ErrRefused, joinOther(3))
		ask("another identity key "+when, ErrRefused, halfIdentity)
		ask("another sign-in key "+when, ErrRefused, halfAuth)
		ask("no keys "+when, ErrRefused, Join{})
		ask("the same "+when, nil, joinOther(2))
		ask("the same under another name "+when, nil, renamed)
		after := rawLinks(t, s)
		if len(after) != len(before) {
			t.Fatalf("asking again %s left %d links of %d", when, len(after), len(before))
		}
		for k, v := range after {
			if !bytes.Equal(before[k], v) {
				t.Fatalf("asking again %s changed what is kept", when)
			}
		}
	}

	show()
	ask("the first time", nil, joinOther(2))
	again("before the approval")
	now = now.Add(LinkLifetime)
	ask("after its time", ErrRefused, joinOther(2))
	show()
	ask("with a new code", nil, joinOther(2))
	if err := s.CancelLink("aylin", first); err != nil {
		t.Fatal(err)
	}
	ask("once cancelled", ErrRefused, joinOther(2))

	show()
	ask("with a third code", nil, joinOther(2))
	d, err := s.ApproveLink("aylin", first, l.ID, func(*proto.DeviceCert) {})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(48 * time.Hour)
	again("after the approval")
	if p, _ := s.Person("aylin"); len(p.Devices) != 2 {
		t.Fatalf("aylin has %d devices", len(p.Devices))
	}
	if err := s.RemoveDevice("aylin", d.ID, first); err != nil {
		t.Fatal(err)
	}
	ask("once removed", ErrRefused, joinOther(2))
}
