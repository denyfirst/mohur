package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// joinOther is a Join for one more device, with keys no other device has.
func joinOther(n int) Join {
	return Join{Label: fmt.Sprintf("laptop %d", n), IdentityKey: fmt.Sprintf("identity-%d", n), AuthKey: fmt.Sprintf("auth-%d", n),
		PreKeys: []proto.PreKey{{ID: 1, Pub: "one"}, {ID: 2, Pub: "two"}}}
}

func signAs(issued *int) func(*proto.DeviceCert) {
	return func(c *proto.DeviceCert) { *issued++; c.Sig = "signed" }
}

func rawPerson(t *testing.T, s *Store, username string) map[string]json.RawMessage {
	t.Helper()
	var out map[string]json.RawMessage
	err := s.db.View(func(tx *bolt.Tx) error { return json.Unmarshal(tx.Bucket(bucketPeople).Get([]byte(username)), &out) })
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A person stored before several devices kept their one device as "device".
// It is read as their first device, and the next write stores the list.
func TestOnePersonDeviceBecomesTheFirstOfTheList(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	old := `{"username":"aylin","name":"Aylin","state":"active","created":1,"nextDevice":2,` +
		`"device":{"id":1,"label":"laptop","cert":{"address":"aylin@alpha.e2e.test","name":"Aylin","device":1,"identityKey":"id","authKey":"auth","issued":5,"sig":"s"},` +
		`"registrationId":7,"signedPreKey":{"id":1,"pub":"p","sig":"s"},"kyberPreKey":{"id":1,"pub":"k","sig":"s"},"preKeys":[{"id":3,"pub":"x"}],"joined":5,"app":"0.1.6"}}`
	invited := `{"username":"murad","name":"Murad","state":"invited","created":1,"nextDevice":1}`
	err := s.db.Update(func(tx *bolt.Tx) error {
		if err := tx.Bucket(bucketPeople).Put([]byte("aylin"), []byte(old)); err != nil {
			return err
		}
		return tx.Bucket(bucketPeople).Put([]byte("murad"), []byte(invited))
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Person("aylin")
	if err != nil || len(p.Devices) != 1 {
		t.Fatalf("read %+v, %v", p, err)
	}
	d := p.Devices[0]
	if d.ID != 1 || d.Label != "laptop" || d.Cert.AuthKey != "auth" || d.RegistrationID != 7 || len(d.PreKeys) != 1 || d.App != "0.1.6" || p.Device(1) != &p.Devices[0] {
		t.Fatalf("first device %+v", d)
	}
	if p, err := s.Person("murad"); err != nil || len(p.Devices) != 0 || p.Device(0) != nil {
		t.Fatalf("invited person %+v, %v", p, err)
	}
	// Mail for the device, and its sign-in, work as before.
	if err := s.Enqueue(proto.Envelope{ID: "m1", To: "aylin@alpha.e2e.test", ToDevice: 1}, s.now()); err != nil {
		t.Fatal(err)
	}
	if err := s.DeviceSignedIn("aylin", 1, "0.1.7"); err != nil {
		t.Fatal(err)
	}
	raw := rawPerson(t, s, "aylin")
	if _, ok := raw["device"]; ok || raw["devices"] == nil {
		t.Fatalf("stored the old way after a write: %s", raw["device"])
	}
	if p, _ := s.Person("aylin"); len(p.Devices) != 1 || p.Devices[0].App != "0.1.7" || p.Devices[0].Cert.AuthKey != "auth" {
		t.Fatalf("after the write %+v", p.Devices)
	}
	// A record with a list is never given the old field's device too.
	both := strings.Replace(old, `"nextDevice":2,`, `"nextDevice":3,"devices":[{"id":2,"label":"other","cert":{"authKey":"two"}}],`, 1)
	if err := s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bucketPeople).Put([]byte("aylin"), []byte(both)) }); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Person("aylin"); len(p.Devices) != 1 || p.Devices[0].ID != 2 {
		t.Fatalf("list and old field read as %+v", p.Devices)
	}
	// A broken record is an error, not an empty person.
	if err := s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bucketPeople).Put([]byte("aylin"), []byte(`{"devices":7}`)) }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Person("aylin"); err == nil {
		t.Fatal("a broken record was read")
	}
}

// A departure recorded before several devices kept its one device as
// "device" and "authKey"; it is read as the list.
func TestOldDepartureNamesItsOneDevice(t *testing.T) {
	var d Departure
	if err := json.Unmarshal([]byte(`{"username":"aylin","name":"Aylin","left":9,"by":"admin","device":3,"authKey":"k","erase":true}`), &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Devices) != 1 || d.Devices[0] != (GoneDevice{ID: 3, AuthKey: "k"}) || !d.Erase || d.GoneDevice(3) == nil || d.GoneDevice(1) != nil {
		t.Fatalf("read %+v", d)
	}
	// Someone who had no device left none to tell.
	d = Departure{}
	if err := json.Unmarshal([]byte(`{"username":"murad","name":"Murad","left":9,"by":"admin"}`), &d); err != nil || len(d.Devices) != 0 || d.GoneDevice(0) != nil {
		t.Fatalf("read %+v, %v", d, err)
	}
	if err := json.Unmarshal([]byte(`{"devices":"x"}`), &d); err == nil {
		t.Fatal("a broken departure was read")
	}
	out, _ := json.Marshal(Departure{Username: "aylin", Devices: []GoneDevice{{ID: 1, AuthKey: "a"}}})
	if strings.Contains(string(out), `"device":`) || strings.Contains(string(out), `"authKey":"a"`) && !strings.Contains(string(out), `"devices":[`) {
		t.Fatalf("written as %s", out)
	}
}

// Another device is certified only with an approval from one of the person's
// own, only up to proto.MaxDevices, and never with keys one of theirs has.
func TestAddingADevice(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	aylin := joinAs(t, s, "aylin", "Aylin")
	joinAs(t, s, "murad", "Murad")
	if _, _, err := s.Invite("nigar", "Nigar"); err != nil {
		t.Fatal(err)
	}
	issued := 0
	first := aylin.Devices[0].ID

	d, err := s.AddDevice("aylin", first, joinOther(2), signAs(&issued))
	if err != nil || d.ID != first+1 || d.AddedBy != first || d.Label != "laptop 2" || issued != 1 ||
		d.Cert.Address != "aylin@alpha.e2e.test" || d.Cert.Name != "Aylin" || d.Cert.Device != d.ID || d.Cert.AuthKey != "auth-2" || d.Cert.Sig != "signed" {
		t.Fatalf("added %+v, %v (signed %d)", d, err, issued)
	}
	p, _ := s.Person("aylin")
	if len(p.Devices) != 2 || p.Devices[0].ID != first || p.Devices[1].ID != d.ID || p.NextDevice != d.ID+1 {
		t.Fatalf("devices %+v, next %d", p.Devices, p.NextDevice)
	}

	for name, try := range map[string]struct {
		user string
		by   uint32
		join Join
	}{
		"by a device that is not theirs": {"aylin", 99, joinOther(3)},
		"by another person's device":     {"murad", first + 1, joinOther(3)},
		"for someone only invited":       {"nigar", 0, joinOther(3)},
		"for no one":                     {"nobody", 1, joinOther(3)},
		"with a known identity key":      {"aylin", first, Join{Label: "x", IdentityKey: "identity-2", AuthKey: "fresh"}},
		"with a known sign-in key":       {"aylin", first, Join{Label: "x", IdentityKey: "fresh", AuthKey: "auth-of-aylin"}},
	} {
		if _, err := s.AddDevice(try.user, try.by, try.join, signAs(&issued)); !errors.Is(err, ErrRefused) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if issued != 1 {
		t.Fatalf("signed %d certificates for refused devices", issued-1)
	}

	// Up to five; the fifth may approve, and then no more.
	for n := 3; n <= proto.MaxDevices; n++ {
		if _, err := s.AddDevice("aylin", d.ID, joinOther(n), signAs(&issued)); err != nil {
			t.Fatalf("device %d: %v", n, err)
		}
	}
	p, _ = s.Person("aylin")
	if _, err := s.AddDevice("aylin", p.Devices[proto.MaxDevices-1].ID, joinOther(9), signAs(&issued)); !errors.Is(err, ErrRefused) || len(p.Devices) != proto.MaxDevices {
		t.Fatalf("a sixth device: %v (has %d)", err, len(p.Devices))
	}

	// New device takes all of them; numbers are never given again.
	if _, _, err := s.ResetDevice("aylin"); err != nil {
		t.Fatal(err)
	}
	p, _ = s.Person("aylin")
	if len(p.Devices) != 0 || p.State != Invited || p.NextDevice != first+proto.MaxDevices {
		t.Fatalf("after New device: %+v", p)
	}
	if _, err := s.AddDevice("aylin", first, joinOther(10), signAs(&issued)); !errors.Is(err, ErrRefused) {
		t.Fatalf("added beside no device: %v", err)
	}
}

// Each device has its own keys and its own mail.
func TestEachDeviceHasItsOwnKeysAndMail(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	code, _, err := s.Invite("aylin", "Aylin")
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := s.Redeem(Join{Code: code, Label: "laptop", IdentityKey: "identity-1", AuthKey: "auth-1", PreKeys: []proto.PreKey{{ID: 1, Pub: "a"}}}, func(*proto.DeviceCert) {})
	if err != nil {
		t.Fatal(err)
	}
	one := p.Devices[0].ID
	two, err := s.AddDevice("aylin", one, joinOther(2), func(*proto.DeviceCert) {})
	if err != nil {
		t.Fatal(err)
	}

	// A bundle for each, oldest first, each spending one of its own prekeys.
	all := func(uint32) bool { return true }
	b, err := s.TakeBundle("aylin", all, true)
	if err != nil || len(b) != 2 || b[0].Cert.Device != one || b[1].Cert.Device != two.ID || b[0].PreKey == nil || b[0].PreKey.Pub != "a" || b[1].PreKey == nil || b[1].PreKey.ID != 1 {
		t.Fatalf("bundles %+v, %v", b, err)
	}
	b, _ = s.TakeBundle("aylin", all, true)
	if len(b) != 2 || b[0].PreKey != nil || b[1].PreKey == nil || b[1].PreKey.ID != 2 {
		t.Fatalf("second bundles %+v", b)
	}
	// Prekeys go to the device that sent them.
	if n, err := s.AddPreKeys("aylin", two.ID, []proto.PreKey{{ID: 9, Pub: "n"}}, nil, nil); err != nil || n != 1 {
		t.Fatalf("added %d, %v", n, err)
	}
	if p, _ := s.Person("aylin"); len(p.Device(one).PreKeys) != 0 || len(p.Device(two.ID).PreKeys) != 1 {
		t.Fatalf("prekeys landed on %+v", p.Devices)
	}
	if _, err := s.AddPreKeys("aylin", one, []proto.PreKey{{ID: 7, Pub: "s"}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	// Without spending, the bundles have no one-time prekey and nothing
	// changes.
	b, _ = s.TakeBundle("aylin", all, false)
	if p, _ := s.Person("aylin"); len(b) != 2 || b[0].PreKey != nil || b[1].PreKey != nil || len(p.Device(one).PreKeys) != 1 || len(p.Device(two.ID).PreKeys) != 1 {
		t.Fatalf("bundles without spending %+v, %+v", b, p.Devices)
	}
	// Only the devices named give bundles, and only they spend.
	b, _ = s.TakeBundle("aylin", func(d uint32) bool { return d == two.ID }, true)
	if p, _ := s.Person("aylin"); len(b) != 1 || b[0].Cert.Device != two.ID || b[0].PreKey == nil || b[0].PreKey.ID != 9 || len(p.Device(one).PreKeys) != 1 {
		t.Fatalf("bundles for the second device %+v, %+v", b, p.Devices)
	}
	// Naming none of the devices is no bundles; someone not here is none.
	if b, err := s.TakeBundle("aylin", func(uint32) bool { return false }, true); err != nil || len(b) != 0 {
		t.Fatalf("bundles for no device %+v, %v", b, err)
	}
	if _, err := s.TakeBundle("nobody", all, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bundles for nobody: %v", err)
	}
	if _, err := s.AddPreKeys("aylin", 99, nil, nil, nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("prekeys for no device: %v", err)
	}
	if err := s.DeviceSignedIn("aylin", two.ID, "0.2.0"); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Person("aylin"); p.Device(one).App != "" || p.Device(two.ID).App != "0.2.0" {
		t.Fatalf("app versions %+v", p.Devices)
	}

	// Mail is for one device; a device it does not name is not the person's.
	now := s.now()
	for _, e := range []proto.Envelope{{ID: "for-one", ToDevice: one}, {ID: "for-two", ToDevice: two.ID}} {
		e.To = "aylin@alpha.e2e.test"
		if err := s.Enqueue(e, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Enqueue(proto.Envelope{ID: "lost", To: "aylin@alpha.e2e.test", ToDevice: 99}, now); !errors.Is(err, ErrNoDevice) {
		t.Fatalf("mail for no device: %v", err)
	}
	if err := s.Enqueue(proto.Envelope{ID: "nobody", To: "nobody@alpha.e2e.test", ToDevice: 1}, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mail for no one: %v", err)
	}
	inbox := func(device uint32) []string {
		t.Helper()
		envs, err := s.Inbox("aylin", device, 100, MaxQueuedBytes)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, e := range envs {
			ids = append(ids, e.ID)
		}
		return ids
	}
	if got := inbox(one); len(got) != 1 || got[0] != "for-one" {
		t.Fatalf("first device has %v", got)
	}
	// A device acknowledges only its own mail.
	if err := s.Ack("aylin", two.ID, []string{"for-one"}); err != nil {
		t.Fatal(err)
	}
	if got := inbox(one); len(got) != 1 {
		t.Fatalf("the second device acknowledged the first's mail: %v", got)
	}
	if err := s.Ack("aylin", two.ID, []string{"for-two"}); err != nil {
		t.Fatal(err)
	}
	if got, other := inbox(two.ID), inbox(one); len(got) != 0 || len(other) != 1 {
		t.Fatalf("after its own ack: %v, first %v", got, other)
	}

	// Leaving records every device, so each can be told.
	d, left, err := s.Remove("aylin", "admin", false)
	if err != nil || !left || len(d.Devices) != 2 || d.Devices[0] != (GoneDevice{ID: one, AuthKey: "auth-1"}) || d.Devices[1] != (GoneDevice{ID: two.ID, AuthKey: "auth-2"}) {
		t.Fatalf("departure %+v, %v", d, err)
	}
	if stored, err := s.Departure("aylin"); err != nil || len(stored.Devices) != 2 || stored.GoneDevice(two.ID) == nil {
		t.Fatalf("stored departure %+v, %v", stored, err)
	}
}

// A file the sender also sent to their own other devices stays after its
// recipient has it, until the sweep; any other file goes.
func TestFilesForOnesOwnDevicesStay(t *testing.T) {
	s, _ := openStore(t)
	kept, gone, left := blobID("kept"), blobID("gone"), blobID("left")
	for _, id := range []string{kept, gone, left} {
		putBlob(t, s, id)
	}
	if err := s.KeepForSender(kept); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepForSender(kept); err != nil {
		t.Fatalf("kept twice: %v", err)
	}
	if err := s.KeepForSender(blobID("none")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("kept a file that is not here: %v", err)
	}
	for _, id := range []string{kept, gone} {
		if err := s.ReleaseBlob(id); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := s.Blob(kept); err != nil || !b.Own {
		t.Fatalf("kept file: %+v, %v", b, err)
	}
	if _, err := readBlob(s, kept); err != nil {
		t.Fatalf("kept file's bytes: %v", err)
	}
	if _, err := s.Blob(gone); !errors.Is(err, ErrNotFound) {
		t.Fatalf("released file: %v", err)
	}
	if _, err := readBlob(s, gone); err == nil {
		t.Fatal("released file's bytes are still here")
	}
	if err := s.ReleaseBlob("../outside"); !errors.Is(err, ErrRefused) {
		t.Fatalf("released a path: %v", err)
	}
	if err := s.ReleaseBlob(blobID("none")); err != nil {
		t.Fatalf("released nothing: %v", err)
	}
	// The recipient leaving does not take what the sender keeps.
	err := s.db.Update(func(tx *bolt.Tx) error {
		dropped, err := dropFilesFor(tx, "aylin@alpha.e2e.test")
		if err == nil && (len(dropped) != 1 || dropped[0] != left) {
			return fmt.Errorf("dropped %v", dropped)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// The sweep takes it when its time is over.
	s.SetClock(func() time.Time { return time.Now().Add(proto.QueueLifetime + time.Minute) })
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Blob(kept); !errors.Is(err, ErrNotFound) {
		t.Fatalf("kept past its time: %v", err)
	}
}
