package store

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// Mail held for a partner keeps the order it was sent in, is bounded, and
// goes when its time is over, when it is released or when its partner is
// dropped, files and all.
func TestHeldMailKeepsItsOrderAndItsTime(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	now := time.Now()
	s.SetClock(func() time.Time { return now })
	const beta, gamma = "beta.test", "gamma.test"
	env := func(body string, sent time.Time, blobs ...string) proto.Envelope {
		return proto.Envelope{ID: proto.B64([]byte(body + " sixteen bytes!!")), From: "aylin@alpha.test", To: "kamran@beta.test",
			ToDevice: 1, Type: proto.TypeWhisper, Body: body, Time: sent.Unix(), Blobs: blobs}
	}
	bodies := func(domain string) []string {
		t.Helper()
		held, err := heldFor(s, domain, MaxHeld)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, h := range held {
			out = append(out, h.Env.Body)
		}
		return out
	}
	stored := func(domain string) int {
		t.Helper()
		n := 0
		_ = s.db.View(func(tx *bolt.Tx) error {
			if b := tx.Bucket(bucketHeld).Bucket([]byte(domain)); b != nil {
				n = b.Stats().KeyN
			}
			return nil
		})
		return n
	}

	// Nothing to hold, or no partner to hold it for, is refused.
	if err := s.Hold("", []proto.Envelope{env("a", now)}); !errors.Is(err, ErrRefused) {
		t.Fatalf("no partner: %v", err)
	}
	if err := s.Hold(beta, nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("nothing: %v", err)
	}
	if s.Holds(beta) {
		t.Fatal("a refused hold left something")
	}

	// Later mail goes behind earlier mail.
	if err := s.Hold(beta, []proto.Envelope{env("one", now), env("two", now)}); err != nil {
		t.Fatal(err)
	}
	if err := s.Hold(beta, []proto.Envelope{env("three", now)}); err != nil {
		t.Fatal(err)
	}
	if got := bodies(beta); !slices.Equal(got, []string{"one", "two", "three"}) {
		t.Fatalf("held = %v", got)
	}
	if !s.Holds(beta) || s.Holds(gamma) {
		t.Fatal("Holds is wrong")
	}
	if d, _ := s.HeldDomains(); !slices.Equal(d, []string{beta}) {
		t.Fatalf("domains = %v", d)
	}
	held, err := heldFor(s, beta, 2)
	if err != nil || len(held) != 2 || held[0].Key >= held[1].Key {
		t.Fatalf("a limit of two: %+v, %v", held, err)
	}

	// Releasing one keeps the order of the rest; releasing all forgets the
	// partner.
	if err := s.Release(beta, held[1]); err != nil {
		t.Fatal(err)
	}
	if got := bodies(beta); !slices.Equal(got, []string{"one", "three"}) {
		t.Fatalf("after releasing two: %v", got)
	}
	rest, _ := heldFor(s, beta, MaxHeld)
	if err := s.Release(beta, rest[0], rest[1]); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.HeldDomains(); s.Holds(beta) || len(d) != 0 {
		t.Fatalf("after releasing all: %v", d)
	}
	if err := s.Release(beta, Held{Key: 1}); err != nil {
		t.Fatalf("releasing for a partner with nothing held: %v", err)
	}

	// At most MaxHeld wait for one partner; a batch that would pass that is
	// refused whole, and other partners are not affected.
	many := make([]proto.Envelope, MaxHeld-1)
	for i := range many {
		many[i] = env("many", now)
	}
	if err := s.Hold(beta, many); err != nil {
		t.Fatal(err)
	}
	if err := s.Hold(beta, []proto.Envelope{env("x", now), env("y", now)}); !errors.Is(err, ErrRefused) || stored(beta) != MaxHeld-1 {
		t.Fatalf("over the bound: %v, %d held", err, stored(beta))
	}
	if err := s.Hold(beta, []proto.Envelope{env("last", now)}); err != nil || stored(beta) != MaxHeld {
		t.Fatalf("up to the bound: %v", err)
	}
	if err := s.Hold(beta, []proto.Envelope{env("over", now)}); !errors.Is(err, ErrRefused) {
		t.Fatalf("past the bound: %v", err)
	}
	if err := s.Hold(gamma, []proto.Envelope{env("g", now)}); err != nil {
		t.Fatalf("another partner: %v", err)
	}
	if err := s.DropHeld(beta); err != nil || s.Holds(beta) || !s.Holds(gamma) {
		t.Fatalf("dropping one partner: %v", err)
	}
	if err := s.DropHeld(gamma); err != nil {
		t.Fatal(err)
	}

	// Dropping a partner's mail deletes the files it names.
	file := proto.B64([]byte("sixteen byte id!"))
	if _, err := s.PutBlob(file, "aylin@alpha.test", "kamran@beta.test", -1, strings.NewReader("sealed")); err != nil {
		t.Fatal(err)
	}
	if err := s.Hold(gamma, []proto.Envelope{env("with a file", now, file)}); err != nil {
		t.Fatal(err)
	}
	if err := s.DropHeld(gamma); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Blob(file); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the file stayed: %v", err)
	}
	if _, err := s.OpenBlob(file); err == nil {
		t.Fatal("the file's bytes stayed")
	}

	// Held mail waits 30 days from when this server took it. An entry that
	// cannot be read is never handed out, and the sweep deletes both.
	if err := s.Hold(beta, []proto.Envelope{env("old", now.Add(-proto.QueueLifetime+time.Minute)), env("new", now)}); err != nil {
		t.Fatal(err)
	}
	_ = s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketHeld).Bucket([]byte(beta)).Put([]byte{0, 0, 0, 0, 0, 0, 0, 99}, []byte("not json"))
	})
	if got := bodies(beta); !slices.Equal(got, []string{"old", "new"}) {
		t.Fatalf("held = %v", got)
	}
	now = now.Add(2 * time.Minute)
	if got := bodies(beta); !slices.Equal(got, []string{"new"}) {
		t.Fatalf("after the first's time: %v", got)
	}
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if n := stored(beta); n != 1 {
		t.Fatalf("after the sweep %d stored", n)
	}
	now = now.Add(proto.QueueLifetime)
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.HeldDomains(); s.Holds(beta) || len(d) != 0 {
		t.Fatalf("after 30 days: %v", d)
	}
}

// Mail that first waited on its sender's server waits here only for what is
// left of its 30 days.
func TestMailThatWaitedOnTheWayWaitsOnlyTheRest(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	now := time.Now()
	s.SetClock(func() time.Time { return now })
	code, _, err := s.Invite("aylin", "Aylin")
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := s.Redeem(Join{Code: code, Label: "laptop"}, func(*proto.DeviceCert) {})
	if err != nil {
		t.Fatal(err)
	}
	const day = 24 * time.Hour
	enqueue := func(id string, sent time.Time) error {
		return s.Enqueue(proto.Envelope{ID: id, From: "kamran@beta.test", To: "aylin@alpha.test", ToDevice: p.Devices[0].ID,
			Type: proto.TypeWhisper, Body: "c2VhbGVk"}, sent)
	}
	if err := enqueue("waited", now.Add(-29*day)); err != nil {
		t.Fatal(err)
	}
	if err := enqueue("over", now.Add(-30*day)); !errors.Is(err, ErrExpired) {
		t.Fatalf("mail whose time is over: %v", err)
	}
	if err := enqueue("ahead", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	ids := func(at time.Time) []string {
		t.Helper()
		now = at
		envs, err := s.Inbox("aylin", p.Devices[0].ID, 100, MaxQueuedBytes)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range envs {
			out = append(out, e.ID)
		}
		return out
	}
	start := now
	for _, step := range []struct {
		after time.Duration
		want  []string
	}{
		{0, []string{"waited", "ahead"}},
		{day - time.Second, []string{"waited", "ahead"}},
		{day, []string{"ahead"}},
		{30*day - time.Second, []string{"ahead"}},
		{30 * day, nil},
	} {
		if got := ids(start.Add(step.after)); !slices.Equal(got, step.want) {
			t.Fatalf("%v later: %v, want %v", step.after, got, step.want)
		}
	}
}

// heldFor is up to limit envelopes waiting for a partner, oldest first.
func heldFor(s *Store, domain string, limit int) ([]Held, error) {
	var out []Held
	err := s.EachHeld(domain, func(h Held) bool {
		if len(out) < limit {
			out = append(out, h)
		}
		return len(out) < limit
	})
	return out, err
}
