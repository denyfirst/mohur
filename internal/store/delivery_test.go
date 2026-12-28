package store

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

func inboxIDs(t *testing.T, s *Store, user string, device uint32) []string {
	t.Helper()
	envs, err := s.Inbox(user, device, 2*MaxQueued, MaxQueuedBytes)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range envs {
		out = append(out, e.ID)
	}
	return out
}

// Each device has its own bound on waiting mail, so one that nobody opens
// holds up none of the person's others. A message goes to the devices with
// room; only when none of the recipient's has room is the sender's app told
// to wait, and then nothing of it is stored. From a partner, such a person
// is left out and named, and so is a person between devices.
func TestEachDeviceHasItsOwnBound(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	now := s.now()
	one := joinAs(t, s, "aylin", "Aylin").Devices[0].ID
	two, err := s.AddDevice("aylin", one, joinOther(2), func(*proto.DeviceCert) {})
	if err != nil {
		t.Fatal(err)
	}
	mine := joinAs(t, s, "murad", "Murad").Devices[0].ID
	const aylin, murad = "aylin@alpha.e2e.test", "murad@alpha.e2e.test"
	mail := func(id, from, to string, device uint32) Mail {
		return Mail{Env: proto.Envelope{ID: id, From: from, To: to, ToDevice: device}, Sent: now}
	}

	// From several colleagues, as no one of them may take it all.
	some := func(i int) string { return fmt.Sprintf("colleague%d@alpha.e2e.test", i%senderShare) }
	full := make([]Mail, MaxQueued)
	for i := range full {
		full[i] = mail(fmt.Sprintf("old-%d", i), some(i), aylin, one)
	}
	if got, left, err := s.EnqueueAll(full, true); err != nil || !slices.Equal(got, []string{"aylin"}) || len(left) != 0 {
		t.Fatalf("filling one device: %v %v %v", got, left, err)
	}
	if err := s.Enqueue(mail("over", murad, aylin, one).Env, now); !errors.Is(err, ErrFull) {
		t.Fatalf("one more for the full device: %v", err)
	}

	// The device with room gets it, and the sender's own copy goes too.
	got, left, err := s.EnqueueAll([]Mail{mail("both", murad, aylin, one), mail("both", murad, aylin, two.ID), mail("copy", murad, murad, mine)}, true)
	if err != nil || !slices.Equal(got, []string{"aylin", "murad"}) || len(left) != 0 {
		t.Fatalf("a message for both: %v %v %v", got, left, err)
	}
	if ids := inboxIDs(t, s, "aylin", two.ID); !slices.Equal(ids, []string{"both"}) {
		t.Fatalf("device two has %v", ids)
	}
	if ids := inboxIDs(t, s, "aylin", one); len(ids) != MaxQueued || slices.Contains(ids, "both") {
		t.Fatalf("the full device has %d", len(ids))
	}

	// A copy for one's own full device is left out; the message still goes.
	if got, _, err := s.EnqueueAll([]Mail{mail("to murad", "aylin@alpha.e2e.test", murad, mine), mail("own copy", aylin, aylin, one)}, true); err != nil || !slices.Equal(got, []string{"murad"}) {
		t.Fatalf("a message with a copy for a full device: %v %v", got, err)
	}

	// Every device full: nothing of the message is stored.
	rest := make([]Mail, MaxQueued-1)
	for i := range rest {
		rest[i] = mail(fmt.Sprintf("two-%d", i), some(i), aylin, two.ID)
	}
	if _, _, err := s.EnqueueAll(rest, true); err != nil {
		t.Fatal(err)
	}
	before := len(inboxIDs(t, s, "murad", mine))
	if _, _, err := s.EnqueueAll([]Mail{mail("late", murad, aylin, one), mail("late", murad, aylin, two.ID), mail("late copy", murad, murad, mine)}, true); !errors.Is(err, ErrFull) {
		t.Fatalf("every device full: %v", err)
	}
	if n := len(inboxIDs(t, s, "murad", mine)); n != before {
		t.Fatal("a copy of a message that was not taken was stored")
	}

	// From a partner: the full person is named and left out, others get it.
	if _, _, err := s.Invite("nigar", "Nigar"); err != nil {
		t.Fatal(err)
	}
	const kamran = "kamran@beta.e2e.test"
	got, left, err = s.EnqueueAll([]Mail{mail("p1", kamran, aylin, one), mail("p2", kamran, aylin, two.ID), mail("p3", kamran, murad, mine), mail("p4", kamran, "nigar@alpha.e2e.test", 1)}, false)
	if err != nil || !slices.Equal(got, []string{"murad"}) || !slices.Equal(left, []string{aylin}) {
		t.Fatalf("from a partner: %v %v %v", got, left, err)
	}
	// From the app, a recipient between devices is told apart, so the app
	// reads the directory again.
	if _, _, err := s.EnqueueAll([]Mail{mail("n", murad, "nigar@alpha.e2e.test", 1)}, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("to someone between devices: %v", err)
	}
	// Mail whose time is over, or for a device that is gone, is left out.
	if got, _, err := s.EnqueueAll([]Mail{{Env: proto.Envelope{ID: "old", From: kamran, To: murad, ToDevice: mine}, Sent: now.Add(-proto.QueueLifetime)},
		mail("gone", kamran, murad, 99)}, false); err != nil || len(got) != 0 {
		t.Fatalf("expired and gone: %v %v", got, err)
	}

	// Each device reads and acknowledges only its own.
	if err := s.Ack("aylin", two.ID, []string{"old-0"}); err != nil {
		t.Fatal(err)
	}
	if ids := inboxIDs(t, s, "aylin", one); len(ids) != MaxQueued || ids[0] != "old-0" {
		t.Fatal("a device acknowledged another's mail")
	}
	if err := s.Ack("aylin", one, []string{"old-0", "old-1"}); err != nil {
		t.Fatal(err)
	}
	if ids := inboxIDs(t, s, "aylin", one); len(ids) != MaxQueued-2 || ids[0] != "old-2" {
		t.Fatalf("after its own ack: %d, %v", len(ids), ids[:1])
	}
}

// Waiting mail as servers up to 0.2.0 keep it, by the order it came alone,
// and as later ones did, by its device and that order, gets today's keys when
// the store opens: in the same order, and counted for its sender.
func TestOldWaitingMailMovesUnderItsDevice(t *testing.T) {
	s, keyFile, _ := setUpAdmin(t, "a long enough admin password")
	dir := filepath.Dir(keyFile)
	one := joinAs(t, s, "aylin", "Aylin").Devices[0].ID
	two, err := s.AddDevice("aylin", one, joinOther(2), func(*proto.DeviceCert) {})
	if err != nil {
		t.Fatal(err)
	}
	expires := s.now().Add(time.Hour).Unix()
	size := 0
	err = s.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.Bucket(bucketQueue).CreateBucketIfNotExists([]byte("aylin"))
		if err != nil {
			return err
		}
		for _, e := range []struct {
			id     string
			device uint32
		}{{"a", one}, {"b", two.ID}, {"c", one}, {"d", two.ID}, {"", 0}} {
			seq, _ := b.NextSequence()
			raw := []byte("not json")
			if e.id != "" {
				raw, _ = json.Marshal(queued{Env: proto.Envelope{ID: e.id, To: "aylin@alpha.e2e.test", ToDevice: e.device}, Expires: expires})
			}
			if err := b.Put(binary.BigEndian.AppendUint64(nil, seq), raw); err != nil {
				return err
			}
		}
		// Kept by a later server, with a key that names the device.
		for _, id := range []string{"a2", ""} {
			seq, _ := b.NextSequence()
			raw := []byte("not json")
			if id != "" {
				raw, _ = json.Marshal(queued{Env: proto.Envelope{ID: id, From: "kamran@beta.e2e.test", To: "aylin@alpha.e2e.test", ToDevice: one}, Expires: expires})
				size = len(raw)
			}
			if err := b.Put(binary.BigEndian.AppendUint64(devicePrefix(one), seq), raw); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	reopen := func() {
		t.Helper()
		_ = s.Close()
		if s, err = Open(dir, keyFile); err != nil {
			t.Fatal(err)
		}
	}
	reopen()
	defer func() { _ = s.Close() }()
	if a, b := inboxIDs(t, s, "aylin", one), inboxIDs(t, s, "aylin", two.ID); !slices.Equal(a, []string{"a", "c", "a2"}) || !slices.Equal(b, []string{"b", "d"}) {
		t.Fatalf("after opening: %v %v", a, b)
	}
	_ = s.db.View(func(tx *bolt.Tx) error {
		w := waitingFor(tx.Bucket(bucketQueue).Bucket([]byte("aylin")), one)
		if w.all.n != 3 || *w.of("kamran@beta.e2e.test") != (tally{1, int64(size)}) || *w.of("@beta.e2e.test") != (tally{1, int64(size)}) {
			t.Errorf("counted after opening: %+v", w.all)
		}
		return nil
	})
	if err := s.Enqueue(proto.Envelope{ID: "e", To: "aylin@alpha.e2e.test", ToDevice: one}, s.now()); err != nil {
		t.Fatal(err)
	}
	reopen()
	if a := inboxIDs(t, s, "aylin", one); !slices.Equal(a, []string{"a", "c", "a2", "e"}) {
		t.Fatalf("after a new one and opening again: %v", a)
	}
	_ = s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketQueue).Bucket([]byte("aylin")).ForEach(func(k, _ []byte) error {
			if len(k) < queueKeyLen {
				t.Errorf("an old key stayed: %x", k)
			}
			return nil
		})
	})
}

// Each upload writes a file of its own, so a file cut off when the server
// stopped, or a second try of the same file at once, never stands in the
// way; the first to finish keeps its file. A sender that stops is told
// apart from this server failing to keep the file.
func TestFilesAreStoredWithoutTrippingOverEachOther(t *testing.T) {
	s, dir := openStore(t)
	files := filepath.Join(dir, "blobs")
	const from, to = "kamran@beta.e2e.test", "aylin@alpha.e2e.test"
	parts := func(id string) []string {
		m, _ := filepath.Glob(filepath.Join(files, id+".*"+partSuffix))
		return m
	}

	cut := blobID("cut off")
	if err := os.WriteFile(filepath.Join(files, cut+partSuffix), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutBlob(cut, from, to, -1, strings.NewReader("whole")); err != nil {
		t.Fatalf("after a cut-off upload: %v", err)
	}
	if got, _ := readBlob(s, cut); got != "whole" {
		t.Fatalf("file %q", got)
	}

	twice := blobID("twice")
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		_, err := s.PutBlob(twice, from, to, -1, pr)
		done <- err
	}()
	if _, err := pw.Write([]byte("slow ")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutBlob(twice, from, to, -1, strings.NewReader("fast")); err != nil {
		t.Fatalf("the second try: %v", err)
	}
	_, _ = pw.Write([]byte("upload"))
	_ = pw.Close()
	if err := <-done; !errors.Is(err, ErrExists) {
		t.Fatalf("the slower try: %v", err)
	}
	if got, _ := readBlob(s, twice); got != "fast" {
		t.Fatalf("file %q", got)
	}
	if b, err := s.Blob(twice); err != nil || b.Size != 4 {
		t.Fatalf("record %+v, %v", b, err)
	}

	for name, r := range map[string]io.Reader{
		"stops": io.MultiReader(strings.NewReader("some"), iotest.ErrReader(errors.New("connection reset"))),
		"empty": strings.NewReader(""),
	} {
		id := blobID(name)
		if _, err := s.PutBlob(id, from, to, -1, r); !errors.Is(err, ErrRefused) || errors.Is(err, ErrStorage) {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := s.Blob(id); !errors.Is(err, ErrNotFound) || len(parts(id)) != 0 {
			t.Fatalf("%s left something: %v %v", name, err, parts(id))
		}
	}

	// Something in the way of the file stands for a disk that fails.
	failing := blobID("no room")
	if err := os.MkdirAll(filepath.Join(files, failing, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutBlob(failing, from, to, -1, strings.NewReader("sealed")); !errors.Is(err, ErrStorage) || errors.Is(err, ErrRefused) {
		t.Fatalf("a failing disk: %v", err)
	}
	if _, err := s.Blob(failing); !errors.Is(err, ErrNotFound) || len(parts(failing)) != 0 {
		t.Fatalf("a failed store left something: %v %v", err, parts(failing))
	}
	for _, id := range []string{cut, twice} {
		if len(parts(id)) != 0 {
			t.Fatalf("an upload left its part: %v", parts(id))
		}
	}
}

// A file no record names is removed: at once when the store opens, as
// nothing is being received then, and while the server runs once it is old
// enough that no upload can still be writing it. Names it does not know, and
// files a record names, stay.
func TestFilesNoRecordNamesAreRemoved(t *testing.T) {
	s, dir := openStore(t)
	files := filepath.Join(dir, "blobs")
	kept := blobID("kept")
	putBlob(t, s, kept)
	write := func(names ...string) {
		t.Helper()
		for _, n := range names {
			if err := os.WriteFile(filepath.Join(files, n), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	there := func(name string) bool {
		_, err := os.Stat(filepath.Join(files, name))
		return err == nil
	}
	stray, part := blobID("stray"), blobID("being received")+".0123456789abcdef"+partSuffix
	write(stray, part, "notes.txt")
	now := time.Now()
	s.SetClock(func() time.Time { return now })
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if !there(stray) || !there(part) {
		t.Fatal("a new file went")
	}
	s.SetClock(func() time.Time { return now.Add(strayBlob + time.Minute) })
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if there(stray) || !there(part) || !there(kept) || !there("notes.txt") {
		t.Fatalf("after an hour: stray %v, part %v, kept %v", there(stray), there(part), there(kept))
	}
	s.SetClock(func() time.Time { return now.Add(strayPart + time.Minute) })
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if there(part) || !there(kept) {
		t.Fatal("a part outlived its day, or a kept file went")
	}

	write(stray, part)
	_ = s.Close()
	s2, err := Open(dir, filepath.Join(dir, "instance.key"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s2.Close() }()
	if there(stray) || there(part) || !there(kept) || !there("notes.txt") {
		t.Fatalf("after opening: stray %v, part %v, kept %v", there(stray), there(part), there(kept))
	}
	if got, err := readBlob(s2, kept); err != nil || got == "" {
		t.Fatalf("kept file: %q %v", got, err)
	}
}

// A held file stays until the last held envelope that names it has gone,
// unless the sender's own devices fetch it too. Releasing goes only by the
// envelope as it was read, so a key read before a partner's mail was dropped
// never releases newer mail.
func TestHeldFilesStayUntilTheLastEnvelopeThatNamesThem(t *testing.T) {
	s, dir := openStore(t)
	now := time.Now()
	s.SetClock(func() time.Time { return now })
	const beta = "beta.test"
	env := func(body string, sent time.Time, blobs ...string) proto.Envelope {
		return proto.Envelope{ID: blobID(body), From: "aylin@alpha.test", To: "kamran@beta.test", ToDevice: 1, Type: proto.TypeWhisper, Body: body, Time: sent.Unix(), Blobs: blobs}
	}
	upload := func(name string) string {
		t.Helper()
		id := blobID(name)
		if _, err := s.PutBlob(id, "aylin@alpha.test", "kamran@beta.test", -1, strings.NewReader("sealed")); err != nil {
			t.Fatal(err)
		}
		return id
	}
	gone := func(id string) bool {
		_, err := s.Blob(id)
		_, ferr := os.Stat(filepath.Join(dir, "blobs", id))
		return errors.Is(err, ErrNotFound) && os.IsNotExist(ferr)
	}

	// One message for two devices, then the same one sent again.
	shared := upload("shared")
	if err := s.Hold(beta, []proto.Envelope{env("one", now, shared), env("two", now, shared)}); err != nil {
		t.Fatal(err)
	}
	if err := s.Hold(beta, []proto.Envelope{env("again", now, shared)}); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.Blob(shared); b.Held != 3 {
		t.Fatalf("held by %d", b.Held)
	}
	held, _ := heldFor(s, beta, 10)
	for i, h := range held {
		if err := s.Release(beta, h); err != nil {
			t.Fatal(err)
		}
		if gone(shared) != (i == len(held)-1) {
			t.Fatalf("after releasing %d of %d the file is gone: %v", i+1, len(held), gone(shared))
		}
	}

	// A file the sender's own devices fetch too stays for them.
	own := upload("own")
	if err := s.KeepForSender(own); err != nil {
		t.Fatal(err)
	}
	if err := s.Hold(beta, []proto.Envelope{env("own", now, own)}); err != nil {
		t.Fatal(err)
	}
	if err := s.DropHeld(beta); err != nil || gone(own) {
		t.Fatalf("own file: %v, gone %v", err, gone(own))
	}

	// A file no held envelope was counted on, as servers up to 0.2.0 kept
	// them, is left to the sweep.
	old := upload("old")
	if err := s.Hold(beta, []proto.Envelope{env("old", now, old)}); err != nil {
		t.Fatal(err)
	}
	_ = s.db.Update(func(tx *bolt.Tx) error {
		b, _ := get[Blob](tx, bucketBlobs, old)
		b.Held = 0
		return put(tx, bucketBlobs, old, b)
	})
	held, _ = heldFor(s, beta, 10)
	if err := s.Release(beta, held...); err != nil || gone(old) {
		t.Fatalf("old file: %v, gone %v", err, gone(old))
	}

	// A stale read releases nothing newer.
	if err := s.Hold(beta, []proto.Envelope{env("first", now)}); err != nil {
		t.Fatal(err)
	}
	stale, _ := heldFor(s, beta, 1)
	if err := s.DropHeld(beta); err != nil {
		t.Fatal(err)
	}
	if err := s.Hold(beta, []proto.Envelope{env("newer", now)}); err != nil {
		t.Fatal(err)
	}
	fresh, _ := heldFor(s, beta, 1)
	if fresh[0].Key != stale[0].Key {
		t.Fatalf("keys %d and %d", fresh[0].Key, stale[0].Key)
	}
	if err := s.Release(beta, stale[0]); err != nil {
		t.Fatal(err)
	}
	if got, _ := heldFor(s, beta, 10); len(got) != 1 || got[0].Env.Body != "newer" {
		t.Fatalf("a stale read released %v", got)
	}
	if err := s.DropHeld(beta); err != nil {
		t.Fatal(err)
	}

	// Held mail whose time is over goes with the sweep, and so does its file.
	expiring := upload("expiring")
	if err := s.Hold(beta, []proto.Envelope{env("expiring", now.Add(-proto.QueueLifetime+time.Minute), expiring)}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if s.Holds(beta) || !gone(expiring) {
		t.Fatalf("after its time: held %v, file gone %v", s.Holds(beta), gone(expiring))
	}
}
