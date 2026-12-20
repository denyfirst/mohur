package server

import (
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// LeftShown is how long colleagues' and partners' apps are told that someone
// left. An app away for longer still cannot write to them: the server refuses
// and says why, as it does for good.
const LeftShown = 90 * 24 * time.Hour

// maxDepartures bounds the departures one directory carries. Tests lower it.
var maxDepartures = 1000

// signDeparture signs a departure as the organization. Tests count it.
var signDeparture = proto.SignDeparture

// departuresFor returns the signed departures of the last LeftShown, for
// this server's own apps (partner "") or for one partner: only those the
// partner could write with when they left, so a partner never learns of
// anyone it was not shown. It filters the list recentLeft keeps, into a new
// slice each time, as callers add to it.
func (s *Server) departuresFor(partner string) []proto.Departure {
	now := s.now()
	out := []proto.Departure{}
	for _, d := range s.recentLeft(now) {
		if now.Sub(time.Unix(d.Left, 0)) > LeftShown || len(out) >= maxDepartures {
			break
		}
		if partner != "" && !slices.Contains(d.partners, partner) {
			continue
		}
		out = append(out, d.Departure)
	}
	return out
}

// leftList is the signed departures of the last LeftShown, newest first, as
// they were when built. Every app reads its contacts each minute and every
// partner the directory, so each read only filters it: nothing is read from
// the database or signed again until the store records a departure, or the
// clock goes back before the build, which may bring an older one back into
// the window (C79).
type leftList struct {
	mu       sync.Mutex
	recorded uint64
	built    time.Time
	list     []leftEntry
}

type leftEntry struct {
	proto.Departure
	// partners are the partners who could write with them when they left.
	partners []string
}

// recentLeft returns the list, built again when it is old. The list is never
// changed once built, only replaced, so it is read without the lock.
func (s *Server) recentLeft(now time.Time) []leftEntry {
	c := &s.left
	c.mu.Lock()
	defer c.mu.Unlock()
	// Read before the departures, so one recorded meanwhile builds again.
	recorded := s.st.DeparturesRecorded()
	if c.list != nil && recorded == c.recorded && !now.Before(c.built) {
		return c.list
	}
	o, key, ok := s.org()
	if !ok {
		return nil
	}
	all, err := s.st.Departures()
	if err != nil {
		return nil
	}
	list := []leftEntry{}
	for _, d := range all {
		if now.Sub(time.Unix(d.Left, 0)) > LeftShown {
			break
		}
		p := proto.Departure{Address: d.Username + "@" + o.Domain, Name: d.Name, Left: d.Left}
		signDeparture(&p, key)
		list = append(list, leftEntry{p, d.Partners})
	}
	c.list, c.recorded, c.built = list, recorded, now
	return list
}

// day is a date as the pages and apps say it, such as 3 December 2026.
func day(unix int64) string {
	return time.Unix(unix, 0).UTC().Format("2 January 2006")
}

// leftHere answers for a person here who left, with what happened and when.
// It reports false for anyone else.
func (s *Server) leftHere(w http.ResponseWriter, username string) bool {
	d, err := s.st.Departure(username)
	if err != nil {
		return false
	}
	o, _, _ := s.org()
	fail(w, http.StatusGone, d.Name+" left "+o.Name+" on "+day(d.Left)+".")
	return true
}

// leftFor reports whether a person here who left could write with this
// partner then. Only such a partner hears that they left; to anyone else
// they are someone the partner may not write to.
func (s *Server) leftFor(username string, c store.Connection) bool {
	d, err := s.st.Departure(username)
	return err == nil && slices.Contains(d.Partners, c.Domain)
}

// tellLeft answers a device a person had when they left, once it signed the
// sign-in challenge with the key it had: each of them, and nothing else, is
// told plainly that it was removed, and when.
func (s *Server) tellLeft(w http.ResponseWriter, d store.Departure, gone *store.GoneDevice) {
	// A device taken from them before they left was told then, or is now.
	if gone.Removed != 0 {
		tellRemoved(w, gone)
		return
	}
	o, _, _ := s.org()
	// The organization may have chosen, when it removed them, that this app
	// deletes what it holds; the app does, then shows these words.
	if d.Erase {
		writeJSON(w, http.StatusGone, map[string]any{"erase": true,
			"error": o.Name + " removed you from Mohur on " + day(d.Left) + ". This app can no longer send or receive messages, and, as " + o.Name + " chose, it deleted your conversations from this computer."})
		return
	}
	fail(w, http.StatusGone, o.Name+" removed you from Mohur on "+day(d.Left)+". This app can no longer send or receive messages. Your conversations stay on this computer.")
}

// heldDays is how long an app removed by another of its person's devices
// keeps their conversations, hidden, before it deletes them.
const heldDays = 7

// tellRemoved tells a device taken from its person, one at a time or with
// all of theirs for a new invite, that it was. A removed device is lost,
// stolen or replaced, so its app always deletes what it holds, then shows
// these words.
//
// Which of two devices is the stolen one, the server cannot tell. So an app
// that another of the person's devices removed is told by which, and "held":
// it deletes its keys at once, hides the conversations, and deletes them
// after heldDays, unless it joins again before (S14). An app from before
// this reads only the rest, and deletes everything at once.
func tellRemoved(w http.ResponseWriter, gone *store.GoneDevice) {
	out := map[string]any{"erase": true,
		"error": "This computer was removed from your Mohur account on " + day(gone.Removed) + ". This app can no longer send or receive messages, and it deleted your conversations from this computer."}
	if gone.By != 0 {
		from := "another of your computers"
		if gone.ByLabel != "" {
			from += ", " + gone.ByLabel
		}
		out["held"] = map[string]any{"days": heldDays,
			"text": "This computer was removed from your Mohur account on " + day(gone.Removed) + ", from " + from + ". If you did not do that, tell your admin now: someone else may be using that computer."}
	}
	writeJSON(w, http.StatusGone, out)
}

// leftThere reports whether a partner's last directory said, signed, that
// someone there left. A partner answers that itself only once a request's
// signature is checked, which for a file comes after its bytes; so a file
// for such a person is refused here first.
func (s *Server) leftThere(c store.Connection, address string) bool {
	people, _, err := s.st.Directory(c.Domain)
	if err != nil {
		return false
	}
	for _, p := range people {
		if p.Left != nil && p.Address == address {
			return true
		}
	}
	return false
}

// partnerLeft reports whether a partner answered that the person there left.
func partnerLeft(err error) bool {
	var fe *fedError
	return errors.As(err, &fe) && fe.status == http.StatusGone
}

// noLongerAt is what a person hears when someone at a partner left. The
// partner's own words are not shown: only that it said so.
func noLongerAt(c store.Connection) string {
	return "That person is no longer at " + c.Name + "."
}

// peopleLeft lists everyone who left, for the People page.
func (s *Server) peopleLeft(w http.ResponseWriter, _ *http.Request, _ string) {
	o, _, _ := s.org()
	all, err := s.st.Departures()
	if err != nil {
		fail(w, http.StatusInternalServerError, "The list could not be read.")
		return
	}
	type leftView struct {
		Username string `json:"username"`
		Address  string `json:"address"`
		Name     string `json:"name"`
		Left     int64  `json:"left"`
		By       string `json:"by"`
		Partners int    `json:"partners"`
	}
	out := make([]leftView, 0, len(all))
	for _, d := range all {
		out = append(out, leftView{Username: d.Username, Address: d.Username + "@" + o.Domain, Name: d.Name, Left: d.Left, By: d.By, Partners: len(d.Partners)})
	}
	writeJSON(w, http.StatusOK, out)
}
