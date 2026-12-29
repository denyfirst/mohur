package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// ClientLifetime is how long an app session token lasts. The app signs in
// again with its device key on its own; people never see this.
const ClientLifetime = time.Hour

func (s *Server) client(h func(http.ResponseWriter, *http.Request, clientSession)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		token, ok := strings.CutPrefix(auth, "Bearer ")
		if !ok || token == "" {
			fail(w, http.StatusUnauthorized, "Sign in again.")
			return
		}
		h2 := sha256.Sum256([]byte(token))
		s.mu.Lock()
		c, found := s.clients[h2]
		s.mu.Unlock()
		if !found || s.now().After(c.expires) {
			fail(w, http.StatusUnauthorized, "Sign in again.")
			return
		}
		give, ok := s.asks.take(r.Context(), c.user, 1, s.log)
		if !ok {
			failWaits(w, http.StatusServiceUnavailable, busyWords)
			return
		}
		defer give()
		// A removed or reset person loses access at once, not at token expiry.
		if _, _, ok := s.asking(w, c); ok {
			h(w, r, c)
		}
	}
}

// asking returns the person whose app asks, and the device it runs on. On
// false the answer has been written: the device is not theirs any more, or
// the server could not tell.
func (s *Server) asking(w http.ResponseWriter, c clientSession) (store.Person, *store.Device, bool) {
	p, err := s.st.Person(c.user)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusServiceUnavailable, cannotCheck)
		return store.Person{}, nil, false
	}
	d := p.Device(c.device)
	if err != nil || p.State != store.Active || d == nil {
		fail(w, http.StatusUnauthorized, "This device is no longer part of the organization.")
		return store.Person{}, nil, false
	}
	return p, d, true
}

// cannotCheck is what an app hears when the server could not read, or write,
// what it keeps of the app's device. It says nothing of the device: the app
// asks again.
const cannotCheck = "The server could not check this computer. Try again in a minute."

// notKnown is what an app hears when its server does not know its device.
const notKnown = "Your server does not know this computer, for example because it was put back from a copy made before this computer joined. Ask your admin for a new invite, then choose Join again."

// newKeys are what a new device sends about itself, with an invite or a link
// code.
type newKeys struct {
	Label          string         `json:"label"`
	IdentityKey    string         `json:"identityKey"`
	AuthKey        string         `json:"authKey"`
	RegistrationID uint32         `json:"registrationId"`
	SignedPreKey   proto.PreKey   `json:"signedPreKey"`
	KyberPreKey    proto.PreKey   `json:"kyberPreKey"`
	PreKeys        []proto.PreKey `json:"preKeys"`
}

// join checks the keys and returns them with the code, as the store takes
// them; ok is false for anything out of shape.
func (k newKeys) join(code string) (store.Join, bool) {
	label, ok := proto.DisplayName(k.Label)
	if !ok || k.RegistrationID == 0 || k.RegistrationID > 16380 || !checkKeys(k.IdentityKey, k.AuthKey, k.SignedPreKey, k.KyberPreKey, k.PreKeys) {
		return store.Join{}, false
	}
	return store.Join{Code: code, Label: label, IdentityKey: k.IdentityKey, AuthKey: k.AuthKey,
		RegistrationID: k.RegistrationID, SignedPreKey: k.SignedPreKey, KyberPreKey: k.KyberPreKey, PreKeys: k.PreKeys}, true
}

type joinRequest struct {
	Invite string `json:"invite"`
	newKeys
}

func checkPreKey(k proto.PreKey, signed bool, maxLen int) bool {
	pub, err := proto.UnB64(k.Pub)
	if err != nil || len(pub) < 33 || len(pub) > maxLen || k.ID == 0 || k.ID > 1<<24 {
		return false
	}
	if signed {
		sig, err := proto.UnB64(k.Sig)
		return err == nil && len(sig) == 64
	}
	return k.Sig == ""
}

// Kyber-1024 public keys are 1568 bytes plus libsignal's type byte.
const maxKyberPub = 1600

func checkKeys(identity, auth string, signed, kyber proto.PreKey, prekeys []proto.PreKey) bool {
	if _, err := proto.IdentityKeyBytes(identity); err != nil {
		return false
	}
	if _, err := proto.PublicKey(auth); err != nil {
		return false
	}
	if !checkPreKey(signed, true, 33) || !checkPreKey(kyber, true, maxKyberPub) || len(prekeys) > store.MaxPreKeys {
		return false
	}
	for _, k := range prekeys {
		if !checkPreKey(k, false, 33) {
			return false
		}
	}
	return true
}

func (s *Server) join(w http.ResponseWriter, r *http.Request) {
	var in joinRequest
	if readJSON(r, 64<<10, &in) != nil {
		fail(w, http.StatusBadRequest, tooMany)
		return
	}
	domain, code, found := strings.Cut(strings.TrimSpace(in.Invite), "/")
	if !s.allowFor(r, "join", s.st.CodeName(code), 10) {
		fail(w, http.StatusBadRequest, tooMany)
		return
	}
	// Joining only checks the version; the sign-in that follows records it.
	if !s.appWorks(w, r) {
		return
	}
	o, key, ok := s.org()
	if !ok {
		fail(w, http.StatusConflict, "This server is not set up yet.")
		return
	}
	j, ok := in.join(code)
	if !found || domain != o.Domain || !ok {
		fail(w, http.StatusBadRequest, "That invite is not for this organization.")
		return
	}
	p, d, err := s.st.Redeem(j, func(c *proto.DeviceCert) { proto.SignDevice(c, key) })
	if errors.Is(err, store.ErrNoNumbers) {
		fail(w, http.StatusForbidden, "Every device number for you is used, so no computer can join for you. Your admin removes you and invites you under a new user name.")
		return
	}
	if errors.Is(err, store.ErrIsLink) {
		fail(w, http.StatusForbidden, "That is a code from another of your computers, not an invite. Choose \"I use Mohur on another computer\" and enter it there.")
		return
	}
	if errors.Is(err, store.ErrRefused) {
		fail(w, http.StatusForbidden, "That invite has expired or was already used. Ask your admin for a new one.")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "The server could not save this, so this computer has not joined yet. Try again later with the same invite.")
		return
	}
	s.changed()
	s.tellPartners("")
	s.log.Info("device joined", "person", p.Username, "device", d.ID)
	writeJSON(w, http.StatusOK, map[string]any{"cert": d.Cert})
}

func (s *Server) sessionChallenge(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Address string `json:"address"`
		Device  uint32 `json:"device"`
	}
	// No limit of its own: it keeps nothing and costs less than the request
	// itself, and one shared by an address would lock an office out (S17).
	if readJSON(r, 4<<10, &in) != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	user, domain, err := proto.Address(in.Address)
	o, _, _ := s.org()
	if err != nil || domain != o.Domain {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"nonce": s.challenge(user, in.Device, s.now().Add(challengeLife).Unix())})
}

// checkSignIn finds the key that a sign-in must prove, says whether it did,
// and what the app is told then: a device of p here now, or one that is gone,
// taken from someone still here or had by someone when they left. Any other is
// checked against a key nobody holds, so every sign-in takes one signature
// check, and every one that proves no key hears the same (S13).
//
// past says that more than an office sends came from its address, so someone
// there may be doing it on purpose. A right signature signs in all the same
// (S17), but these are checked one at a time, so that all of them together
// take little of the server.
func (s *Server) checkSignIn(ctx context.Context, past bool, user, domain, address string, device uint32, nonce, sig string) (p store.Person, left *store.Departure, gone *store.GoneDevice, proved bool, err error) {
	if past {
		ctx, stop := context.WithTimeout(ctx, pastCheckWait)
		defer stop()
		select {
		case s.pastCheck <- struct{}{}:
			defer func() { <-s.pastCheck }()
		case <-ctx.Done():
			return p, nil, nil, false, ctx.Err()
		}
	}
	key := nobodysKey
	p, err = s.st.Person(user)
	switch {
	case err == nil && p.Device(device) != nil:
		key = p.Device(device).Cert.AuthKey
	case err == nil:
		if gone = p.Gone(device); gone != nil {
			key = gone.AuthKey
		}
	case errors.Is(err, store.ErrNotFound):
		d, err := s.st.Departure(user)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return p, nil, nil, false, err
		}
		if gone = d.GoneDevice(device); gone != nil {
			left, key = &d, gone.AuthKey
		}
	default:
		return p, nil, nil, false, err
	}
	return p, left, gone, sessionSigned(key, domain, address, device, nonce, sig), nil
}

func (s *Server) sessionCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Address string `json:"address"`
		Device  uint32 `json:"device"`
		Nonce   string `json:"nonce"`
		Sig     string `json:"sig"`
	}
	if readJSON(r, 4<<10, &in) != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	app, ok := appGiven(w, r)
	if !ok {
		return
	}
	// An app too old for this server is asked to update, whatever else is
	// wrong. Only one whose device was removed, and that proves its key, hears
	// that instead: a lost or left computer may never update, and it deletes
	// what it holds once it is told.
	old := s.tooOld(app)
	user, domain, err := proto.Address(in.Address)
	if err != nil || !s.challenged(in.Nonce, user, in.Device) {
		if old {
			s.askToUpdate(w)
			return
		}
		fail(w, http.StatusUnauthorized, "Refused.")
		return
	}
	past := !s.allow(r, "session", appSignInPerMinute)
	p, left, gone, proved, err := s.checkSignIn(r.Context(), past, user, domain, in.Address, in.Device, in.Nonce, in.Sig)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, cannotCheck)
		return
	}
	if old && (!proved || gone == nil || appOlder(app, firstToldApp)) {
		s.askToUpdate(w)
		return
	}
	if !proved {
		// Put back from a copy made before it joined, or never here: its app
		// offers to join again with a new invite. Nothing is proved, so the
		// app only asks.
		writeJSON(w, http.StatusUnauthorized, map[string]any{"code": "unknown", "error": notKnown})
		return
	}
	switch {
	case left != nil:
		s.tellLeft(w, *left, gone)
		return
	case gone != nil:
		tellRemoved(w, gone)
		return
	case p.State != store.Active:
		fail(w, http.StatusUnauthorized, "This device is no longer part of the organization.")
		return
	case !s.signedIn(in.Nonce):
		fail(w, http.StatusUnauthorized, "Refused.")
		return
	}
	// Only a signed-in device records its version and the day, and only when
	// either changed.
	err = s.st.DeviceSignedIn(user, in.Device, app)
	if errors.Is(err, store.ErrRefused) {
		fail(w, http.StatusUnauthorized, "This device is no longer part of the organization.")
		return
	}
	if err != nil {
		fail(w, http.StatusServiceUnavailable, cannotCheck)
		return
	}
	token, h := randomToken()
	s.mu.Lock()
	s.clients[h] = clientSession{user: user, device: in.Device, expires: s.now().Add(ClientLifetime)}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"token": token})
}

type orgView struct {
	Domain string `json:"domain"`
	Name   string `json:"name"`
	Key    string `json:"key"`
}

// localPeople is this organization's directory: everyone with a device, and
// each with all of their devices, oldest first.
func (s *Server) localPeople() []proto.Person {
	return s.directoryWhere(func(string) bool { return true })
}

// localPeopleFor is the part of the directory a partner may see: the people
// here who may write with it.
func (s *Server) localPeopleFor(c store.Connection) []proto.Person {
	return s.directoryWhere(c.Allows)
}

func (s *Server) directoryWhere(include func(username string) bool) []proto.Person {
	people, _ := s.st.People()
	out := []proto.Person{}
	for _, p := range people {
		if p.State != store.Active || len(p.Devices) == 0 || !include(p.Username) {
			continue
		}
		certs := make([]proto.DeviceCert, 0, len(p.Devices))
		for _, d := range p.Devices {
			certs = append(certs, d.Cert)
		}
		out = append(out, proto.Person{Address: certs[0].Address, Name: p.Name, Devices: certs})
	}
	return out
}

// notAllowed is what a person hears when their admin has not chosen them to
// write with a partner.
func notAllowed(c store.Connection) string {
	return "You cannot write to " + c.Name + ". Your admin chooses who can, on the Partners page."
}

// A partner's people are read from the partner and kept here. A list younger
// than dirFresh answers at once. Otherwise one read of that partner runs at
// a time, shared by everyone asking, for at most dirTry on its own clock, so
// a slow partner still fills the cache for the next ask. An ask waits for it
// only as long as its caller allows, and then has the cached list. A read
// that fails is not tried again for dirRetryFirst, then twice as long each
// time, at most dirRetryMost; a fresh ask does not wait for that.
const (
	dirFresh      = time.Minute
	dirRetryFirst = time.Minute
	dirRetryMost  = 10 * time.Minute
)

// dirTry is the longest one read of a partner takes, and dirWait how long
// contacts waits for all partners together, well inside the 30 seconds an
// app waits for its answer. Tests shorten both with setDirTimes.
const (
	dirTry  = 10 * time.Second
	dirWait = 4 * time.Second
)

// Every signature in a list is checked, and a partner chooses what is in it:
// 10,000 people with five devices each take several seconds. So those kept
// from its last list are not checked again (checkDirectory), and a list that
// took checkQuick or longer rests: none of that partner's is read again
// before checkShare times as long has passed, at most dirRetryMost, whoever
// asks. Checking one partner's lists takes one part in checkShare of a
// processor's time at most, whatever it sends (S52).
const (
	checkQuick = 500 * time.Millisecond
	checkShare = 20
)

// restAfter is how long a partner's lists rest after a check that took so
// long.
func restAfter(took time.Duration) time.Duration {
	if took < checkQuick {
		return 0
	}
	return min(checkShare*took, dirRetryMost)
}

// setRestTime replaces restAfter; tests only.
func (s *Server) setRestTime(f func(took time.Duration) time.Duration) { s.restTime.Store(&f) }

// resting reports how much longer a partner's lists rest; zero or less when
// they do not.
func (s *Server) resting(domain string) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Until(s.rests[domain])
}

// setDirTimes replaces dirWait and dirTry; tests only.
func (s *Server) setDirTimes(wait, try time.Duration) {
	s.dirWait.Store(int64(wait))
	s.dirTry.Store(int64(try))
}

// dirRead is a partner whose people are being read, or whose last read
// failed.
type dirRead struct {
	done chan struct{} // closed when the read that runs ends; nil when none runs
	next time.Time     // no read before this, after a failed one
	wait time.Duration // the wait before next
}

// partnerPeople returns a partner's people: the cached list while it is
// fresh, else what a read gives within ctx, else the cached list.
func (s *Server) partnerPeople(ctx context.Context, c store.Connection, fresh bool) []proto.Person {
	cached, fetched, err := s.st.Directory(c.Domain)
	if err == nil && !fresh && s.now().Sub(fetched) < dirFresh {
		return cached
	}
	done := s.readPartner(c, fresh)
	if done == nil {
		return cached
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
	// The list is taken as it is now, also when the wait ran out: another read
	// may have ended meanwhile, and an app given an older list than it has
	// would say that a device was removed and then came back.
	people, _, err := s.st.Directory(c.Domain)
	if err != nil {
		return cached
	}
	return people
}

// readPartner starts a read of a partner's people, or joins the one that
// runs, and returns what closes when it ends. It returns nil while the
// partner's lists rest, and while a failed read is waited out unless fresh
// is set.
func (s *Server) readPartner(c store.Connection, fresh bool) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.dirs[c.Domain]
	if r != nil && r.done != nil {
		return r.done
	}
	if time.Now().Before(s.rests[c.Domain]) {
		return nil
	}
	if r == nil {
		r = &dirRead{}
		s.dirs[c.Domain] = r
	}
	if !fresh && s.now().Before(r.next) {
		return nil
	}
	done := make(chan struct{})
	r.done = done
	s.dirWork.Add(1)
	go func() {
		defer s.dirWork.Done()
		// A read during which the list was marked old puts nothing back and
		// runs again, so whoever joined it gets the new list.
		var ok bool
		var checking time.Duration
		for range 3 {
			gen := s.st.DirectoryGen(c.Domain)
			var took time.Duration
			ok, took = s.fetchPartner(c, gen)
			checking += took
			if !ok || s.st.DirectoryGen(c.Domain) == gen {
				break
			}
		}
		rest := (*s.restTime.Load())(checking)
		s.mu.Lock()
		defer s.mu.Unlock()
		r.done = nil
		if rest > 0 {
			s.rests[c.Domain] = time.Now().Add(rest)
			s.log.Info("a partner's list of people took long to check, so it is read less often", "partner", c.Domain, "took", checking, "again in", rest)
		}
		if ok {
			delete(s.dirs, c.Domain)
		} else {
			r.wait = min(max(dirRetryFirst, 2*r.wait), dirRetryMost)
			r.next = s.now().Add(r.wait)
		}
		close(done)
	}()
	return done
}

// changedGap is the least time between the starts of two refreshes of one
// partner that its change notices ask for. Tests shorten it.
const changedGap = 10 * time.Second

// setChangedGap replaces changedGap; tests only.
func (s *Server) setChangedGap(d time.Duration) { s.changedGap.Store(int64(d)) }

// partnerRefresh is a partner whose change notices are acted on: whether a
// refresh runs, whether another notice came meanwhile, and when the last
// refresh began.
type partnerRefresh struct {
	running, again bool
	began          time.Time
}

// refreshPartner reads a partner's people again, joined to any read that
// runs, then wakes our apps, so they find the new list ready instead of
// each asking at once. A refresh begins no sooner than changedGap after the
// last one began, and not while the partner's lists rest, and notices that
// come meanwhile fold into it: a partner that keeps sending them reads and
// wakes nothing more often than that.
func (s *Server) refreshPartner(c store.Connection) {
	s.mu.Lock()
	r := s.refreshes[c.Domain]
	if r == nil {
		r = &partnerRefresh{}
		s.refreshes[c.Domain] = r
	}
	if r.running {
		r.again = true
		s.mu.Unlock()
		return
	}
	r.running = true
	s.mu.Unlock()
	s.dirWork.Add(1)
	go func() {
		defer s.dirWork.Done()
		for {
			s.mu.Lock()
			wait := time.Until(r.began.Add(time.Duration(s.changedGap.Load())))
			s.mu.Unlock()
			select {
			case <-time.After(max(wait, s.resting(c.Domain))):
			case <-s.stopping:
				// The list stays marked old, so the next start reads it.
				s.mu.Lock()
				r.running = false
				s.mu.Unlock()
				return
			}
			s.mu.Lock()
			r.began, r.again = time.Now(), false
			s.mu.Unlock()
			// As the partner is now: one removed meanwhile is not read.
			if now, err := s.st.Connection(c.Domain); err == nil && now.State == store.Connected {
				s.readAgain(now.Domain)
				if done := s.readPartner(now, true); done != nil {
					<-done
				}
				s.changed()
			}
			s.mu.Lock()
			if !r.again {
				r.running = false
				s.mu.Unlock()
				return
			}
			s.mu.Unlock()
		}
	}()
}

// readAgain forgets a failed read of a partner, whose connection changed or
// who just told us its people changed, so the next ask reads it at once.
func (s *Server) readAgain(domain string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.dirs[domain]; r != nil {
		r.next, r.wait = time.Time{}, 0
	}
}

// fetchPartner reads a partner's people and keeps those its key vouches for,
// unless the list was marked old since generation gen. It reports whether
// the partner answered, and how long its list took to check.
func (s *Server) fetchPartner(c store.Connection, gen uint64) (ok bool, took time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(s.dirTry.Load()))
	defer cancel()
	var got personList
	if err := s.fedCall(ctx, c, "GET", "/fed/v1/directory", nil, &got); err != nil {
		s.log.Info("a partner's people could not be read", "partner", c.Domain, "err", err)
		return false, 0
	}
	began := time.Now()
	people := checkDirectory(c, got, s.st.CheckedPeople(c.Domain, c.Key))
	took = time.Since(began)
	_ = s.st.SetDirectory(c.Domain, c.Key, gen, people)
	return true, took
}

// checkDirectory keeps the entries of a partner's directory that its own key
// vouches for: people with certified devices, and people who left with a
// signed departure. Anything else, or past the bounds, is dropped. checked is
// what an earlier list kept, checked with the same key: a certificate or a
// departure in it that comes again, the same in every field, is not checked
// again.
func checkDirectory(c store.Connection, got, checked []proto.Person) []proto.Person {
	key, kerr := proto.PublicKey(c.Key)
	certs, left := map[proto.DeviceCert]bool{}, map[proto.Departure]bool{}
	for _, p := range checked {
		for _, d := range p.Devices {
			certs[d] = true
		}
		if p.Left != nil {
			left[*p.Left] = true
		}
	}
	valid := []proto.Person{}
	departures := 0
	for _, p := range got {
		if _, d, err := proto.Address(p.Address); err != nil || d != c.Domain || kerr != nil {
			continue
		}
		// Someone who left comes with the partner's signed departure instead
		// of devices.
		if p.Left != nil {
			if len(p.Devices) == 0 && p.Left.Address == p.Address && departures < maxDepartures && (left[*p.Left] || p.Left.Check(key, c.Domain) == nil) {
				valid = append(valid, proto.Person{Address: p.Address, Name: p.Left.Name, Devices: []proto.DeviceCert{}, Left: p.Left})
				departures++
			}
			continue
		}
		name, ok := proto.DisplayName(p.Name)
		if !ok || len(p.Devices) == 0 || len(p.Devices) > proto.MaxDevices {
			continue
		}
		// Each device of a person once, each certified by the partner for
		// that person; one bad device drops the person, not just the device,
		// and the rest are not checked.
		good := true
		seen := map[uint32]bool{}
		for _, d := range p.Devices {
			if d.Address != p.Address || seen[d.Device] || !certs[d] && d.Check(key, c.Domain) != nil {
				good = false
				break
			}
			seen[d.Device] = true
		}
		if good {
			valid = append(valid, proto.Person{Address: p.Address, Name: name, Devices: p.Devices})
		}
		if len(valid) >= 10000 {
			break
		}
	}
	return valid
}

// freshPerMinute is how often one person may have partners' lists read again
// at once (the app's Refresh). Beyond that the cached lists answer, so no
// app can make this server call its partners without limit.
const freshPerMinute = 6

// contacts lists colleagues and the people of each partner this person may
// write with. The directory version is read first, so a change made while
// the list is built shows as a newer version with the next mail.
func (s *Server) contacts(w http.ResponseWriter, r *http.Request, c clientSession) {
	version := s.directoryVersion()
	fresh := r.URL.Query().Get("fresh") == "1" && s.allowFor(r, "fresh", c.user, freshPerMinute)
	o, _, _ := s.org()
	people := s.localPeople()
	// People who left, here and at partners, each signed by their own
	// organization, so an app checks them as it checks certificates.
	left := s.departuresFor("")
	orgs := []orgView{{Domain: o.Domain, Name: o.Name, Key: proto.B64(o.Pub)}}
	conns, _ := s.st.Connections()
	conns = slices.DeleteFunc(conns, func(conn store.Connection) bool { return conn.State != store.Connected || !conn.Allows(c.user) })
	// Every partner is read at once, and none is waited for longer than
	// dirWait: one that cannot be reached answers with its cached list.
	lists := make([][]proto.Person, len(conns))
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(s.dirWait.Load()))
	defer cancel()
	var wg sync.WaitGroup
	for i, conn := range conns {
		wg.Go(func() { lists[i] = s.partnerPeople(ctx, conn, fresh) })
	}
	wg.Wait()
	for i, conn := range conns {
		orgs = append(orgs, orgView{Domain: conn.Domain, Name: conn.Name, Key: conn.Key})
		for _, p := range lists[i] {
			if p.Left != nil {
				left = append(left, *p.Left)
			} else {
				people = append(people, p)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"orgs": orgs, "people": people, "left": left, "directory": version,
		// How long this organization's apps keep messages; 0 is no limit.
		"retention": s.st.Retention().Days})
}

func (s *Server) keys(w http.ResponseWriter, r *http.Request, c clientSession) {
	user, domain, err := proto.Address(r.URL.Query().Get("address"))
	named, ok := namedDevices(r.URL.Query())
	if err != nil || !ok {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	o, _, _ := s.org()
	var bundles []proto.Bundle
	if domain == o.Domain {
		if s.leftHere(w, user) {
			return
		}
		// An app has no session with itself: its own keys are neither
		// given nor spent.
		var not uint32
		if user == c.user {
			not = c.device
		}
		bundles, err = s.takeKeys(user, wanted(named, not), "asker|"+c.user, keysPerAsker)
	} else {
		conn, cerr := s.st.Connection(domain)
		if cerr != nil || conn.State != store.Connected {
			fail(w, http.StatusForbidden, "Your organization is not connected with "+domain+".")
			return
		}
		if !conn.Allows(c.user) {
			fail(w, http.StatusForbidden, notAllowed(conn))
			return
		}
		var got bundleList
		err = s.fedCall(r.Context(), conn, "GET", keysPath(user, named), nil, &got)
		bundles = got
		// A partner that cannot give keys now, because it cannot be reached,
		// is busy or runs another Mohur, is answered as mail for it is: the
		// app keeps the message and tries again.
		switch {
		case partnerLeft(err):
			fail(w, http.StatusGone, noLongerAt(conn))
			return
		case unreachablePerson(err):
			// Its admin did not choose the person for us: as send says (C165).
			fail(w, http.StatusForbidden, "That person at "+conn.Name+" cannot receive messages from you. Their admin chooses who can.")
			return
		case endedThere(err):
			fail(w, http.StatusForbidden, "Your organization is not connected with "+domain+".")
			return
		case err != nil && clockOff(err):
			failWaits(w, http.StatusServiceUnavailable, "Your server and "+conn.Name+"'s ("+domain+") do not agree on the time, so they cannot exchange messages. Your message waits until an admin puts the clock right.")
			return
		case err != nil && partnerOlder(err):
			failWaits(w, http.StatusServiceUnavailable, conn.Name+" ("+domain+") runs an older version of Mohur. Your message waits until its admin updates Mohur.")
			return
		case err != nil && partnerNewer(err):
			failWaits(w, http.StatusServiceUnavailable, conn.Name+" ("+domain+") runs a newer version of Mohur. Your message waits until your admin updates Mohur.")
			return
		case err != nil && waitable(err):
			failWaits(w, http.StatusServiceUnavailable, domain+" could not be reached. Mohur will try again.")
			return
		}
	}
	// A person here or at a partner who has devices, none of them those
	// named or other than the asking one, is no bundles.
	if err != nil {
		fail(w, http.StatusNotFound, "That person has no device yet.")
		return
	}
	if bundles == nil {
		bundles = []proto.Bundle{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"bundles": bundles})
}

func (s *Server) prekeys(w http.ResponseWriter, r *http.Request, c clientSession) {
	var in struct {
		PreKeys      []proto.PreKey `json:"preKeys"`
		SignedPreKey *proto.PreKey  `json:"signedPreKey,omitempty"`
		KyberPreKey  *proto.PreKey  `json:"kyberPreKey,omitempty"`
	}
	if readJSON(r, 64<<10, &in) != nil || len(in.PreKeys) > store.MaxPreKeys {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	for _, k := range in.PreKeys {
		if !checkPreKey(k, false, 33) {
			fail(w, http.StatusBadRequest, "Refused.")
			return
		}
	}
	if (in.SignedPreKey != nil && !checkPreKey(*in.SignedPreKey, true, 33)) || (in.KyberPreKey != nil && !checkPreKey(*in.KyberPreKey, true, maxKyberPub)) {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	n, err := s.st.AddPreKeys(c.user, c.device, in.PreKeys, in.SignedPreKey, in.KyberPreKey)
	if err != nil {
		fail(w, http.StatusConflict, "Refused.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": n})
}

func (s *Server) send(w http.ResponseWriter, r *http.Request, c clientSession) {
	var in struct {
		Envelopes envelopeList `json:"envelopes"`
	}
	if r.ContentLength > maxMailBody {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	give, ok := s.appMail.take(r.Context(), c.user, bodySize(r), s.log)
	if !ok {
		failWaits(w, http.StatusServiceUnavailable, busyWords)
		return
	}
	defer give()
	if readJSON(r, maxMailBody, &in) != nil || len(in.Envelopes) == 0 || len(in.Envelopes) > proto.MaxEnvelopesSend {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	want, ok := readEvery(r.URL.Query())
	if !ok {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	o, _, _ := s.org()
	me, err := s.st.Person(c.user)
	dev := me.Device(c.device)
	if err != nil || dev == nil {
		fail(w, http.StatusUnauthorized, "Sign in again.")
		return
	}
	from := c.user + "@" + o.Domain
	to, ok := want.recipient(in.Envelopes, from)
	if !ok {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	remote := map[string][]proto.Envelope{}
	var local []proto.Envelope
	ids := make([]string, len(in.Envelopes))
	for i, e := range in.Envelopes {
		if e.CheckShape() != nil {
			fail(w, http.StatusBadRequest, "Refused.")
			return
		}
		e.ID, e.From, e.FromDevice, e.FromCert, e.Time = randomID(), from, c.device, dev.Cert, s.now().Unix()
		// A copy for one of the sender's other devices carries the files of
		// the message it copies; they were uploaded for its recipient.
		own := e.To == from
		if own && e.ToDevice == c.device {
			fail(w, http.StatusBadRequest, "Refused.")
			return
		}
		for _, id := range e.Blobs {
			b, err := s.st.Blob(id)
			if err != nil || b.From != from || (b.To != e.To && !own) {
				fail(w, http.StatusBadRequest, "An attached file is missing. Send it again.")
				return
			}
			// A file waits at most 30 days from when it came, and a message
			// that names it waits no longer, so neither outlives the other.
			e.Time = min(e.Time, b.Created)
		}
		toUser, domain, _ := proto.Address(e.To)
		if domain == o.Domain {
			if s.leftHere(w, toUser) {
				return
			}
			local = append(local, e)
		} else {
			remote[domain] = append(remote[domain], e)
		}
		ids[i] = e.ID
	}
	// Every local envelope must be for a device its recipient has now, or the
	// app is told to read the directory again; it is checked before anything
	// is sent, so no part of a message goes out alone.
	for _, e := range local {
		user, _, _ := proto.Address(e.To)
		if p, err := s.st.Person(user); err != nil || p.State != store.Active || p.Device(e.ToDevice) == nil {
			devicesChanged(w, missed{})
			return
		}
	}
	// So must every device be that the app asks for. Mail that stays here is
	// looked at as it is stored, below; once a partner has a message, it is
	// too late to refuse it.
	every := want.here(to, from, c.device)
	if len(remote) > 0 {
		var m missed
		if want.own {
			m.Own = proto.LeftOut(in.Envelopes, from, me.DeviceIDs(), append([]uint32{c.device}, want.ownBut...))
		}
		if want.to {
			m.To = proto.LeftOut(in.Envelopes, to, s.partnerDevices(c.user, to), want.toBut)
		}
		if len(m.To) > 0 || len(m.Own) > 0 {
			devicesChanged(w, m)
			return
		}
		every = nil
	}
	// Files sent to one's own other devices stay after the recipient has
	// them, until they are QueueLifetime old.
	for _, e := range local {
		if e.To != from {
			continue
		}
		for _, id := range e.Blobs {
			if s.st.KeepForSender(id) != nil {
				fail(w, http.StatusBadRequest, "An attached file is missing. Send it again.")
				return
			}
		}
	}
	for domain, envs := range remote {
		conn, err := s.st.Connection(domain)
		if err != nil || conn.State != store.Connected {
			fail(w, http.StatusForbidden, "Your organization is not connected with "+domain+".")
			return
		}
		if !conn.Allows(c.user) {
			fail(w, http.StatusForbidden, notAllowed(conn))
			return
		}
		// Mail already waiting for this partner keeps its place: this goes
		// behind it, and the hold loop sends them in order. While the partner
		// takes mail and only files wait, that is so for their conversations.
		if s.waitsBehind(domain, envs) {
			if !s.hold(w, conn, envs) {
				return
			}
			continue
		}
		// The app waits for this answer, so the first try is short. A try that
		// runs out of time is finished by the hold loop; a file the partner
		// already has is not sent again.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), directTry)
		err = s.forward(ctx, conn, envs)
		cancel()
		if err == nil {
			for _, id := range blobsOf(envs) {
				_ = s.st.ReleaseBlob(id)
			}
			continue
		}
		s.log.Warn("delivery to partner failed", "partner", domain, "err", err)
		switch {
		case partnerLeft(err):
			fail(w, http.StatusGone, noLongerAt(conn))
			return
		case unreachablePerson(err):
			fail(w, http.StatusForbidden, "That person at "+conn.Name+" cannot receive messages from you. Their admin chooses who can.")
			return
		case endedThere(err):
			fail(w, http.StatusForbidden, "Your organization is not connected with "+domain+".")
			return
		case onlyFile(err):
			// The partner answers, but did not take a file of this message
			// now: it waits, and what follows it, and nothing else does.
			if !s.hold(w, conn, envs) {
				return
			}
		case waitable(err):
			if !s.hold(w, conn, envs) {
				return
			}
			s.retrySoon(domain)
		case errors.As(err, new(localError)):
			fail(w, http.StatusInternalServerError, "Your server could not send this message.")
			return
		case refusedForGood(err):
			// Trying again would only be refused again.
			fail(w, http.StatusUnprocessableEntity, conn.Name+" refused this message.")
			return
		default:
			failWaits(w, http.StatusBadGateway, domain+" could not be reached. Mohur will try again.")
			return
		}
	}
	// Local envelopes are stored last, all in one change. A device removed
	// since the check above simply misses this message, and so does a device
	// of the sender's own with too much waiting. When every device of the
	// recipient has too much waiting, the app keeps the message and tries
	// again.
	mail := make([]store.Mail, len(local))
	for i, e := range local {
		mail[i] = store.Mail{Env: e, Sent: time.Unix(e.Time, 0)}
	}
	got, _, err := s.st.EnqueueAll(mail, true, every...)
	var left *store.MissedError
	switch {
	case err == nil:
	case errors.As(err, &left):
		devicesChanged(w, missed{To: left.Devices[to], Own: left.Devices[from]})
		return
	case len(remote) > 0:
		// The message went to its recipient; only copies for the sender's
		// other devices are missing, and the message stays sent.
		s.log.Warn("copies of a sent message could not be stored", "err", err)
	case errors.Is(err, store.ErrFull):
		failWaits(w, http.StatusServiceUnavailable, "Too much is waiting for that person. Mohur will try again.")
		return
	case errors.Is(err, store.ErrNotFound):
		devicesChanged(w, missed{})
		return
	default:
		s.log.Warn("a message could not be stored", "err", err)
		failWaits(w, http.StatusServiceUnavailable, "Your server could not store the message. Mohur will try again.")
		return
	}
	for _, user := range got {
		s.notify(user)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ids": ids})
}

func (s *Server) inbox(w http.ResponseWriter, r *http.Request, c clientSession) {
	// Mail is read only once there is room for it, which is given back when
	// the answer is written, or at once when nothing was there to answer.
	var envs []proto.Envelope
	give := func() {}
	defer func() { give() }()
	read := func() bool {
		n, err := s.st.Waiting(c.user, c.device)
		if err == nil && n > 0 {
			var ok bool
			if give, ok = s.appMail.take(r.Context(), c.user, min(n, maxInboxBytes), s.log); !ok {
				give = func() {}
				failWaits(w, http.StatusServiceUnavailable, busyWords)
				return false
			}
			if envs, err = s.st.Inbox(c.user, c.device, 100, maxInboxBytes); len(envs) == 0 {
				give()
			}
		}
		if err != nil {
			fail(w, http.StatusInternalServerError, "Refused.")
			return false
		}
		return true
	}
	if !read() {
		return
	}
	if len(envs) == 0 && r.URL.Query().Get("wait") == "1" {
		ch, done := s.wait(c.user)
		// Read again after registering, so mail that arrived in between is not missed.
		ok := read()
		if ok && len(envs) == 0 {
			select {
			case <-ch:
			case <-time.After(25 * time.Second):
			case <-r.Context().Done():
			case <-s.stopping:
			}
			ok = read()
		}
		done()
		if !ok {
			return
		}
	}
	if envs == nil {
		envs = []proto.Envelope{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"envelopes": envs, "directory": s.directoryVersion()})
}

func (s *Server) ack(w http.ResponseWriter, r *http.Request, c clientSession) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if readJSON(r, 64<<10, &in) != nil || len(in.IDs) > 500 {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	if err := s.st.Ack(c.user, c.device, in.IDs); err != nil {
		fail(w, http.StatusInternalServerError, "Refused.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// canReach reports whether the person here named from may send to address.
func (s *Server) canReach(from, address string) bool {
	user, domain, err := proto.Address(address)
	if err != nil {
		return false
	}
	o, _, _ := s.org()
	if domain == o.Domain {
		p, err := s.st.Person(user)
		return err == nil && p.State == store.Active
	}
	conn, err := s.st.Connection(domain)
	return err == nil && conn.State == store.Connected && conn.Allows(from)
}

func (s *Server) blobUpload(w http.ResponseWriter, r *http.Request, c clientSession) {
	o, _, _ := s.org()
	to := r.URL.Query().Get("to")
	if user, domain, err := proto.Address(to); err == nil {
		if domain == o.Domain && s.leftHere(w, user) {
			return
		}
		if conn, err := s.st.Connection(domain); err == nil && conn.State == store.Connected && conn.Allows(c.user) && s.leftThere(conn, to) {
			fail(w, http.StatusGone, noLongerAt(conn))
			return
		}
	}
	if !s.canReach(c.user, to) || r.ContentLength > proto.MaxBlob {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, proto.MaxBlob)
	b, err := s.st.PutBlob(randomID(), c.user+"@"+o.Domain, to, r.ContentLength, r.Body)
	switch {
	case errors.Is(err, store.ErrSenderFiles):
		fail(w, http.StatusRequestEntityTooLarge, "Files you sent may take up to "+sizeWords(s.st.FileLimits().Sender)+" on your server at once, and each waits there up to 30 days. Send a smaller file, or try again later.")
	case errors.Is(err, store.ErrNoRoom):
		s.fileRefused(err, "")
		fail(w, http.StatusInsufficientStorage, "Your server is short of disk space, so it takes no files now. Messages still go. Tell your admin.")
	case errors.Is(err, store.ErrNotHere):
		// The sender, or the person here it was for, left during the upload.
		if p, err := s.st.Person(c.user); err != nil || p.State != store.Active {
			fail(w, http.StatusUnauthorized, "Sign in again.")
			return
		}
		if user, _, err := proto.Address(to); err == nil && s.leftHere(w, user) {
			return
		}
		fail(w, http.StatusGone, "That person is no longer at "+o.Name+".")
	case errors.Is(err, store.ErrStorage):
		s.log.Warn("a file could not be stored", "err", err)
		fail(w, http.StatusServiceUnavailable, "Your server cannot store files now. Try again later.")
	case err != nil:
		fail(w, http.StatusBadRequest, "The file could not be stored. Files can be up to 100 MB.")
	default:
		writeJSON(w, http.StatusOK, map[string]any{"id": b.ID})
	}
}

// sizeWords says a size in whole gigabytes or megabytes, as the bounds on
// files are set.
func sizeWords(n int64) string {
	if n >= 1<<30 {
		return strconv.FormatInt(n>>30, 10) + " GB"
	}
	return strconv.FormatInt(n>>20, 10) + " MB"
}

// fileRefused logs a file refused for want of room, at most once a minute
// for each reason and partner, so a flood of refusals is no flood of lines.
// partner is empty for one of our people, and is a partner only once its
// signature was checked, so no one else can name what is logged. One of our
// people at their own bound is told, and not logged.
func (s *Server) fileRefused(err error, partner string) {
	var key, msg string
	switch {
	case errors.Is(err, store.ErrNoRoom):
		key, msg = "room", "files are refused: they would leave too little room on the disk"
	case partner == "":
		return
	case errors.Is(err, store.ErrPartnerFiles):
		key, msg = "partner|"+partner, "a partner's files are refused: its people's files waiting here are at their limit"
	case errors.Is(err, store.ErrSenderFiles):
		key, msg = "sender|"+partner, "a file from a partner's person is refused: that person's files waiting here are at their limit"
	default:
		return
	}
	s.mu.Lock()
	now := s.limits.take("log|files|"+key, s.now(), 1, s.log)
	s.mu.Unlock()
	if !now {
		return
	}
	if partner == "" {
		s.log.Warn(msg)
		return
	}
	s.log.Warn(msg, "partner", partner)
}

func (s *Server) blobDownload(w http.ResponseWriter, r *http.Request, c clientSession) {
	o, _, _ := s.org()
	id := r.PathValue("id")
	b, err := s.st.Blob(id)
	me := c.user + "@" + o.Domain
	// The recipient may fetch a file, and so may the sender's other devices
	// when it was sent to them too.
	if err != nil || (b.To != me && (b.From != me || !b.Own)) {
		fail(w, http.StatusNotFound, "That file is no longer available.")
		return
	}
	f, err := s.st.OpenBlob(id)
	if err != nil {
		fail(w, http.StatusNotFound, "That file is no longer available.")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(b.Size, 10))
	if _, err := io.Copy(w, f); err != nil && !errors.Is(err, context.Canceled) {
		s.log.Debug("file download ended early", "err", err)
	}
}

func (s *Server) prekeyCount(w http.ResponseWriter, _ *http.Request, c clientSession) {
	p, err := s.st.Person(c.user)
	d := p.Device(c.device)
	if err != nil || d == nil {
		fail(w, http.StatusUnauthorized, "Sign in again.")
		return
	}
	// The ids of the signed pair let an app see that a restored copy holds an
	// older pair, and offer its current one again. The ids of the one-time
	// prekeys tell it which were handed out, so it can forget them in time.
	ids := make([]uint32, len(d.PreKeys))
	for i, k := range d.PreKeys {
		ids[i] = k.ID
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": len(d.PreKeys), "ids": ids, "signed": d.SignedPreKey.ID, "kyber": d.KyberPreKey.ID})
}
