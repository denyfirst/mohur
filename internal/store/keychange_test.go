package store

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
)

// A partner's key changes when it sets up its server again. What it had is
// paused until our admin accepts the new key, and goes on as it was when the
// earlier key comes back.

// openWithAylin is a store whose aylin can be chosen for partners.
func openWithAylin(t *testing.T) (*Store, func(time.Duration)) {
	t.Helper()
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	joinAs(t, s, "aylin", "Aylin")
	now := time.Now()
	s.SetClock(func() time.Time { return now })
	return s, func(d time.Duration) { now = now.Add(d) }
}

func keyDoc(d, key string) proto.OrgDoc {
	return proto.OrgDoc{Domain: d, Name: d + " " + key, Server: "mohur." + d + "." + key, Key: key}
}

func mustConnection(t *testing.T, s *Store, d string) Connection {
	t.Helper()
	c, err := s.Connection(d)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAPartnerThatAsksWithAnotherKeyIsPausedAndGoesOnWithTheEarlierOne(t *testing.T) {
	s, _ := openWithAylin(t)
	const d = "beta.example.com"
	if _, err := s.Asked(keyDoc(d, "k")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Accept(d); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SetAccess(d, nil, []string{"aylin"}); err != nil {
		t.Fatal(err)
	}
	c, err := s.Asked(keyDoc(d, "new"))
	if err != nil || c.State != KeyChanged || c.Key != "k" || c.NewKey != "new" || c.NewName != d+" new" || c.Paused != Connected {
		t.Fatalf("asked with a new key: %+v, %v", c, err)
	}
	if c, err := s.Asked(keyDoc(d, "newer")); err != nil || c.State != KeyChanged || c.NewKey != "newer" || c.Paused != Connected {
		t.Fatalf("asked with yet another key: %+v, %v", c, err)
	}
	c, err = s.Asked(keyDoc(d, "k"))
	if err != nil || c.State != Connected || c.Key != "k" || c.NewKey != "" || c.NewName != "" || c.NewServer != "" || c.Paused != "" {
		t.Fatalf("asked with the earlier key: %+v, %v", c, err)
	}
	if !slices.Equal(c.People, []string{"aylin"}) {
		t.Fatalf("people chosen: %v", c.People)
	}
}

func TestANewRequestReplacesOneFromOrToAServerThatIsGone(t *testing.T) {
	s, wait := openWithAylin(t)
	const d, ours = "beta.example.com", "gamma.example.com"
	first, err := s.Asked(keyDoc(d, "k"))
	if err != nil {
		t.Fatal(err)
	}
	wait(time.Minute)
	c, err := s.Asked(keyDoc(d, "new"))
	if err != nil || c.State != Incoming || c.Key != "new" || c.Name != d+" new" || c.Created == first.Created || c.NewKey != "" {
		t.Fatalf("their request again with a new key: %+v, %v", c, err)
	}
	// Our request to a server that is gone: theirs takes its place, for our
	// admin to accept.
	if _, err := s.Ask(keyDoc(ours, "k")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SetAccess(ours, nil, []string{"aylin"}); err != nil {
		t.Fatal(err)
	}
	c, err = s.Asked(keyDoc(ours, "new"))
	if err != nil || c.State != Incoming || c.Key != "new" || !slices.Equal(c.People, []string{"aylin"}) {
		t.Fatalf("our request, and theirs with a new key: %+v, %v", c, err)
	}
}

func TestOnlyAConnectionOrOurRequestIsPausedForANewKey(t *testing.T) {
	s, _ := openForRequests(t)
	if _, err := s.Asked(keyDoc("in.example.com", "k")); err != nil {
		t.Fatal(err)
	}
	if err := s.KeyMismatch(keyDoc("in.example.com", "new")); !errors.Is(err, ErrRefused) {
		t.Fatalf("a request to us was paused: %v", err)
	}
	if _, err := s.Ask(keyDoc("out.example.com", "k")); err != nil {
		t.Fatal(err)
	}
	if err := s.KeyMismatch(keyDoc("out.example.com", "new")); err != nil {
		t.Fatal(err)
	}
	if c := mustConnection(t, s, "out.example.com"); c.State != KeyChanged || c.Paused != Outgoing || c.NewKey != "new" {
		t.Fatalf("our request: %+v", c)
	}
	// Paused again with another key, it keeps the state it had.
	if err := s.KeyMismatch(keyDoc("out.example.com", "newer")); err != nil {
		t.Fatal(err)
	}
	if c := mustConnection(t, s, "out.example.com"); c.State != KeyChanged || c.Paused != Outgoing || c.NewKey != "newer" {
		t.Fatalf("our request, paused again: %+v", c)
	}
	if err := s.KeyMismatch(keyDoc("out.example.com", "k")); !errors.Is(err, ErrRefused) {
		t.Fatalf("paused for the key it has: %v", err)
	}
	if err := s.KeyMismatch(keyDoc("none.example.com", "new")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no connection: %v", err)
	}
}

func TestTheEarlierKeyBackGivesBackTheStateItHad(t *testing.T) {
	s, _ := openWithAylin(t)
	if _, err := s.Ask(keyDoc("out.example.com", "k")); err != nil {
		t.Fatal(err)
	}
	connectedWith(t, s, "con.example.com", Connected, "aylin")
	// A connection paused before Paused was kept reads as Connected.
	connectedWith(t, s, "old.example.com", KeyChanged)
	for _, d := range []string{"out.example.com", "con.example.com"} {
		if err := s.KeyMismatch(keyDoc(d, "new")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.KeyBack(keyDoc("out.example.com", "new")); !errors.Is(err, ErrRefused) {
		t.Fatalf("back with the new key: %v", err)
	}
	for d, want := range map[string]string{"out.example.com": Outgoing, "con.example.com": Connected, "old.example.com": Connected} {
		c, err := s.KeyBack(keyDoc(d, "k"))
		if err != nil || c.State != want || c.NewKey != "" || c.Paused != "" || c.Name != d+" k" || c.Server != "mohur."+d+".k" {
			t.Fatalf("%s back: %+v, %v", d, c, err)
		}
	}
	if c := mustConnection(t, s, "con.example.com"); !slices.Equal(c.People, []string{"aylin"}) {
		t.Fatalf("people chosen: %v", c.People)
	}
	if _, err := s.KeyBack(keyDoc("con.example.com", "k")); !errors.Is(err, ErrRefused) {
		t.Fatalf("back when not paused: %v", err)
	}
}

func TestAcceptingANewKeyAsksAgainAndDropsThePeopleKeptUnderTheOld(t *testing.T) {
	s, _ := openWithAylin(t)
	const d = "beta.example.com"
	connectedWith(t, s, d, Connected, "aylin")
	gen := s.DirectoryGen(d)
	if err := s.SetDirectory(d, "k", gen, []proto.Person{{Address: "kamran@" + d, Name: "Kamran"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.KeyMismatch(keyDoc(d, "new")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TrustNewKey(d, "other"); !errors.Is(err, ErrRefused) {
		t.Fatalf("another key accepted: %v", err)
	}
	c, err := s.TrustNewKey(d, "new")
	if err != nil || c.State != Outgoing || c.Key != "new" || c.Name != d+" new" || c.Server != "mohur."+d+".new" || c.NewKey != "" || c.Paused != "" {
		t.Fatalf("accepted: %+v, %v", c, err)
	}
	if !slices.Equal(c.People, []string{"aylin"}) {
		t.Fatalf("people chosen: %v", c.People)
	}
	if people, fetched, _ := s.Directory(d); len(people) != 0 || fetched.Unix() != 0 {
		t.Fatalf("kept under the old key: %v, %v", people, fetched)
	}
	// A read begun before puts nothing back, even once connected.
	if _, err := s.Accepted(d); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDirectory(d, "new", gen, []proto.Person{{Address: "kamran@" + d, Name: "Kamran"}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a read begun before: %v", err)
	}
	if _, err := s.TrustNewKey(d, "new"); !errors.Is(err, ErrRefused) {
		t.Fatalf("accepted twice: %v", err)
	}
}
