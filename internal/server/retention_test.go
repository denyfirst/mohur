package server

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/denyfirst/mohur/internal/backups"
	"github.com/denyfirst/mohur/internal/store"
)

// retentionOf is how long a device's own organization tells it to keep
// messages.
func (d *device) retentionOf() int {
	d.org.lab.t.Helper()
	var res struct {
		Retention *int `json:"retention"`
	}
	d.call("GET", "/api/v1/contacts", nil, &res, 200)
	if res.Retention == nil {
		d.org.lab.t.Fatal("contacts carry no retention")
	}
	return *res.Retention
}

// chosen is a retention choice as a page sends it, over the one it showed.
func chosen(days int, erase bool, wasDays int, wasErase bool) map[string]any {
	return map[string]any{"days": days, "eraseOnRemoval": erase, "was": map[string]any{"days": wasDays, "eraseOnRemoval": wasErase}}
}

// An admin chooses how long the organization's apps keep messages, and
// whether a removed person's app deletes them. Only the offered choices are
// taken, only from an admin, and only the organization's own apps hear them.
func TestRetentionIsChosenByAdminsAndReachesOnlyTheirApps(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	nigar := alpha.join(alpha.invite("nigar", "Nigar"), 200)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	kamran := beta.join(beta.invite("kamran", "Kamran"), 200)
	connect(t, alpha, beta)

	var view retentionView
	alpha.adminCall("retention", nil, &view, 200)
	if view.Days != 0 || view.EraseOnRemoval || !slices.Equal(view.Choices, store.RetentionDays) ||
		view.QueueDays != 30 || view.ReportDays != 90 || view.LeftDays != 90 || view.Removed != store.MaxRemoved || view.Copies != backups.Keep {
		t.Fatalf("before any choice: %+v", view)
	}
	if got := aylin.retentionOf(); got != 0 {
		t.Fatalf("an app is told to keep messages %d days before any choice", got)
	}

	// A choice reaches the organization's apps at once, and no one else's.
	var before inboxAnswer
	aylin.call("GET", "/api/v1/inbox", nil, &before, 200)
	alpha.adminCall("retention", chosen(30, true, 0, false), &view, 200)
	if view.Days != 30 || !view.EraseOnRemoval {
		t.Fatalf("after the choice: %+v", view)
	}
	var after inboxAnswer
	aylin.call("GET", "/api/v1/inbox", nil, &after, 200)
	if after.Directory == before.Directory {
		t.Fatal("apps were not told to read their contacts again")
	}
	if got := aylin.retentionOf(); got != 30 {
		t.Fatalf("Alpha's app keeps %d days", got)
	}
	if got := kamran.retentionOf(); got != 0 {
		t.Fatalf("a partner's app follows Alpha's choice: %d days", got)
	}

	// Anything but both choices, as offered, over both the page showed, is
	// refused and changes nothing.
	const seen = `"was":{"days":30,"eraseOnRemoval":true}`
	for _, in := range []string{
		`{"days":3,"eraseOnRemoval":false,` + seen + `}`, `{"days":-30,"eraseOnRemoval":false,` + seen + `}`, `{"days":366,"eraseOnRemoval":false,` + seen + `}`,
		`{"days":7,` + seen + `}`, `{"eraseOnRemoval":false,` + seen + `}`, `{` + seen + `}`, `{}`, `{"days":"7","eraseOnRemoval":true,` + seen + `}`,
		`{"days":7.5,"eraseOnRemoval":true,` + seen + `}`, `{"days":7,"eraseOnRemoval":"yes",` + seen + `}`,
		`{"days":7,"eraseOnRemoval":true,"everyone":true,` + seen + `}`, `{"days":7,"eraseOnRemoval":false,` + seen + `} {}`,
		`[30,true]`, `{"days":null,"eraseOnRemoval":true,` + seen + `}`,
		`{"days":7,"eraseOnRemoval":true}`, `{"days":7,"eraseOnRemoval":true,"was":null}`, `{"days":7,"eraseOnRemoval":true,"was":{}}`,
		`{"days":7,"eraseOnRemoval":true,"was":{"days":30}}`, `{"days":7,"eraseOnRemoval":true,"was":{"eraseOnRemoval":true}}`,
		`{"days":7,"eraseOnRemoval":true,"was":{"days":30,"eraseOnRemoval":true,"was":{}}}`,
	} {
		req, _ := http.NewRequest("POST", alpha.url("/admin/api/retention"), strings.NewReader(in))
		req.Header.Set("X-Mohur", "1")
		req.Header.Set("Origin", "https://"+alpha.server)
		req.Header.Set("Content-Type", "application/json")
		alpha.do(req, nil, 400)
	}
	// Other sites, signed-out browsers and apps cannot choose.
	choice := []byte(`{"days":7,"eraseOnRemoval":false,` + seen + `}`)
	req, _ := http.NewRequest("POST", alpha.url("/admin/api/retention"), bytes.NewReader(choice))
	req.Header.Set("X-Mohur", "1")
	req.Header.Set("Origin", "https://evil.e2e.test")
	req.Header.Set("Content-Type", "application/json")
	alpha.do(req, nil, 403)
	req, _ = http.NewRequest("POST", alpha.url("/admin/api/retention"), bytes.NewReader(choice))
	req.Header.Set("X-Mohur", "1")
	req.Header.Set("Origin", "https://"+alpha.server)
	req.Header.Set("Content-Type", "application/json")
	resp, err := l.client(nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("signed out: %d", resp.StatusCode)
	}
	if code, _ := aylin.raw("POST", "/admin/api/retention", chosen(7, false, 30, true)); code != 401 && code != 403 {
		t.Fatalf("an app chose: %d", code)
	}
	// Nor can they read it.
	req, _ = http.NewRequest("GET", alpha.url("/admin/api/retention"), nil)
	req.Header.Set("X-Mohur", "1")
	resp, err = l.client(nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("signed out, read: %d", resp.StatusCode)
	}
	if code, _ := aylin.raw("GET", "/admin/api/retention", nil); code != 401 && code != 403 {
		t.Fatalf("an app read the choice: %d", code)
	}
	if alpha.adminCall("retention", nil, &view, 200); view.Days != 30 || !view.EraseOnRemoval {
		t.Fatalf("a refused choice changed it: %+v", view)
	}

	// A removed app is told to delete what it holds only when Alpha chose so,
	// and only once it proves its key.
	alpha.adminCall("people/remove", map[string]any{"username": "nigar", "erase": true}, nil, 200)
	forged := *nigar
	_, forged.auth, _ = ed25519.GenerateKey(rand.Reader)
	if code, a := forged.signInAnswer(); code != 401 || a.Erase {
		t.Fatalf("another key heard %d %+v", code, a)
	}
	code, a := nigar.signInAnswer()
	if code != 410 || !a.Erase || !strings.HasPrefix(a.Error, "Alpha LLC removed you from Mohur on ") ||
		!strings.HasSuffix(a.Error, "and, as Alpha LLC chose, it deleted your conversations from this computer.") {
		t.Fatalf("with erase chosen, the removed app heard %d %+v", code, a)
	}
	alpha.adminCall("retention", chosen(30, false, 30, true), &view, 200)
	alpha.adminCall("people/remove", map[string]any{"username": "murad", "erase": false}, nil, 200)
	code, a = murad.signInAnswer()
	if code != 410 || a.Erase || !strings.HasSuffix(a.Error, "Your conversations stay on this computer.") {
		t.Fatalf("without erase, the removed app heard %d %+v", code, a)
	}
	// What was chosen when someone was removed holds for them: a later choice
	// spares no one and reaches no one removed before.
	if code, a := nigar.signInAnswer(); code != 410 || !a.Erase {
		t.Fatalf("turning erase off spared someone removed while it was on: %d %+v", code, a)
	}
	alpha.adminCall("retention", chosen(30, true, 30, false), &view, 200)
	if code, a := murad.signInAnswer(); code != 410 || a.Erase {
		t.Fatalf("turning erase on reached someone removed before: %d %+v", code, a)
	}
}
