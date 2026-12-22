package store

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/denyfirst/mohur/internal/proto"
)

func TestSetAccessKeepsOnlyRealPeopleWithinTheBound(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, filepath.Join(dir, "instance.key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	c, err := s.Asked(proto.OrgDoc{Domain: "beta.e2e.test", Name: "Beta LLC", Server: "mohur.beta.e2e.test", Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"murad", "aylin"} {
		if _, _, err := s.Invite(u, u); err != nil {
			t.Fatal(err)
		}
	}
	// No one, until chosen.
	if stored, _ := s.Connection("beta.e2e.test"); c.Allows("aylin") || stored.Allows("aylin") || stored.Allows("murad") {
		t.Fatalf("a new partner allows someone: %+v", c)
	}

	c, changed, err := s.SetAccess("beta.e2e.test", nil, []string{"murad", "aylin", "murad"})
	if err != nil || !changed || !slices.Equal(c.People, []string{"aylin", "murad"}) || !c.Allows("aylin") || c.Allows("nigar") {
		t.Fatalf("chosen: %+v, %v", c, err)
	}
	// Past the bound, even with real people, nothing changes.
	many := make([]string, MaxChosen+1)
	for i := range many {
		many[i] = "aylin"
	}
	both := []string{"aylin", "murad"}
	if _, _, err := s.SetAccess("beta.e2e.test", both, many); !errors.Is(err, ErrRefused) {
		t.Fatalf("too many: %v", err)
	}
	if _, changed, err := s.SetAccess("beta.e2e.test", both, []string{"nobody"}); !errors.Is(err, ErrRefused) || changed {
		t.Fatalf("not a person: %v", err)
	}
	if _, _, err := s.SetAccess("gamma.e2e.test", nil, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not a partner: %v", err)
	}
	if c, _ := s.Connection("beta.e2e.test"); !slices.Equal(c.People, []string{"aylin", "murad"}) {
		t.Fatalf("a refused change was saved: %+v", c)
	}
	c, changed, err = s.SetAccess("beta.e2e.test", both, nil)
	if err != nil || !changed || len(c.People) != 0 || c.Allows("aylin") {
		t.Fatalf("no one: %+v, %v", c, err)
	}
}

func TestSetPartnersChangesOnePersonOnEveryList(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, filepath.Join(dir, "instance.key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for _, d := range []string{"beta.e2e.test", "gamma.e2e.test", "delta.e2e.test"} {
		connectedWith(t, s, d, Connected)
	}
	for _, u := range []string{"murad", "aylin"} {
		if _, _, err := s.Invite(u, u); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.SetAccess("delta.e2e.test", nil, []string{"aylin", "murad"}); err != nil {
		t.Fatal(err)
	}
	lists := func() map[string][]string {
		out := map[string][]string{}
		conns, _ := s.Connections()
		for _, c := range conns {
			out[c.Domain] = c.People
		}
		return out
	}

	changed, err := s.SetPartners("murad", []string{"delta.e2e.test"}, []string{"gamma.e2e.test", "beta.e2e.test", "gamma.e2e.test"})
	slices.Sort(changed)
	if err != nil || !slices.Equal(changed, []string{"beta.e2e.test", "delta.e2e.test", "gamma.e2e.test"}) {
		t.Fatalf("changed %v, %v", changed, err)
	}
	got := lists()
	if !slices.Equal(got["beta.e2e.test"], []string{"murad"}) || !slices.Equal(got["gamma.e2e.test"], []string{"murad"}) || !slices.Equal(got["delta.e2e.test"], []string{"aylin"}) {
		t.Fatalf("lists %v", got)
	}
	// The same choice again changes nothing.
	both := []string{"beta.e2e.test", "gamma.e2e.test"}
	if changed, err := s.SetPartners("murad", both, both); err != nil || len(changed) != 0 {
		t.Fatalf("again: %v, %v", changed, err)
	}
	// Unknown people and partners change nothing at all.
	if _, err := s.SetPartners("nobody", nil, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown person: %v", err)
	}
	if _, err := s.SetPartners("murad", both, []string{"beta.e2e.test", "omega.e2e.test"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("unknown partner: %v", err)
	}
	if after := lists(); !slices.Equal(after["beta.e2e.test"], []string{"murad"}) || !slices.Equal(after["gamma.e2e.test"], []string{"murad"}) {
		t.Fatalf("a refused change was saved: %v", after)
	}
	// None: off every list.
	if _, err := s.SetPartners("murad", both, nil); err != nil {
		t.Fatal(err)
	}
	for d, people := range lists() {
		if slices.Contains(people, "murad") {
			t.Fatalf("murad is still on %s", d)
		}
	}
}

// A partner's people are kept only while it is connected with the key they
// were checked with: a read that ends after a removal, a pause for a new key
// or the new key's acceptance puts nothing back.
func TestSetDirectoryKeepsOnlyWhatTheCurrentKeyChecked(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, filepath.Join(dir, "instance.key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	people := []proto.Person{{Address: "kamran@beta.e2e.test", Name: "Kamran"}}
	refused := func(key, why string) {
		t.Helper()
		_ = s.DropDirectory("beta.e2e.test")
		if err := s.SetDirectory("beta.e2e.test", key, s.DirectoryGen("beta.e2e.test"), people); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: %v", why, err)
		}
		if _, _, err := s.Directory("beta.e2e.test"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: the list was kept (%v)", why, err)
		}
	}
	kept := func(key string) {
		t.Helper()
		if err := s.SetDirectory("beta.e2e.test", key, s.DirectoryGen("beta.e2e.test"), people); err != nil {
			t.Fatal(err)
		}
		if got, _, err := s.Directory("beta.e2e.test"); err != nil || len(got) != 1 {
			t.Fatalf("the list was not kept: %v (%v)", got, err)
		}
	}

	refused("k", "not a partner")
	doc := proto.OrgDoc{Domain: "beta.e2e.test", Name: "Beta LLC", Server: "mohur.beta.e2e.test", Key: "k"}
	if _, err := s.Asked(doc); err != nil {
		t.Fatal(err)
	}
	refused("k", "asked, not yet connected")
	if _, err := s.Accept("beta.e2e.test"); err != nil {
		t.Fatal(err)
	}
	refused("other", "another key")
	kept("k")
	if err := s.KeyMismatch(proto.OrgDoc{Domain: "beta.e2e.test", Name: "Beta LLC", Server: "mohur.beta.e2e.test", Key: "new"}); err != nil {
		t.Fatal(err)
	}
	refused("k", "paused for a new key")
	if _, err := s.TrustNewKey("beta.e2e.test", "new"); err != nil {
		t.Fatal(err)
	}
	refused("k", "the old key after the new one was accepted")
	refused("new", "asked again with the new key, not yet connected")
	if _, err := s.Accepted("beta.e2e.test"); err != nil {
		t.Fatal(err)
	}
	kept("new")
	if err := s.Disconnect("beta.e2e.test"); err != nil {
		t.Fatal(err)
	}
	refused("new", "removed")
}

// A change notice marks a partner's people old: they stay for when the
// partner cannot be read, and a read that began before puts nothing back.
func TestADirectoryMarkedOldKeepsItsPeopleAndAnOlderReadPutsNothingBack(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, filepath.Join(dir, "instance.key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	const d = "beta.e2e.test"
	if _, err := s.Asked(proto.OrgDoc{Domain: d, Name: "Beta LLC", Server: "mohur.beta.e2e.test", Key: "k"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Accept(d); err != nil {
		t.Fatal(err)
	}
	before := []proto.Person{{Address: "kamran@beta.e2e.test", Name: "Kamran"}}
	after := []proto.Person{{Address: "leyla@beta.e2e.test", Name: "Leyla"}}
	if err := s.SetDirectory(d, "k", s.DirectoryGen(d), before); err != nil {
		t.Fatal(err)
	}
	// A read begins, then the partner says its people changed.
	began := s.DirectoryGen(d)
	if err := s.StaleDirectory(d); err != nil {
		t.Fatal(err)
	}
	got, fetched, err := s.Directory(d)
	if err != nil || len(got) != 1 || got[0].Name != "Kamran" || fetched.Unix() != 0 {
		t.Fatalf("not kept as old: %v %v (%v)", got, fetched, err)
	}
	if err := s.SetDirectory(d, "k", began, after); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a read from before the notice was kept: %v", err)
	}
	if got, _, _ := s.Directory(d); len(got) != 1 || got[0].Name != "Kamran" {
		t.Fatalf("a read from before the notice changed the list: %v", got)
	}
	if err := s.SetDirectory(d, "k", s.DirectoryGen(d), after); err != nil {
		t.Fatal(err)
	}
	if got, fetched, _ := s.Directory(d); len(got) != 1 || got[0].Name != "Leyla" || fetched.Unix() == 0 {
		t.Fatalf("a read after the notice was not kept: %v %v", got, fetched)
	}
	// Only a partner's list is marked.
	if err := s.StaleDirectory("gamma.e2e.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a stranger's list was marked: %v", err)
	}
	if got, _, err := s.Directory("gamma.e2e.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a stranger's list exists: %v (%v)", got, err)
	}
}
