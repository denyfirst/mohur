package store

import (
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
)

// Two admins work at once, or one in two tabs. What is saved is what an admin
// decided on what holds, never a choice made on something replaced since.

func TestAccessChosenOnAnOlderListIsRefused(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	for _, u := range []string{"aylin", "kamran", "leyla"} {
		if _, _, err := s.Invite(u, u); err != nil {
			t.Fatal(err)
		}
	}
	const beta = "beta.e2e.test"
	connectedWith(t, s, beta, Connected, "aylin", "kamran")

	// Kamran is taken off. The other admin's page still shows him, and adds
	// Leyla.
	if _, changed, err := s.SetAccess(beta, []string{"kamran", "aylin"}, []string{"aylin"}); err != nil || !changed {
		t.Fatalf("taking Kamran off: %v, %v", changed, err)
	}
	stale := [][]string{{"aylin", "kamran"}, {}, nil, {"kamran"}, {"aylin", "aylin", "leyla"}}
	for _, was := range stale {
		if _, changed, err := s.SetAccess(beta, was, []string{"aylin", "kamran", "leyla"}); !errors.Is(err, ErrStale) || changed {
			t.Fatalf("saved over %v: %v, %v", was, changed, err)
		}
	}
	if c := mustConnection(t, s, beta); !slices.Equal(c.People, []string{"aylin"}) {
		t.Fatalf("a refused choice was saved: %v", c.People)
	}
	// The list as it is, which a double click asks for again, is no change,
	// whatever the page showed.
	for _, was := range stale {
		if c, changed, err := s.SetAccess(beta, was, []string{"aylin", "aylin"}); err != nil || changed || !slices.Equal(c.People, []string{"aylin"}) {
			t.Fatalf("the same over %v: %v, %v, %v", was, c.People, changed, err)
		}
	}
}

func TestPartnersChosenOnAnOlderPageAreRefused(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	code, _, err := s.Invite("kamran", "Kamran")
	if err != nil {
		t.Fatal(err)
	}
	const beta, gamma = "beta.e2e.test", "gamma.e2e.test"
	connectedWith(t, s, beta, Connected, "kamran")
	connectedWith(t, s, gamma, Outgoing)
	if changed, err := s.SetPartners("kamran", []string{beta}, nil); err != nil || !slices.Equal(changed, []string{beta}) {
		t.Fatalf("taking Kamran off: %v, %v", changed, err)
	}
	created := mustPerson(t, s, "kamran").Created

	if changed, err := s.SetPartners("kamran", []string{beta}, []string{beta, gamma}); !errors.Is(err, ErrStale) || len(changed) != 0 {
		t.Fatalf("saved over an older page: %v, %v", changed, err)
	}
	// A renewed invite with such a choice is not made: the old one still works.
	if code, _, _, err := s.RenewInvite("kamran", "Kamran Əliyev", created, []string{beta}, []string{beta}); !errors.Is(err, ErrStale) || code != "" {
		t.Fatalf("an invite was made over an older page: %q, %v", code, err)
	}
	for _, d := range []string{beta, gamma} {
		if c := mustConnection(t, s, d); len(c.People) != 0 {
			t.Fatalf("%s allows %v", d, c.People)
		}
	}
	if p := mustPerson(t, s, "kamran"); p.Name != "Kamran" {
		t.Fatalf("a refused renewal renamed the person: %q", p.Name)
	}
	if _, _, err := s.Redeem(Join{Code: code, Label: "laptop", AuthKey: "k"}, func(*proto.DeviceCert) {}); err != nil {
		t.Fatalf("the invite before a refused renewal: %v", err)
	}
	// The same choice again is no change, whatever the page showed.
	if changed, err := s.SetPartners("kamran", []string{beta, gamma}, nil); err != nil || len(changed) != 0 {
		t.Fatalf("the same: %v, %v", changed, err)
	}

	// Renewing without a partner list leaves the partners and asks nothing.
	if _, _, err := s.Invite("leyla", "Leyla"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetPartners("leyla", nil, []string{gamma}); err != nil {
		t.Fatal(err)
	}
	if _, _, changed, err := s.RenewInvite("leyla", "Leyla", mustPerson(t, s, "leyla").Created, nil, nil); err != nil || len(changed) != 0 {
		t.Fatalf("a renewal without a list: %v, %v", changed, err)
	}
	if _, _, changed, err := s.RenewInvite("leyla", "Leyla", mustPerson(t, s, "leyla").Created, []string{gamma}, []string{beta}); err != nil || len(changed) != 2 {
		t.Fatalf("a renewal on the list as it is: %v, %v", changed, err)
	}
}

func TestRetentionChosenOnAnOlderPageIsRefused(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	month, forever := Retention{Days: 30}, Retention{}
	if changed, err := s.SetRetention(forever, month); err != nil || !changed {
		t.Fatal(changed, err)
	}
	// Another admin lifts the limit; the first page still shows 30 days.
	if changed, err := s.SetRetention(month, forever); err != nil || !changed {
		t.Fatal(changed, err)
	}
	for _, next := range []Retention{{Days: 30, EraseOnRemoval: true}, {Days: 90}, {Days: 7}} {
		if changed, err := s.SetRetention(month, next); !errors.Is(err, ErrStale) || changed {
			t.Fatalf("%+v saved over an older page: %v, %v", next, changed, err)
		}
	}
	// Either half alone is enough to be another choice.
	if _, err := s.SetRetention(Retention{EraseOnRemoval: true}, month); !errors.Is(err, ErrStale) {
		t.Fatalf("saved over another erase choice: %v", err)
	}
	if r := s.Retention(); r != forever {
		t.Fatalf("a refused choice was saved: %+v", r)
	}
	if changed, err := s.SetRetention(month, forever); err != nil || changed {
		t.Fatalf("the choice that holds: %v, %v", changed, err)
	}

	// Of many decided on the same page, exactly one is saved.
	var saved atomic.Int32
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			next := Retention{Days: RetentionDays[1+i%5], EraseOnRemoval: i >= 5}
			switch changed, err := s.SetRetention(forever, next); {
			case err == nil && changed:
				saved.Add(1)
			case err != nil && !errors.Is(err, ErrStale):
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := saved.Load(); n != 1 {
		t.Fatalf("%d choices were saved over one page", n)
	}
}

func TestRemovingSomeoneKeepsToWhatTheAdminWasTold(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	joinAs(t, s, "aylin", "Aylin")
	joinAs(t, s, "murad", "Murad")
	// The admin read that the conversations stay; erasing was chosen since.
	if _, err := s.SetRetention(Retention{}, Retention{EraseOnRemoval: true}); err != nil {
		t.Fatal(err)
	}
	if _, left, err := s.Remove("aylin", "admin", false); !errors.Is(err, ErrStale) || left {
		t.Fatalf("removed someone against what was said: %v, %v", left, err)
	}
	if p := mustPerson(t, s, "aylin"); p.State != Active || len(p.Devices) != 1 {
		t.Fatalf("a refused removal changed %+v", p)
	}
	if _, err := s.Departure("aylin"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a refused removal is recorded: %v", err)
	}
	if d, left, err := s.Remove("aylin", "admin", true); err != nil || !left || !d.Erase {
		t.Fatalf("as said: %+v, %v, %v", d, left, err)
	}
	if _, err := s.SetRetention(Retention{EraseOnRemoval: true}, Retention{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Remove("murad", "admin", true); !errors.Is(err, ErrStale) {
		t.Fatalf("the other way round: %v", err)
	}
	// Someone only invited has no conversations to say anything about.
	if _, _, err := s.Invite("nigar", "Nigar"); err != nil {
		t.Fatal(err)
	}
	if _, left, err := s.Remove("nigar", "admin", true); err != nil || left {
		t.Fatalf("someone only invited: %v, %v", left, err)
	}
}

func TestAPartnerIsEndedOnlyAsItWasSeen(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	at := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return at })
	const beta = "beta.example.com"
	joinAs(t, s, "aylin", "Aylin")
	connectedWith(t, s, beta, Connected, "aylin")
	if err := s.Hold(beta, []proto.Envelope{{ID: "m1", From: "aylin@alpha.e2e.test", To: "kamran@" + beta}}); err != nil {
		t.Fatal(err)
	}
	is := func(state string) func(Connection) bool {
		return func(c Connection) bool { return c.State == state }
	}
	for _, state := range []string{Outgoing, Incoming, KeyChanged, ""} {
		if c, err := s.DisconnectIf(beta, is(state)); !errors.Is(err, ErrStale) || c.State != Connected {
			t.Fatalf("seen as %q: %+v, %v", state, c, err)
		}
	}
	if _, err := s.Decline(beta); !errors.Is(err, ErrStale) {
		t.Fatalf("declining a partner: %v", err)
	}
	// Nothing of it went: the partner, who may write, or the mail that waits.
	if c := mustConnection(t, s, beta); c.State != Connected || !c.Allows("aylin") || !s.Holds(beta) {
		t.Fatalf("a refused end changed %+v, mail waits: %v", c, s.Holds(beta))
	}
	if keys, err := s.EndedKeys(beta); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a refused end kept keys as ended: %v, %v", keys, err)
	}
	if s.Declined(Owner(beta)) != 0 {
		t.Fatal("a refused end declined the owner")
	}
	if c, err := s.DisconnectIf(beta, is(Connected)); err != nil || c.Domain != beta || c.State != Connected {
		t.Fatalf("as seen: %+v, %v", c, err)
	}
	if _, err := s.Connection(beta); !errors.Is(err, ErrNotFound) || s.Holds(beta) {
		t.Fatalf("the partner stayed: %v", err)
	}
	if _, err := s.DisconnectIf(beta, is(Connected)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("twice: %v", err)
	}
}
