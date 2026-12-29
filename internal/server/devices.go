package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// A person's own devices: the list, adding one with a link code that a device
// they already use shows and approves, and removing one. The decisions are in
// docs/design/devices.md.

// linksPerMinute is how many link codes one person may make a minute.
const linksPerMinute = 10

// devicesList lists the person's devices, oldest first, for the app's Devices
// page.
func (s *Server) devicesList(w http.ResponseWriter, _ *http.Request, c clientSession) {
	p, _, ok := s.asking(w, c)
	if !ok {
		return
	}
	type ownDevice struct {
		ID     uint32 `json:"id"`
		Label  string `json:"label"`
		Joined int64  `json:"joined"`
		// AddedBy is the device that approved this one; zero for one that
		// joined with an invite.
		AddedBy uint32 `json:"addedBy,omitempty"`
		App     string `json:"app,omitempty"`
		// This is the device asking.
		This bool `json:"this,omitempty"`
	}
	out := make([]ownDevice, 0, len(p.Devices))
	for _, d := range p.Devices {
		out = append(out, ownDevice{ID: d.ID, Label: d.Label, Joined: d.Joined, AddedBy: d.AddedBy, App: d.App, This: d.ID == c.device})
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out})
}

// devicesRemove removes one of the person's devices, this one included, but
// never their last. The request carries a signature with this device's
// sign-in key (proto.ContextRemove) over the person's address and the numbers
// of both devices, so a session token alone removes nothing (S14). The
// signature is in a header, which a server from before it passes over.
func (s *Server) devicesRemove(w http.ResponseWriter, r *http.Request, c clientSession) {
	var in struct {
		Device uint32 `json:"device"`
	}
	if readJSON(r, 1<<10, &in) != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	sigs := r.Header.Values(hSig)
	if len(sigs) == 0 {
		fail(w, http.StatusForbidden, "This Mohur app is too old to remove a computer. Update Mohur, or ask your admin to remove it.")
		return
	}
	o, _, _ := s.org()
	_, dev, ok := s.asking(w, c)
	if !ok {
		return
	}
	auth, err := proto.PublicKey(dev.Cert.AuthKey)
	if err != nil || len(sigs) > 1 || !proto.Verify(auth, sigs[0], proto.ContextRemove, c.user+"@"+o.Domain, deviceNumber(c.device), deviceNumber(in.Device)) {
		fail(w, http.StatusForbidden, "Refused.")
		return
	}
	err = s.st.RemoveDevice(c.user, in.Device, c.device)
	switch {
	case err == nil:
	case errors.Is(err, store.ErrLastDevice):
		fail(w, http.StatusConflict, "This is your only device, so it stays. If it is lost, your admin can give you a new one with New device.")
		return
	case errors.Is(err, store.ErrRefused):
		// This device was removed meanwhile.
		fail(w, http.StatusUnauthorized, "Sign in again.")
		return
	case errors.Is(err, store.ErrNotFound):
		fail(w, http.StatusNotFound, "That device is not on your account.")
		return
	default:
		fail(w, http.StatusInternalServerError, "The server could not save this, so the device stays. Try again later.")
		return
	}
	s.deviceGone()
	s.log.Info("device removed", "person", c.user, "device", in.Device, "by device", c.device)
	writeJSON(w, http.StatusOK, map[string]any{})
}

// deviceNumber is a device's number as signatures name it.
func deviceNumber(id uint32) string { return strconv.FormatUint(uint64(id), 10) }

// deviceGone lets apps here and partners read the directory at once, so
// nobody encrypts to a removed device a minute longer, and wakes a removed
// device's waiting mail check, which then hears it was removed.
func (s *Server) deviceGone() {
	s.changed()
	s.tellPartners("")
}

// linkStart makes a one-time code with which the person adds a computer. A
// code of theirs not yet approved stops working.
func (s *Server) linkStart(w http.ResponseWriter, r *http.Request, c clientSession) {
	if !s.allowFor(r, "link-code", c.user, linksPerMinute) || readJSON(r, 1<<10, &struct{}{}) != nil {
		fail(w, http.StatusBadRequest, tooMany)
		return
	}
	code, l, err := s.st.NewLink(c.user, c.device)
	switch {
	case err == nil:
	case errors.Is(err, store.ErrMostDevices):
		fail(w, http.StatusConflict, "You have "+strconv.Itoa(proto.MaxDevices)+" devices, the most one person can have. Remove one under Devices first.")
		return
	case s.addsNoMore(w, c, err):
		return
	case errors.Is(err, store.ErrRefused):
		// This device was removed meanwhile.
		fail(w, http.StatusUnauthorized, "Sign in again.")
		return
	default:
		fail(w, http.StatusInternalServerError, "The server could not save this, so there is no code. Try again later.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"code": s.inviteText(code), "link": l.ID, "expires": l.Expires})
}

// addsNoMore answers a person who can add no computer now, and reports whether
// that is what err says.
func (s *Server) addsNoMore(w http.ResponseWriter, c clientSession, err error) bool {
	switch {
	case errors.Is(err, store.ErrNoNumbers):
		fail(w, http.StatusConflict, "Every device number for you is used, so no more computers can be added. Your admin can remove you and invite you under a new user name.")
	case errors.Is(err, store.ErrManyAdded):
		// Someone with a computer that was left unlocked may be at it.
		s.log.Warn("a computer was not added: this person added as many as one can in a day", "person", c.user, "device", c.device)
		fail(w, http.StatusConflict, "You added "+strconv.Itoa(store.AddsPerDay)+" computers in the last day, the most one person can. Add the next one tomorrow.")
	default:
		return false
	}
	return true
}

// linkWaiting shows the device that showed a code what a new computer sent
// with it: its name and public keys, from which the app works out the number
// both screens show.
func (s *Server) linkWaiting(w http.ResponseWriter, _ *http.Request, c clientSession) {
	l, err := s.st.WaitingLink(c.user, c.device)
	if errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusNotFound, "No code is waiting. Show a new one.")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "The server could not look up the code. Try again later.")
		return
	}
	out := map[string]any{"link": l.ID, "expires": l.Expires}
	if l.Asked != nil {
		out["asked"] = map[string]any{"label": l.Asked.Label, "identityKey": l.Asked.IdentityKey, "authKey": l.Asked.AuthKey}
	}
	writeJSON(w, http.StatusOK, out)
}

// notAdded is what a person hears when the server could not write that a
// computer was added. Their code still waits, so they can press Add again.
const notAdded = "The server could not save this, so the computer was not added. Try again later."

// linkApprove adds the computer that asked with this device's code. The
// approval is signed with this device's sign-in key (proto.ContextLink) over
// the link, the person's address and the new computer's name and keys, and
// the server checks it against this device's certificate before it signs the
// new one.
func (s *Server) linkApprove(w http.ResponseWriter, r *http.Request, c clientSession) {
	var in struct {
		Link string `json:"link"`
		Sig  string `json:"sig"`
	}
	if readJSON(r, 4<<10, &in) != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	l, err := s.st.WaitingLink(c.user, c.device)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusInternalServerError, notAdded)
		return
	}
	if err != nil || l.ID != in.Link || l.Asked == nil {
		fail(w, http.StatusNotFound, "That code has expired. Show a new one.")
		return
	}
	o, key, _ := s.org()
	_, dev, ok := s.asking(w, c)
	if !ok {
		return
	}
	auth, err := proto.PublicKey(dev.Cert.AuthKey)
	if err != nil || !proto.Verify(auth, in.Sig, proto.ContextLink, l.ID, c.user+"@"+o.Domain, l.Asked.Label, l.Asked.IdentityKey, l.Asked.AuthKey) {
		fail(w, http.StatusForbidden, "Refused.")
		return
	}
	d, err := s.st.ApproveLink(c.user, c.device, l.ID, func(cert *proto.DeviceCert) { proto.SignDevice(cert, key) })
	if s.addsNoMore(w, c, err) {
		return
	}
	if errors.Is(err, store.ErrRefused) {
		fail(w, http.StatusConflict, "That computer could not be added. Show a new code and try again.")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, notAdded)
		return
	}
	s.changed()
	s.tellPartners("")
	s.log.Info("device added", "person", c.user, "device", d.ID, "approved by device", c.device)
	writeJSON(w, http.StatusOK, map[string]any{"device": d.ID})
}

// linkCancel drops this device's code, unless it was approved.
func (s *Server) linkCancel(w http.ResponseWriter, r *http.Request, c clientSession) {
	if readJSON(r, 1<<10, &struct{}{}) != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	if err := s.st.CancelLink(c.user, c.device); err != nil {
		fail(w, http.StatusInternalServerError, "The server could not save this, so the code still works until its time is over. Try again later.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

type linkAskRequest struct {
	Code string `json:"code"`
	newKeys
}

// linkAsk is the new computer's side: it sends its public keys with the code
// and waits for the person's approval. The code is spent then; the same
// computer, with the same keys, may ask again after an answer was lost.
func (s *Server) linkAsk(w http.ResponseWriter, r *http.Request) {
	var in linkAskRequest
	if readJSON(r, 64<<10, &in) != nil {
		fail(w, http.StatusBadRequest, tooMany)
		return
	}
	domain, code, found := strings.Cut(strings.TrimSpace(in.Code), "/")
	if !s.allowFor(r, "link-ask", s.st.CodeName(code), 10) {
		fail(w, http.StatusBadRequest, tooMany)
		return
	}
	if !s.appWorks(w, r) {
		return
	}
	o, _, ok := s.org()
	if !ok {
		fail(w, http.StatusConflict, "This server is not set up yet.")
		return
	}
	j, ok := in.join(code)
	if !found || domain != o.Domain || !ok {
		fail(w, http.StatusBadRequest, "That code is not for this organization.")
		return
	}
	l, err := s.st.AskLink(code, j)
	if errors.Is(err, store.ErrIsInvite) {
		fail(w, http.StatusForbidden, "That is an invite, not a code from another computer. Choose \"I have an invite instead\" and enter it there.")
		return
	}
	if errors.Is(err, store.ErrRefused) {
		fail(w, http.StatusForbidden, "That code has expired or was already used. Show a new one on a computer you already use.")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "The server could not save this. The code still works until its time is over, so try again.")
		return
	}
	// The device that showed the code may be waiting for mail; it looks at
	// its code when that check returns.
	s.notify(l.Username)
	writeJSON(w, http.StatusOK, map[string]any{"expires": l.Expires})
}

// linkResult tells the new computer, by the sign-in key it sent, whether it
// was added, with its certificate once it was, however late it asks, until it
// first signs in.
func (s *Server) linkResult(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code    string `json:"code"`
		AuthKey string `json:"authKey"`
	}
	if readJSON(r, 4<<10, &in) != nil {
		fail(w, http.StatusBadRequest, tooMany)
		return
	}
	domain, code, found := strings.Cut(strings.TrimSpace(in.Code), "/")
	if !s.allowFor(r, "link-result", s.st.CodeName(code), 60) {
		fail(w, http.StatusBadRequest, tooMany)
		return
	}
	o, _, ok := s.org()
	if !ok || !found || domain != o.Domain {
		fail(w, http.StatusBadRequest, "That code is not for this organization.")
		return
	}
	cert, err := s.st.LinkResult(code, in.AuthKey)
	switch {
	case errors.Is(err, store.ErrRefused):
		fail(w, http.StatusForbidden, "This computer was not added. Show a new code on a computer you already use, and try again.")
	case err != nil:
		// The new computer asks again: it may have been added.
		fail(w, http.StatusServiceUnavailable, cannotCheck)
	case cert.Sig == "":
		writeJSON(w, http.StatusOK, map[string]any{"state": "waiting"})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"state": "added", "cert": cert})
	}
}

// peopleDeviceRemove removes one of a person's devices, for the admin. Their
// last device is removed only with New device, which invites them again.
func (s *Server) peopleDeviceRemove(w http.ResponseWriter, r *http.Request, admin string) {
	var in struct {
		Username string `json:"username"`
		Device   uint32 `json:"device"`
	}
	if readJSON(r, 4<<10, &in) != nil {
		fail(w, http.StatusBadRequest, "That device could not be removed.")
		return
	}
	err := s.st.RemoveDevice(in.Username, in.Device, 0)
	switch {
	case errors.Is(err, store.ErrLastDevice):
		fail(w, http.StatusConflict, "That is their only device. To give them a new one, choose New device.")
		return
	case errors.Is(err, store.ErrNotFound):
		fail(w, http.StatusNotFound, "That device is not on their account any more.")
		return
	case err != nil:
		fail(w, http.StatusInternalServerError, "The server could not save this, so the device stays. Try again later.")
		return
	}
	s.deviceGone()
	s.log.Info("device removed", "admin", admin, "person", in.Username, "device", in.Device)
	writeJSON(w, http.StatusOK, map[string]any{})
}
