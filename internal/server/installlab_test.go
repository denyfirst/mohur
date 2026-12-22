//go:build installlab

package server

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

const labNewPassword = "install lab new password"

type labCall func(method, path string, in any, want int, out any)

// labClient calls the installed server at MOHUR_LAB_URL (https://name:port),
// trusting MOHUR_LAB_CA (PEM), with a cookie jar for an admin session.
func labClient(t *testing.T) labCall {
	t.Helper()
	base, caFile := os.Getenv("MOHUR_LAB_URL"), os.Getenv("MOHUR_LAB_CA")
	if base == "" || caFile == "" {
		t.Skip("run by scripts/install-lab.sh")
	}
	pem, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		t.Fatal("no CA certificate")
	}
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: time.Minute, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	return func(method, path string, in any, want int, out any) {
		t.Helper()
		var body io.Reader
		if in != nil {
			b, _ := json.Marshal(in)
			body = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, base+path, body)
		req.Header.Set("X-Mohur", "1")
		req.Header.Set(AppHeader, OldestApp)
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: %d, want %d: %s", method, path, resp.StatusCode, want, b)
		}
		if out != nil {
			if err := json.Unmarshal(b, out); err != nil {
				t.Fatal(err)
			}
		}
	}
}

type labBackups struct {
	Available bool   `json:"available"`
	Folder    string `json:"folder"`
	KeyFile   string `json:"keyFile"`
	Command   string `json:"command"`
	Count     int    `json:"count"`
	Failed    *struct {
		Reason string `json:"reason"`
	} `json:"failed"`
}

// TestInstalledServer drives a mohurd that scripts/install.sh installed under
// systemd, with all its sandboxing, through setup, sign-in, an invite, a join,
// an app session and an admin reset. scripts/install-lab.sh runs it with
// MOHUR_LAB_URL, MOHUR_LAB_CA, MOHUR_LAB_CODE, MOHUR_LAB_RESET (a code from
// `sudo mohurd reset-admin`) and MOHUR_LAB_SEED, a file for the reset
// admin's authenticator seed, which TestRestoredServer reads.
func TestInstalledServer(t *testing.T) {
	code, resetCode, seedFile := os.Getenv("MOHUR_LAB_CODE"), os.Getenv("MOHUR_LAB_RESET"), os.Getenv("MOHUR_LAB_SEED")
	if code == "" || resetCode == "" || seedFile == "" {
		t.Skip("run by scripts/install-lab.sh")
	}
	call := labClient(t)

	var start struct {
		Seed string `json:"seed"`
	}
	call("POST", "/admin/api/setup/start", map[string]any{"code": code}, 200, &start)
	call("POST", "/admin/api/setup/finish", map[string]any{"code": code, "orgName": "CI LLC", "domain": "ci.test", "server": "mohur.ci.test:8443",
		"username": "admin", "password": "install lab password", "totp": store.TOTP(start.Seed, time.Now())}, 200, nil)
	call("POST", "/admin/api/setup/start", map[string]any{"code": code}, 403, nil)

	var doc proto.OrgDoc
	call("GET", "/.well-known/mohur", nil, 200, &doc)
	if _, err := doc.Check(); err != nil || doc.Domain != "ci.test" {
		t.Fatalf("organization document: %+v, %v", doc, err)
	}
	var inv struct {
		Invite string `json:"invite"`
	}
	call("POST", "/admin/api/people/invite", map[string]any{"username": "aylin", "name": "Aylin"}, 200, &inv)

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	var joined struct {
		Cert proto.DeviceCert `json:"cert"`
	}
	call("POST", "/api/v1/join", map[string]any{"invite": inv.Invite, "label": "CI", "identityKey": randomB64(33, 5), "authKey": proto.B64(pub), "registrationId": 7,
		"signedPreKey": map[string]any{"id": 1, "pub": randomB64(33, 5), "sig": randomB64(64, 0)},
		"kyberPreKey":  map[string]any{"id": 1, "pub": randomB64(1569, 8), "sig": randomB64(64, 0)}}, 200, &joined)
	var ch struct {
		Nonce string `json:"nonce"`
	}
	call("POST", "/api/v1/session/challenge", map[string]any{"address": joined.Cert.Address, "device": joined.Cert.Device}, 200, &ch)
	sig := proto.Sign(priv, proto.ContextSession, "ci.test", joined.Cert.Address, strconv.Itoa(int(joined.Cert.Device)), ch.Nonce)
	call("POST", "/api/v1/session", map[string]any{"address": joined.Cert.Address, "device": joined.Cert.Device, "nonce": ch.Nonce, "sig": sig}, 200, nil)
	var people []struct {
		Username string `json:"username"`
		Devices  []struct {
			App string `json:"app"`
		} `json:"devices"`
	}
	call("GET", "/admin/api/people", nil, 200, &people)
	if len(people) != 1 || len(people[0].Devices) != 1 || people[0].Devices[0].App != OldestApp {
		t.Fatalf("the People page does not show the app version: %+v", people)
	}

	// The Server page names where the installed server keeps its copies.
	var bak labBackups
	call("GET", "/admin/api/backups", nil, 200, &bak)
	if !bak.Available || bak.Folder != "/var/lib/mohur/backups" || bak.KeyFile != "/etc/mohur/instance.key" || bak.Command != "sudo mohurd restore" || bak.Failed != nil {
		t.Fatalf("backups: %+v", bak)
	}

	// The operator's code from `sudo mohurd reset-admin` works on the
	// sandboxed service, which kept running, and only once.
	var reset struct {
		Admin string `json:"admin"`
		Seed  string `json:"seed"`
	}
	call("POST", "/admin/api/reset/start", map[string]any{"code": resetCode}, 200, &reset)
	call("POST", "/admin/api/reset/finish", map[string]any{"code": resetCode, "username": reset.Admin, "password": labNewPassword,
		"totp": store.TOTP(reset.Seed, time.Now())}, 200, nil)
	call("POST", "/admin/api/reset/start", map[string]any{"code": resetCode}, 403, nil)
	call("GET", "/admin/api/people", nil, 200, nil)
	if err := os.WriteFile(seedFile, []byte(reset.Admin+"\n"+reset.Seed+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestRestoredServer signs in to a server put back from a copy on a new
// host, with the admin's password and authenticator from before: only the
// instance key kept with the copy unseals them. scripts/install-lab.sh runs
// it with MOHUR_LAB_URL, MOHUR_LAB_CA and the MOHUR_LAB_SEED file
// TestInstalledServer wrote.
func TestRestoredServer(t *testing.T) {
	seedFile := os.Getenv("MOHUR_LAB_SEED")
	if seedFile == "" {
		t.Skip("run by scripts/install-lab.sh")
	}
	b, err := os.ReadFile(seedFile)
	if err != nil {
		t.Fatal(err)
	}
	var admin, seed string
	if _, err := fmt.Sscan(string(b), &admin, &seed); err != nil {
		t.Fatal(err)
	}
	call := labClient(t)
	// Nothing told the restore what changed since the copy, so the admin's
	// credentials in it work only after a reset, with a code made since.
	var refused Problem
	call("POST", "/admin/api/signin", map[string]any{"username": admin, "password": labNewPassword, "code": store.TOTP(seed, time.Now())}, 401, &refused)
	if !strings.Contains(refused.Error, "put back from a copy") || !strings.Contains(refused.Error, "sudo mohurd reset-admin") {
		t.Fatalf("the sign-in after the restore says %q", refused.Error)
	}
	resetCode := os.Getenv("MOHUR_LAB_RESET")
	var reset struct {
		Admin string `json:"admin"`
		Seed  string `json:"seed"`
	}
	call("POST", "/admin/api/reset/start", map[string]any{"code": resetCode}, 200, &reset)
	call("POST", "/admin/api/reset/finish", map[string]any{"code": resetCode, "username": reset.Admin, "password": labNewPassword,
		"totp": store.TOTP(reset.Seed, time.Now())}, 200, nil)
	if reset.Admin != admin {
		t.Fatalf("the reset was for %q, want %q", reset.Admin, admin)
	}
	var people []struct {
		Username string `json:"username"`
	}
	call("GET", "/admin/api/people", nil, 200, &people)
	if len(people) != 1 || people[0].Username != "aylin" {
		t.Fatalf("people after the restore: %+v", people)
	}
	var bak labBackups
	call("GET", "/admin/api/backups", nil, 200, &bak)
	if !bak.Available || bak.Failed != nil {
		t.Fatalf("backups after the restore: %+v", bak)
	}
}
