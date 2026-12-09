package server

import (
	"strings"
	"testing"

	"github.com/denyfirst/mohur/internal/proto"
)

type heldKeys struct {
	Count  int    `json:"count"`
	Signed uint32 `json:"signed"`
	Kyber  uint32 `json:"kyber"`
}

func (d *device) held() heldKeys {
	d.org.lab.t.Helper()
	var h heldKeys
	d.call("GET", "/api/v1/prekeys", nil, &h, 200)
	return h
}

func (d *device) bundleOf(address string) proto.Bundle {
	d.org.lab.t.Helper()
	var keys struct {
		Bundles []proto.Bundle `json:"bundles"`
	}
	d.call("GET", "/api/v1/keys?address="+address, nil, &keys, 200)
	if len(keys.Bundles) != 1 {
		d.org.lab.t.Fatalf("bundles for %s: %+v", address, keys.Bundles)
	}
	return keys.Bundles[0]
}

// An app replaces its signed prekey and its post-quantum prekey over time.
// The server takes a well-formed pair from the device's own session only,
// hands it out from then on, and tells the device which pair it holds.
func TestASignedPairIsReplacedOnlyWhole(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	kamran := beta.join(beta.invite("kamran", "Kamran"), 200)
	connect(t, alpha, beta)
	alpha.access("beta.e2e.test", []string{"aylin"}, 200)
	beta.access("alpha.e2e.test", []string{"kamran"}, 200)

	if h := kamran.held(); h.Count != 2 || h.Signed != 1 || h.Kyber != 1 {
		t.Fatalf("after joining: %+v", h)
	}
	signed := map[string]any{"id": 2, "pub": randomB64(33, 5), "sig": randomB64(64, 0)}
	kyber := map[string]any{"id": 2, "pub": randomB64(1569, 8), "sig": randomB64(64, 0)}
	kamran.call("POST", "/api/v1/prekeys", map[string]any{"preKeys": []any{}, "signedPreKey": signed, "kyberPreKey": kyber}, nil, 200)
	if h := kamran.held(); h.Count != 2 || h.Signed != 2 || h.Kyber != 2 {
		t.Fatalf("after the new pair: %+v", h)
	}
	b := aylin.bundleOf("kamran@beta.e2e.test")
	if b.SignedPreKey.ID != 2 || b.SignedPreKey.Pub != signed["pub"] || b.SignedPreKey.Sig != signed["sig"] ||
		b.KyberPreKey.ID != 2 || b.KyberPreKey.Pub != kyber["pub"] || b.KyberPreKey.Sig != kyber["sig"] {
		t.Fatalf("a partner gets the old pair: %+v", b)
	}

	// A malformed key is refused, and nothing in the request is taken.
	key := func(id any, pubLen int, sigLen int) map[string]any {
		k := map[string]any{"id": id, "pub": randomB64(pubLen, 5)}
		if sigLen > 0 {
			k["sig"] = randomB64(sigLen, 0)
		}
		return k
	}
	good := key(3, 33, 64)
	goodKyber := key(3, 1569, 64)
	for name, in := range map[string]map[string]any{
		"a signed prekey without a signature":    {"signedPreKey": key(3, 33, 0), "kyberPreKey": goodKyber},
		"a short signature":                      {"signedPreKey": key(3, 33, 63), "kyberPreKey": goodKyber},
		"a long signature":                       {"signedPreKey": key(3, 33, 65), "kyberPreKey": goodKyber},
		"id 0":                                   {"signedPreKey": key(0, 33, 64), "kyberPreKey": goodKyber},
		"an id past 2^24":                        {"signedPreKey": key(1<<24+1, 33, 64), "kyberPreKey": goodKyber},
		"a negative id":                          {"signedPreKey": key(-1, 33, 64), "kyberPreKey": goodKyber},
		"an id that is text":                     {"signedPreKey": key("3", 33, 64), "kyberPreKey": goodKyber},
		"a short public key":                     {"signedPreKey": key(3, 32, 64), "kyberPreKey": goodKyber},
		"a long public key":                      {"signedPreKey": key(3, 34, 64), "kyberPreKey": goodKyber},
		"a post-quantum key without a signature": {"signedPreKey": good, "kyberPreKey": key(3, 1569, 0)},
		"a post-quantum key too long":            {"signedPreKey": good, "kyberPreKey": key(3, 1601, 64)},
		"a public key that is not base64url":     {"signedPreKey": map[string]any{"id": 3, "pub": "+/" + strings.Repeat("A", 42), "sig": randomB64(64, 0)}, "kyberPreKey": goodKyber},
		"a one-time prekey with a signature":     {"preKeys": []any{key(9, 33, 64)}, "signedPreKey": good, "kyberPreKey": goodKyber},
		"a pair that is text":                    {"signedPreKey": "3", "kyberPreKey": goodKyber},
	} {
		if _, ok := in["preKeys"]; !ok {
			in["preKeys"] = []any{}
		}
		kamran.call("POST", "/api/v1/prekeys", in, nil, 400)
		if h := kamran.held(); h.Signed != 2 || h.Kyber != 2 || h.Count != 1 {
			t.Fatalf("%s changed what the server holds: %+v", name, h)
		}
	}
	if b := aylin.bundleOf("kamran@beta.e2e.test"); b.SignedPreKey.Pub != signed["pub"] || b.KyberPreKey.Pub != kyber["pub"] {
		t.Fatalf("a refused pair reached a partner: %+v", b)
	}

	// Without a session nothing is taken or told, and a session changes only
	// its own device's pair.
	stranger := &device{org: beta, http: beta.lab.client(nil), app: testApp}
	stranger.call("GET", "/api/v1/prekeys", nil, nil, 401)
	stranger.call("POST", "/api/v1/prekeys", map[string]any{"preKeys": []any{}, "signedPreKey": good, "kyberPreKey": goodKyber}, nil, 401)
	aylin.call("POST", "/api/v1/prekeys", map[string]any{"preKeys": []any{}, "signedPreKey": key(7, 33, 64), "kyberPreKey": key(7, 1569, 64)}, nil, 200)
	if h := aylin.held(); h.Signed != 7 || h.Kyber != 7 {
		t.Fatalf("Aylin's own pair: %+v", h)
	}
	if h := kamran.held(); h.Signed != 2 || h.Kyber != 2 {
		t.Fatalf("Aylin's session changed Kamran's pair: %+v", h)
	}
}
