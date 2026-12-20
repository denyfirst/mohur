package server

import (
	"net/http"
	"regexp"
	"strconv"
)

// OldestApp is the oldest desktop app this server works with. Raise it only
// when a change needs a newer app, and only once people can get that app, so
// no one is asked to update to an app they cannot get yet: from the Microsoft
// Store once Mohur is listed there, and until then from the release's tag.
//
// 0.2.0 brings several devices per person. Older apps understand one device
// and would break conversations without a word (docs/design/devices.md,
// section 8).
const OldestApp = "0.2.0"

// AppHeader carries the app's version when it joins and signs in. It is what
// the app says about itself: it decides whom to ask to update, never whom to
// trust. It goes to the person's own server only, and partners never see it.
const AppHeader = "Mohur-App"

var appVersionRE = regexp.MustCompile(`^(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})$`)

// parseApp reads an app version such as 0.1.0.
func parseApp(v string) ([3]int, bool) {
	m := appVersionRE.FindStringSubmatch(v)
	if m == nil {
		return [3]int{}, false
	}
	var out [3]int
	for i := range out {
		out[i], _ = strconv.Atoi(m[i+1])
	}
	return out, true
}

// appOlder reports whether app version a comes before b. Both are valid, or
// "" for an app that gave none, which comes before every other.
func appOlder(a, b string) bool {
	x, _ := parseApp(a)
	y, _ := parseApp(b)
	for i := range x {
		if x[i] != y[i] {
			return x[i] < y[i]
		}
	}
	return false
}

// oldestApp is OldestApp, or what a test set.
func (s *Server) oldestApp() string { return *s.oldest.Load() }

// setOldestApp raises or lowers the oldest app; tests only.
func (s *Server) setOldestApp(v string) { s.oldest.Store(&v) }

// firstToldApp is the first app that knows the answer that its device was
// removed (410). One before it would only ask again and again, so it is asked
// to update, and hears the rest then.
const firstToldApp = "0.1.4"

// appGiven reads the version the app gave, "" when it gave none. A malformed
// version, or more than one, is refused: on false the answer has been written.
func appGiven(w http.ResponseWriter, r *http.Request) (string, bool) {
	vals := r.Header.Values(AppHeader)
	if len(vals) == 0 {
		return "", true
	}
	if _, ok := parseApp(vals[0]); !ok || len(vals) > 1 {
		fail(w, http.StatusBadRequest, "Refused.")
		return "", false
	}
	return vals[0], true
}

// tooOld reports whether this server no longer works with an app of this
// version, or with one that gave none.
func (s *Server) tooOld(app string) bool { return appOlder(app, s.oldestApp()) }

// askToUpdate answers an app that is too old for this server.
func (s *Server) askToUpdate(w http.ResponseWriter) {
	fail(w, http.StatusUpgradeRequired, "This Mohur app is too old for your organization's server. Update Mohur to "+s.oldestApp()+" or newer, then open it again.")
}

// appWorks reports whether this server works with the app that asks to join.
// On false the answer has been written: an app too old, or one that gives no
// version, is asked to update, and a malformed version is refused.
func (s *Server) appWorks(w http.ResponseWriter, r *http.Request) bool {
	app, ok := appGiven(w, r)
	if ok && s.tooOld(app) {
		s.askToUpdate(w)
		return false
	}
	return ok
}
