package store

import (
	"encoding/json"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Since is when a partner came to stand as it does: asked by either side, or
// connected. Asking again and a key that changes for a while move nothing
// (C122).
func TestSinceIsWhenAPartnerCameToStandAsItDoes(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	start := time.Unix(1_800_000_000, 0)
	hour := 0
	s.SetClock(func() time.Time { return start.Add(time.Duration(hour) * time.Hour) })
	const d = "beta.example.com"
	ask := func(key string) func() error {
		return func() error { _, err := s.Ask(keyDoc(d, key)); return err }
	}
	asked := func(key string) func() error {
		return func() error { _, err := s.Asked(keyDoc(d, key)); return err }
	}
	accept := func() error { _, err := s.Accept(d); return err }
	accepted := func() error { _, err := s.Accepted(d); return err }
	mismatch := func() error { return s.KeyMismatch(keyDoc(d, "new")) }
	back := func() error { _, err := s.KeyBack(keyDoc(d, "k")); return err }
	trust := func() error { _, err := s.TrustNewKey(d, "new"); return err }
	// older puts back the record as a server before kept it.
	older := func() error {
		return s.db.Update(func(tx *bolt.Tx) error {
			c, err := get[Connection](tx, bucketConnections, d)
			if err != nil {
				return err
			}
			c.Since = 0
			return put(tx, bucketConnections, d, c)
		})
	}
	type step struct {
		do    func() error
		state string
		since int // the hour, or -1 for none
	}
	for name, steps := range map[string][]step{
		"we ask": {
			{ask("k"), Outgoing, 0}, {ask("k"), Outgoing, 0}, {accepted, Connected, 2}, {accepted, Connected, 2},
			{mismatch, KeyChanged, 2}, {mismatch, KeyChanged, 2}, {back, Connected, 2},
			{mismatch, KeyChanged, 2}, {asked("k"), Connected, 2}, {asked("k"), Connected, 2},
			{mismatch, KeyChanged, 2}, {trust, Outgoing, 11}, {accepted, Connected, 12},
		},
		"they ask": {
			{asked("k"), Incoming, 0}, {asked("k"), Incoming, 0}, {accept, Connected, 2},
		},
		"they ask, then we do": {
			{asked("k"), Incoming, 0}, {ask("k"), Connected, 1},
		},
		"we ask, then they do": {
			{ask("k"), Outgoing, 0}, {asked("k"), Connected, 1},
		},
		"they ask again after a new start": {
			{asked("k"), Incoming, 0}, {asked("other"), Incoming, 1},
		},
		"a request is paused": {
			{ask("k"), Outgoing, 0}, {mismatch, KeyChanged, 0}, {back, Outgoing, 0}, {mismatch, KeyChanged, 0}, {asked("k"), Connected, 4},
		},
		"connected before it was kept": {
			{ask("k"), Outgoing, 0}, {accepted, Connected, 1}, {older, Connected, -1}, {accepted, Connected, -1},
			{mismatch, KeyChanged, -1}, {back, Connected, -1}, {mismatch, KeyChanged, -1}, {trust, Outgoing, 7},
		},
		"asked before it was kept": {
			{ask("k"), Outgoing, 0}, {older, Outgoing, -1}, {ask("k"), Outgoing, -1}, {accepted, Connected, 3},
		},
	} {
		hour = 0
		_ = s.Disconnect(d)
		for i, x := range steps {
			hour = i
			if err := x.do(); err != nil {
				t.Fatalf("%s, step %d: %v", name, i, err)
			}
			want := int64(0)
			if x.since >= 0 {
				want = start.Add(time.Duration(x.since) * time.Hour).Unix()
			}
			if c := mustConnection(t, s, d); c.State != x.state || c.Since != want || c.Created != start.Unix() && name != "they ask again after a new start" {
				t.Fatalf("%s, step %d: %s since %d, want %s since %d", name, i, c.State, c.Since, x.state, want)
			}
		}
	}

	// A pause recorded by an older server names no state: it was connected.
	var c Connection
	if err := json.Unmarshal([]byte(`{"state":"key-changed","since":5}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.become(Connected, 9); c.Since != 5 || c.State != Connected {
		t.Fatalf("after an older pause: %+v", c)
	}
}
