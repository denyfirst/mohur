package store

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

// reportsOf returns the reports of s, none of them damaged.
func reportsOf(t *testing.T, s *Store) []Report {
	t.Helper()
	list, damaged, err := s.Reports()
	if err != nil || damaged != 0 {
		t.Fatalf("reports: %d damaged, %v", damaged, err)
	}
	return list
}

// openCount checks that the count agrees with the list.
func openCount(t *testing.T, s *Store) int {
	t.Helper()
	list, _, err := s.Reports()
	n, cerr := s.OpenReports()
	in := 0
	for _, r := range list {
		if r.Closed == 0 {
			in++
		}
	}
	if err != nil || cerr != nil || n != in {
		t.Fatalf("%d open counted, %d listed: %v, %v", n, in, err, cerr)
	}
	return n
}

// pile stores n open reports from one person as a server before the limit for
// each person would have, and returns their IDs.
func pile(t *testing.T, s *Store, from string, n int) []string {
	t.Helper()
	ids := make([]string, n)
	if err := s.db.Update(func(tx *bolt.Tx) error {
		for i := range ids {
			ids[i] = fmt.Sprintf("%-26s%06d", from, i)
			if err := put(tx, bucketReports, ids[i], reportRecord{Report: Report{ID: ids[i], From: from, About: "aylin@alpha.e2e.test", Reason: "spam", At: s.now().Unix()}}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return ids
}

func TestReportNotesAreSealedAndReportsCapped(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	now := time.Now()
	s.SetClock(func() time.Time { return now })

	const note = "He keeps sending contract drafts I never asked for."
	r, err := s.AddReport(Report{From: "aylin", About: "kamran@beta.e2e.test", Reason: "spam", Note: note})
	if err != nil || len(r.ID) != 32 || r.At != now.Unix() {
		t.Fatalf("add: %+v, %v", r, err)
	}
	// The note is sealed on disk; the rest is not secret.
	err = s.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(bucketReports).Get([]byte(r.ID))
		if raw == nil || bytes.Contains(raw, []byte("contract drafts")) {
			t.Fatalf("stored record: %q", raw)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if list := reportsOf(t, s); len(list) != 1 || list[0].Note != note || list[0].NoteLost || list[0].From != "aylin" {
		t.Fatalf("read back: %+v", list)
	}
	// A sealed note moved to another report does not open, and costs nothing
	// but itself.
	other, _ := s.AddReport(Report{From: "murad", About: "aylin@alpha.e2e.test", Reason: "other"})
	_ = s.db.Update(func(tx *bolt.Tx) error {
		a, _ := get[reportRecord](tx, bucketReports, r.ID)
		b, _ := get[reportRecord](tx, bucketReports, other.ID)
		b.Note = a.Note
		return put(tx, bucketReports, other.ID, b)
	})
	for _, x := range reportsOf(t, s) {
		if want := x.ID == other.ID; x.NoteLost != want || (x.Note == note) == want {
			t.Fatalf("a note moved between reports: %+v", x)
		}
	}

	// Closing: once, and only an existing report.
	if n, err := s.CloseReports([]string{r.ID}, "admin"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := s.CloseReports([]string{r.ID}, "admin"); !errors.Is(err, ErrRefused) || n != 0 {
		t.Fatalf("closed twice: %d, %v", n, err)
	}
	if n, err := s.CloseReports([]string{"nope"}, "admin"); !errors.Is(err, ErrNotFound) || n != 0 {
		t.Fatalf("unknown report: %d, %v", n, err)
	}

	// Open reports are capped; a handled one does not count.
	for i := 0; openCount(t, s) < MaxOpenReports; i++ { // "other" is already open
		pile(t, s, fmt.Sprintf("p%d", i), min(MaxOpenFrom, MaxOpenReports-openCount(t, s)))
	}
	if _, err := s.AddReport(Report{From: "aylin", About: "murad@alpha.e2e.test", Reason: "spam"}); !errors.Is(err, ErrFull) {
		t.Fatalf("over the cap: %v", err)
	}

	// Handling one frees a place. Handled reports go after ReportKeep; the
	// one just handled and every open one stay.
	now = now.Add(ReportKeep + time.Hour)
	if _, err := s.CloseReports([]string{other.ID}, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddReport(Report{From: "aylin", About: "murad@alpha.e2e.test", Reason: "spam"}); err != nil {
		t.Fatalf("after handling one: %v", err)
	}
	list := reportsOf(t, s)
	for _, x := range list {
		if x.ID == r.ID {
			t.Fatal("a report handled long ago was kept")
		}
	}
	if open := openCount(t, s); open != MaxOpenReports || len(list) != MaxOpenReports+1 || list[len(list)-1].ID != other.ID {
		t.Fatalf("%d reports kept (%d open), want %d with the handled one last", len(list), open, MaxOpenReports+1)
	}
}

// One person's open reports are limited, and take no one else's place, not
// even a pile from before there was a limit for each (S16).
func TestOnePersonCannotKeepOthersFromReporting(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	add := func(from string) (string, error) {
		r, err := s.AddReport(Report{From: from, About: "kamran@beta.e2e.test", Reason: "spam"})
		return r.ID, err
	}
	first, _ := add("murad")
	for i := 1; i < MaxOpenFrom; i++ {
		if _, err := add("murad"); err != nil {
			t.Fatalf("report %d: %v", i+1, err)
		}
	}
	if _, err := add("murad"); !errors.Is(err, ErrOwnReports) {
		t.Fatalf("over one person's limit: %v", err)
	}
	if _, err := add("aylin"); err != nil {
		t.Fatalf("someone else: %v", err)
	}
	if _, err := s.CloseReports([]string{first}, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := add("murad"); err != nil {
		t.Fatalf("after one was handled: %v", err)
	}
	if _, err := add("murad"); !errors.Is(err, ErrOwnReports) {
		t.Fatalf("over the limit again: %v", err)
	}

	old := pile(t, s, "older", MaxOpenReports)
	if _, err := add("older"); !errors.Is(err, ErrOwnReports) {
		t.Fatalf("one more on the pile: %v", err)
	}
	if _, err := add("aylin"); err != nil {
		t.Fatalf("beside a pile from before: %v", err)
	}
	// The whole pile is handled in one step, and nothing else with it.
	before := openCount(t, s)
	if n, err := s.CloseReports(old, "admin"); err != nil || n != MaxOpenReports || openCount(t, s) != before-n {
		t.Fatalf("the pile: %d handled, %v, %d open of %d", n, err, openCount(t, s), before)
	}
	if _, err := add("older"); err != nil {
		t.Fatalf("after the pile was handled: %v", err)
	}
}

// Handling several takes those still open, and says nothing was when none is.
func TestReportsAreHandledTogether(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	now := time.Now()
	s.SetClock(func() time.Time { return now })
	ids := pile(t, s, "murad", 4)
	if n, err := s.CloseReports(ids[:1], "first"); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	now = now.Add(time.Hour)
	if n, err := s.CloseReports(append([]string{strings.Repeat("0", 32)}, ids[:3]...), "second"); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	for _, r := range reportsOf(t, s) {
		want := map[string]string{ids[0]: "first", ids[1]: "second", ids[2]: "second"}[r.ID]
		if r.ClosedBy != want || (r.Closed == 0) != (want == "") || want == "first" && r.Closed == now.Unix() {
			t.Fatalf("%s: %+v, want %q", r.ID, r, want)
		}
	}
	if n, err := s.CloseReports(ids[:3], "third"); n != 0 || !errors.Is(err, ErrRefused) {
		t.Fatalf("all handled before: %d, %v", n, err)
	}
}

// One damaged record keeps no one from reporting, hides no other report and
// is told of (C75).
func TestADamagedReportCostsOnlyItself(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	good, err := s.AddReport(Report{From: "aylin", About: "kamran@beta.e2e.test", Reason: "spam", Note: "A note."})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketReports)
		whole := b.Get([]byte(good.ID))
		for k, v := range map[string][]byte{"cut": whole[:len(whole)/2], "empty": []byte("{}"), "misplaced": whole} {
			if err := b.Put([]byte(k), v); err != nil {
				return err
			}
		}
		return nil
	})
	check := func(when string, want int) {
		t.Helper()
		list, damaged, err := s.Reports()
		if err != nil || damaged != 3 || len(list) != want {
			t.Fatalf("%s: %d reports, %d damaged, %v", when, len(list), damaged, err)
		}
		if n := openCount(t, s); n != want {
			t.Fatalf("%s: %d open", when, n)
		}
	}
	check("damaged", 1)
	if _, err := s.AddReport(Report{From: "aylin", About: "kamran@beta.e2e.test", Reason: "spam"}); err != nil {
		t.Fatalf("a new report beside damaged ones: %v", err)
	}
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	check("after a new one and the sweep", 2)
	if n, err := s.CloseReports([]string{good.ID}, "admin"); n != 1 || err != nil {
		t.Fatal(n, err)
	}
}

// A handled report goes ReportKeep after it was handled, by the server's
// regular sweep, even when no new report comes. Open ones stay, and so does
// one handled since; a record that does not read stops nothing.
func TestHandledReportsGoWithTheSweep(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	now := time.Now()
	s.SetClock(func() time.Time { return now })
	add := func() Report {
		r, err := s.AddReport(Report{From: "aylin", About: "kamran@beta.e2e.test", Reason: "spam", Note: "A note."})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	old, recent, open := add(), add(), add()
	if _, err := s.CloseReports([]string{old.ID}, "admin"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(ReportKeep - time.Hour)
	if _, err := s.CloseReports([]string{recent.ID}, "admin"); err != nil {
		t.Fatal(err)
	}
	_ = s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bucketReports).Put([]byte("odd"), []byte("{")) })
	ids := func() []string {
		var out []string
		_ = s.db.View(func(tx *bolt.Tx) error {
			return tx.Bucket(bucketReports).ForEach(func(k, _ []byte) error { out = append(out, string(k)); return nil })
		})
		sort.Strings(out)
		return out
	}
	want := []string{"odd", old.ID, open.ID, recent.ID}
	sort.Strings(want)
	if err := s.Sweep(); err != nil || !slices.Equal(ids(), want) {
		t.Fatalf("before ReportKeep: %v %v", ids(), err)
	}
	now = now.Add(2 * time.Hour)
	want = []string{"odd", open.ID, recent.ID}
	sort.Strings(want)
	if err := s.Sweep(); err != nil || !slices.Equal(ids(), want) {
		t.Fatalf("after ReportKeep: %v %v", ids(), err)
	}
}
