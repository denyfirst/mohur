package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	bolt "go.etcd.io/bbolt"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

type reportRow struct {
	ID         string `json:"id"`
	From       string `json:"from"`
	FromName   string `json:"fromName"`
	FromLeft   int64  `json:"fromLeft"`
	About      string `json:"about"`
	AboutName  string `json:"aboutName"`
	AboutOrg   string `json:"aboutOrg"`
	AboutHere  bool   `json:"aboutHere"`
	AboutLeft  int64  `json:"aboutLeft"`
	Stands     string `json:"stands"`
	Reason     string `json:"reason"`
	ReasonText string `json:"reasonText"`
	Note       string `json:"note"`
	Closed     int64  `json:"closed"`
	ClosedBy   string `json:"closedBy"`
}

func (o *org) reports() []reportRow {
	o.lab.t.Helper()
	var out struct {
		Reports  []reportRow `json:"reports"`
		Damaged  *int        `json:"damaged"`
		MostOpen int         `json:"mostOpen"`
	}
	o.adminCall("reports", nil, &out, 200)
	if out.Damaged == nil || *out.Damaged != 0 || out.MostOpen != store.MaxOpenFrom {
		o.lab.t.Fatalf("beside the reports: %+v", out)
	}
	return out.Reports
}

func (o *org) openReportCount() int {
	o.lab.t.Helper()
	var st struct {
		OpenReports int `json:"openReports"`
	}
	o.adminCall("state", nil, &st, 200)
	return st.OpenReports
}

func (d *device) report(about, reason, note string, want int) string {
	d.org.lab.t.Helper()
	var res struct {
		ID string `json:"id"`
	}
	d.call("POST", "/api/v1/report", map[string]any{"about": about, "reason": reason, "note": note}, &res, want)
	return res.ID
}

// row returns the one report about someone.
func (o *org) reportAbout(address string) reportRow {
	o.lab.t.Helper()
	list := slices.DeleteFunc(o.reports(), func(r reportRow) bool { return r.About != address })
	if len(list) != 1 {
		o.lab.t.Fatalf("%d reports about %s", len(list), address)
	}
	return list[0]
}

// refusedReport is what a person is told when a report is refused.
func (d *device) refusedReport(about, note string, want int) string {
	d.org.lab.t.Helper()
	b, _ := json.Marshal(map[string]any{"about": about, "reason": "abuse", "note": note})
	user, _, _ := strings.Cut(d.address, "@")
	w := httptest.NewRecorder()
	d.org.srv.report(w, jsonPost(string(b)), clientSession{user: user, device: d.id})
	var p Problem
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || w.Code != want {
		d.org.lab.t.Fatalf("a report about %s: %d %s, want %d", about, w.Code, w.Body, want)
	}
	return p.Error
}

func TestReportsReachOnlyTheReportersAdmin(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	connect(t, alpha, beta)
	aylin := alpha.join(alpha.inviteFor("aylin", "Aylin Məmmədova", "beta.e2e.test"), 200)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	kamran := beta.join(beta.inviteFor("kamran", "Kamran", "alpha.e2e.test"), 200)
	// Alpha learns Beta's names. Kamran's invite and join each tell Alpha,
	// and a fresh read joins one already running, which may have begun
	// before he joined; so first let those notices and their reads end.
	quiet(t, alpha, beta)
	aylin.contacts(true)

	note := "Keeps sending me offers.\nI asked him to stop."
	id := aylin.report(kamran.address, "spam", "  "+note+"  ", 200)
	murad.report(aylin.address, "abuse", "", 200)
	if len(id) != 32 {
		t.Fatalf("report id %q", id)
	}
	if n := alpha.openReportCount(); n != 2 {
		t.Fatalf("open reports on Alpha: %d", n)
	}
	got := alpha.reports()
	if len(got) != 2 {
		t.Fatalf("Alpha's reports: %+v", got)
	}
	var partner, colleague reportRow
	for _, r := range got {
		if r.About == kamran.address {
			partner = r
		} else {
			colleague = r
		}
	}
	if partner.ID != id || partner.From != "aylin" || partner.FromName != "Aylin Məmmədova" || partner.AboutName != "Kamran" ||
		partner.AboutOrg != "Beta LLC" || partner.AboutHere || partner.Stands != "there" || partner.ReasonText != "Spam" || partner.Note != note {
		t.Fatalf("report about a partner's person: %+v", partner)
	}
	if colleague.About != aylin.address || !colleague.AboutHere || colleague.Stands != "there" || colleague.Note != "" || colleague.ReasonText != "Harassment or abuse" {
		t.Fatalf("report about a colleague: %+v", colleague)
	}
	// The partner, and the person reported, hear nothing of it.
	if got := beta.reports(); len(got) != 0 || beta.openReportCount() != 0 {
		t.Fatalf("Beta sees Alpha's reports: %+v", got)
	}

	// Handling a report: once, by an existing id.
	alpha.adminCall("reports/close", map[string]any{"ids": []string{id}}, nil, 200)
	alpha.adminCall("reports/close", map[string]any{"ids": []string{id}}, nil, 409)
	alpha.adminCall("reports/close", map[string]any{"ids": []string{strings.Repeat("0", 32)}}, nil, 404)
	alpha.adminCall("reports/close", map[string]any{"ids": []string{colleague.ID, "short"}}, nil, 400)
	alpha.adminCall("reports/close", map[string]any{"ids": slices.Repeat([]string{colleague.ID}, store.MaxOpenReports+1)}, nil, 400)
	alpha.adminCall("reports/close", map[string]any{"ids": colleague.ID}, nil, 400)
	beta.adminCall("reports/close", map[string]any{"ids": []string{colleague.ID}}, nil, 404)
	// A page from before several were handled at once is told to load again.
	if p := alpha.refused("reports/close", map[string]any{"ids": []string{}}, 400); p.Error != oldPage {
		t.Fatalf("no report chosen: %+v", p)
	}
	if n := alpha.openReportCount(); n != 1 {
		t.Fatalf("open reports after handling one: %d", n)
	}
	for _, r := range alpha.reports() {
		if r.ID == id && (r.Closed == 0 || r.ClosedBy != "admin") {
			t.Fatalf("handled report: %+v", r)
		}
	}
}

func TestReportRefusals(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)

	// Refused attempts count towards the limit too, so the clock moves on a
	// minute before each one here.
	clock := &testClock{t: time.Now()}
	alpha.srv.SetClock(clock.Now)
	defer alpha.srv.SetClock(time.Now)
	for _, c := range []struct{ about, reason, note string }{
		{"", "spam", ""},
		{"not an address", "spam", ""},
		{"Murad@alpha.e2e.test", "spam", ""},
		{murad.address + "\n", "spam", ""},
		{aylin.address, "spam", ""}, // yourself
		{murad.address, "", ""},
		{murad.address, "Spam", ""},
		{murad.address, "hate", ""},
		{murad.address, "other", strings.Repeat("é", 1001)},
		{murad.address, "other", "a" + strings.Repeat("\t", 999) + "b"},
	} {
		clock.Add(time.Minute)
		aylin.report(c.about, c.reason, c.note, 400)
	}
	clock.Add(time.Minute)
	aylin.report(murad.address, "other", strings.Repeat("é", 1000), 200)
	if n := alpha.openReportCount(); n != 1 {
		t.Fatalf("refused reports were stored: %d open", n)
	}

	// Not signed in.
	signedOut := *aylin
	signedOut.token = ""
	signedOut.report(murad.address, "spam", "", 401)

	// Five a minute per person, refused ones included; then the sixth waits,
	// and others are not held up.
	clock.Add(time.Minute)
	for i := 0; i < 5; i++ {
		aylin.report(murad.address, "spam", "", 200)
	}
	aylin.report(murad.address, "spam", "", 429)
	murad.report(aylin.address, "spam", "", 200)
	// Nor does another address give the same person more.
	for i, want := range []int{200, 200, 200, 200, 200, 429, 429} {
		r := jsonPost(`{"about":"aylin@alpha.e2e.test","reason":"spam"}`)
		r.RemoteAddr = fmt.Sprintf("203.0.113.%d:443", i+1)
		w := httptest.NewRecorder()
		if alpha.srv.report(w, r, clientSession{user: "murad2"}); w.Code != want {
			t.Fatalf("report %d from another address: %d %s", i+1, w.Code, w.Body)
		}
	}

	// The admin pages refuse cross-site calls to reports.
	for _, path := range []string{"/admin/api/reports", "/admin/api/reports/close"} {
		method := "GET"
		var body *bytes.Reader
		if strings.HasSuffix(path, "close") {
			method, body = "POST", bytes.NewReader([]byte(`{"id":"`+strings.Repeat("0", 32)+`"}`))
		} else {
			body = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(method, alpha.url(path), body)
		req.Header.Set("X-Mohur", "1")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://evil.e2e.test")
		alpha.do(req, nil, 403)
	}
}

// A person reports only someone who can write with them: a colleague, also one
// who left, or someone at a partner their admin lets them write with (C77).
func TestAReportIsAboutSomeoneWhoCanWriteWithYou(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	alpha.invite("leyla", "Leyla") // not joined yet
	const kamran = "kamran@beta.e2e.test"
	clock := &testClock{t: time.Now()}
	for _, o := range []*org{alpha, beta} {
		o.srv.SetClock(clock.Now)
		o.st.SetClock(clock.Now)
	}
	refused := func(when, about, why string) {
		t.Helper()
		clock.Add(time.Minute)
		if got := aylin.refusedReport(about, "", 403); !strings.Contains(got, why) {
			t.Fatalf("%s: %q", when, got)
		}
	}
	taken := func(about string) {
		t.Helper()
		clock.Add(time.Minute)
		aylin.report(about, "abuse", "", 200)
	}
	const noOne, notConnected, cannot = "No one at Alpha LLC", "not connected with ", "cannot write to each other now"
	refused("no one here", "ghost@alpha.e2e.test", noOne)
	refused("invited, not joined", "leyla@alpha.e2e.test", noOne)
	refused("a stranger", "ceo@competitor.com", notConnected+"competitor.com")
	refused("not connected yet", kamran, notConnected+"beta.e2e.test")
	alpha.adminCall("partners/connect", map[string]any{"domain": beta.domain}, nil, 200)
	refused("asked only", kamran, notConnected)
	beta.adminCall("partners/accept", map[string]any{"domain": alpha.domain}, nil, 200)
	quiet(t, alpha, beta)
	refused("connected, but not chosen", kamran, cannot)
	if n := alpha.openReportCount(); n != 0 {
		t.Fatalf("refused reports were stored: %d open", n)
	}

	alpha.access(beta.domain, []string{"aylin"}, 200)
	taken(kamran) // Beta has not chosen him for us, or no longer does
	alpha.adminCall("people/remove", map[string]any{"username": "murad", "erase": false}, nil, 200)
	taken(murad.address)
	// A changed key pauses the partner; its admin has yet to decide on it.
	if err := alpha.st.KeyMismatch(proto.OrgDoc{Domain: beta.domain, Name: "Beta LLC", Server: beta.server, Key: "another"}); err != nil {
		t.Fatal(err)
	}
	taken("nigar@beta.e2e.test")
	alpha.adminCall("partners/remove", map[string]any{"domain": beta.domain, "state": store.KeyChanged}, nil, 200)
	refused("disconnected", kamran, notConnected)
	if n := alpha.openReportCount(); n != 3 {
		t.Fatalf("%d reports taken", n)
	}
}

// The Reports page says how the two stand now, so it offers nothing that no
// longer helps (C80).
func TestAReportSaysHowThePersonStandsNow(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	connect(t, alpha, beta)
	aylin := alpha.join(alpha.inviteFor("aylin", "Aylin", "beta.e2e.test"), 200)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	kamran := beta.join(beta.inviteFor("kamran", "Kamran", "alpha.e2e.test"), 200)
	const nigar, ghost = "nigar@beta.e2e.test", "ghost@alpha.e2e.test"
	quiet(t, alpha, beta)
	// Beta's list was never read, so nothing is said of who is on it.
	if err := alpha.st.DropDirectory(beta.domain); err != nil {
		t.Fatal(err)
	}
	beta.gate.Store(gateCut)
	aylin.report(nigar, "spam", "", 200)
	if r := alpha.reportAbout(nigar); r.Stands != "there" || r.AboutName != "" || r.AboutOrg != "Beta LLC" {
		t.Fatalf("at a partner whose list was not read: %+v", r)
	}
	beta.gate.Store(0)
	quiet(t, alpha, beta)
	aylin.contacts(true)
	aylin.report(kamran.address, "spam", "", 200)
	murad.report(aylin.address, "spam", "", 200)
	aylin.report(murad.address, "spam", "", 200)
	// One from before reports about no one were refused.
	if _, err := alpha.st.AddReport(store.Report{From: "aylin", About: ghost, Reason: "spam"}); err != nil {
		t.Fatal(err)
	}
	stands := func(about, want string, left bool) reportRow {
		t.Helper()
		r := alpha.reportAbout(about)
		if r.Stands != want || (r.AboutLeft != 0) != left {
			t.Fatalf("%s: %+v, want %s", about, r, want)
		}
		return r
	}
	stands(nigar, "none", false)
	stands(kamran.address, "there", false)
	stands(murad.address, "there", false)
	stands(ghost, "none", false)

	alpha.adminCall("people/remove", map[string]any{"username": "murad", "erase": false}, nil, 200)
	beta.adminCall("people/remove", map[string]any{"username": "kamran", "erase": false}, nil, 200)
	quiet(t, alpha, beta)
	aylin.contacts(true)
	if r := stands(murad.address, "left", true); r.AboutName != "Murad" || !r.AboutHere {
		t.Fatalf("someone who left: %+v", r)
	}
	if r := stands(kamran.address, "left", true); r.AboutName != "Kamran" || r.AboutHere {
		t.Fatalf("someone who left a partner: %+v", r)
	}
	// Whoever reported and left since is still named, and their report stays.
	if r := stands(aylin.address, "there", false); r.FromName != "Murad" || r.FromLeft == 0 || r.Closed != 0 {
		t.Fatalf("from someone who left: %+v", r)
	}
	alpha.adminCall("partners/remove", map[string]any{"domain": beta.domain, "state": store.Connected}, nil, 200)
	stands(kamran.address, "ended", false)
	stands(nigar, "ended", false)
}

// One person's open reports are limited, and an admin handles them all in one
// press: those the page showed, and none that came since (S16).
func TestAllOfOnePersonsReportsAreHandledAtOnce(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	clock := &testClock{t: time.Now()}
	alpha.srv.SetClock(clock.Now)
	for range store.MaxOpenFrom {
		clock.Add(time.Minute)
		murad.report(aylin.address, "spam", "", 200)
	}
	clock.Add(time.Minute)
	if why := murad.refusedReport(aylin.address, "", 409); !strings.Contains(why, "20 open reports from you") {
		t.Fatalf("over one person's limit: %q", why)
	}
	aylin.report(murad.address, "abuse", "", 200)
	alpha.adminCall("people/remove", map[string]any{"username": "murad", "erase": false}, nil, 200)

	var shown []string
	for _, r := range alpha.reports() {
		if r.From == "murad" {
			shown = append(shown, r.ID)
		}
	}
	late, err := alpha.st.AddReport(store.Report{From: "aylin", About: murad.address, Reason: "spam"})
	if err != nil {
		t.Fatal(err)
	}
	var res struct {
		Handled int `json:"handled"`
	}
	alpha.adminCall("reports/close", map[string]any{"ids": shown}, &res, 200)
	if n := alpha.openReportCount(); res.Handled != store.MaxOpenFrom || n != 2 {
		t.Fatalf("%d handled, %d open", res.Handled, n)
	}
	for _, r := range alpha.reports() {
		if (r.From == "murad") != (r.Closed != 0) || r.ID == late.ID && r.Closed != 0 {
			t.Fatalf("after handling Murad's: %+v", r)
		}
	}
}

// notes are what a person may paste, and what the admin sees of it (C76).
var notes = []struct{ in, want string }{
	{"  He wrote:\n\n  stop.  ", "He wrote:\n\n  stop."},
	{"Item\tPrice\r\nPen\t2\rInk\t3", "Item\tPrice\nPen\t2\nInk\t3"},
	{"one\vtwo\fthree\u0085four\u2028five\u2029six", "one\ntwo\nthree\nfour\nfive\nsix"},
	{"bell\a, nul\x00, escape\x1b[31m, delete\x7f, c1\u0090", "bell, nul, escape[31m, delete, c1"},
	{"invoice\u202efdp.exe\u202c", "invoicefdp.exe"},
	{"\u2066a\u2067b\u2068c\u2069\u202ad\u202be\u202df", "abcdef"},
	// What scripts and emoji are written with stays.
	{"👩\u200d💻 می\u200cخواهم \u200fשלום\u200e", "👩\u200d💻 می\u200cخواهم \u200fשלום\u200e"},
	{"\u202e\a", ""},
}

func TestANoteIsPlainTextInTheOrderItWasWritten(t *testing.T) {
	for _, c := range notes {
		if got, ok := cleanNote(c.in); !ok || got != c.want {
			t.Errorf("%q: %q, %v, want %q", c.in, got, ok, c.want)
		}
	}
	if _, ok := cleanNote(strings.Repeat("é", maxReportNote) + "\u202e\r\n"); !ok {
		t.Error("what is taken out counted")
	}
	if _, ok := cleanNote(strings.Repeat("é", maxReportNote+1)); ok {
		t.Error("a note that is too long was taken")
	}

	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	aylin.report(murad.address, "other", notes[1].in, 200)
	if r := alpha.reportAbout(murad.address); r.Note != notes[1].want {
		t.Fatalf("shown to the admin: %q", r.Note)
	}
	// One stored before notes were cleaned is cleaned as it is shown.
	if _, err := alpha.st.AddReport(store.Report{From: "murad", About: aylin.address, Reason: "other", Note: notes[4].in}); err != nil {
		t.Fatal(err)
	}
	if r := alpha.reportAbout(aylin.address); r.Note != notes[4].want {
		t.Fatalf("an older note: %q", r.Note)
	}
	// The person hears what is wrong with one that is too long.
	if why := aylin.refusedReport(murad.address, strings.Repeat("a", 1001), 400); why != "The note can be up to 1,000 characters." {
		t.Fatalf("too long: %q", why)
	}
}

func FuzzANoteIsPlainText(f *testing.F) {
	for _, c := range notes {
		f.Add(c.in)
	}
	f.Fuzz(func(t *testing.T, in string) {
		got, _ := cleanNote(in)
		if again, _ := cleanNote(got); again != got {
			t.Fatalf("%q cleaned again: %q", got, again)
		}
		if strings.ContainsFunc(got, func(r rune) bool { return r != '\n' && r != '\t' && unicode.IsControl(r) || proto.Reorders(r) }) {
			t.Fatalf("%q: %q", in, got)
		}
	})
}

// What a damaged database costs is said: on the page, in the log, and never as
// no reports at all (C75).
func TestDamagedReportsAreSaid(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "instance.key")
	st, err := store.Open(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := st.AddReport(store.Report{From: "aylin", About: "murad@alpha.e2e.test", Reason: "spam", Note: "A note."}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	// One record is cut short, and the note of another is overwritten.
	db, err := bolt.Open(filepath.Join(dir, "mohur.db"), 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		b, i := tx.Bucket([]byte("reports")), 0
		changed := map[string][]byte{}
		_ = b.ForEach(func(k, v []byte) error {
			switch i++; i {
			case 1:
				changed[string(k)] = bytes.Clone(v[:20])
			case 2:
				var rec map[string]any
				_ = json.Unmarshal(v, &rec)
				rec["note"] = "AAAA"
				changed[string(k)], _ = json.Marshal(rec)
			}
			return nil
		})
		for k, v := range changed {
			if err := b.Put([]byte(k), v); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err = store.Open(dir, key); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	logs := &logBuffer{}
	s := New(st, nil, slog.New(slog.NewTextHandler(logs, nil)))
	w := httptest.NewRecorder()
	s.reportsList(w, nil, "admin")
	var out struct {
		Reports []struct {
			Note     string `json:"note"`
			NoteLost bool   `json:"noteLost"`
		} `json:"reports"`
		Damaged int `json:"damaged"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 || out.Damaged != 1 || len(out.Reports) != 2 {
		t.Fatalf("%d %s, %v", w.Code, w.Body, err)
	}
	lost := 0
	for _, r := range out.Reports {
		if r.NoteLost != (r.Note == "") {
			t.Fatalf("a note: %+v", r)
		}
		if r.NoteLost {
			lost++
		}
	}
	if lost != 1 || s.openReports() != 2 || !strings.Contains(logs.String(), "their records are damaged") {
		t.Fatalf("%d notes lost, %d open; the log: %s", lost, s.openReports(), logs)
	}
}
