// Package certs says how the server's certificate stands, for the admin
// pages, and serves one that the operator keeps renewed in files. Once it
// ends, no app and no partner reaches the server, so whoever can act is told
// before that, not only the log (C88).
package certs

import "time"

// State is how the served certificate stands.
type State struct {
	// Auto means this server gets it from Let's Encrypt and renews it.
	Auto bool
	// From and Until are when it is valid; both zero while there is none.
	From, Until time.Time
	// Renew is when it is due for renewal, with Auto.
	Renew time.Time
	// Problem is why there is no newer one, in plain words: why the last
	// attempt to renew failed, or why changed files are not used. Tried is
	// when that was, and Next when Let's Encrypt is asked again.
	Problem     string
	Tried, Next time.Time
	// Unkept means that it is served but could not be kept in the database,
	// so a restart is without it.
	Unkept bool
	// File is where the operator keeps it, without Auto.
	File string
}

// What a certificate asks of the admin.
const (
	Fine = ""     // nothing
	Warn = "warn" // look at it in the next days
	Bad  = "bad"  // it has ended, or ends within days
)

const day = 24 * time.Hour

// Attention is what the certificate asks of the admin at now. The days left
// are bounded by shares of its life, as some authorities issue certificates
// for a few days only, which would else ask all their life.
func (s State) Attention(now time.Time) string {
	left := s.Until.Sub(now)
	switch {
	case left <= 0 || left < min(7*day, s.Until.Sub(s.From)/8):
		return Bad
	case s.endsSoon(now), s.Unkept:
		return Warn
	case s.Auto && now.Sub(s.Renew) > day:
		return Warn // a day of attempts did not renew it
	case !s.Auto && s.Problem != "":
		return Warn
	}
	return Fine
}

func (s State) endsSoon(now time.Time) bool {
	return s.Until.Sub(now) < min(14*day, s.Until.Sub(s.From)/4)
}
