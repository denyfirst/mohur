package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// A removal by another of the person's devices is recorded with which one
// and both names. One by the admin, by New device or by the device itself is
// not, and one by a device no longer theirs is refused.
func TestARemovalRecordsWhichDeviceDidIt(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	joinAs(t, s, "aylin", "Aylin")
	for n := 2; n <= 5; n++ {
		if _, err := s.AddDevice("aylin", 1, joinOther(n), func(*proto.DeviceCert) {}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RemoveDevice("aylin", 2, 3); err != nil {
		t.Fatal(err)
	}
	for _, by := range []uint32{2, 99} {
		if err := s.RemoveDevice("aylin", 4, by); !errors.Is(err, ErrRefused) {
			t.Fatalf("removed by device %d, which is not theirs: %v", by, err)
		}
	}
	if err := s.RemoveDevice("aylin", 4, 4); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveDevice("aylin", 5, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ResetDevice("aylin"); err != nil {
		t.Fatal(err)
	}
	p, _ := s.Person("aylin")
	if g := p.Gone(2); g == nil || g.By != 3 || g.Label != "laptop 2" || g.ByLabel != "laptop 3" {
		t.Fatalf("removed by another: %+v", g)
	}
	for _, id := range []uint32{1, 3, 4, 5} {
		if g := p.Gone(id); g == nil || g.By != 0 || g.Label != "" || g.ByLabel != "" {
			t.Fatalf("device %d: %+v", id, g)
		}
	}

	// The names go when the person leaves; that another did it stays.
	d, _, err := s.Remove("aylin", "admin", false)
	if err != nil {
		t.Fatal(err)
	}
	if g := d.GoneDevice(2); g == nil || g.By != 3 || g.Label != "" || g.ByLabel != "" {
		t.Fatalf("in the departure: %+v", g)
	}
	if raw := string(rawLeft(t, s, "aylin")); strings.Contains(raw, "laptop") {
		t.Fatalf("a departure names a device: %s", raw)
	}
}

// A copy put back knows a removal made since, with which device did it.
func TestARestoreKeepsWhichDeviceDidIt(t *testing.T) {
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	joinAs(t, s, "aylin", "Aylin")
	if _, err := s.AddDevice("aylin", 1, joinOther(2), func(*proto.DeviceCert) {}); err != nil {
		t.Fatal(err)
	}
	copyPath := writeCopy(t, s)
	if err := s.RemoveDevice("aylin", 1, 2); err != nil {
		t.Fatal(err)
	}
	was, _ := s.Person("aylin")
	_, back := restoreOver(t, s, keyFile, copyPath, time.Now().Add(time.Hour))
	p := mustPerson(t, back, "aylin")
	if g := p.Gone(1); g == nil || *g != *was.Gone(1) || g.By != 2 || g.ByLabel != "laptop 2" {
		t.Fatalf("after the restore: %+v, before it %+v", g, was.Gone(1))
	}
}

// rawLeft is a departure as the database keeps it.
func rawLeft(t *testing.T, s *Store, username string) []byte {
	t.Helper()
	var raw []byte
	if err := s.db.View(func(tx *bolt.Tx) error {
		raw = append(raw, tx.Bucket(bucketLeft).Get([]byte(username))...)
		return nil
	}); err != nil || len(raw) == 0 {
		t.Fatalf("no departure: %v", err)
	}
	return raw
}
