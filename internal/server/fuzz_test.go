package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// Who sends a fuzzed request.
const (
	asStranger = iota // anyone who reaches the server
	asPerson          // the app of a person here
	asPartner         // a partner's server, which signs what it sends
	senders
)

// routes are the server's own, as server.go has them, so a new one is fuzzed
// from the day it is there.
func routes(f *testing.F) []string {
	src, err := os.ReadFile("server.go")
	if err != nil {
		f.Fatal(err)
	}
	var out []string
	for _, m := range regexp.MustCompile(`mux\.HandleFunc\("([A-Z]+ /[^"]+)"`).FindAllStringSubmatch(string(src), -1) {
		out = append(out, m[1])
	}
	if len(out) < 60 {
		f.Fatalf("server.go has %d routes, so this test reads it wrong", len(out))
	}
	return out
}

// Whatever comes, the server answers it, and not with 500: that is an error
// of its own, which no request may cause. What it logs of it names nobody.
func FuzzAnyRequest(f *testing.F) {
	l := newLab(f)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	alpha.join(alpha.invite("murad", "Murad"), 200)
	kamran := beta.join(beta.invite("kamran", "Kamran"), 200)
	connect(f, alpha, beta)
	alpha.adminCall("partners/access", map[string]any{"domain": beta.domain, "was": []string{}, "people": []string{"aylin"}}, nil, 200)
	beta.adminCall("partners/access", map[string]any{"domain": alpha.domain, "was": []string{}, "people": []string{"kamran"}}, nil, 200)
	quiet(f, alpha, beta)

	paths, h := routes(f), alpha.srv.Handler()
	route := func(name string) uint8 {
		for i, p := range paths {
			if p == name {
				return uint8(i)
			}
		}
		f.Fatalf("no route %q", name)
		return 0
	}
	cert, err := json.Marshal(kamran.cert)
	if err != nil {
		f.Fatal(err)
	}
	// Keys are new in every process that fuzzes, so a seed names them.
	fill := strings.NewReplacer("$cert", string(cert), "$id", randomB64(16, 0), "$key33", randomB64(33, 5), "$key32", proto.B64(alpha.key),
		"$kyber", randomB64(1569, 8), "$sig", randomB64(64, 0))
	send := func(who, route uint8, id, query, head string, body []byte) *httptest.ResponseRecorder {
		method, path, _ := strings.Cut(paths[int(route)%len(paths)], " ")
		path = strings.Replace(path, "{$}", "", 1)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if path == "/api/v1/inbox" {
			// One that waits for mail is answered when its app hangs up.
			ctx, cancel = context.WithTimeout(ctx, 50*time.Millisecond)
			defer cancel()
		}
		body = []byte(fill.Replace(string(body)))
		req := httptest.NewRequestWithContext(ctx, method, "https://"+alpha.server+"/", bytes.NewReader(body))
		req.URL.Path, req.URL.RawQuery = strings.Replace(path, "{id}", fill.Replace(id), 1), query
		req.RequestURI = req.URL.RequestURI()
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Mohur", "1")
		req.Header.Set(AppHeader, testApp)
		for line := range strings.Lines(fill.Replace(head)) {
			if k, v, ok := strings.Cut(strings.TrimRight(line, "\r\n"), ":"); ok {
				req.Header.Set(k, strings.TrimSpace(v))
			}
		}
		switch who % senders {
		case asPerson:
			req.Header.Set("Authorization", "Bearer "+aylin.token)
		case asPartner:
			if err := beta.srv.signRequest(req, alpha.domain, sum256(body)); err != nil {
				panic(err)
			}
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		// The next request finds no limit reached by this one.
		alpha.srv.mu.Lock()
		alpha.srv.limits, alpha.srv.proved, alpha.srv.spends = limiter{windows: map[string]*window{}}, limiter{windows: map[string]*window{}}, newSpends()
		alpha.srv.mu.Unlock()
		return rec
	}

	keys := `"identityKey":"$key33","authKey":"$key32","registrationId":7,"signedPreKey":{"id":2,"pub":"$key33","sig":"$sig"},"kyberPreKey":{"id":2,"pub":"$kyber","sig":"$sig"},"preKeys":[{"id":3,"pub":"$key33"}]`
	for _, s := range []struct {
		who               uint8
		route             string
		id, query, header string
		body              string
		want              int
	}{
		{asStranger, "GET /.well-known/mohur", "", "", "", ``, 200},
		{asStranger, "GET /{$}", "", "", "", ``, 200},
		{asStranger, "GET /admin/api/state", "", "", "", ``, 200},
		{asStranger, "GET /admin/api/people", "", "", "Cookie: __Host-mohur=x", ``, 401},
		{asStranger, "POST /admin/api/setup/start", "", "", "", `{"code":"AAAA-BBBB-CCCC-DDDD-EEEE-FFFF"}`, 403},
		{asStranger, "POST /admin/api/reset/start", "", "", "", `{"code":"AAAA-BBBB-CCCC-DDDD-EEEE-FFFF"}`, 403},
		{asStranger, "POST /admin/api/signin", "", "", "Sec-Fetch-Site: same-origin", `{"username":"admin","password":"wrong","code":"000000"}`, 401},
		{asStranger, "POST /api/v1/join", "", "", "", `{"invite":"alpha.e2e.test/AAAA-BBBB-CCCC-DDDD-EEEE-FFFF","label":"Laptop",` + keys + `}`, 403},
		{asStranger, "POST /api/v1/devices/link/ask", "", "", "", `{"code":"alpha.e2e.test/AAAA-BBBB-CCCC-DDDD-EEEE-FFFF","label":"Laptop",` + keys + `}`, 403},
		{asStranger, "POST /api/v1/devices/link/ask", "", "", "", `{"code":" alpha.e2e.test/A/B ","label":"Laptop",` + keys + `}`, 403},
		{asStranger, "POST /api/v1/devices/link/result", "", "", "", `{"code":"alpha.e2e.test/AAAA-BBBB-CCCC-DDDD-EEEE-FFFF","authKey":"$key32"}`, 403},
		{asStranger, "POST /api/v1/session/challenge", "", "", "", `{"address":"aylin@alpha.e2e.test","device":1}`, 200},
		{asStranger, "POST /api/v1/session", "", "", "", `{"address":"aylin@alpha.e2e.test","device":1,"nonce":"$id","sig":"$sig"}`, 401},
		{asStranger, "GET /api/v1/contacts", "", "", "Authorization: Bearer $id", ``, 401},
		{asStranger, "POST /fed/v1/connect", "", "", "Mohur-From: gamma.e2e.test\nMohur-To: alpha.e2e.test\nMohur-Time: 1\nMohur-Nonce: $id\nMohur-Body: $key32\nMohur-Sig: $sig", `{}`, 403},
		{asPerson, "GET /api/v1/contacts", "", "fresh=1", "", ``, 200},
		{asPerson, "GET /api/v1/keys", "", "address=kamran@beta.e2e.test&device=1", "", ``, 200},
		{asPerson, "GET /api/v1/keys", "", "address=murad@alpha.e2e.test", "", ``, 200},
		{asPerson, "GET /api/v1/keys", "", "address=murad@alpha.e2e.test&device=1&device=2&device=3&device=4&device=5&device=6", "", ``, 400},
		{asPerson, "GET /api/v1/prekeys", "", "", "", ``, 200},
		{asPerson, "POST /api/v1/prekeys", "", "", "", `{` + keys[strings.Index(keys, `"signedPreKey"`):] + `}`, 200},
		{asPerson, "POST /api/v1/send", "", "", "", `{"envelopes":[{"to":"murad@alpha.e2e.test","toDevice":1,"type":3,"body":"AAAA"}]}`, 200},
		{asPerson, "POST /api/v1/send", "", "", "", `{"envelopes":[{"to":"kamran@beta.e2e.test","toDevice":1,"type":3,"body":"AAAA"}]}`, 200},
		{asPerson, "GET /api/v1/inbox", "", "wait=1", "", ``, 200},
		{asPerson, "POST /api/v1/inbox/ack", "", "", "", `{"ids":["$id"]}`, 200},
		{asPerson, "POST /api/v1/blobs", "", "to=murad@alpha.e2e.test", "", `a file`, 200},
		{asPerson, "GET /api/v1/blobs/{id}", "$id", "", "", ``, 404},
		{asPerson, "POST /api/v1/report", "", "", "", `{"about":"kamran@beta.e2e.test","reason":"spam","note":"A note."}`, 200},
		{asPerson, "GET /api/v1/devices", "", "", "", ``, 200},
		{asPerson, "POST /api/v1/devices/link", "", "", "", `{}`, 200},
		{asPerson, "GET /api/v1/devices/link", "", "", "", ``, 200},
		{asPerson, "POST /api/v1/devices/link/approve", "", "", "", `{"link":"$id","sig":"$sig"}`, 404},
		{asPerson, "POST /api/v1/devices/link/cancel", "", "", "", `{}`, 200},
		{asPartner, "GET /fed/v1/directory", "", "", "", ``, 200},
		{asPartner, "GET /fed/v1/keys", "", "user=aylin&device=1", "", ``, 200},
		{asPartner, "GET /fed/v1/keys", "", "user=aylin&user=murad&device=0", "", ``, 400},
		{asPartner, "POST /fed/v1/changed", "", "", "", `{}`, 200},
		{asPartner, "PUT /fed/v1/blobs/{id}", "$id", "from=kamran%40beta.e2e.test&to=aylin%40alpha.e2e.test", "", `a file`, 200},
		{asPartner, "POST /fed/v1/deliver", "", "", "", `{"envelopes":[{"id":"$id","from":"kamran@beta.e2e.test","fromDevice":1,"fromCert":$cert,"to":"aylin@alpha.e2e.test","toDevice":1,"type":3,"body":"AAAA","time":1}]}`, 200},
	} {
		if rec := send(s.who, route(s.route), s.id, s.query, s.header, []byte(s.body)); rec.Code != s.want {
			f.Errorf("%s: status %d, want %d, so what follows it is not fuzzed: %s", s.route, rec.Code, s.want, rec.Body)
		}
		f.Add(s.who, route(s.route), s.id, s.query, s.header, []byte(s.body))
	}
	if f.Failed() {
		f.FailNow()
	}

	f.Fuzz(func(t *testing.T, who, route uint8, id, query, head string, body []byte) {
		name := paths[int(route)%len(paths)]
		// These end what every other request here needs: the person's session
		// and the partner's connection.
		if who%senders == asPerson && name == "POST /api/v1/devices/remove" || who%senders == asPartner && name == "POST /fed/v1/disconnect" {
			return
		}
		rec := send(who, route, id, query, head, body)
		if rec.Code >= 500 && rec.Code != http.StatusServiceUnavailable && rec.Code != http.StatusInsufficientStorage {
			t.Errorf("%s: status %d: %s", name, rec.Code, rec.Body)
		}
		if strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") && !json.Valid(rec.Body.Bytes()) {
			t.Errorf("%s: not JSON: %q", name, rec.Body)
		}
		for _, o := range []*org{alpha, beta} {
			o.logs.mu.Lock()
			said := o.logs.buf.String()
			o.logs.buf.Reset()
			o.logs.mu.Unlock()
			for line := range strings.Lines(said) {
				if saysTraffic(line) {
					t.Errorf("%s: the log of %s says who writes with whom: %s", name, o.domain, line)
				}
			}
		}
	})
}

// Whatever a partner answers, the app that waits for it gets an answer of
// this server's, and not more keys than one person has devices.
func FuzzPartnerAnswer(f *testing.F) {
	l := newLab(f)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	beta.join(beta.invite("kamran", "Kamran"), 200)
	connect(f, alpha, beta)
	alpha.adminCall("partners/access", map[string]any{"domain": beta.domain, "was": []string{}, "people": []string{"aylin"}}, nil, 200)
	quiet(f, alpha, beta)

	for _, s := range []struct {
		status              uint16
		fed, least, at, typ string
		body                string
	}{
		{200, "2", "", "1", "application/json", `[]`},
		{200, "2", "", "", "application/json", `[{"cert":{},"registrationId":7,"signedPreKey":{"id":1,"pub":"AA","sig":"AA"},"kyberPreKey":{"id":1}}]`},
		{200, "2", "", "", "application/json", `[{},{},{},{},{},{}]`},
		{200, "", "", "", "text/html", `<html>`},
		{403, "", "", "", "application/json", `{"error":"Refused."}`},
		{403, "3", "3", "", "application/json", `{"error":"Refused."}`},
		{403, "2", "", "99999", "application/json", `{"error":"Refused."}`},
		{404, "2", "", "", "application/json", `{"error":"x"}`},
		{410, "2", "", "", "application/json", `{"error":"x"}`},
		{429, "2", "-1", "-1", "", ``},
		{503, "x", "x", "x", "x", `x`},
	} {
		f.Add(s.status, s.fed, s.least, s.at, s.typ, []byte(s.body))
	}
	h := alpha.srv.Handler()
	f.Fuzz(func(t *testing.T, status uint16, fed, least, at, typ string, body []byte) {
		if status < 200 || status > 999 {
			return
		}
		answer := func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.HasPrefix(r.URL.Path, "/fed/") {
				return false
			}
			for k, v := range map[string]string{hFed: fed, hFedMin: least, hTime: at, "Content-Type": typ} {
				if v != "" {
					w.Header().Set(k, v)
				}
			}
			w.WriteHeader(int(status))
			_, _ = w.Write(body)
			return true
		}
		beta.answer.Store(&answer)
		defer beta.answer.Store(nil)
		req := httptest.NewRequest("GET", "https://"+alpha.server+"/api/v1/keys?address="+url.QueryEscape("kamran@"+beta.domain), nil)
		req.Header.Set("Authorization", "Bearer "+aylin.token)
		req.Header.Set(AppHeader, testApp)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var got struct {
			Bundles []proto.Bundle `json:"bundles"`
			Error   string         `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code == http.StatusInternalServerError || len(got.Bundles) > proto.MaxDevices ||
			(rec.Code == http.StatusOK) != (got.Error == "") {
			t.Fatalf("to %d %q the app heard %d %s, %v", status, body, rec.Code, rec.Body, err)
		}
	})
}

// A partner signs whatever it likes. Of its people, only those are kept whose
// address is under its own domain, whose name shows as it is, and who have at
// most as many devices as a person may, each once.
func FuzzPartnerPeople(f *testing.F) {
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	pub := key.Public().(ed25519.PublicKey)
	c := store.Connection{Domain: "beta.example", Key: proto.B64(pub), State: store.Connected}
	device := `{"address":"kamran@beta.example","name":"Kamran","device":1,"identityKey":"` + proto.B64(append([]byte{5}, make([]byte, 32)...)) + `","authKey":"` + proto.B64(pub) + `","issued":1}`
	for _, s := range []string{
		`[{"address":"kamran@beta.example","name":"Kamran","devices":[` + device + `]}]`,
		`[{"address":"kamran@beta.example","name":"Kamran","devices":[` + device + `,` + device + `]}]`,
		`[{"address":"kamran@beta.example","name":"Kamran","devices":[` + strings.Replace(device, "kamran", "aylin", 1) + `]}]`,
		`[{"address":"kamran@beta.example","name":" Kamran\u202e ","devices":[` + device + `]}]`,
		`[{"address":"kamran@beta.example","name":"Kamran","devices":[],"left":{"address":"kamran@beta.example","name":"Kamran","left":5}}]`,
		`[{"address":"kamran@alpha.example","name":"Kamran","devices":[` + strings.ReplaceAll(device, "beta", "alpha") + `]}]`,
		`[1,null,{},{"devices":[{},{},{},{},{},{}]}]`, `null`, `{}`,
	} {
		f.Add([]byte(s), true)
		f.Add([]byte(s), false)
	}
	f.Fuzz(func(t *testing.T, data []byte, signs bool) {
		var list personList
		if json.Unmarshal(data, &list) != nil {
			return
		}
		for i := range list {
			for j := range list[i].Devices {
				if signs {
					proto.SignDevice(&list[i].Devices[j], key)
				}
			}
			if list[i].Left != nil && signs {
				proto.SignDeparture(list[i].Left, key)
			}
		}
		kept := checkDirectory(c, list, nil)
		if len(kept) > len(list) || !signs && len(kept) > 0 {
			t.Fatalf("%d kept of %d, signed: %v", len(kept), len(list), signs)
		}
		for _, p := range kept {
			_, domain, err := proto.Address(p.Address)
			if name, ok := proto.DisplayName(p.Name); err != nil || domain != c.Domain || !ok || name != p.Name || len(p.Devices) > proto.MaxDevices || (p.Left == nil) != (len(p.Devices) > 0) {
				t.Fatalf("kept: %+v", p)
			}
			seen := map[uint32]bool{}
			for _, d := range p.Devices {
				if d.Address != p.Address || seen[d.Device] || d.Device < 1 || d.Device > proto.MaxDeviceID {
					t.Fatalf("kept: %+v", p)
				}
				seen[d.Device] = true
			}
		}
		raw, err := json.Marshal(kept)
		var again []proto.Person
		if err != nil || json.Unmarshal(raw, &again) != nil || !reflect.DeepEqual(kept, again) {
			t.Fatalf("kept as %+v, read again as %+v", kept, again)
		}
	})
}
