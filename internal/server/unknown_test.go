package server

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/denyfirst/mohur/internal/proto"
)

// sessionAnswer signs d in and returns the status and the JSON answer.
func sessionAnswer(t *testing.T, d *device) (int, map[string]any) {
	t.Helper()
	var ch struct {
		Nonce string `json:"nonce"`
	}
	d.call("POST", "/api/v1/session/challenge", map[string]any{"address": d.address, "device": d.id}, &ch, 200)
	sig := proto.Sign(d.auth, proto.ContextSession, d.org.domain, d.address, strconv.Itoa(int(d.id)), ch.Nonce)
	b, _ := json.Marshal(map[string]any{"address": d.address, "device": d.id, "nonce": ch.Nonce, "sig": sig})
	req, _ := http.NewRequest("POST", d.org.url("/api/v1/session"), bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if d.app != "" {
		req.Header.Set(AppHeader, d.app)
	}
	resp, err := d.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("session answer %d: %s", resp.StatusCode, body)
	}
	return resp.StatusCode, out
}

// A server says plainly when it does not know a device at all, so its app
// can offer to join again. A known device with the wrong key hears the
// same, as nothing is proved (S13); a removed device or a known device hear
// what they did before.
func TestAServerSaysWhenItDoesNotKnowADevice(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	rauf := alpha.join(alpha.invite("rauf", "Rauf"), 200)

	unknown := func(name string, d *device) {
		t.Helper()
		status, out := sessionAnswer(t, d)
		if status != 401 || out["code"] != "unknown" || !strings.Contains(out["error"].(string), "Join again") {
			t.Fatalf("%s: %d %v", name, status, out)
		}
	}
	// A number aylin never had, and a person never here.
	other := *aylin
	other.id = 7
	unknown("a number never given", &other)
	nobody := *aylin
	nobody.address = "murad@alpha.e2e.test"
	unknown("a person never here", &nobody)

	// A known device with the wrong key proves nothing either.
	wrong := *aylin
	_, wrong.auth, _ = ed25519.GenerateKey(rand.Reader)
	if status, out := sessionAnswer(t, &wrong); status != 401 || out["code"] != "unknown" {
		t.Fatalf("the wrong key: %d %v", status, out)
	}
	// A device that is known signs in.
	if status, out := sessionAnswer(t, aylin); status != 200 || out["code"] != nil {
		t.Fatalf("a known device: %d %v", status, out)
	}
	// A removed device is told it was removed, not that it is unknown.
	alpha.adminCall("people/remove", map[string]any{"username": "rauf", "erase": false}, nil, 200)
	if status, out := sessionAnswer(t, rauf); status != 410 || out["code"] != nil {
		t.Fatalf("a removed device: %d %v", status, out)
	}
}
