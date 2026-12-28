package server

import (
	"crypto/x509"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/discover"
	"github.com/denyfirst/mohur/internal/store"
)

// copyNow writes a copy of the organization's database, as the server makes
// one each day.
func (o *org) copyNow() string {
	o.lab.t.Helper()
	dir := o.lab.t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		o.lab.t.Fatal(err)
	}
	defer root.Close()
	if _, err := o.st.MakeCopy(root, "copy.db", time.Now()); err != nil {
		o.lab.t.Fatal(err)
	}
	return filepath.Join(dir, "copy.db")
}

// restored stops the organization's server, puts the copy back with mohurd
// restore's own code, and starts a server on the result. With lost, the old
// database is gone first, as on a new server. The admin signs in again.
func (o *org) restored(copyPath string, lost bool) store.Restored {
	t := o.lab.t
	t.Helper()
	dir := filepath.Dir(o.keyFile)
	if err := o.st.Close(); err != nil {
		t.Fatal(err)
	}
	if lost {
		if err := os.Remove(filepath.Join(dir, "mohur.db")); err != nil {
			t.Fatal(err)
		}
	}
	// A reset code works from the minute after the restore on.
	r, err := store.Restore(copyPath, dir, o.keyFile, time.Now().Add(-2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir, o.keyFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	st.SetFileLimits(store.FileLimits{Sender: store.SenderFiles, Partner: store.PartnerFiles, Reserve: store.FileReserve, Free: roomUnknown})
	disc, err := discover.New(discover.Config{Resolver: o.lab.dns.Addr(), ExtraRoots: []*x509.Certificate{o.lab.ca}, AllowPrivate: true, LabStrangers: !o.lab.strict})
	if err != nil {
		t.Fatal(err)
	}
	srv := New(st, disc, slog.New(slog.NewTextHandler(o.logs, nil)))
	h := srv.Handler()
	answer := func(w http.ResponseWriter, r *http.Request) bool {
		h.ServeHTTP(w, r)
		return true
	}
	o.srv, o.st = srv, st
	o.answer.Store(&answer)
	if r.AdminReset {
		code, err := store.ResetCode(o.keyFile, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		var start resetStartAnswer
		o.adminCall("reset/start", map[string]any{"code": code}, &start, 200)
		o.adminCall("reset/finish", map[string]any{"code": code, "username": "admin", "password": adminPassword, "totp": store.TOTP(start.Seed, time.Now())}, nil, 200)
		o.seed = start.Seed
	}
	return r
}

// A partner that accepted our request after the copy was made is connected
// again once Mohur runs: the request in the copy is sent again (C57).
func TestAPartnerThatAcceptedSinceTheCopyConnectsAfterARestore(t *testing.T) {
	for _, lost := range []bool{false, true} {
		l := newLab(t)
		alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
		if a := alpha.partners("partners/connect", beta.domain, http.StatusOK); a.State != store.Outgoing {
			t.Fatalf("alpha's Connect: %+v", a)
		}
		copyPath := alpha.copyNow()
		beta.partners("partners/accept", alpha.domain, http.StatusOK)
		if got := [2]string{stateAt(alpha, beta.domain), stateAt(beta, alpha.domain)}; got != [2]string{store.Connected, store.Connected} {
			t.Fatalf("before the restore: %v", got)
		}
		r := alpha.restored(copyPath, lost)
		if r.Kept == lost || len(r.Asked) != 1 || r.Asked[0] != beta.domain || stateAt(alpha, beta.domain) != store.Outgoing {
			t.Fatalf("lost %v: restored %+v, alpha sees beta as %s", lost, r, stateAt(alpha, beta.domain))
		}
		payOwed(alpha)
		if got := [2]string{stateAt(alpha, beta.domain), stateAt(beta, alpha.domain)}; got != [2]string{store.Connected, store.Connected} {
			t.Fatalf("lost %v: after the restore: %v", lost, got)
		}
		if got := owes(t, alpha); len(got) != 0 {
			t.Fatalf("lost %v: alpha still owes %v", lost, got)
		}
	}
}

// Undoing a restore lets the computers it took out sign in again, and tells
// none of them that they were removed (F1).
func TestComputersAddedSinceSignInAgainOnceARestoreIsUndone(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	copyPath := alpha.copyNow()
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)

	first := alpha.restored(copyPath, false)
	aylin.signIn(200)
	if code, _ := murad.signInRaw(); code == 200 {
		t.Fatal("a computer the copy does not know signs in")
	}
	if r := alpha.restored(first.Before, false); len(r.Back) != 1 || r.Back[0] != "murad" {
		t.Fatalf("the restore undone: %+v", r)
	}
	aylin.signIn(200)
	murad.signIn(200)
	if left := aylin.leftSeen(true); len(left) != 0 {
		t.Fatalf("aylin is told of departures: %+v", left)
	}
}

// After a restore on a new server, someone just invited has had no computer:
// the page offers to withdraw the invite, which frees the user name, and no
// one can report them yet (F9).
func TestSomeoneInvitedAfterARestoreIsNotKnownYet(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	alpha.restored(alpha.copyNow(), true)
	aylin.signIn(200)
	alpha.invite("nigra", "Nigar")
	if row, _ := peopleRow(t, alpha, "nigra"); row.Known {
		t.Fatalf("nigra counts as having had a computer: %+v", row)
	}
	if row, _ := peopleRow(t, alpha, "aylin"); !row.Known {
		t.Fatalf("aylin: %+v", row)
	}
	if code, a := aylin.answer("POST", "/api/v1/report", map[string]any{"about": "nigra@alpha.e2e.test", "reason": "spam", "note": ""}); code != 403 || !strings.HasPrefix(a.Error, "No one at ") {
		t.Fatalf("a report about someone only invited: %d %q", code, a.Error)
	}
	alpha.adminCall("people/remove", map[string]any{"username": "nigra", "withdraw": true}, nil, 200)
	if _, ok := peopleRow(t, alpha, "nigra"); ok {
		t.Fatal("nigra is still listed")
	}
	alpha.join(alpha.invite("nigra", "Nigra"), 200)
	if row, _ := peopleRow(t, alpha, "nigra"); !row.Known {
		t.Fatalf("nigra joined: %+v", row)
	}
}
