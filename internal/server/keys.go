package server

import (
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// One-time prekeys are spent within budgets of an hour, so nobody who may
// write to a person can keep that person's one-time prekeys used up, or
// make their apps make more without end (S4, S12, S45, S47). A request past
// a budget still gets the bundles, without one-time prekeys: a session then
// starts from the signed prekeys alone, and no message waits.
var (
	// keysPerAsker is what one person here may spend of one person's.
	keysPerAsker = 10
	// keysPerPartner is what one partner may spend of one of our people's.
	keysPerPartner = 60
	// keysPerPerson is what everyone together may spend of one person's.
	keysPerPerson = 100
)

// spendsFull is what the log says when the budget table is full.
const spendsFull = "the one-time prekey budget table is full: keys go without one-time prekeys until windows end"

// newSpends is the budget table: hour windows, bounded as the per-source
// limits are.
func newSpends() limiter {
	return limiter{span: time.Hour, fullLog: spendsFull, windows: map[string]*window{}}
}

// takeKeys hands out user's bundles for the devices want names, spending
// one-time prekeys within asker's budget. A budget is counted only for a
// person who is here, and only when a device is wanted.
func (s *Server) takeKeys(user string, want func(uint32) bool, asker string, perAsker int) ([]proto.Bundle, error) {
	p, err := s.st.Person(user)
	if err != nil || p.State != store.Active || len(p.Devices) == 0 {
		return nil, store.ErrNotFound
	}
	if !slices.ContainsFunc(p.Devices, func(d store.Device) bool { return want(d.ID) }) {
		return []proto.Bundle{}, nil
	}
	return s.st.TakeBundle(user, want, s.spendKeys(asker, perAsker, user))
}

// spendKeys says whether asker may take one-time prekeys of user's now:
// within asker's budget for user, and then within user's own. A request past
// asker's budget leaves user's budget to the others.
func (s *Server) spendKeys(asker string, perAsker int, user string) bool {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spends.take(asker+"|"+user, now, perAsker, s.log) && s.spends.take("person|"+user, now, keysPerPerson, s.log)
}

// namedDevices reads the devices a request for keys names. None names every
// device. More than one person may have, or anything that is not a device
// number, is refused.
func namedDevices(q url.Values) ([]uint32, bool) {
	vals := q["device"]
	if len(vals) > proto.MaxDevices {
		return nil, false
	}
	out := make([]uint32, 0, len(vals))
	for _, v := range vals {
		n, ok := readDeviceNumber(v)
		if !ok {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

// readDeviceNumber reads a device number, written one way only.
func readDeviceNumber(v string) (uint32, bool) {
	n, err := strconv.ParseUint(v, 10, 32)
	if err != nil || n < 1 || n > proto.MaxDeviceID || strconv.FormatUint(n, 10) != v {
		return 0, false
	}
	return uint32(n), true
}

// wanted is the devices a request for keys gets: those named, or every one
// when none is, but never the asking device itself (not; 0 is none).
func wanted(named []uint32, not uint32) func(uint32) bool {
	return func(d uint32) bool {
		return d != not && (len(named) == 0 || slices.Contains(named, d))
	}
}

// keysPath is the request for user's keys at a partner, naming the devices
// the app named. A partner older than this release gives every device's.
func keysPath(user string, named []uint32) string {
	q := url.Values{"user": {user}}
	for _, d := range named {
		q.Add("device", strconv.FormatUint(uint64(d), 10))
	}
	return "/fed/v1/keys?" + q.Encode()
}
