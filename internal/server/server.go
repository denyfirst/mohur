// Package server is mohurd's HTTPS surface: the admin pages and their API,
// the desktop app's API and the federation API other Mohur servers call.
package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log/slog"

	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/denyfirst/mohur/internal/backups"
	"github.com/denyfirst/mohur/internal/discover"
	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
	"github.com/denyfirst/mohur/internal/updates"
	"github.com/denyfirst/mohur/web"
)

// Server serves one organization.
type Server struct {
	st      *store.Store
	disc    *discover.Verifier
	log     *slog.Logger
	clock   atomic.Pointer[func() time.Time]
	oldest  atomic.Pointer[string]
	updates *updates.Service
	backups *backups.Service
	cert    Certificate
	// left keeps the signed departures apps and partners are told of.
	left leftList

	mu        sync.Mutex
	admins    map[[32]byte]adminSession
	clients   map[[32]byte]clientSession
	setupSeed map[[32]byte]pendingSeed // setup or reset code hash -> seed offered
	waiters   map[string][]chan struct{}
	limits    limiter
	// proved is limits for those who prove who they are (allowFor).
	proved  limiter
	spends  limiter          // one-time prekey budgets
	retries map[string]retry // partners whose held mail waits for its next try
	serving map[string]bool  // partners whose held mail is being sent now
	// behind holds, for each partner that takes mail while files for it wait,
	// the conversations with mail that waits; other mail for it goes at once.
	// since is, while a partner's held mail is being sent, the conversations of
	// what was held since that was last read.
	behind, since map[string]map[conversation]bool
	// challengeKey makes and checks app sign-in challenges; signedNow and
	// signedBefore are the challenges that signed in since signedSince and
	// in the minute before it.
	challengeKey            [32]byte
	signedNow, signedBefore map[string]bool
	signedSince             time.Time
	// pastCheck holds the one place for the app sign-ins of addresses that
	// send more than an office does (checkSignIn).
	pastCheck chan struct{}
	// directory changes whenever who can write to whom may have changed:
	// people, partners or a partner's people. Apps read it with their mail.
	directory int64
	// heldWork is the held mail being sent, one worker per partner.
	heldWork sync.WaitGroup
	// fileQuiet is how long a file going to a partner may stand still.
	fileQuiet atomic.Int64
	// owedNext is when each partner's owed notice is next tried, paying the
	// partners whose notice is being sent now, and owedWork those tries.
	owedNext map[string]retry
	// clocks is how far each partner's clock is from ours, in seconds,
	// where its last answer showed a minute or more (clockSeen).
	clocks   map[string]int64
	paying   map[string]bool
	owedWork sync.WaitGroup
	// dirs are the partners whose people are being read, or whose last read
	// failed; dirWork is those reads.
	dirs    map[string]*dirRead
	dirWork sync.WaitGroup
	dirWait atomic.Int64
	dirTry  atomic.Int64
	// refreshes are the partners whose change notices were acted on lately;
	// tellWork is the notices this server is sending its partners.
	refreshes  map[string]*partnerRefresh
	changedGap atomic.Int64
	// rests says until when no list of a partner's people is read, as its
	// last took long to check; restAfter says for how long, and tests
	// replace it.
	rests    map[string]time.Time
	restTime atomic.Pointer[func(took time.Duration) time.Duration]
	tellWork sync.WaitGroup

	// pace is how slowly a request may move (S21).
	pace atomic.Pointer[pace]
	// stopping closes when mohurd stops, so the inbox requests that wait
	// answer at once; reqN counts the requests being handled, and reqClosed
	// turns new ones away once Wait began (C82).
	stopping  chan struct{}
	stopOnce  sync.Once
	reqMu     sync.Mutex
	reqIdle   *sync.Cond
	reqN      int
	reqClosed bool
	// olderBy holds, by the partner each claims to be, the large bodies of
	// older senders being read before their signature checks (olderRead).
	olderMu sync.Mutex
	olderBy map[string]bool
	// appMail and fedMail are the room for mail in the requests and answers
	// of apps and of partners, and asks for each person's requests at once.
	appMail, fedMail, asks *room
}

type adminSession struct {
	username string
	expires  time.Time
	// codeFails is how many wrong codes came with the admin's password
	// before this sign-in or a confirm since; the pages show it until the
	// password changes.
	codeFails int
	// fresh is until when the admin may change their own sign-in without
	// confirming it is them: freshProof after signing in or a confirm.
	fresh time.Time
	// misses counts wrong confirms in a row; confirmMisses end the session.
	misses int
	// recovery means a recovery code opened or confirmed the session, so the
	// admin's phone may be lost (C114).
	recovery bool
}

type clientSession struct {
	user    string
	device  uint32
	expires time.Time
}

// New makes a server over an open store.
func New(st *store.Store, disc *discover.Verifier, log *slog.Logger) *Server {
	s := &Server{st: st, disc: disc, log: log,
		admins: map[[32]byte]adminSession{}, clients: map[[32]byte]clientSession{},
		setupSeed: map[[32]byte]pendingSeed{}, waiters: map[string][]chan struct{}{},
		limits: limiter{windows: map[string]*window{}}, proved: limiter{windows: map[string]*window{}, fullLog: "the limit table of those who prove who they are is full: new ones are refused until windows end"}, spends: newSpends(), retries: map[string]retry{}, serving: map[string]bool{}, behind: map[string]map[conversation]bool{}, since: map[string]map[conversation]bool{}, dirs: map[string]*dirRead{}, refreshes: map[string]*partnerRefresh{}, rests: map[string]time.Time{}, owedNext: map[string]retry{}, clocks: map[string]int64{}, paying: map[string]bool{}, directory: time.Now().Unix()}
	s.stopping, s.pastCheck = make(chan struct{}), make(chan struct{}, 1)
	s.olderBy = map[string]bool{}
	s.appMail, s.fedMail, s.asks = mailRoom("apps"), mailRoom("partners"), personRoom()
	s.reqIdle = sync.NewCond(&s.reqMu)
	s.setPace(defaultPace)
	s.fileQuiet.Store(int64(fileQuiet))
	if _, err := rand.Read(s.challengeKey[:]); err != nil {
		panic("mohur: random source failed")
	}
	s.SetClock(time.Now)
	s.setDirTimes(dirWait, dirTry)
	s.setChangedGap(changedGap)
	s.setRestTime(restAfter)
	s.setOldestApp(OldestApp)
	return s
}

// SetClock replaces the clock; tests only. It is safe while requests run.
func (s *Server) SetClock(now func() time.Time) { s.clock.Store(&now) }

func (s *Server) now() time.Time { return (*s.clock.Load())() }

// Handler returns the complete HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /.well-known/mohur", s.wellKnown)

	// Admin pages: one document; the script shows the right view.
	mux.HandleFunc("GET /{$}", s.page)
	for _, p := range []string{"/people", "/partners", "/reports", "/domain", "/server", "/account", "/signin", "/setup", "/reset"} {
		mux.HandleFunc("GET "+p, s.page)
	}
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", web.Assets()))

	mux.HandleFunc("GET /admin/api/state", s.adminState)
	mux.HandleFunc("POST /admin/api/setup/start", s.setupStart)
	mux.HandleFunc("POST /admin/api/setup/finish", s.setupFinish)
	mux.HandleFunc("POST /admin/api/signin", s.signIn)
	mux.HandleFunc("POST /admin/api/signout", s.signOut)
	mux.HandleFunc("POST /admin/api/reset/start", s.resetStart)
	mux.HandleFunc("POST /admin/api/reset/finish", s.resetFinish)
	mux.HandleFunc("POST /admin/api/domain/check", s.admin(s.domainCheck))
	mux.HandleFunc("GET /admin/api/people", s.admin(s.peopleList))
	mux.HandleFunc("POST /admin/api/people/invite", s.admin(s.peopleInvite))
	mux.HandleFunc("POST /admin/api/people/remove", s.admin(s.peopleRemove))
	mux.HandleFunc("POST /admin/api/people/reset", s.admin(s.peopleReset))
	mux.HandleFunc("POST /admin/api/people/devices/remove", s.admin(s.peopleDeviceRemove))
	mux.HandleFunc("POST /admin/api/people/partners", s.admin(s.peoplePartners))
	mux.HandleFunc("GET /admin/api/people/left", s.admin(s.peopleLeft))
	mux.HandleFunc("GET /admin/api/retention", s.admin(s.retentionState))
	mux.HandleFunc("POST /admin/api/retention", s.admin(s.retentionSet))
	mux.HandleFunc("GET /admin/api/partners", s.admin(s.partnersList))
	mux.HandleFunc("GET /admin/api/partners/choices", s.admin(s.partnerChoices))
	mux.HandleFunc("POST /admin/api/partners/preview", s.admin(s.partnersPreview))
	mux.HandleFunc("POST /admin/api/partners/connect", s.admin(s.partnersConnect))
	mux.HandleFunc("POST /admin/api/partners/accept", s.admin(s.partnersAccept))
	mux.HandleFunc("POST /admin/api/partners/remove", s.admin(s.partnersRemove))
	mux.HandleFunc("POST /admin/api/partners/trust", s.admin(s.partnersTrust))
	mux.HandleFunc("GET /admin/api/partners/access", s.admin(s.partnerAccess))
	mux.HandleFunc("POST /admin/api/partners/access", s.admin(s.partnersAccess))
	mux.HandleFunc("GET /admin/api/reports", s.admin(s.reportsList))
	mux.HandleFunc("POST /admin/api/reports/close", s.admin(s.reportsClose))
	mux.HandleFunc("GET /admin/api/updates", s.admin(s.updatesState))
	mux.HandleFunc("POST /admin/api/updates/check", s.admin(s.updatesCheck))
	mux.HandleFunc("POST /admin/api/updates/daily", s.admin(s.updatesDaily))
	mux.HandleFunc("GET /admin/api/backups", s.admin(s.backupsState))
	mux.HandleFunc("GET /admin/api/certificate", s.admin(s.certificateState))
	mux.HandleFunc("POST /admin/api/look", s.admin(s.adminLook))
	mux.HandleFunc("POST /admin/api/account/confirm", s.own(s.accountConfirm))
	mux.HandleFunc("POST /admin/api/account/password", s.fresh(s.accountPassword))
	mux.HandleFunc("POST /admin/api/account/authenticator", s.fresh(s.accountAuthenticator))
	mux.HandleFunc("POST /admin/api/account/authenticator/finish", s.fresh(s.accountAuthenticatorFinish))
	mux.HandleFunc("POST /admin/api/account/recovery", s.fresh(s.accountRecovery))

	mux.HandleFunc("POST /api/v1/join", s.join)
	mux.HandleFunc("POST /api/v1/session/challenge", s.sessionChallenge)
	mux.HandleFunc("POST /api/v1/session", s.sessionCreate)
	mux.HandleFunc("GET /api/v1/contacts", s.client(s.contacts))
	mux.HandleFunc("GET /api/v1/keys", s.client(s.keys))
	mux.HandleFunc("GET /api/v1/prekeys", s.client(s.prekeyCount))
	mux.HandleFunc("POST /api/v1/prekeys", s.client(s.prekeys))
	mux.HandleFunc("POST /api/v1/send", s.client(s.send))
	mux.HandleFunc("GET /api/v1/inbox", s.client(s.inbox))
	mux.HandleFunc("POST /api/v1/inbox/ack", s.client(s.ack))
	mux.HandleFunc("POST /api/v1/blobs", s.client(s.blobUpload))
	mux.HandleFunc("GET /api/v1/blobs/{id}", s.client(s.blobDownload))
	mux.HandleFunc("POST /api/v1/report", s.client(s.report))
	mux.HandleFunc("GET /api/v1/devices", s.client(s.devicesList))
	mux.HandleFunc("POST /api/v1/devices/remove", s.client(s.devicesRemove))
	mux.HandleFunc("POST /api/v1/devices/link", s.client(s.linkStart))
	mux.HandleFunc("GET /api/v1/devices/link", s.client(s.linkWaiting))
	mux.HandleFunc("POST /api/v1/devices/link/approve", s.client(s.linkApprove))
	mux.HandleFunc("POST /api/v1/devices/link/cancel", s.client(s.linkCancel))
	// The new computer has no session yet: it shows the code instead.
	mux.HandleFunc("POST /api/v1/devices/link/ask", s.linkAsk)
	mux.HandleFunc("POST /api/v1/devices/link/result", s.linkResult)

	// The paths keep v1: the version is in what is signed (proto.ContextFed)
	// and in the Mohur-Fed header of every answer.
	mux.HandleFunc("POST /fed/v1/connect", s.fedRoute(s.fedConnect))
	mux.HandleFunc("POST /fed/v1/accept", s.fedRoute(s.fed(fedNotice, s.fedAccept)))
	mux.HandleFunc("POST /fed/v1/disconnect", s.fedRoute(s.fed(fedNotice, s.fedDisconnect)))
	mux.HandleFunc("GET /fed/v1/directory", s.fedRoute(s.fed(fedNoBody, s.fedDirectory)))
	mux.HandleFunc("GET /fed/v1/keys", s.fedRoute(s.fed(fedNoBody, s.fedKeys)))
	mux.HandleFunc("POST /fed/v1/deliver", s.fedRoute(s.fed(maxMailBody, s.fedDeliver)))
	mux.HandleFunc("POST /fed/v1/changed", s.fedRoute(s.fed(fedNotice, s.fedChanged)))
	mux.HandleFunc("PUT /fed/v1/blobs/{id}", s.fedRoute(s.fedBlob))

	return s.tracked(s.paced(secureHeaders(mux)))
}

func secureHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Strict-Transport-Security", "max-age=63072000")
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Referrer-Policy", "no-referrer")
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Cross-Origin-Opener-Policy", "same-origin")
		hd.Set("Cross-Origin-Resource-Policy", "same-origin")
		hd.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), interest-cohort=()")
		hd.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		hd.Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

// sweepEvery is how often tidy runs.
const sweepEvery = 10 * time.Minute

// tidy is the ten-minute sweep: old data, ended sessions and offered keys go,
// and an expired setup code is replaced.
func (s *Server) tidy() {
	if err := s.st.Sweep(); err != nil {
		s.log.Warn("sweep failed", "err", err)
	}
	s.expireSessions()
	s.renewSetupCode()
}

// Run starts background work: sweeping old data, re-checking partners and
// trying again the mail held for partners that could not be reached. Once
// ctx ends, it returns when the held mail and owed notices being sent have
// stopped (C82).
func (s *Server) Run(ctx context.Context) {
	held := make(chan struct{})
	go func() {
		defer close(held)
		s.holdLoop(ctx)
	}()
	defer func() { <-held }()
	sweep := time.NewTicker(sweepEvery)
	// A restart starts the ticker again; partners not checked for as long are
	// checked now.
	s.recheckPartners(ctx, recheckEvery)
	recheck := time.NewTicker(recheckEvery)
	defer sweep.Stop()
	defer recheck.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sweep.C:
			s.tidy()
		case <-recheck.C:
			s.recheckPartners(ctx, 0)
		}
	}
}

func (s *Server) expireSessions() {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.admins {
		if now.After(v.expires) {
			delete(s.admins, k)
		}
	}
	for k, v := range s.clients {
		if now.After(v.expires) {
			delete(s.clients, k)
		}
	}
	for k, v := range s.setupSeed {
		if now.After(v.expires) {
			delete(s.setupSeed, k)
		}
	}
	s.limits.drop(now)
	s.proved.drop(now)
	s.spends.drop(now)
	for k, r := range s.refreshes {
		if !r.running && time.Since(r.began) > time.Duration(s.changedGap.Load()) {
			delete(s.refreshes, k)
		}
	}
	for k, until := range s.rests {
		if time.Now().After(until) {
			delete(s.rests, k)
		}
	}
}

// recheckEvery is how often partners are verified again.
const recheckEvery = 6 * time.Hour

// recheckPartners verifies partners again: those not checked for at least
// since, or all. A connection or request of ours whose partner shows another
// verified key is paused until an admin accepts it. A paused one whose
// partner shows the earlier key again goes on as it was (C54); one that shows
// yet another key shows the newest. A partner that cannot be reached is left
// as it is.
func (s *Server) recheckPartners(ctx context.Context, since time.Duration) {
	conns, err := s.st.Connections()
	if err != nil {
		return
	}
	now := s.now()
	for _, c := range conns {
		if c.State == store.Incoming || (since > 0 && now.Sub(time.Unix(c.Checked, 0)) < since) {
			continue
		}
		d, err := s.disc.Lookup(ctx, c.Domain)
		if err != nil {
			continue
		}
		switch {
		case d.Key == c.Key && c.State == store.KeyChanged:
			if back, err := s.st.KeyBack(d); err == nil {
				s.keyBack(back)
			}
		case d.Key == c.Key:
			_ = s.st.Checked(d)
		case c.State == store.KeyChanged && d.Key == c.NewKey:
			// Still the key shown for review.
		default:
			if s.st.KeyMismatch(d) == nil {
				s.changed()
				s.log.Warn("partner key changed; connection paused", "partner", c.Domain, "was", c.State)
			}
		}
	}
}

func (s *Server) org() (store.Org, ed25519.PrivateKey, bool) {
	o, k, err := s.st.Org()
	return o, k, err == nil
}

func (s *Server) wellKnown(w http.ResponseWriter, _ *http.Request) {
	o, k, ok := s.org()
	if !ok {
		http.NotFound(w, nil)
		return
	}
	d := proto.OrgDoc{Domain: o.Domain, Name: o.Name, Server: o.Server, Key: proto.B64(o.Pub)}
	proto.SignOrg(&d, k)
	writeJSON(w, http.StatusOK, d)
}

// page sends the one admin document, drawn in the colour scheme the admin
// picked: the account's choice when signed in, else the browser's copy of it.
func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	look := requestLook(r)
	if admin, ok := s.adminSession(r); ok {
		saved := s.st.AdminLook(admin)
		if saved != look {
			http.SetCookie(w, lookCookieOf(saved))
		}
		look = saved
	}
	page, ok := withLook(web.Page(), look)
	if !ok {
		fail(w, http.StatusInternalServerError, "Refused.")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(page)
}

// lookCookie carries the admin's colour scheme to the pages drawn before
// anyone signs in, so the sign-in page looks like the pages it opens. The
// admin account keeps the choice; the browser holds only a copy of one fixed
// word, "light" or "dark", which this server writes when it draws the page
// for a signed-in admin or the choice changes. Following the system holds
// nothing.
const lookCookie = "mohur-look"

func lookCookieOf(look string) *http.Cookie {
	c := &http.Cookie{Name: lookCookie, Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode}
	if look == "light" || look == "dark" {
		c.Value, c.MaxAge = look, 400*24*60*60
	}
	return c
}

// requestLook reads that copy: exactly one such cookie, holding one of the
// two words. Anything else follows the system.
func requestLook(r *http.Request) string {
	value, count := "", 0
	for _, c := range r.Cookies() {
		if c.Name == lookCookie {
			value = c.Value
			count++
		}
	}
	// The words returned are this program's own, never the cookie's bytes.
	if count == 1 {
		switch value {
		case "light":
			return "light"
		case "dark":
			return "dark"
		}
	}
	return ""
}

// pageRoot is the admin document's root tag, where the scheme is written.
const pageRoot = `<html lang="en">`

// withLook writes a colour scheme on the page's root tag, so the page is
// drawn in it from its first paint. Only the two words are written; a page
// without exactly one root tag is refused rather than drawn in the other
// scheme.
func withLook(page []byte, look string) ([]byte, bool) {
	if bytes.Count(page, []byte(pageRoot)) != 1 {
		return nil, false
	}
	switch look {
	case "light":
		return bytes.Replace(page, []byte(pageRoot), []byte(`<html lang="en" data-theme="light">`), 1), true
	case "dark":
		return bytes.Replace(page, []byte(pageRoot), []byte(`<html lang="en" data-theme="dark">`), 1), true
	}
	return page, true
}

// adminLook keeps the colour scheme the admin picked, and the browser's copy.
func (s *Server) adminLook(w http.ResponseWriter, r *http.Request, admin string) {
	var in struct {
		Look *string `json:"look"`
	}
	if readJSON(r, 1<<10, &in) != nil || in.Look == nil || !store.LookOK(*in.Look) {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	if err := s.st.SetAdminLook(admin, *in.Look); err != nil {
		fail(w, http.StatusInternalServerError, "Refused.")
		return
	}
	http.SetCookie(w, lookCookieOf(*in.Look))
	writeJSON(w, http.StatusOK, map[string]any{"look": *in.Look})
}

// Waiters let a long-polling inbox request return as soon as mail arrives.
func (s *Server) wait(user string) (chan struct{}, func()) {
	ch := make(chan struct{})
	s.mu.Lock()
	s.waiters[user] = append(s.waiters[user], ch)
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		list := s.waiters[user]
		for i, c := range list {
			if c == ch {
				s.waiters[user] = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(s.waiters[user]) == 0 {
			delete(s.waiters, user)
		}
	}
}

func (s *Server) notify(user string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ch := range s.waiters[user] {
		close(ch)
	}
	delete(s.waiters, user)
}

// changed records that who can write to whom may have changed and wakes every
// waiting app, so each reads its contacts at once instead of within a minute.
func (s *Server) changed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.directory++
	for user, list := range s.waiters {
		for _, ch := range list {
			close(ch)
		}
		delete(s.waiters, user)
	}
}

func (s *Server) directoryVersion() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.directory
}

// tellPartners lets connected partners (or only the one named) know that
// our people changed, so their apps show it at once. It is best effort:
// partners read our directory again within a minute anyway.
func (s *Server) tellPartners(only string) {
	conns, err := s.st.Connections()
	if err != nil {
		return
	}
	for _, c := range conns {
		if c.State != store.Connected || (only != "" && c.Domain != only) {
			continue
		}
		s.tellWork.Add(1)
		go func(c store.Connection) {
			defer s.tellWork.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := s.fedCall(ctx, c, "POST", "/fed/v1/changed", struct{}{}, nil); err != nil {
				s.log.Debug("partner not told of a change", "partner", c.Domain, "err", err)
			}
		}(c)
	}
}

func randomID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("mohur: random source failed")
	}
	return proto.B64(b)
}

func randomToken() (string, [32]byte) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("mohur: random source failed")
	}
	t := proto.B64(b)
	return t, sha256.Sum256([]byte(t))
}

// Problem is the JSON error body. Message is safe to show to a person.
type Problem struct {
	Error string `json:"error"`
	// Again means the step needs its code entered again: the page asks for
	// it and keeps the rest (C121).
	Again bool `json:"again,omitempty"`
	// Stale means the change was decided on something that changed
	// meanwhile: the page reads it again and shows it before it asks anew.
	Stale bool `json:"stale,omitempty"`
	// Waits means the message is refused only for now, for the reason given:
	// the app keeps it, shows the reason with it and tries again (C156).
	Waits bool `json:"waits,omitempty"`
}

// oldPage answers a page that does not say what it showed, as one opened
// before this server was updated.
const oldPage = "This page is from before an update of Mohur. Load it again, then choose once more."

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, Problem{Error: msg})
}

// failWaits refuses a message for now, for a reason that whoever wrote it
// can read while it waits.
func failWaits(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, Problem{Error: msg, Waits: true})
}

// stale refuses a change decided on something that changed meanwhile.
func stale(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, Problem{Error: msg, Stale: true})
}

// failAgain refuses a step of setup or a reset that has to start again from
// its code.
func failAgain(w http.ResponseWriter, msg string) {
	writeJSON(w, http.StatusForbidden, Problem{Error: msg, Again: true})
}

// readJSON decodes a bounded JSON body that must contain exactly one value of
// a known shape.
func readJSON(r *http.Request, limit int64, v any) error {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		return errors.New("content type")
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data")
	}
	return nil
}
