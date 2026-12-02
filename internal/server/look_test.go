package server

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/store"
)

// pageWith fetches the admin document with a Cookie header of its own and no
// session, and returns its body and the response.
func pageWith(t *testing.T, o *org, cookie string) (string, *http.Response) {
	t.Helper()
	req, _ := http.NewRequest("GET", o.url("/signin"), nil)
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := o.lab.client(nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("page: status %d", resp.StatusCode)
	}
	return string(b), resp
}

// signedInPage fetches the admin document as the signed-in admin.
func signedInPage(t *testing.T, o *org) (string, *http.Response) {
	t.Helper()
	resp, err := o.admin.Get(o.url("/"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("page: status %d", resp.StatusCode)
	}
	return string(b), resp
}

func lookCookieIn(resp *http.Response) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == lookCookie {
			return c
		}
	}
	return nil
}

// root returns the page's root tag.
func root(t *testing.T, page string) string {
	t.Helper()
	i := strings.Index(page, "<html")
	if i < 0 || strings.Count(page, "<html") != 1 {
		t.Fatal("the page has no single root tag")
	}
	return page[i : i+strings.Index(page[i:], ">")+1]
}

func TestLookIsKeptWithTheAdmin(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test") // signed in from setup

	var st struct {
		Look *string `json:"look"`
	}
	alpha.adminCall("state", nil, &st, 200)
	if st.Look == nil || *st.Look != "" {
		t.Fatalf("a new admin has a look: %v", st.Look)
	}
	page, resp := signedInPage(t, alpha)
	if root(t, page) != `<html lang="en">` || lookCookieIn(resp) != nil {
		t.Fatalf("a new admin's page is not drawn as the system's: %s", root(t, page))
	}

	// Picking dark keeps it with the account and gives the browser its copy.
	req, _ := http.NewRequest("POST", alpha.url("/admin/api/look"), strings.NewReader(`{"look":"dark"}`))
	req.Header.Set("X-Mohur", "1")
	req.Header.Set("Origin", "https://"+alpha.server)
	req.Header.Set("Content-Type", "application/json")
	resp, err := alpha.admin.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	c := lookCookieIn(resp)
	if resp.StatusCode != 200 || c == nil || c.Value != "dark" || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.MaxAge <= 0 || c.Path != "/" {
		t.Fatalf("picking dark: status %d, cookie %+v", resp.StatusCode, c)
	}
	if got := alpha.st.AdminLook("admin"); got != "dark" {
		t.Fatalf("the account keeps %q", got)
	}
	alpha.adminCall("state", nil, &st, 200)
	if *st.Look != "dark" {
		t.Fatalf("state says %q", *st.Look)
	}
	page, _ = signedInPage(t, alpha)
	if root(t, page) != `<html lang="en" data-theme="dark">` {
		t.Fatalf("the admin's page: %s", root(t, page))
	}

	// Anything but the three words is refused, and the choice stays.
	for _, bad := range []any{map[string]any{"look": "sepia"}, map[string]any{"look": "Dark"}, map[string]any{"look": `dark" onload="x`},
		map[string]any{"look": 1}, map[string]any{}, map[string]any{"look": nil}, "not an object"} {
		alpha.adminCall("look", bad, nil, 400)
	}
	if got := alpha.st.AdminLook("admin"); got != "dark" {
		t.Fatalf("a refused pick changed the account to %q", got)
	}

	// Signed out or from another site, nothing is kept.
	away := alpha.browser()
	away.adminCall("look", map[string]any{"look": "light"}, nil, 401)
	req, _ = http.NewRequest("POST", alpha.url("/admin/api/look"), strings.NewReader(`{"look":"light"}`))
	req.Header.Set("X-Mohur", "1")
	req.Header.Set("Origin", "https://evil.e2e.test")
	req.Header.Set("Content-Type", "application/json")
	alpha.do(req, nil, 403)
	req, _ = http.NewRequest("POST", alpha.url("/admin/api/look"), strings.NewReader(`{"look":"light"}`))
	req.Header.Set("Origin", "https://"+alpha.server)
	req.Header.Set("Content-Type", "application/json")
	alpha.do(req, nil, 403) // no X-Mohur header
	if got := alpha.st.AdminLook("admin"); got != "dark" {
		t.Fatalf("a refused call changed the account to %q", got)
	}

	// Before sign-in, the page is drawn from the browser's copy: exactly one
	// cookie holding one of the two words, and nothing of its bytes.
	for cookie, want := range map[string]string{
		"":                                  `<html lang="en">`,
		"mohur-look=light":                  `<html lang="en" data-theme="light">`,
		"mohur-look=dark":                   `<html lang="en" data-theme="dark">`,
		"other=1; mohur-look=dark; x=y":     `<html lang="en" data-theme="dark">`,
		"mohur-look=DARK":                   `<html lang="en">`,
		"mohur-look=sepia":                  `<html lang="en">`,
		"mohur-look=":                       `<html lang="en">`,
		"mohur-look=dark; mohur-look=light": `<html lang="en">`,
		"mohur-look=dark; mohur-look=dark":  `<html lang="en">`,
		`mohur-look="dark"`:                 `<html lang="en" data-theme="dark">`,
		"mohur-look=dark%22%3E%3Cscript%3E": `<html lang="en">`,
		`mohur-look=dark"><script>`:         `<html lang="en">`,
	} {
		page, resp := pageWith(t, alpha, cookie)
		if got := root(t, page); got != want {
			t.Errorf("cookie %q: root %s, want %s", cookie, got, want)
		}
		if strings.Contains(page, "%3Cscript") || strings.Count(page, "<script") != 1 {
			t.Errorf("cookie %q: the page holds the cookie's bytes", cookie)
		}
		if lookCookieIn(resp) != nil {
			t.Errorf("cookie %q: a signed-out page wrote the look", cookie)
		}
	}

	// Signed in, the account's choice wins over a stale copy, and the copy is
	// brought up to date.
	if err := alpha.st.SetAdminLook("admin", "light"); err != nil {
		t.Fatal(err)
	}
	page, resp = signedInPage(t, alpha)
	if root(t, page) != `<html lang="en" data-theme="light">` {
		t.Fatalf("a stale copy won: %s", root(t, page))
	}
	if c := lookCookieIn(resp); c == nil || c.Value != "light" {
		t.Fatalf("the stale copy was not replaced: %+v", c)
	}
	page, resp = signedInPage(t, alpha)
	if root(t, page) != `<html lang="en" data-theme="light">` || lookCookieIn(resp) != nil {
		t.Fatal("an up-to-date copy was written again")
	}

	// Following the system again removes the copy.
	var out struct {
		Look string `json:"look"`
	}
	alpha.adminCall("look", map[string]any{"look": ""}, &out, 200)
	if out.Look != "" || alpha.st.AdminLook("admin") != "" {
		t.Fatalf("following the system: %+v", out)
	}
	page, resp = signedInPage(t, alpha)
	if root(t, page) != `<html lang="en">` {
		t.Fatalf("following the system: %s", root(t, page))
	}
	if c := lookCookieIn(resp); c != nil {
		t.Fatalf("following the system wrote a copy: %+v", c)
	}
	u, _ := url.Parse(alpha.url("/"))
	for _, c := range alpha.admin.Jar.Cookies(u) {
		if c.Name == lookCookie {
			t.Fatalf("the browser still holds a copy: %+v", c)
		}
	}
}

func TestStoreKeepsOnlyKnownLooks(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	if err := alpha.st.SetAdminLook("admin", "sepia"); !errors.Is(err, store.ErrRefused) {
		t.Fatalf("an unknown look: %v", err)
	}
	if err := alpha.st.SetAdminLook("nobody", "dark"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an unknown admin: %v", err)
	}
	if alpha.st.AdminLook("nobody") != "" || alpha.st.AdminLook("admin") != "" {
		t.Fatal("a look appeared from nowhere")
	}
	// A new password keeps the admin's look.
	if err := alpha.st.SetAdminLook("admin", "dark"); err != nil {
		t.Fatal(err)
	}
	code, err := store.ResetCode(alpha.keyFile, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	away := alpha.browser()
	var start resetStartAnswer
	away.adminCall("reset/start", map[string]any{"code": code}, &start, 200)
	away.adminCall("reset/finish", map[string]any{"code": code, "username": "admin", "password": "a brand new admin password", "totp": store.TOTP(start.Seed, time.Now())}, nil, 200)
	if got := alpha.st.AdminLook("admin"); got != "dark" {
		t.Fatalf("a reset changed the look to %q", got)
	}
}

func TestWithLookNeedsOneRoot(t *testing.T) {
	for _, page := range []string{"<p>no root</p>", `<html lang="en"><html lang="en">`, `<html lang="az">`} {
		if _, ok := withLook([]byte(page), "dark"); ok {
			t.Errorf("drawn without one root tag: %q", page)
		}
	}
	// Only the two words are ever written; anything else follows the system.
	for _, look := range []string{"", "sepia", "Dark", `dark" onload="x`, "dark><script>"} {
		got, ok := withLook([]byte(`<!doctype html><html lang="en"><body>`), look)
		if !ok || string(got) != `<!doctype html><html lang="en"><body>` {
			t.Errorf("look %q changed the page: %q", look, got)
		}
	}
}

func TestRequestLookReadsOnlyTwoWords(t *testing.T) {
	for cookie, want := range map[string]string{
		"": "", "mohur-look=dark": "dark", "mohur-look=light": "light", "a=b; mohur-look=light": "light",
		"mohur-look=sepia": "", "mohur-look=Dark": "", "mohur-look=dark%20": "", "mohur-look=darker": "",
		"mohur-look=dark; mohur-look=dark": "", "mohur-look=light; mohur-look=dark": "", "mohur-looks=dark": "",
	} {
		r, _ := http.NewRequest("GET", "https://mohur.example.com/", nil)
		if cookie != "" {
			r.Header.Set("Cookie", cookie)
		}
		if got := requestLook(r); got != want {
			t.Errorf("cookie %q: look %q, want %q", cookie, got, want)
		}
	}
}
