package server

import (
	"strings"
	"testing"
)

// peopleRow returns the People page's row for a user name.
func peopleRow(t *testing.T, o *org, user string) (personView, bool) {
	t.Helper()
	var people []personView
	o.adminCall("people", nil, &people, 200)
	for _, p := range people {
		if p.Username == user {
			return p, true
		}
	}
	return personView{}, false
}

// The admin's invite, renewal, withdrawal and New device answers say what
// happened, and none of them takes over or removes someone by mistake.
func TestInvitesNeverTakeOverOrRemoveSomeoneByMistake(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")

	// A second invite under an invited user name is refused, and the first
	// person's code still works.
	first := alpha.invite("aylin", "Aylin Mammadova")
	var problem Problem
	alpha.adminCall("people/invite", map[string]any{"username": "aylin", "name": "Aylin Huseynova"}, &problem, 409)
	if problem.Error != "The user name aylin is already invited, for Aylin Mammadova. Choose another user name, or press New invite next to Aylin Mammadova on the People page." {
		t.Fatalf("refused with %q", problem.Error)
	}
	row, ok := peopleRow(t, alpha, "aylin")
	if !ok || row.Name != "Aylin Mammadova" || row.Created == 0 {
		t.Fatalf("the row after a refused invite: %+v", row)
	}
	// A renewal must name the record the page showed.
	alpha.adminCall("people/invite", map[string]any{"username": "aylin", "name": "Aylin Mammadova", "renew": row.Created + 1}, &problem, 409)
	aylin := alpha.join(first, 200)

	// Someone who uses Mohur is told how a computer is added.
	alpha.adminCall("people/invite", map[string]any{"username": "aylin", "name": "Aylin Mammadova"}, &problem, 409)
	if !strings.Contains(problem.Error, "under Your devices in their app") || strings.Contains(problem.Error, "To move them") {
		t.Fatalf("refused with %q", problem.Error)
	}

	// Withdrawing an invite someone used meanwhile removes no one.
	nigarInvite := alpha.invite("nigar", "Nigar")
	nigar := alpha.join(nigarInvite, 200)
	alpha.adminCall("people/remove", map[string]any{"username": "nigar", "withdraw": true}, &problem, 409)
	if problem.Error != "This person joined meanwhile, so nothing was withdrawn. To take them out, press Remove." {
		t.Fatalf("refused with %q", problem.Error)
	}
	nigar.call("GET", "/api/v1/contacts", nil, nil, 200)
	var res struct {
		Left bool `json:"left"`
	}
	alpha.invite("murad", "Murad")
	alpha.adminCall("people/remove", map[string]any{"username": "murad", "withdraw": true}, &res, 200)
	if res.Left {
		t.Fatal("a withdrawn invite was recorded as leaving")
	}
	if _, ok := peopleRow(t, alpha, "murad"); ok {
		t.Fatal("a withdrawn invite stayed on the People page")
	}

	// New device answers with a code that works, and the name stays.
	var reset struct {
		Invite string `json:"invite"`
	}
	alpha.adminCall("people/reset", map[string]any{"username": "aylin"}, &reset, 200)
	aylin.call("GET", "/api/v1/contacts", nil, nil, 401)
	row, _ = peopleRow(t, alpha, "aylin")
	alpha.adminCall("people/invite", map[string]any{"username": "aylin", "name": "Aylin Huseynova", "renew": row.Created}, &problem, 409)
	if problem.Error != "Aylin Mammadova had a device, so colleagues and partners know them by that name. It stays as it is." {
		t.Fatalf("refused with %q", problem.Error)
	}
	var renewed struct {
		Invite string `json:"invite"`
	}
	alpha.adminCall("people/invite", map[string]any{"username": "aylin", "name": "Aylin Mammadova", "renew": row.Created}, &renewed, 200)
	alpha.join(reset.Invite, 403)
	if again := alpha.join(renewed.Invite, 200); again.cert.Name != "Aylin Mammadova" || again.id != 2 {
		t.Fatalf("joined again as %+v", again.cert)
	}
	// Someone reset is known: only Remove takes them out.
	alpha.adminCall("people/remove", map[string]any{"username": "aylin", "withdraw": true}, nil, 409)
}
