package server

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// reportReasons are the reasons a person can give, in the app's words.
var reportReasons = map[string]string{
	"spam":    "Spam",
	"abuse":   "Harassment or abuse",
	"illegal": "Something illegal",
	"other":   "Something else",
}

// maxReportNote is how long a person's note to their admin may be.
const maxReportNote = 1000

// lineEnds are what programs other than ours end a line with, in text that
// was pasted.
var lineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\v", "\n", "\f", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")

// cleanNote makes a note plain text, as the admin will see it. Pasted text can
// hold characters that no one sees, so none of them refuses a note: every end
// of a line becomes a new line, tabs stay, and other control characters and
// those that would show the admin another order are taken out (C76). Only a
// note that is too long is refused.
func cleanNote(note string) (string, bool) {
	note = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) || proto.Reorders(r) {
			return -1
		}
		return r
	}, lineEnds.Replace(note)))
	return note, utf8.RuneCountInString(note) <= maxReportNote
}

// reportsPerMinute is how many reports a person may send in a minute, from
// whatever address and refused ones included.
const reportsPerMinute = 5

// unreportable says why a person may not report someone, or nothing. They may
// report who can write with them: someone here who joined, also when that one
// left since, and anyone at a partner their admin lets them write with, on its
// list now or not (C77).
func (s *Server) unreportable(o store.Org, reporter, user, domain string) string {
	if domain == o.Domain {
		if p, err := s.st.Person(user); err == nil && p.NextDevice > 1 {
			return ""
		}
		if _, err := s.st.Departure(user); err == nil {
			return ""
		}
		return "No one at " + o.Name + " uses Mohur with that address."
	}
	conn, err := s.st.Connection(domain)
	switch {
	case err != nil || conn.State != store.Connected && conn.State != store.KeyChanged:
		return "Your organization is not connected with " + domain + ", so no one there can write to you now. For something from before, tell your admin directly."
	case !conn.Allows(reporter):
		return "You and the people of " + conn.Name + " cannot write to each other now. For something from before, tell your admin directly."
	}
	return ""
}

// report lets a person tell their own admin about someone they talk to. It
// carries a reason and the person's own words; the messages themselves stay
// encrypted between the two people and are never sent.
func (s *Server) report(w http.ResponseWriter, r *http.Request, c clientSession) {
	s.mu.Lock()
	now := s.limits.take("report|"+c.user, s.now(), reportsPerMinute, s.log)
	s.mu.Unlock()
	if !now {
		fail(w, http.StatusTooManyRequests, "Too many reports at once. Try again in a minute.")
		return
	}
	var in struct {
		About  string `json:"about"`
		Reason string `json:"reason"`
		Note   string `json:"note"`
	}
	if readJSON(r, 16<<10, &in) != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	o, _, ok := s.org()
	if !ok {
		fail(w, http.StatusServiceUnavailable, "Refused.")
		return
	}
	user, domain, err := proto.Address(in.About)
	if err != nil {
		fail(w, http.StatusBadRequest, "Choose someone from your list.")
		return
	}
	if in.About == c.user+"@"+o.Domain {
		fail(w, http.StatusBadRequest, "You cannot report yourself.")
		return
	}
	if _, ok := reportReasons[in.Reason]; !ok {
		fail(w, http.StatusBadRequest, "Choose a reason.")
		return
	}
	note, ok := cleanNote(in.Note)
	if !ok {
		fail(w, http.StatusBadRequest, "The note can be up to 1,000 characters.")
		return
	}
	if why := s.unreportable(o, c.user, user, domain); why != "" {
		fail(w, http.StatusForbidden, why)
		return
	}
	rep, err := s.st.AddReport(store.Report{From: c.user, About: in.About, Reason: in.Reason, Note: note})
	switch {
	case errors.Is(err, store.ErrOwnReports):
		fail(w, http.StatusConflict, fmt.Sprintf("Your admin has %d open reports from you, the most one person can have. Tell them directly, or send this once they have handled some.", store.MaxOpenFrom))
	case errors.Is(err, store.ErrFull):
		fail(w, http.StatusServiceUnavailable, "Your admin has too many open reports. Tell them directly.")
	case err != nil:
		fail(w, http.StatusInternalServerError, "Refused.")
	default:
		s.log.Info("report received", "from", c.user, "reason", in.Reason)
		writeJSON(w, http.StatusOK, map[string]any{"id": rep.ID})
	}
}

// How the person a report is about stands now, for the Reports page.
const (
	standsThere = "there" // here, or at a connected partner
	standsLeft  = "left"
	standsNone  = "none"  // no one here, or not on the partner's list
	standsEnded = "ended" // at an organization we are not connected with
)

type reportView struct {
	store.Report
	Note     string `json:"note,omitempty"`
	NoteLost bool   `json:"noteLost,omitempty"`
	FromName string `json:"fromName"`
	// FromLeft and AboutLeft are when the two left, if they did.
	FromLeft   int64  `json:"fromLeft,omitempty"`
	AboutName  string `json:"aboutName,omitempty"`
	AboutOrg   string `json:"aboutOrg,omitempty"`
	AboutHere  bool   `json:"aboutHere"`
	AboutLeft  int64  `json:"aboutLeft,omitempty"`
	Stands     string `json:"stands"`
	ReasonText string `json:"reasonText"`
}

// known is what we know of an address: a name, and when they left if they did.
type known struct {
	name string
	left int64
}

// reportsList shows reports with the names the admin knows them by, and how
// each person stands now, and says how many records could not be read.
func (s *Server) reportsList(w http.ResponseWriter, _ *http.Request, _ string) {
	reports, damaged, err := s.st.Reports()
	if err != nil {
		fail(w, http.StatusInternalServerError, "Refused.")
		return
	}
	if damaged > 0 {
		s.log.Warn("reports could not be read: their records are damaged", "count", damaged)
	}
	o, _, _ := s.org()
	at := func(username string) string { return username + "@" + o.Domain }
	who := map[string]known{}
	people, perr := s.st.People()
	for _, p := range people {
		who[at(p.Username)] = known{name: p.Name}
	}
	left, lerr := s.st.Departures()
	for _, d := range left {
		who[at(d.Username)] = known{d.Name, d.Left}
	}
	orgs := map[string]string{o.Domain: o.Name}
	// unread are the lists that were not read, as a partner's that never
	// answered, which say nothing of who is on them.
	unread := map[string]bool{o.Domain: perr != nil || lerr != nil}
	conns, _ := s.st.Connections()
	for _, c := range conns {
		if c.State != store.Connected && c.State != store.KeyChanged {
			continue
		}
		orgs[c.Domain] = c.Name
		cached, fetched, err := s.st.Directory(c.Domain)
		unread[c.Domain] = err != nil || fetched.Unix() == 0 && len(cached) == 0
		for _, p := range cached {
			k := known{name: p.Name}
			if p.Left != nil {
				k = known{p.Left.Name, p.Left.Left}
			}
			who[p.Address] = k
		}
	}
	out := []reportView{}
	for _, rep := range reports {
		_, domain, _ := proto.Address(rep.About)
		from, about := who[at(rep.From)], who[rep.About]
		// A note from before notes were cleaned is cleaned as it is shown.
		note, _ := cleanNote(rep.Note)
		v := reportView{Report: rep, Note: note, NoteLost: rep.NoteLost, FromName: from.name, FromLeft: from.left, AboutName: about.name,
			AboutLeft: about.left, AboutOrg: orgs[domain], AboutHere: domain == o.Domain, Stands: standsThere, ReasonText: reportReasons[rep.Reason]}
		switch {
		case orgs[domain] == "":
			v.Stands = standsEnded
		case about.left != 0:
			v.Stands = standsLeft
		case about.name == "" && !unread[domain]:
			v.Stands = standsNone
		}
		if v.FromName == "" {
			v.FromName = rep.From
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"reports": out, "damaged": damaged, "mostOpen": store.MaxOpenFrom})
}

// reportsClose marks reports handled: those the page showed, by their ids, so
// none that came since is marked unseen.
func (s *Server) reportsClose(w http.ResponseWriter, r *http.Request, admin string) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if readJSON(r, 64<<10, &in) != nil || len(in.IDs) > store.MaxOpenReports || slices.ContainsFunc(in.IDs, func(id string) bool { return len(id) != 32 }) {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	if len(in.IDs) == 0 {
		fail(w, http.StatusBadRequest, oldPage)
		return
	}
	n, err := s.st.CloseReports(in.IDs, admin)
	switch {
	case errors.Is(err, store.ErrNotFound):
		fail(w, http.StatusNotFound, "That report is gone.")
	case errors.Is(err, store.ErrRefused):
		fail(w, http.StatusConflict, "That report was already handled.")
	case err != nil:
		fail(w, http.StatusInternalServerError, "Refused.")
	default:
		s.log.Info("reports handled", "admin", admin, "count", n)
		writeJSON(w, http.StatusOK, map[string]any{"handled": n})
	}
}

// openReports counts reports no admin has handled yet.
func (s *Server) openReports() int {
	n, err := s.st.OpenReports()
	if err != nil {
		s.log.Error("open reports could not be counted", "err", err)
	}
	return n
}
