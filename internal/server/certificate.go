package server

import (
	"net/http"
	"time"

	"github.com/denyfirst/mohur/internal/certs"
)

// Certificate says how the server's certificate stands.
type Certificate interface {
	State() certs.State
}

// SetCertificate gives the admin pages the server's certificate. Without one
// (tests that do not need it) they say nothing of it.
func (s *Server) SetCertificate(c Certificate) { s.cert = c }

// certificateView is what the pages show about the certificate. Times are
// left out when there are none.
type certificateView struct {
	Attention string `json:"attention,omitempty"` // "warn" or "bad"
	Auto      bool   `json:"auto"`
	From      int64  `json:"from,omitempty"`
	Until     int64  `json:"until,omitempty"`
	Ended     bool   `json:"ended,omitempty"`
	Renew     int64  `json:"renew,omitempty"`
	Problem   string `json:"problem,omitempty"`
	Tried     int64  `json:"tried,omitempty"`
	Next      int64  `json:"next,omitempty"`
	Unkept    bool   `json:"unkept,omitempty"`
	File      string `json:"file,omitempty"`
}

// certificate is how the certificate stands now, or nil when nothing is
// known of it.
func (s *Server) certificate() *certificateView {
	if s.cert == nil {
		return nil
	}
	unix := func(t time.Time) int64 {
		if t.IsZero() {
			return 0
		}
		return t.Unix()
	}
	st, now := s.cert.State(), s.now()
	return &certificateView{Attention: st.Attention(now), Auto: st.Auto, From: unix(st.From), Until: unix(st.Until),
		Ended: !st.Until.IsZero() && !now.Before(st.Until), Renew: unix(st.Renew), Problem: st.Problem,
		Tried: unix(st.Tried), Next: unix(st.Next), Unkept: st.Unkept, File: st.File}
}

// certificateState tells the Server page how the certificate stands: null
// when nothing is known of it.
func (s *Server) certificateState(w http.ResponseWriter, _ *http.Request, _ string) {
	writeJSON(w, http.StatusOK, s.certificate())
}
