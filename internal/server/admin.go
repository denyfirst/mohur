package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"

	"github.com/denyfirst/mohur/internal/certs"
	"github.com/denyfirst/mohur/internal/discover"
	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/qrcode"
	"github.com/denyfirst/mohur/internal/store"
)

const adminCookie = "__Host-mohur-admin"

// knownCookie marks a browser that the admin signed in from
// (store.KnownBrowser). It stays when they sign out, and opens nothing.
const knownCookie = "__Host-mohur-known"

// AdminLifetime is how long an admin stays signed in.
const AdminLifetime = 8 * time.Hour

// sameOrigin refuses cross-site admin calls: the page sends a custom header a
// form or another site cannot, and the browser's Origin must be this server.
func sameOrigin(r *http.Request) bool {
	if r.Header.Get("X-Mohur") != "1" {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		if err != nil || u.Host != r.Host || u.Scheme != "https" {
			return false
		}
	}
	return r.Header.Get("Sec-Fetch-Site") == "" || r.Header.Get("Sec-Fetch-Site") == "same-origin"
}

func (s *Server) adminSession(r *http.Request) (string, bool) {
	a, ok := s.session(r)
	return a.username, ok
}

// session is the admin's session the request's cookie names.
func (s *Server) session(r *http.Request) (adminSession, bool) {
	_, a, ok := s.sessionKey(r)
	return a, ok
}

// sessionKey is session with the key the session is kept under.
func (s *Server) sessionKey(r *http.Request) ([32]byte, adminSession, bool) {
	c, err := r.Cookie(adminCookie)
	if err != nil {
		return [32]byte{}, adminSession{}, false
	}
	h := sha256.Sum256([]byte(c.Value))
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.admins[h]
	if !ok || s.now().After(a.expires) {
		delete(s.admins, h)
		return [32]byte{}, adminSession{}, false
	}
	return h, a, true
}

func (s *Server) admin(h func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !sameOrigin(r) {
			fail(w, http.StatusForbidden, "Refused.")
			return
		}
		user, ok := s.adminSession(r)
		if !ok {
			fail(w, http.StatusUnauthorized, "Sign in again.")
			return
		}
		h(w, r, user)
	}
}

// startAdminSession signs a browser in. Signing in proved the password and
// a code, so it counts as a confirm for freshProof.
func (s *Server) startAdminSession(w http.ResponseWriter, a adminSession) {
	token, h := randomToken()
	a.expires = s.now().Add(AdminLifetime)
	a.fresh = s.now().Add(freshProof)
	s.mu.Lock()
	s.admins[h] = a
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: adminCookie, Value: token, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: int(AdminLifetime.Seconds())})
	s.markBrowser(w, a.username)
}

// markBrowser has this browser known from now on as one the admin uses.
func (s *Server) markBrowser(w http.ResponseWriter, user string) {
	if token := s.st.KnownBrowser(user); token != "" {
		http.SetCookie(w, &http.Cookie{Name: knownCookie, Value: token, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: int(store.KnownLifetime.Seconds())})
	}
}

// browserOf names the browser of a request for allowFor when it is one that
// user, an admin, signed in from before, and is "" for any other.
func (s *Server) browserOf(r *http.Request, user string) string {
	c, err := r.Cookie(knownCookie)
	if err != nil {
		return ""
	}
	return s.st.BrowserName(user, c.Value)
}

type stateOrg struct {
	Name        string      `json:"name"`
	Domain      string      `json:"domain"`
	Server      string      `json:"server"`
	Key         string      `json:"key"`
	Record      string      `json:"record"`
	RecordName  string      `json:"recordName"`
	RecordShort []shortName `json:"recordShort"`
	DNSChecked  int64       `json:"dnsChecked"`
}

// shortName is the record's name as a DNS provider that manages zone and
// adds it to every name wants it typed.
type shortName struct {
	Zone string `json:"zone"`
	Name string `json:"name"`
}

// recordShort lists the record's name for each zone the domain can be
// managed in: the registrable domain first, then each name down to the
// domain itself.
func recordShort(domain string) []shortName {
	top, err := publicsuffix.EffectiveTLDPlusOne(domain)
	if err != nil || (top != domain && !strings.HasSuffix(domain, "."+top)) {
		top = domain
	}
	var out []shortName
	for zone := top; ; {
		name := "_mohur"
		if zone != domain {
			name += "." + strings.TrimSuffix(domain, "."+zone)
		}
		out = append(out, shortName{Zone: zone, Name: name})
		if zone == domain {
			return out
		}
		labels := strings.Split(strings.TrimSuffix(domain, "."+zone), ".")
		zone = labels[len(labels)-1] + "." + zone
	}
}

func (s *Server) adminState(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		fail(w, http.StatusForbidden, "Refused.")
		return
	}
	out := map[string]any{"setup": !s.st.HasAdmin()}
	if a, ok := s.session(r); ok {
		user := a.username
		out["admin"] = user
		if a.codeFails > 0 {
			out["codeFails"] = a.codeFails
		}
		if a.recovery {
			out["recoveryUsed"] = true
		}
		out["look"] = s.st.AdminLook(user)
		out["recoveryLeft"] = s.st.RecoveryLeft(user)
		out["openReports"] = s.openReports()
		out["waitingPartners"] = s.waitingPartners()
		if v := s.newerRelease(); v != "" {
			out["newerRelease"] = v
		}
		// Only what needs the admin: the overview and the rail show it (C88).
		if c := s.certificate(); c != nil && c.Attention != certs.Fine {
			out["certificate"] = c
		}
		if o, _, ok := s.org(); ok {
			out["org"] = stateOrg{Name: o.Name, Domain: o.Domain, Server: o.Server, Key: proto.B64(o.Pub),
				Record: proto.TXTValue(o.Server, o.Key()), RecordName: "_mohur." + o.Domain, RecordShort: recordShort(o.Domain), DNSChecked: o.DNSChecked}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// waitingPartners counts the partners that wait for our admin: requests, and
// connections and requests paused by a changed key (C118).
func (s *Server) waitingPartners() int {
	conns, _ := s.st.Connections()
	n := 0
	for _, c := range conns {
		if c.State == store.Incoming || c.State == store.KeyChanged {
			n++
		}
	}
	return n
}

func qrRows(text string) []string {
	code, err := qrcode.Encode([]byte(text))
	if err != nil {
		return nil
	}
	rows := make([]string, len(code))
	for y, line := range code {
		b := make([]byte, len(line))
		for x, dark := range line {
			b[x] = '0'
			if dark {
				b[x] = '1'
			}
		}
		rows[y] = string(b)
	}
	return rows
}

func (s *Server) setupStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if !sameOrigin(r) || readJSON(r, 4<<10, &in) != nil {
		fail(w, http.StatusForbidden, "Refused.")
		return
	}
	code := store.NormalizeCode(in.Code)
	right := s.st.CheckSetupCode(code)
	if !s.allowFor(r, "setup", proof(right), 10) {
		fail(w, http.StatusForbidden, tooMany)
		return
	}
	if s.st.HasAdmin() {
		fail(w, http.StatusForbidden, setupDone)
		return
	}
	if !right {
		msg := "That setup code is not right. The install showed it; on the server, sudo cat " + s.st.SetupCodePath() + " shows it until setup is done."
		if s.renewSetupCode() {
			msg = "The setup code had expired, so the server made a new one, which works for 24 hours. On the server, sudo cat " + s.st.SetupCodePath() + " shows it."
		}
		fail(w, http.StatusForbidden, msg)
		return
	}
	seed := store.NewSeed()
	s.keepSeed(sha256.Sum256([]byte(code)), seed)
	// Before setup, the name this page was opened at is the server's.
	writeJSON(w, http.StatusOK, map[string]any{"seed": seed, "qr": qrRows(store.SeedURI(strings.ToLower(r.Host), seed))})
}

// setupDone answers a step of setup once an admin exists, as when setup was
// finished in another tab.
const setupDone = "Setup is done already. Sign in instead."

// pendingSeed is an authenticator seed offered by setup or a reset, kept
// until the step finishes or seedLifetime passes (C120).
type pendingSeed struct {
	seed    string
	expires time.Time
}

// seedLifetime is how long an offered seed waits for its step to finish.
const seedLifetime = time.Hour

func (s *Server) keepSeed(slot [32]byte, seed string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setupSeed[slot] = pendingSeed{seed: seed, expires: s.now().Add(seedLifetime)}
}

// seedFor returns the seed offered under slot, or "" once it has expired.
func (s *Server) seedFor(slot [32]byte) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.setupSeed[slot]
	if !ok || s.now().After(p.expires) {
		delete(s.setupSeed, slot)
		return ""
	}
	return p.seed
}

// renewSetupCode replaces an expired setup code until setup is done, and
// says where the new one is; the code itself never goes to the log (C84).
func (s *Server) renewSetupCode() bool {
	renewed, err := s.st.RenewSetupCode()
	if err != nil {
		s.log.Warn("the expired setup code could not be replaced", "err", err)
		return false
	}
	if renewed {
		s.log.Info("the setup code had expired, so a new one works for 24 hours; only root can read it", "show", "sudo cat "+s.st.SetupCodePath())
	}
	return renewed
}

// asciiServer writes a server name typed with letters beyond ASCII, such as
// mohur.bücher.de, as DNS and certificates have it (C163). Anything that is
// not a name is left for ServerName to refuse.
func asciiServer(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		host, port = s, ""
	}
	if h, err := proto.Domain(host); err == nil {
		host = h
	}
	if port != "" {
		return net.JoinHostPort(host, port)
	}
	return host
}

func (s *Server) setupFinish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code     string `json:"code"`
		OrgName  string `json:"orgName"`
		Domain   string `json:"domain"`
		Server   string `json:"server"`
		Username string `json:"username"`
		Password string `json:"password"`
		TOTP     string `json:"totp"`
	}
	if !sameOrigin(r) || readJSON(r, 8<<10, &in) != nil {
		fail(w, http.StatusForbidden, "Refused.")
		return
	}
	code := store.NormalizeCode(in.Code)
	if !s.allowFor(r, "setup", proof(s.st.CheckSetupCode(code)), 10) {
		fail(w, http.StatusForbidden, tooMany)
		return
	}
	name, ok := proto.DisplayName(in.OrgName)
	if !ok {
		fail(w, http.StatusBadRequest, "Enter the organization's name.")
		return
	}
	domain, err := proto.Domain(in.Domain)
	if err != nil {
		fail(w, http.StatusBadRequest, "Enter the organization's domain, such as example.com.")
		return
	}
	server, err := proto.ServerName(asciiServer(in.Server), domain)
	if err != nil {
		fail(w, http.StatusBadRequest, "The server address must be the domain or a name under it, such as mohur."+domain+".")
		return
	}
	user := strings.ToLower(strings.TrimSpace(in.Username))
	if !proto.Username(user) {
		fail(w, http.StatusBadRequest, "Use lowercase letters and digits for the admin name.")
		return
	}
	if !store.PasswordOK(in.Password) {
		fail(w, http.StatusBadRequest, "Use a password of at least 15 characters.")
		return
	}
	if s.st.HasAdmin() {
		fail(w, http.StatusForbidden, setupDone)
		return
	}
	h := sha256.Sum256([]byte(code))
	seed := s.seedFor(h)
	if seed == "" {
		failAgain(w, "Enter the setup code again: the server restarted, or an hour passed since it was entered. What you typed is kept. The key shown next is new: add it to your authenticator app in place of the one before.")
		return
	}
	codes, err := s.st.FinishSetup(store.Setup{Code: code, OrgName: name, Domain: domain, Server: server, Username: user, Password: in.Password, Seed: seed, TOTP: strings.TrimSpace(in.TOTP)})
	switch {
	case errors.Is(err, store.ErrBusy):
		fail(w, http.StatusServiceUnavailable, "The server is busy with other sign-ins. Try again in a minute.")
		return
	case errors.Is(err, store.ErrNotFound) && s.st.HasAdmin():
		fail(w, http.StatusForbidden, setupDone)
		return
	case errors.Is(err, store.ErrNotFound):
		s.renewSetupCode()
		failAgain(w, "That setup code no longer works. On the server, sudo cat "+s.st.SetupCodePath()+" shows the one that does. Enter it to go on: what you typed is kept, and the key shown next is new.")
		return
	case errors.Is(err, store.ErrRefused):
		fail(w, http.StatusForbidden, "The authenticator code was not accepted. Wait for a new code and try again.")
		return
	case err != nil:
		s.log.Warn("setup could not be saved", "err", err)
		fail(w, http.StatusInternalServerError, "Setup could not be saved. Try again.")
		return
	}
	s.mu.Lock()
	delete(s.setupSeed, h)
	s.mu.Unlock()
	s.log.Info("setup finished", "domain", domain, "admin", user, "from", sourceHost(r))
	s.startAdminSession(w, adminSession{username: user})
	writeJSON(w, http.StatusOK, map[string]any{"recovery": codes})
}

const notAccepted = "The name, password or code was not accepted."

// tooMany is the answer to one try too many in a minute.
const tooMany = "Refused. Wait a minute and try again."

// notChecked is what an admin hears when the server itself failed at a
// sign-in or a confirm, as with a full disk (F10).
const notChecked = "The server could not save this, so it did not go through. That does not mean that what you typed is wrong. The server's disk may be full: whoever runs it sees why with sudo journalctl -u mohurd -n 50. Try again once that is put right."

func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !sameOrigin(r) || readJSON(r, 4<<10, &in) != nil {
		fail(w, http.StatusForbidden, tooMany)
		return
	}
	user := strings.ToLower(strings.TrimSpace(in.Username))
	// A browser the admin signed in from before has tries of its own, and a
	// place for its password check, so nobody at the same address or
	// elsewhere can use them up (S17, F11).
	browser, check := s.browserOf(r, user), s.st.SignIn
	if browser != "" {
		check = s.st.SignInKnown
	}
	if !s.allowFor(r, "signin", browser, 20) {
		fail(w, http.StatusForbidden, tooMany)
		return
	}
	// Every sign-in goes into the log with where it came from (S20); the
	// name only when it is an admin's, as anything else typed there may be
	// a password.
	who := "(not an admin)"
	if s.st.IsAdmin(user) {
		who = user
	}
	refused := func(why string) { s.log.Warn("admin sign-in refused", "admin", who, "from", sourceHost(r), "why", why) }
	got, err := check(r.Context(), user, in.Password, strings.TrimSpace(in.Code))
	var wait *store.CodeWaitError
	var off *store.ClockOffError
	switch {
	case err == nil:
	case errors.Is(err, store.ErrBusy):
		refused("too many sign-ins being checked")
		fail(w, http.StatusServiceUnavailable, "The server is busy with other sign-ins. Try again in a minute.")
		return
	case errors.Is(err, store.ErrMustReset):
		refused("put back from a copy; a reset comes first")
		fail(w, http.StatusUnauthorized, "This server was put back from a copy, and the password and authenticator in the copy may be ones replaced since. Sign in with a reset code: whoever runs the server makes one with sudo mohurd reset-admin, then choose Forgot your password?.")
		return
	case errors.As(err, &wait):
		refused("codes wait after wrong ones with the right password")
		fail(w, http.StatusTooManyRequests, codeWaitWords(wait.Until.Sub(s.now())))
		return
	case errors.As(err, &off):
		refused("a code for another time: a clock is off")
		fail(w, http.StatusUnauthorized, clockOffWords(off.Off))
		return
	case errors.Is(err, store.ErrCodeUsed):
		refused("a code that signed in already")
		fail(w, http.StatusUnauthorized, "That code has signed in already. Wait for the next one, then enter it.")
		return
	case errors.Is(err, store.ErrWrongCode):
		refused("a wrong code with the right password")
		fail(w, http.StatusUnauthorized, notAccepted)
		return
	case errors.Is(err, store.ErrRefused):
		refused("a wrong name or password")
		fail(w, http.StatusUnauthorized, notAccepted)
		return
	default:
		s.log.Warn("admin sign-in could not be checked", "admin", who, "from", sourceHost(r), "err", err)
		fail(w, http.StatusServiceUnavailable, notChecked)
		return
	}
	if got.CodeFails > 0 {
		s.log.Warn("admin signed in after wrong codes with the right password", "admin", user, "from", sourceHost(r), "wrongCodes", got.CodeFails, "recoveryCode", got.Recovery)
	} else {
		s.log.Info("admin signed in", "admin", user, "from", sourceHost(r), "recoveryCode", got.Recovery)
	}
	s.startAdminSession(w, adminSession{username: user, codeFails: got.CodeFails, recovery: got.Recovery})
	writeJSON(w, http.StatusOK, map[string]any{"admin": user})
}

// codeWaitWords says how long codes wait, to someone who gave the right
// password: they are the admin, or someone who knows the admin's password.
func codeWaitWords(left time.Duration) string {
	return "Too many wrong codes in a row came with this password, so codes are refused for " + minutesMore(left) + ". If they were not all yours, someone knows your password: once you are signed in, change it on the Account page. Or ask whoever runs the server for a reset code (sudo mohurd reset-admin), then choose Forgot your password? to set a new one."
}

// clockOffWords says that a code is the one for another time (C125). Phones
// set their clocks themselves, so the server's is the likely one.
func clockOffWords(off time.Duration) string {
	n := max(int((off.Abs()+30*time.Second)/time.Minute), 1)
	about := "about a minute"
	if n > 1 {
		about = fmt.Sprintf("about %d minutes", n)
	}
	when := "This code would be right " + about + " from now by this server's clock"
	if off < 0 {
		when = "This code was right " + about + " ago by this server's clock"
	}
	return when + ", so the server's clock and your authenticator's differ. Phones set their clocks themselves, so it is most likely the server's: on the server, timedatectl shows whether it keeps time, and sudo timedatectl set-ntp true makes it."
}

func (s *Server) signOut(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		fail(w, http.StatusForbidden, "Refused.")
		return
	}
	if c, err := r.Cookie(adminCookie); err == nil {
		h := sha256.Sum256([]byte(c.Value))
		s.mu.Lock()
		delete(s.admins, h)
		s.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: adminCookie, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]any{})
}

const badResetCode = "That reset code is not right or has expired. Run sudo mohurd reset-admin on the server for a new one."

// resetSlot keys the new authenticator seed of a reset in progress, apart
// from setup's.
func resetSlot(code string) [32]byte { return sha256.Sum256([]byte("reset/" + code)) }

// resetStart checks a code from `mohurd reset-admin` and offers a new
// authenticator for the admin, whose name it shows.
func (s *Server) resetStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if !sameOrigin(r) || readJSON(r, 4<<10, &in) != nil {
		fail(w, http.StatusForbidden, tooMany)
		return
	}
	code := store.NormalizeCode(in.Code)
	right := s.st.CheckResetCode(code)
	if !s.allowFor(r, "reset", proof(right), 10) {
		fail(w, http.StatusForbidden, tooMany)
		return
	}
	admin := s.st.AdminName()
	if admin == "" || !right {
		fail(w, http.StatusForbidden, badResetCode)
		return
	}
	name := r.Host
	if o, _, ok := s.org(); ok {
		name = o.Server
	}
	seed := store.NewSeed()
	s.keepSeed(resetSlot(code), seed)
	writeJSON(w, http.StatusOK, map[string]any{"admin": admin, "seed": seed, "qr": qrRows(store.SeedURI(strings.ToLower(name), seed))})
}

// resetFinish sets the new password and authenticator, ends the admin's
// other sessions and signs this browser in.
func (s *Server) resetFinish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code     string `json:"code"`
		Username string `json:"username"`
		Password string `json:"password"`
		TOTP     string `json:"totp"`
	}
	if !sameOrigin(r) || readJSON(r, 8<<10, &in) != nil {
		fail(w, http.StatusForbidden, tooMany)
		return
	}
	code := store.NormalizeCode(in.Code)
	if !s.allowFor(r, "reset", proof(s.st.CheckResetCode(code)), 10) {
		fail(w, http.StatusForbidden, tooMany)
		return
	}
	if !store.PasswordOK(in.Password) {
		fail(w, http.StatusBadRequest, "Use a password of at least 15 characters.")
		return
	}
	slot := resetSlot(code)
	seed := s.seedFor(slot)
	if seed == "" {
		failAgain(w, "Enter the reset code again: the server restarted, or an hour passed since it was entered. What you typed is kept. The key shown next is new: add it to your authenticator app in place of the one before.")
		return
	}
	user := strings.ToLower(strings.TrimSpace(in.Username))
	codes, err := s.st.ResetAdmin(store.Reset{Code: code, Username: user, Password: in.Password, Seed: seed, TOTP: strings.TrimSpace(in.TOTP)})
	switch {
	case errors.Is(err, store.ErrBusy):
		fail(w, http.StatusServiceUnavailable, "The server is busy with other sign-ins. Try again in a minute.")
		return
	case errors.Is(err, store.ErrRefused):
		fail(w, http.StatusForbidden, "The authenticator code was not accepted. Wait for a new code and try again.")
		return
	case errors.Is(err, store.ErrNotFound):
		failAgain(w, badResetCode)
		return
	case err != nil:
		s.log.Warn("the reset could not be saved", "err", err)
		fail(w, http.StatusInternalServerError, "The reset could not be saved. Try again.")
		return
	}
	s.mu.Lock()
	delete(s.setupSeed, slot)
	for h, a := range s.admins {
		if a.username == user {
			delete(s.admins, h)
		}
	}
	s.mu.Unlock()
	s.log.Info("admin access reset", "admin", user, "from", sourceHost(r))
	s.startAdminSession(w, adminSession{username: user})
	writeJSON(w, http.StatusOK, map[string]any{"admin": user, "recovery": codes})
}

// domainCheck looks at this organization from outside, as a partner would.
func (s *Server) domainCheck(w http.ResponseWriter, r *http.Request, _ string) {
	o, _, ok := s.org()
	if !ok {
		fail(w, http.StatusConflict, "Finish setup first.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	name := "_mohur." + o.Domain
	t, err := s.disc.TXT(ctx, o.Domain)
	if errors.Is(err, discover.ErrLookup) {
		s.dnsUnanswered(w, name)
		return
	}
	if err != nil {
		_ = s.st.MarkDNS(0)
		var problem string
		switch {
		case errors.Is(err, discover.ErrRecords):
			problem = "There is more than one Mohur record at " + name + ", so partners cannot tell which is yours. Keep only the record shown here and delete the others, such as one left from before Mohur was set up again."
		case errors.Is(err, discover.ErrBadRecord):
			problem = "The record at " + name + " is not as shown here, so partners cannot read it. Copy the record shown here into its value again, with nothing around it, such as quotes."
		default:
			problem = "No Mohur record was found at " + name + ". DNS changes can take a few minutes to appear."
			// A provider that adds its zone to every name puts a full
			// name there twice; say so, with the name to type instead.
			for _, sn := range recordShort(o.Domain) {
				at := name + "." + sn.Zone
				if _, err := s.disc.TXTAt(ctx, at, o.Domain); err == nil {
					problem = "The record was added as " + at + ": your DNS provider adds " + sn.Zone + " to the name itself. Change its name to " + sn.Name + "."
					break
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "problem": problem})
		return
	}
	if t.Server != o.Server || !t.Key.Equal(o.Key()) {
		_ = s.st.MarkDNS(0)
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "problem": "The record exists but does not match this server. Replace it with the record shown here."})
		return
	}
	if _, err := s.disc.Verify(ctx, o.Domain, t); err != nil {
		_ = s.st.MarkDNS(0)
		problem := "The record is right, but https://" + o.Server + " could not be reached with a valid certificate."
		if errors.Is(err, discover.ErrMismatch) || errors.Is(err, discover.ErrNotMohur) {
			problem = "The record is right, but https://" + o.Server + " does not answer with this server's details. Check that " + strings.Split(o.Server, ":")[0] + " points at this server, and at nothing else."
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "problem": problem})
		return
	}
	now := s.now().Unix()
	_ = s.st.MarkDNS(now)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "checked": now})
}

// dnsUnanswered says the check could not be made: DNS gave no answer about
// the record, which says nothing of it, so the domain keeps its mark (C113).
func (s *Server) dnsUnanswered(w http.ResponseWriter, name string) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": false, "unsure": true,
		"problem": "DNS did not answer about " + name + ", so nothing was checked and nothing changed. This server's DNS resolver or your domain's DNS servers failed; try again in a few minutes. If it keeps failing, partners cannot find you either: check your domain's DNS with its provider."})
}

type personView struct {
	Username      string `json:"username"`
	Address       string `json:"address"`
	Name          string `json:"name"`
	State         string `json:"state"`
	InviteExpires int64  `json:"inviteExpires,omitempty"`
	// Created tells this person's record from one made later under the same
	// user name; a renewed invite names it.
	Created int64 `json:"created"`
	// Devices are all of the person's devices, oldest first.
	Devices []deviceView `json:"devices"`
	// Removed are devices another of the person's devices removed lately, the
	// newest first: a stolen one could do that.
	Removed []removedView `json:"removed"`
	// Known says whether the person ever had a device, so removing them is
	// recorded and their user name is kept from anyone else.
	Known bool `json:"known"`
	// Partners names the connected partners this person may write with;
	// PartnerDomains lists every partner they are chosen for, in any state.
	Partners       []string `json:"partners"`
	PartnerDomains []string `json:"partnerDomains"`
}

// deviceView is one of a person's devices as the People page shows it.
type deviceView struct {
	ID     uint32 `json:"id"`
	Label  string `json:"label"`
	Joined int64  `json:"joined"`
	App    string `json:"app,omitempty"`
	// AddedBy is the device that approved this one; zero for one that
	// joined with an invite.
	AddedBy uint32 `json:"addedBy,omitempty"`
	// Seen is the day, in UTC, it last signed in.
	Seen int64 `json:"seen,omitempty"`
}

// removedView is a device that another of the person's devices removed, as
// the People page shows it.
type removedView struct {
	Label string `json:"label"`
	By    string `json:"by"`
	// ByGone says the device that did it was removed too since.
	ByGone bool  `json:"byGone,omitempty"`
	At     int64 `json:"at"`
}

// The People page shows a removed device for removedShown, and at most
// removedMost of one person's.
const (
	removedShown = 30 * 24 * time.Hour
	removedMost  = proto.MaxDevices
)

// removedLately lists the devices that others of the person's devices
// removed lately, the newest first.
func removedLately(p store.Person, now time.Time) []removedView {
	out := []removedView{}
	for _, g := range slices.Backward(p.Removed) {
		if len(out) == removedMost {
			break
		}
		if g.By != 0 && now.Sub(time.Unix(g.Removed, 0)) <= removedShown {
			out = append(out, removedView{Label: g.Label, By: g.ByLabel, ByGone: p.Device(g.By) == nil, At: g.Removed})
		}
	}
	return out
}

func (s *Server) peopleList(w http.ResponseWriter, _ *http.Request, _ string) {
	o, _, _ := s.org()
	people, err := s.st.People()
	if err != nil {
		fail(w, http.StatusInternalServerError, "The list could not be read.")
		return
	}
	conns, _ := s.st.Connections()
	sort.Slice(conns, func(i, j int) bool { return conns[i].Name < conns[j].Name })
	out := make([]personView, 0, len(people))
	for _, p := range people {
		v := personView{Username: p.Username, Address: p.Username + "@" + o.Domain, Name: p.Name, State: p.State, InviteExpires: p.InviteExpires,
			Created: p.Created, Known: p.HadDevice(), Devices: []deviceView{}, Removed: removedLately(p, s.now()), Partners: []string{}, PartnerDomains: []string{}}
		for _, d := range p.Devices {
			v.Devices = append(v.Devices, deviceView{ID: d.ID, Label: d.Label, Joined: d.Joined, App: d.App, AddedBy: d.AddedBy, Seen: d.Seen})
		}
		for _, c := range conns {
			if !c.Allows(p.Username) {
				continue
			}
			v.PartnerDomains = append(v.PartnerDomains, c.Domain)
			if c.State == store.Connected {
				v.Partners = append(v.Partners, c.Name)
			}
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) inviteText(code string) string {
	o, _, _ := s.org()
	var groups []string
	for i := 0; i < len(code); i += 4 {
		groups = append(groups, code[i:min(i+4, len(code))])
	}
	return o.Domain + "/" + strings.Join(groups, "-")
}

func (s *Server) peopleInvite(w http.ResponseWriter, r *http.Request, admin string) {
	var in struct {
		Username string   `json:"username"`
		Name     string   `json:"name"`
		Partners []string `json:"partners"`
		// Renew is the Created of the invited person whose invite is
		// renewed; without it, the invite is for someone new.
		Renew int64 `json:"renew"`
		// Was are the partners the page showed for a person whose invite is
		// renewed with a partner list.
		Was []string `json:"was"`
	}
	if readJSON(r, 128<<10, &in) != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	if in.Renew != 0 && in.Partners != nil && in.Was == nil {
		fail(w, http.StatusBadRequest, oldPage)
		return
	}
	user := strings.ToLower(strings.TrimSpace(in.Username))
	name, ok := proto.DisplayName(in.Name)
	if !proto.Username(user) || !ok {
		fail(w, http.StatusBadRequest, "Enter a name and a short user name of lowercase letters and digits.")
		return
	}
	partners, ok := s.knownPartners(in.Partners)
	if !ok {
		stale(w, http.StatusBadRequest, "Choose partners from your Partners page.")
		return
	}
	// Without a partner list, a renewed invite keeps the person's partners.
	if in.Partners == nil {
		partners = nil
	}
	// The person, the code and their partners are made in one change, so an
	// invite is either made whole, with a code to send, or not at all.
	var code string
	var p store.Person
	var changed []string
	var err error
	if in.Renew != 0 {
		code, p, changed, err = s.st.RenewInvite(user, name, in.Renew, in.Was, partners)
	} else {
		code, p, changed, err = s.st.NewInvite(user, name, partners)
	}
	switch {
	case errors.Is(err, store.ErrLeft):
		d, _ := s.st.Departure(user)
		fail(w, http.StatusConflict, "The user name "+user+" belonged to "+d.Name+", who left on "+day(d.Left)+". Choose another, so no one takes a new person for them.")
		return
	case errors.Is(err, store.ErrInvited):
		fail(w, http.StatusConflict, "The user name "+user+" is already invited, for "+p.Name+". Choose another user name, or press New invite next to "+p.Name+" on the People page.")
		return
	case errors.Is(err, store.ErrRefused):
		fail(w, http.StatusConflict, "This person already uses Mohur. They add another computer themselves, under Your devices in their app. New device is only for someone who lost every device.")
		return
	case errors.Is(err, store.ErrNameKept):
		fail(w, http.StatusConflict, p.Name+" had a device, so colleagues and partners know them by that name. It stays as it is.")
		return
	case errors.Is(err, store.ErrNotFound):
		fail(w, http.StatusConflict, "This invite was withdrawn or made again meanwhile. Look at the People page again.")
		return
	case errors.Is(err, store.ErrPartners):
		stale(w, http.StatusBadRequest, "Choose partners from your Partners page. No invite was made.")
		return
	case errors.Is(err, store.ErrStale):
		stale(w, http.StatusConflict, "The partners "+p.Name+" can write with were changed on another page meanwhile, so no invite was made.")
		return
	case errors.Is(err, store.ErrNoNumbers) && in.Renew != 0:
		fail(w, http.StatusConflict, noNumbers(p.Name))
		return
	case errors.Is(err, store.ErrNoNumbers):
		fail(w, http.StatusConflict, "The user name "+user+" had every device number Mohur gives one person, after the server was put back from copies. Choose another user name.")
		return
	case err != nil:
		fail(w, http.StatusInternalServerError, "The invite could not be made.")
		return
	}
	s.partnersChanged(changed)
	s.log.Info("invite made", "admin", admin, "person", user, "renewed", in.Renew != 0, "partners", len(partners))
	writeJSON(w, http.StatusOK, map[string]any{"invite": s.inviteText(code), "expires": p.InviteExpires})
}

// knownPartners checks domains an admin picked against the partner list.
func (s *Server) knownPartners(domains []string) ([]string, bool) {
	if len(domains) > 1000 {
		return nil, false
	}
	out := make([]string, 0, len(domains))
	for _, d := range domains {
		d, err := proto.Domain(d)
		if err != nil {
			return nil, false
		}
		if _, err := s.st.Connection(d); err != nil {
			return nil, false
		}
		out = append(out, d)
	}
	return out, true
}

// partnersChanged tells apps here and the partners whose lists changed.
func (s *Server) partnersChanged(domains []string) {
	if len(domains) == 0 {
		return
	}
	s.changed()
	for _, d := range domains {
		s.tellPartners(d)
	}
}

// peoplePartners sets which partners one person may write with, over those
// the page showed (was) and no others.
func (s *Server) peoplePartners(w http.ResponseWriter, r *http.Request, admin string) {
	var in struct {
		Username string   `json:"username"`
		Was      []string `json:"was"`
		Partners []string `json:"partners"`
	}
	if readJSON(r, 128<<10, &in) != nil || !proto.Username(in.Username) {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	if in.Was == nil {
		fail(w, http.StatusBadRequest, oldPage)
		return
	}
	partners, ok := s.knownPartners(in.Partners)
	if !ok {
		stale(w, http.StatusBadRequest, "Choose partners from your Partners page.")
		return
	}
	changed, err := s.st.SetPartners(in.Username, in.Was, partners)
	if errors.Is(err, store.ErrNotFound) {
		stale(w, http.StatusNotFound, "That person is not in your organization.")
		return
	}
	if errors.Is(err, store.ErrStale) {
		stale(w, http.StatusConflict, "This person's partners were changed on another page meanwhile, so nothing was saved.")
		return
	}
	if err != nil {
		stale(w, http.StatusBadRequest, "Choose partners from your Partners page.")
		return
	}
	if len(changed) != 0 {
		s.partnersChanged(changed)
		s.log.Info("person's partners changed", "admin", admin, "person", in.Username, "partners", len(partners))
	}
	writeJSON(w, http.StatusOK, map[string]any{"partners": partners})
}

// partnerChoices lists the partners an admin can pick, without asking them
// anything, for the invite and person dialogs.
func (s *Server) partnerChoices(w http.ResponseWriter, _ *http.Request, _ string) {
	conns, err := s.st.Connections()
	if err != nil {
		fail(w, http.StatusInternalServerError, "The list could not be read.")
		return
	}
	sort.Slice(conns, func(i, j int) bool { return conns[i].Name < conns[j].Name })
	type choice struct {
		Domain string `json:"domain"`
		Name   string `json:"name"`
		State  string `json:"state"`
	}
	out := make([]choice, 0, len(conns))
	for _, c := range conns {
		out = append(out, choice{Domain: c.Domain, Name: c.Name, State: c.State})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) peopleRemove(w http.ResponseWriter, r *http.Request, admin string) {
	var in struct {
		Username string `json:"username"`
		// Withdraw says the admin saw an invite never used: someone who
		// joined meanwhile is then not removed.
		Withdraw bool `json:"withdraw"`
		// Erase is what the page said becomes of the person's
		// conversations.
		Erase *bool `json:"erase"`
	}
	if readJSON(r, 4<<10, &in) != nil {
		fail(w, http.StatusBadRequest, "That person could not be removed.")
		return
	}
	if in.Withdraw {
		err := s.st.WithdrawInvite(in.Username)
		if errors.Is(err, store.ErrJoined) {
			fail(w, http.StatusConflict, "This person joined meanwhile, so nothing was withdrawn. To take them out, press Remove.")
			return
		}
		if err != nil {
			fail(w, http.StatusBadRequest, "That invite could not be withdrawn.")
			return
		}
		s.changed()
		s.tellPartners("")
		s.log.Info("invite withdrawn", "admin", admin, "person", in.Username)
		writeJSON(w, http.StatusOK, map[string]any{"left": false})
		return
	}
	if in.Erase == nil {
		fail(w, http.StatusBadRequest, oldPage)
		return
	}
	d, left, err := s.st.Remove(in.Username, admin, *in.Erase)
	if errors.Is(err, store.ErrStale) {
		stale(w, http.StatusConflict, "Whether a removed person's conversations are deleted was changed on another page meanwhile, so no one was removed. Press Remove again to see what holds now.")
		return
	}
	if err != nil {
		fail(w, http.StatusBadRequest, "That person could not be removed.")
		return
	}
	// Apps here and partners read the directory again at once, and those who
	// knew the person see that they left.
	s.changed()
	s.tellPartners("")
	if left {
		s.log.Info("person removed", "admin", admin, "person", in.Username, "partners told", len(d.Partners))
	} else {
		s.log.Info("invite withdrawn", "admin", admin, "person", in.Username)
	}
	writeJSON(w, http.StatusOK, map[string]any{"left": left})
}

// peopleReset removes a person's device and makes a new invite, for a lost or
// replaced computer. Their partners see a new-device notice afterwards.
func (s *Server) peopleReset(w http.ResponseWriter, r *http.Request, admin string) {
	var in struct {
		Username string `json:"username"`
	}
	if readJSON(r, 4<<10, &in) != nil {
		fail(w, http.StatusBadRequest, "That device could not be reset.")
		return
	}
	// The devices go and the new invite is made in one change, so a reset
	// always comes with a code to send.
	code, p, err := s.st.ResetDevice(in.Username)
	if errors.Is(err, store.ErrNoNumbers) {
		fail(w, http.StatusConflict, noNumbers(p.Name))
		return
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		stale(w, http.StatusNotFound, "That person is not on the list any more.")
		return
	case errors.Is(err, store.ErrRefused):
		stale(w, http.StatusConflict, p.Name+" has no device now, so there is nothing to reset. Choose New invite to make another invite.")
		return
	case err != nil:
		fail(w, http.StatusInternalServerError, "The devices could not be reset, so they still work.")
		return
	}
	s.changed()
	s.tellPartners("")
	s.log.Info("device reset", "admin", admin, "person", in.Username)
	writeJSON(w, http.StatusOK, map[string]any{"invite": s.inviteText(code), "expires": p.InviteExpires})
}

type partnerView struct {
	Domain  string `json:"domain"`
	Name    string `json:"name"`
	Server  string `json:"server"`
	State   string `json:"state"`
	Created int64  `json:"created"`
	// Since is store.Connection's: when it was connected or asked; none for
	// one that stands as it did before that was kept.
	Since        int64  `json:"since,omitempty"`
	SecurityCode string `json:"securityCode,omitempty"`
	NewKey       string `json:"newKey,omitempty"`
	NewName      string `json:"newName,omitempty"`
	NewCode      string `json:"newCode,omitempty"`
	// People are who here may write with the partner; Theirs is how many of
	// the partner's people our people see, and none until its list was read.
	// TheirsOld says the list is from before the partner stopped answering.
	People    []string `json:"people"`
	Theirs    *int     `json:"theirs,omitempty"`
	TheirsOld bool     `json:"theirsOld,omitempty"`
	// Version is store.VersionOlder when the partner must update Mohur, with
	// UpdateWords for our admin to pass on, as its own pages do not say so;
	// store.VersionNewer when this server must. Mail waits meanwhile.
	Version     string `json:"version,omitempty"`
	UpdateWords string `json:"updateWords,omitempty"`
	// HeldSince is when the oldest mail still waiting here for the partner
	// came; it is deleted QueueLifetime after that unless the partner takes
	// it first.
	HeldSince int64 `json:"heldSince,omitempty"`
	// HeldFiles says that the partner takes mail, and that what waits is files
	// it did not take now, with what was sent after each in its conversation.
	HeldFiles bool `json:"heldFiles,omitempty"`
	// Clock is how far the partner's clock was from ours at its last answer,
	// in seconds, when a minute or more; Now is our time then, so the page
	// can tell which clock is off against the admin's computer (C162).
	Clock int64 `json:"clock,omitempty"`
	Now   int64 `json:"now,omitempty"`
	// Owner is the domain a request's domain is registered under: Decline
	// refuses its requests for a while.
	Owner string `json:"owner,omitempty"`
	// Unsent says our request or acceptance has not reached the partner
	// yet; Mohur keeps sending it.
	Unsent bool `json:"unsent,omitempty"`
	// AddUs and Unanswered say why our request waits for nothing that comes
	// on its own: the partner's admin has to add us, or no one answered it
	// for as long as it is kept.
	AddUs      bool `json:"addUs,omitempty"`
	Unanswered bool `json:"unanswered,omitempty"`
}

// theirPeople counts the people of partner c that ours see, without those who
// left (C59). It is nil when their list was never read, and old when the
// partner no longer answers with a newer one.
func (s *Server) theirPeople(ctx context.Context, c store.Connection) (n *int, old bool) {
	s.partnerPeople(ctx, c, false)
	people, fetched, err := s.st.Directory(c.Domain)
	if err != nil || fetched.Unix() == 0 && len(people) == 0 {
		return nil, false
	}
	here := 0
	for _, p := range people {
		if p.Left == nil {
			here++
		}
	}
	// While its lists rest, an older one says nothing of whether it answers.
	return &here, s.now().Sub(fetched) >= dirFresh && s.resting(c.Domain) <= 0
}

func (s *Server) partnersList(w http.ResponseWriter, r *http.Request, _ string) {
	o, _, _ := s.org()
	conns, err := s.st.Connections()
	if err != nil {
		fail(w, http.StatusInternalServerError, "The list could not be read.")
		return
	}
	sort.Slice(conns, func(i, j int) bool { return conns[i].Domain < conns[j].Domain })
	// Count each connected partner's people at once; one that cannot be
	// reached shows its last known count.
	theirs, old := make([]*int, len(conns)), make([]bool, len(conns))
	var wg sync.WaitGroup
	for i, c := range conns {
		if c.State != store.Connected {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			theirs[i], old[i] = s.theirPeople(ctx, c)
		}()
	}
	wg.Wait()
	owed := map[string]string{}
	if all, err := s.st.OwedAll(); err == nil {
		for _, o := range all {
			owed[o.Conn.Domain] = o.What
		}
	}
	out := make([]partnerView, 0, len(conns))
	for i, c := range conns {
		v := partnerView{Domain: c.Domain, Name: c.Name, Server: c.Server, State: c.State, Created: c.Created, Since: c.Since,
			People: append([]string{}, c.People...), Theirs: theirs[i], TheirsOld: old[i], Version: c.Version}
		if c.Version == store.VersionOlder {
			v.UpdateWords = s.updateWords()
		}
		if since, ok := s.st.HeldSince(c.Domain); ok {
			v.HeldSince, v.HeldFiles = since, s.onlyFilesWait(c.Domain)
		}
		if off, ok := s.clockOffBy(c.Domain); ok {
			v.Clock, v.Now = off, s.now().Unix()
		}
		if k, err := proto.PublicKey(c.Key); err == nil {
			v.SecurityCode = proto.Fingerprint(o.Key(), k)
		}
		if c.State == store.Incoming {
			v.Owner = store.Owner(c.Domain)
		}
		v.Unsent = owed[c.Domain] == store.OweConnect && c.State == store.Outgoing || owed[c.Domain] == store.OweAccept && c.State == store.Connected
		v.AddUs = c.AddUs && c.State == store.Outgoing
		v.Unanswered = !v.Unsent && c.Unanswered(s.now())
		if c.NewKey != "" {
			v.NewKey, v.NewName = c.NewKey, c.NewName
			if k, err := proto.PublicKey(c.NewKey); err == nil {
				v.NewCode = proto.Fingerprint(o.Key(), k)
			}
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func discoverMessage(err error) string {
	switch {
	case errors.Is(err, discover.ErrNoRecord):
		return "That domain has no Mohur DNS record yet. Its admin adds it on their Domain page."
	case errors.Is(err, discover.ErrRecords):
		return "That domain has more than one Mohur DNS record, so it cannot be trusted until its admin deletes all but one. Their Domain page says so."
	case errors.Is(err, discover.ErrBadRecord):
		return "That domain's Mohur DNS record cannot be read. Its admin checks it on their Domain page."
	case errors.Is(err, discover.ErrLookup):
		return "DNS did not answer about that domain, from this server's resolver or that domain's DNS servers. Try again in a few minutes."
	case errors.Is(err, discover.ErrMismatch):
		return "That domain's DNS record and its server do not agree, so it cannot be trusted. Ask its admin to check their Domain page."
	case errors.Is(err, discover.ErrNotMohur):
		return "That organization's server answered, but not as Mohur does. Try again in a few minutes. If it stays so, ask its admin to check their Domain page."
	default:
		return "That organization's Mohur server could not be reached with a valid certificate."
	}
}

func (s *Server) partnerDomain(w http.ResponseWriter, r *http.Request) (string, bool) {
	var in struct {
		Domain string `json:"domain"`
	}
	if readJSON(r, 4<<10, &in) != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return "", false
	}
	d, err := proto.Domain(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(in.Domain), "https://"), "http://"))
	o, _, _ := s.org()
	if err != nil || d == o.Domain {
		fail(w, http.StatusBadRequest, "Enter the other organization's domain, such as partner.com.")
		return "", false
	}
	return d, true
}

func (s *Server) partnersPreview(w http.ResponseWriter, r *http.Request, _ string) {
	d, ok := s.partnerDomain(w, r)
	if !ok {
		return
	}
	doc, err := s.disc.Lookup(r.Context(), d)
	if err != nil {
		fail(w, http.StatusBadGateway, discoverMessage(err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"domain": doc.Domain, "name": doc.Name, "server": doc.Server})
}

func (s *Server) partnersConnect(w http.ResponseWriter, r *http.Request, admin string) {
	d, ok := s.partnerDomain(w, r)
	if !ok {
		return
	}
	doc, err := s.disc.Lookup(r.Context(), d)
	if err != nil {
		fail(w, http.StatusBadGateway, discoverMessage(err))
		return
	}
	c, err := s.st.Ask(doc)
	if err != nil {
		fail(w, http.StatusConflict, "There is already a connection with this organization.")
		return
	}
	// Ask made us Connected when the partner had asked us first; its answer
	// says whether it had (S8).
	ctx, cancel := context.WithTimeout(r.Context(), tellTry)
	asked := c.State
	c, theirs, err := s.askPartner(ctx, c)
	cancel()
	note := ""
	switch {
	case err == nil && theirs == store.KeyChanged:
		note = keyChangedNote(d)
	case err == nil && asked == store.Connected && c.State == store.Outgoing:
		note = withdrawnNote(d)
	case err == nil:
	case noticeRefused(err) && c.State == store.Outgoing:
		s.dropRequest(d)
		s.log.Info("connection request refused", "admin", admin, "partner", d, "err", err)
		fail(w, http.StatusConflict, d+" refused the request. Its admin can connect to you instead.")
		return
	case noticeRefused(err):
		s.log.Info("connection request refused", "admin", admin, "partner", d, "err", err)
		note = d + " did not take the connection. Ask its admin to look at its Partners page."
	case addFirst(err):
		// Sending it again does not help; its admin adding us does.
		s.log.Info("connection request kept: the partner's admin adds us", "admin", admin, "partner", d)
		note = "Request saved. " + addNote(d)
	default:
		s.log.Warn("connect request not delivered; it is sent again", "partner", d, "err", err)
		what := store.OweConnect
		if c.State == store.Connected {
			what = store.OweAccept
		}
		s.owe(c, what, true)
		note = connectNote(d, c.State, err)
	}
	if c.State == store.Connected {
		s.changed()
	}
	s.log.Info("connection requested", "admin", admin, "partner", d, "state", c.State)
	writeJSON(w, http.StatusOK, withNote(map[string]any{"state": c.State}, note))
}

// connectNote says why a request or acceptance has not reached the partner
// yet, and that Mohur sends it on its own.
func connectNote(d, state string, err error) string {
	switch {
	case state == store.Connected:
		return notReached(d)
	case partnerOlder(err):
		return "Request saved. " + d + " runs an older version of Mohur. Ask its admin to update Mohur; the request goes once it has."
	case clockOff(err):
		return "Request saved. The clocks of this server and " + d + " differ by more than five minutes, so it refused the request. It goes once they agree; the Partners page says which clock is off."
	case partnerNewer(err):
		return "Request saved. " + d + " runs a newer version of Mohur that no longer takes this server's requests. Update Mohur on this server; the request goes once it has."
	case requestsFull(err):
		return "Request saved. " + d + " has too many connection requests waiting. Ask its admin to answer them; Mohur keeps sending the request meanwhile."
	}
	return "Request saved. " + d + " could not be reached now; Mohur sends the request when it can."
}

// addNote says that a partner cannot check us from a request, as this
// server is not at a public address on port 443: its admin adds us.
func addNote(d string) string {
	return d + " cannot check your organization from a request, as this server is not at a public address on port 443. Ask its admin to add your organization on their Partners page; you are connected then."
}

// keyChangedNote says that a partner knew us by an earlier key: we set up
// our server again, and its admin must accept the new key.
func keyChangedNote(d string) string {
	return "Request sent. " + d + " knew your organization by an earlier key; you are connected once its admin accepts the new one."
}

// withdrawnNote says that a partner whose request we connected on had taken it
// back meanwhile, and has ours now.
func withdrawnNote(d string) string {
	return d + " had withdrawn its request, so yours was sent to it. You are connected once its admin accepts."
}

func notReached(d string) string {
	return d + " could not be reached now; Mohur tells it when it can."
}

func withNote(out map[string]any, note string) map[string]any {
	if note != "" {
		out["note"] = note
	}
	return out
}

func (s *Server) partnersAccept(w http.ResponseWriter, r *http.Request, admin string) {
	d, ok := s.partnerDomain(w, r)
	if !ok {
		return
	}
	// Verify the organization again now: accept only the key it still shows.
	if c, err := s.st.Connection(d); err == nil && c.State == store.Incoming {
		doc, err := s.disc.Lookup(r.Context(), d)
		if err != nil {
			fail(w, http.StatusBadGateway, discoverMessage(err))
			return
		}
		if doc.Key != c.Key {
			fail(w, http.StatusConflict, d+" has a new key since it asked, so this request no longer counts. Ask its admin to press Connect again, or connect to it from here: either takes its place.")
			return
		}
	}
	c, err := s.st.Accept(d)
	if err != nil {
		fail(w, http.StatusConflict, "There is no request from this organization to accept.")
		return
	}
	s.changed()
	note := ""
	if !s.tell(r.Context(), c, store.OweAccept) {
		note = notReached(d)
	}
	if _, err := s.st.Connection(d); errors.Is(err, store.ErrNotFound) {
		// It answered that it has no connection with us (endHere).
		fail(w, http.StatusConflict, d+" withdrew its request.")
		return
	}
	s.log.Info("connection accepted", "admin", admin, "partner", d)
	writeJSON(w, http.StatusOK, withNote(map[string]any{"state": c.State}, note))
}

func (s *Server) partnersRemove(w http.ResponseWriter, r *http.Request, admin string) {
	var in struct {
		Domain string `json:"domain"`
		// State is how the page showed the partner: what is declined,
		// cancelled or disconnected is that, never what it became meanwhile.
		State string `json:"state"`
	}
	if readJSON(r, 4<<10, &in) != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	d, err := proto.Domain(in.Domain)
	if err != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	if in.State == "" {
		fail(w, http.StatusBadRequest, oldPage)
		return
	}
	var c store.Connection
	if in.State == store.Incoming {
		c, err = s.st.Decline(d)
	} else {
		c, err = s.st.DisconnectIf(d, func(c store.Connection) bool { return c.State == in.State })
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		stale(w, http.StatusNotFound, "There is no connection with "+d+" any more.")
		return
	case errors.Is(err, store.ErrStale):
		stale(w, http.StatusConflict, "The connection with "+c.Name+" changed meanwhile, so it was left as it is. Its row shows how it stands now.")
		return
	case err != nil:
		fail(w, http.StatusInternalServerError, "The connection could not be removed.")
		return
	}
	// Declining a request keeps its owner from asking again for a while, and
	// tells the asker, so it waits for nothing.
	if c.State == store.Incoming {
		s.changed()
		note := ""
		if !s.tell(r.Context(), c, store.OweDisconnect) {
			note = notReached(d)
		}
		s.log.Info("connection request declined", "admin", admin, "partner", d, "owner", store.Owner(d))
		writeJSON(w, http.StatusOK, withNote(map[string]any{}, note))
		return
	}
	// Removed here first, which forgets what we owed the partner; then it is
	// told, now or later.
	s.retryDone(d)
	s.readAgain(d)
	s.changed()
	if c.State == store.KeyChanged && c.NewServer != "" {
		// Paused for a new key: the partner answers at its new server,
		// where it may have asked us and waits.
		c.Server = c.NewServer
	}
	note := ""
	if !s.tell(r.Context(), c, store.OweDisconnect) {
		note = notReached(d)
	}
	s.log.Info("connection removed", "admin", admin, "partner", d)
	writeJSON(w, http.StatusOK, withNote(map[string]any{}, note))
}

// partnersTrust accepts a partner's new key, after verifying it again now.
func (s *Server) partnersTrust(w http.ResponseWriter, r *http.Request, admin string) {
	var in struct {
		Domain string `json:"domain"`
		Key    string `json:"key"`
	}
	if readJSON(r, 4<<10, &in) != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	doc, err := s.disc.Lookup(r.Context(), in.Domain)
	if err != nil {
		fail(w, http.StatusBadGateway, discoverMessage(err))
		return
	}
	if doc.Key != in.Key {
		// It shows the key kept before the change again: nothing to accept
		// (C54).
		if back, err := s.st.KeyBack(doc); err == nil {
			s.keyBack(back)
			writeJSON(w, http.StatusOK, withNote(map[string]any{"state": back.State}, in.Domain+" shows its earlier key again, so nothing changed: you go on as before."))
			return
		}
		// Another key since: the page shows it to review.
		if s.st.KeyMismatch(doc) == nil {
			fail(w, http.StatusConflict, "The organization's key changed again. Review the new one.")
			return
		}
		fail(w, http.StatusConflict, "There is no key change to accept.")
		return
	}
	c, err := s.st.TrustNewKey(in.Domain, in.Key)
	if err != nil {
		fail(w, http.StatusConflict, "There is no key change to accept.")
		return
	}
	s.readAgain(in.Domain)
	s.changed()
	// A new key means the partner set up its server again and may not know
	// us: we ask again. If it asked us, both are connected now (C49).
	ctx, cancel := context.WithTimeout(r.Context(), tellTry)
	c, _, err = s.askPartner(ctx, c)
	cancel()
	note := ""
	switch {
	case err == nil:
	case noticeRefused(err):
		note = "New key accepted. " + in.Domain + " did not take the connection. Ask its admin to look at its Partners page."
	case addFirst(err):
		note = "New key accepted. " + addNote(in.Domain)
	default:
		s.owe(c, store.OweConnect, true)
		note = "New key accepted. " + connectNote(in.Domain, c.State, err)
	}
	s.log.Info("partner key accepted", "admin", admin, "partner", in.Domain, "state", c.State)
	writeJSON(w, http.StatusOK, withNote(map[string]any{"state": c.State}, note))
}

// keyBack follows a paused connection that goes on with the key kept before
// the change: held mail goes at once, and a request of ours is sent again,
// since what was owed went while it was paused.
func (s *Server) keyBack(c store.Connection) {
	if c.State == store.Outgoing {
		s.owe(c, store.OweConnect, false)
	}
	s.retryDone(c.Domain)
	s.readAgain(c.Domain)
	s.changed()
	s.log.Info("partner shows its earlier key again; connection goes on", "partner", c.Domain, "state", c.State)
}

// partnerAccess answers who here may write with one partner, for the dialog
// that changes it, without asking the partner anything.
func (s *Server) partnerAccess(w http.ResponseWriter, r *http.Request, _ string) {
	d, err := proto.Domain(r.URL.Query().Get("domain"))
	if err != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	c, err := s.st.Connection(d)
	if err != nil {
		fail(w, http.StatusNotFound, "There is no connection with "+d+" any more.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"domain": c.Domain, "name": c.Name, "people": append([]string{}, c.People...)})
}

// partnersAccess sets who here may write with a partner: only the chosen
// people, or no one, over the list the page showed (was) and no other. The
// partner then sees only them, and our server refuses anything to or from
// anyone else here.
func (s *Server) partnersAccess(w http.ResponseWriter, r *http.Request, admin string) {
	var in struct {
		Domain string   `json:"domain"`
		Was    []string `json:"was"`
		People []string `json:"people"`
	}
	if readJSON(r, 1<<20, &in) != nil || len(in.People) > store.MaxChosen {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	if in.Was == nil {
		fail(w, http.StatusBadRequest, oldPage)
		return
	}
	d, err := proto.Domain(in.Domain)
	if err != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	for _, u := range in.People {
		if !proto.Username(u) {
			fail(w, http.StatusBadRequest, "Choose people from your organization.")
			return
		}
	}
	c, changed, err := s.st.SetAccess(d, in.Was, in.People)
	switch {
	case errors.Is(err, store.ErrNotFound):
		stale(w, http.StatusNotFound, "There is no connection with "+d+" any more.")
		return
	case errors.Is(err, store.ErrStale):
		stale(w, http.StatusConflict, "Who can write with "+c.Name+" was changed on another page meanwhile, so nothing was saved.")
		return
	case errors.Is(err, store.ErrRefused):
		stale(w, http.StatusBadRequest, "Choose people from your organization.")
		return
	case err != nil:
		fail(w, http.StatusInternalServerError, "The choice could not be saved.")
		return
	}
	if changed {
		s.changed()
		s.tellPartners(c.Domain)
		s.log.Info("partner access changed", "admin", admin, "partner", c.Domain, "people", len(c.People))
	}
	writeJSON(w, http.StatusOK, map[string]any{"people": append([]string{}, c.People...)})
}

// noNumbers says why no device can join for someone who had every device
// number there is.
func noNumbers(name string) string {
	return name + " had every device number Mohur gives one person, so no new device can join for them. Remove them, then invite them under a new user name."
}
