package store

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

// What our own requests to connect wait for (F22, F24, F33).

const asksFor = "beta.example.com"

func asked(t *testing.T, s *Store, key string) Connection {
	t.Helper()
	c, err := s.Ask(keyDoc(asksFor, key))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A request counts from when the partner took it, as that is how long the
// partner keeps it, and from when it was made until then.
func TestARequestIsUnansweredThirtyDaysAfterThePartnerTookIt(t *testing.T) {
	s, wait := openWithAylin(t)
	unanswered := func() bool { return mustConnection(t, s, asksFor).Unanswered(s.now()) }
	c := asked(t, s, "k")
	wait(IncomingKeep - time.Second)
	if unanswered() {
		t.Fatal("not taken yet, and a second short of thirty days")
	}
	wait(time.Second)
	if !unanswered() {
		t.Fatal("thirty days without being taken")
	}
	// It got through at last, so it counts from now; asking again while the
	// partner keeps it changes nothing.
	if err := s.RequestTaken(c); err != nil {
		t.Fatal(err)
	}
	took := s.now().Unix()
	wait(IncomingKeep / 2)
	c = asked(t, s, "k")
	if err := s.RequestTaken(c); err != nil {
		t.Fatal(err)
	}
	if c = mustConnection(t, s, asksFor); c.Taken != took {
		t.Fatalf("taken at %d, then %d", took, c.Taken)
	}
	wait(IncomingKeep/2 - time.Second)
	if unanswered() {
		t.Fatal("a second before the partner drops it")
	}
	wait(time.Second)
	if !unanswered() {
		t.Fatal("once the partner dropped it")
	}
	// One sent again after that is a new one there.
	if err := s.RequestTaken(c); err != nil || unanswered() {
		t.Fatalf("taken anew: %v, unanswered %v", err, unanswered())
	}
	wait(IncomingKeep)
	if c = asked(t, s, "k"); c.Taken != 0 || c.Since != s.now().Unix() || unanswered() {
		t.Fatalf("asked again once unanswered: %+v", c)
	}
	// Connected, it is no request any more, however long ago.
	if _, err := s.Accepted(asksFor); err != nil {
		t.Fatal(err)
	}
	wait(5 * IncomingKeep)
	if unanswered() {
		t.Fatal("a connection is unanswered")
	}
}

// A partner that cannot check us from a request keeps none, so none goes
// unanswered; what it said is forgotten once anything else is known.
func TestAPartnerThatHasToAddUsIsMarkedUntilThatChanges(t *testing.T) {
	for name, then := range map[string]func(s *Store, c Connection) error{
		"it takes the request": func(s *Store, c Connection) error { return s.RequestTaken(c) },
		"asked again":          func(s *Store, _ Connection) error { _, err := s.Ask(keyDoc(asksFor, "k")); return err },
		"its admin added us":   func(s *Store, _ Connection) error { _, err := s.Asked(keyDoc(asksFor, "k")); return err },
		"it accepted":          func(s *Store, _ Connection) error { _, err := s.Accepted(asksFor); return err },
		"its new key is accepted": func(s *Store, _ Connection) error {
			if err := s.KeyMismatch(keyDoc(asksFor, "new")); err != nil {
				return err
			}
			_, err := s.TrustNewKey(asksFor, "new")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, wait := openWithAylin(t)
			c := asked(t, s, "k")
			if err := s.RequestTaken(c); err != nil {
				t.Fatal(err)
			}
			if err := s.RequestNeedsAdd(c); err != nil {
				t.Fatal(err)
			}
			wait(2 * IncomingKeep)
			if c = mustConnection(t, s, asksFor); !c.AddUs || c.Taken != 0 || c.Unanswered(s.now()) {
				t.Fatalf("marked: %+v", c)
			}
			// A pause for a new key that ends in the earlier one keeps it.
			if err := s.KeyMismatch(keyDoc(asksFor, "new")); err != nil {
				t.Fatal(err)
			}
			if c, err := s.KeyBack(keyDoc(asksFor, "k")); err != nil || c.State != Outgoing || !c.AddUs {
				t.Fatalf("after a pause: %+v, %v", c, err)
			}
			if err := then(s, c); err != nil {
				t.Fatal(err)
			}
			if c := mustConnection(t, s, asksFor); c.AddUs {
				t.Fatalf("still marked: %+v", c)
			}
		})
	}
}

// An answer to a request that is not ours any more changes nothing.
func TestAnAnswerToAnEarlierRequestChangesNothing(t *testing.T) {
	s, wait := openWithAylin(t)
	first := asked(t, s, "k")
	all := func(c Connection) map[string]error {
		_, err := s.RequestWithdrawn(c)
		return map[string]error{"taken": s.RequestTaken(c), "needs add": s.RequestNeedsAdd(c), "withdrawn": err}
	}
	if err := s.Disconnect(asksFor); err != nil {
		t.Fatal(err)
	}
	for what, err := range all(first) {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s once it is gone: %v", what, err)
		}
	}
	wait(time.Minute)
	second := asked(t, s, "k")
	third := second
	third.Key = "new"
	for name, c := range map[string]Connection{"another request": first, "another key": third} {
		for what, err := range all(c) {
			if !errors.Is(err, ErrStale) {
				t.Errorf("%s of %s: %v", what, name, err)
			}
		}
	}
	if c := mustConnection(t, s, asksFor); c.State != Outgoing || c.Taken != 0 || c.AddUs {
		t.Fatalf("the request became %+v", c)
	}
	// Connected meanwhile: an answer to the request before says nothing of it.
	if _, err := s.Accepted(asksFor); err != nil {
		t.Fatal(err)
	}
	if err := s.RequestTaken(second); !errors.Is(err, ErrStale) {
		t.Fatalf("taken once connected: %v", err)
	}
	if err := s.RequestNeedsAdd(second); !errors.Is(err, ErrStale) {
		t.Fatalf("needs add once connected: %v", err)
	}
}

// A request withdrawn while we connected on it leaves our own request, with
// whom we chose, from then on.
func TestAConnectionOnAWithdrawnRequestBecomesOurRequest(t *testing.T) {
	s, wait := openWithAylin(t)
	if _, err := s.Asked(keyDoc(asksFor, "k")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SetAccess(asksFor, nil, []string{"aylin"}); err != nil {
		t.Fatal(err)
	}
	c := asked(t, s, "k")
	if c.State != Connected {
		t.Fatalf("on its request: %+v", c)
	}
	wait(time.Minute)
	c, err := s.RequestWithdrawn(c)
	if err != nil || c.State != Outgoing || c.Since != s.now().Unix() || !c.Allows("aylin") {
		t.Fatalf("withdrawn: %+v, %v", c, err)
	}
	if _, err := s.RequestWithdrawn(c); !errors.Is(err, ErrStale) {
		t.Fatalf("withdrawn twice: %v", err)
	}
}

// Requests kept by an earlier Mohur have neither time: they count from when
// they were made.
func TestARequestFromAnEarlierMohurCountsFromWhenItWasMade(t *testing.T) {
	s, wait := openWithAylin(t)
	for _, raw := range []string{
		`{"domain":"beta.example.com","key":"k","state":"outgoing","created":%d,"since":%d}`,
		`{"domain":"beta.example.com","key":"k","state":"outgoing","created":%d}`,
	} {
		made := s.now().Unix()
		var c Connection
		if err := json.Unmarshal([]byte(strings.ReplaceAll(raw, "%d", strconv.FormatInt(made, 10))), &c); err != nil {
			t.Fatal(err)
		}
		if err := s.db.Update(func(tx *bolt.Tx) error { return put(tx, bucketConnections, asksFor, c) }); err != nil {
			t.Fatal(err)
		}
		wait(IncomingKeep - time.Second)
		if mustConnection(t, s, asksFor).Unanswered(s.now()) {
			t.Fatalf("%s: a second short", raw)
		}
		wait(time.Second)
		if !mustConnection(t, s, asksFor).Unanswered(s.now()) {
			t.Fatalf("%s: after thirty days", raw)
		}
	}
}
