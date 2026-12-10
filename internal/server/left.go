package server

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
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

// departuresFor returns the signed departures of the last LeftShown, for
// this server's own apps (partner "") or for one partner: only those the
// partner could write with when they left, so a partner never learns of
// anyone it was not shown.
func (s *Server) departuresFor(partner string) []proto.Departure {
	o, key, ok := s.org()
	if !ok {
		return nil
	}
	all, err := s.st.Departures()
	if err != nil {
		return nil
	}
	out := []proto.Departure{}
	for _, d := range all {
		if s.now().Sub(time.Unix(d.Left, 0)) > LeftShown || len(out) >= maxDepartures {
			break
		}
		if partner != "" && !slices.Contains(d.Partners, partner) {
			continue
		}
		p := proto.Departure{Address: d.Username + "@" + o.Domain, Name: d.Name, Left: d.Left}
		proto.SignDeparture(&p, key)
		out = append(out, p)
	}
	return out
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

// removedDevice answers a device a person had when they left, once it signs
// the sign-in challenge with the key it had: each of them, and nothing else,
// is told plainly that it was removed, and when. It reports false for any
// other device.
func (s *Server) removedDevice(w http.ResponseWriter, user, domain, address string, device uint32, nonce, sig string) bool {
	d, err := s.st.Departure(user)
	if err != nil {
		return false
	}
	gone := d.GoneDevice(device)
	if gone == nil || !goneSigned(gone, domain, address, device, nonce, sig) {
		return false
	}
	// A device taken from them before they left was told then, or is now.
	if gone.Removed != 0 {
		tellRemoved(w, gone)
		return true
	}
	o, _, _ := s.org()
	// The organization may have chosen, when it removed them, that this app
	// deletes what it holds; the app does, then shows these words.
	if d.Erase {
		writeJSON(w, http.StatusGone, map[string]any{"erase": true,
			"error": o.Name + " removed you from Mohur on " + day(d.Left) + ". This app can no longer send or receive messages, and, as " + o.Name + " chose, it deleted your conversations from this computer."})
		return true
	}
	fail(w, http.StatusGone, o.Name+" removed you from Mohur on "+day(d.Left)+". This app can no longer send or receive messages. Your conversations stay on this computer.")
	return true
}

// removedOwnDevice answers a device taken from a person who is still here,
// one at a time or with all of theirs for a new invite, once it signs the
// sign-in challenge with the key it had. It reports false for any other
// device.
func (s *Server) removedOwnDevice(w http.ResponseWriter, p store.Person, domain, address string, device uint32, nonce, sig string) bool {
	gone := p.Gone(device)
	if gone == nil || !goneSigned(gone, domain, address, device, nonce, sig) {
		return false
	}
	tellRemoved(w, gone)
	return true
}

// goneSigned reports whether a removed device signed a sign-in challenge with
// the key it had.
func goneSigned(gone *store.GoneDevice, domain, address string, device uint32, nonce, sig string) bool {
	auth, err := proto.PublicKey(gone.AuthKey)
	return err == nil && proto.Verify(auth, sig, proto.ContextSession, domain, address, strconv.FormatUint(uint64(device), 10), nonce)
}

// tellRemoved tells a device taken from its person that it was. A removed
// device is lost, stolen or replaced, so its app always deletes what it
// holds, then shows these words.
func tellRemoved(w http.ResponseWriter, gone *store.GoneDevice) {
	writeJSON(w, http.StatusGone, map[string]any{"erase": true,
		"error": "This computer was removed from your Mohur account on " + day(gone.Removed) + ". This app can no longer send or receive messages, and it deleted your conversations from this computer."})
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
