package store

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
)

// joinAs invites user under name and joins a device whose certificate
// carries the name and an auth key.
func joinAs(t *testing.T, s *Store, user, name string) Person {
	t.Helper()
	code, _, err := s.Invite(user, name)
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := s.Redeem(Join{Code: code, Label: "laptop", AuthKey: "auth-of-" + user}, func(*proto.DeviceCert) {})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// connectedWith makes a partner in the given state that allows people.
func connectedWith(t *testing.T, s *Store, domain, state string, people ...string) {
	t.Helper()
	if _, err := s.Asked(proto.OrgDoc{Domain: domain, Name: domain, Server: "mohur." + domain, Key: "k"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SetAccess(domain, nil, people); err != nil {
		t.Fatal(err)
	}
	if _, err := s.change(domain, func(c *Connection) error { c.State = state; return nil }); err != nil {
		t.Fatal(err)
	}
}

// Someone who had a device leaves a record: when, who removed them, the name
// others knew, the partners who could write with them then, and their last
// device. Their user name is never given to anyone else. Someone only
// invited leaves nothing, and their user name is free again.
func TestRemovingSomeoneWhoJoinedKeepsTheirDepartureForGood(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	at := time.Date(2026, 12, 3, 9, 30, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return at })
	aylin := joinAs(t, s, "aylin", "Aylin Məmmədova")
	joinAs(t, s, "murad", "Murad")
	if _, _, err := s.Invite("nigar", "Nigar"); err != nil {
		t.Fatal(err)
	}
	connectedWith(t, s, "beta.e2e.test", Connected, "aylin", "murad")
	connectedWith(t, s, "gamma.e2e.test", KeyChanged, "aylin")
	connectedWith(t, s, "delta.e2e.test", Outgoing, "aylin")
	connectedWith(t, s, "omega.e2e.test", Connected, "murad")

	d, left, err := s.Remove("aylin", "admin", false)
	if err != nil || !left {
		t.Fatalf("removed: %v, left %v", err, left)
	}
	want := Departure{Username: "aylin", Name: "Aylin Məmmədova", Left: at.Unix(), By: "admin",
		Partners: []string{"beta.e2e.test", "gamma.e2e.test"}, Devices: []GoneDevice{{ID: aylin.Devices[0].ID, AuthKey: "auth-of-aylin"}}}
	if d.Username != want.Username || d.Name != want.Name || d.Left != want.Left || d.By != want.By || !slices.Equal(d.Partners, want.Partners) ||
		!slices.Equal(d.Devices, want.Devices) {
		t.Fatalf("departure %+v, want %+v", d, want)
	}
	if stored, err := s.Departure("aylin"); err != nil || stored.Name != want.Name || !slices.Equal(stored.Partners, want.Partners) {
		t.Fatalf("stored %+v, %v", stored, err)
	}
	if _, err := s.Person("aylin"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("still a person: %v", err)
	}
	for _, domain := range []string{"beta.e2e.test", "gamma.e2e.test", "delta.e2e.test"} {
		if c, _ := s.Connection(domain); c.Allows("aylin") {
			t.Fatalf("%s still allows aylin", domain)
		}
	}
	if _, _, err := s.Invite("aylin", "Another Aylin"); !errors.Is(err, ErrLeft) {
		t.Fatalf("the user name was given again: %v", err)
	}
	if _, _, err := s.Remove("aylin", "admin", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed twice: %v", err)
	}

	// Only invited: no record, and the name is free.
	if _, left, err := s.Remove("nigar", "admin", false); err != nil || left {
		t.Fatalf("an invite withdrawn: left %v, %v", left, err)
	}
	if _, err := s.Departure("nigar"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an invite left a record: %v", err)
	}
	if _, _, err := s.Invite("nigar", "Nigar"); err != nil {
		t.Fatalf("the name of someone only invited is not free: %v", err)
	}

	// A device reset leaves the person invited again; they are still known,
	// and so is the device the reset took, which stays told it was removed.
	if _, _, err := s.ResetDevice("murad"); err != nil {
		t.Fatal(err)
	}
	s.SetClock(func() time.Time { return at.Add(time.Hour) })
	d, left, err = s.Remove("murad", "rash", false)
	if err != nil || !left || d.Name != "Murad" || len(d.Devices) != 1 || d.Devices[0].ID != 1 || d.Devices[0].Removed != at.Unix() || d.By != "rash" ||
		!slices.Equal(d.Partners, []string{"beta.e2e.test", "omega.e2e.test"}) {
		t.Fatalf("after a reset: %+v, left %v, %v", d, left, err)
	}
	all, err := s.Departures()
	if err != nil || len(all) != 2 || all[0].Username != "murad" || all[1].Username != "aylin" {
		t.Fatalf("departures %+v, %v", all, err)
	}
	if _, _, err := s.Remove("nobody", "admin", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed no one: %v", err)
	}
}

// Files waiting for the person go with them; files they sent before are
// still delivered.
func TestRemovingSomeoneDropsOnlyTheFilesWaitingForThem(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	joinAs(t, s, "aylin", "Aylin")
	joinAs(t, s, "murad", "Murad")
	files := map[string][2]string{
		blobID("to-aylin"):     {"kamran@beta.e2e.test", "aylin@alpha.e2e.test"},
		blobID("to-aylin-2"):   {"murad@alpha.e2e.test", "aylin@alpha.e2e.test"},
		blobID("from-aylin"):   {"aylin@alpha.e2e.test", "murad@alpha.e2e.test"},
		blobID("aylin-beta"):   {"kamran@beta.e2e.test", "aylin@beta.e2e.test"},
		blobID("to-murad-too"): {"kamran@beta.e2e.test", "murad@alpha.e2e.test"},
	}
	for id, ft := range files {
		if _, err := s.PutBlob(id, ft[0], ft[1], -1, strings.NewReader("sealed bytes")); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.Remove("aylin", "admin", false); err != nil {
		t.Fatal(err)
	}
	for id, ft := range files {
		_, err := s.Blob(id)
		_, ferr := os.Stat(filepath.Join(s.dir, "blobs", id))
		gone := ft[1] == "aylin@alpha.e2e.test"
		if gone != errors.Is(err, ErrNotFound) || gone != errors.Is(ferr, os.ErrNotExist) {
			t.Fatalf("file %s → %s: record %v, file %v", ft[0], ft[1], err, ferr)
		}
	}
}
