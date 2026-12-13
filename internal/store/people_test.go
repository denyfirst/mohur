package store

import (
	"errors"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
)

// An app's version is kept with the device that gave it, and only for the
// person's current device.
func TestDeviceAppVersionBelongsToTheCurrentDevice(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	code, _, err := s.Invite("aylin", "Aylin")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Invite("murad", "Murad"); err != nil {
		t.Fatal(err)
	}
	p, _, err := s.Redeem(Join{Code: code, Label: "laptop"}, func(*proto.DeviceCert) {})
	if err != nil || p.Devices[0].App != "" {
		t.Fatalf("joined with %+v, %v", p.Devices, err)
	}
	if err := s.DeviceSignedIn("aylin", p.Devices[0].ID, "0.1.0"); err != nil {
		t.Fatal(err)
	}
	app := func(user string) string {
		t.Helper()
		p, err := s.Person(user)
		if err != nil || len(p.Devices) == 0 {
			return ""
		}
		return p.Devices[0].App
	}
	if app("aylin") != "0.1.0" {
		t.Fatalf("stored %q", app("aylin"))
	}
	if err := s.DeviceSignedIn("aylin", p.Devices[0].ID, "0.2.0"); err != nil || app("aylin") != "0.2.0" {
		t.Fatalf("update: %v, stored %q", err, app("aylin"))
	}
	for _, c := range []struct {
		user   string
		device uint32
	}{{"aylin", p.Devices[0].ID + 1}, {"murad", 0}, {"murad", 1}, {"nobody", 1}} {
		if err := s.DeviceSignedIn(c.user, c.device, "9.9.9"); !errors.Is(err, ErrRefused) {
			t.Fatalf("%s device %d: %v", c.user, c.device, err)
		}
	}
	if app("aylin") != "0.2.0" {
		t.Fatalf("another device changed it: %q", app("aylin"))
	}
	if _, _, err := s.ResetDevice("aylin"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeviceSignedIn("aylin", p.Devices[0].ID, "9.9.9"); !errors.Is(err, ErrRefused) {
		t.Fatalf("a reset device recorded a version: %v", err)
	}
}

// A sign-in keeps the day, in UTC, and not the time; a device writes at most
// once a day, unless its app version changes.
func TestDeviceSignedInKeepsOnlyTheDayAndWritesOnceADay(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	code, _, err := s.Invite("aylin", "Aylin")
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := s.Redeem(Join{Code: code, Label: "laptop"}, func(*proto.DeviceCert) {})
	if err != nil {
		t.Fatal(err)
	}
	id := p.Devices[0].ID
	at := time.Date(2026, 12, 10, 21, 30, 5, 0, time.UTC)
	s.SetClock(func() time.Time { return at })
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC).Unix()
	seen := func() (int64, string) {
		t.Helper()
		p, err := s.Person("aylin")
		if err != nil {
			t.Fatal(err)
		}
		return p.Devices[0].Seen, p.Devices[0].App
	}
	if err := s.DeviceSignedIn("aylin", id, "0.1.6"); err != nil {
		t.Fatal(err)
	}
	if d, app := seen(); d != day || app != "0.1.6" {
		t.Fatalf("kept %d %q, want the day's start %d", d, app, day)
	}
	// Later the same day, with the same app: nothing is written.
	at = time.Date(2026, 12, 10, 23, 59, 59, 0, time.UTC)
	written := func() int64 { st := s.db.Stats(); return st.TxStats.GetWrite() }
	writes := written()
	if err := s.DeviceSignedIn("aylin", id, "0.1.6"); err != nil {
		t.Fatal(err)
	}
	if got := written(); got != writes {
		t.Fatalf("a second sign-in the same day wrote %d pages", got-writes)
	}
	// A new version the same day is kept, the day stays.
	if err := s.DeviceSignedIn("aylin", id, "0.1.7"); err != nil {
		t.Fatal(err)
	}
	if d, app := seen(); d != day || app != "0.1.7" {
		t.Fatalf("after an update: %d %q", d, app)
	}
	// The next day moves it, to that day's start.
	at = time.Date(2026, 12, 11, 0, 0, 1, 0, time.UTC)
	if err := s.DeviceSignedIn("aylin", id, "0.1.7"); err != nil {
		t.Fatal(err)
	}
	if d, _ := seen(); d != day+86400 {
		t.Fatalf("the next day kept %d, want %d", d, day+86400)
	}
	for _, c := range []struct {
		t    time.Time
		want int64
	}{
		{time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), day},
		{time.Date(2026, 12, 10, 23, 59, 59, 0, time.UTC), day},
		{time.Date(2026, 12, 11, 3, 59, 0, 0, time.FixedZone("Baku", 4*3600)), day},
	} {
		if got := SeenDay(c.t); got != c.want {
			t.Errorf("SeenDay(%v) = %d, want %d", c.t, got, c.want)
		}
	}
	// A device not on the account, or of someone not active, records nothing.
	if err := s.DeviceSignedIn("aylin", id+1, "0.1.7"); !errors.Is(err, ErrRefused) {
		t.Fatalf("another device: %v", err)
	}
}
