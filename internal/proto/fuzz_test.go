package proto

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

// A TXT record comes from whoever answers DNS for a name somebody typed.
func FuzzTXTRecord(f *testing.F) {
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)).Public().(ed25519.PublicKey)
	good := TXTValue("chat.alpha.example:8443", key)
	for _, r := range []string{good, good + "\n" + good, "v=spf1 -all\n" + good, good + " new=field", good + " server=alpha.example", "v=mohur1", "v=mohur1 server= key=", "v=mohur1 server=evil.example key=" + B64(key),
		"v=mohur1 server=alpha.example key=" + B64(key[:31])} {
		f.Add(r, "alpha.example")
	}
	f.Fuzz(func(t *testing.T, records, domain string) {
		// The domain is one that Domain has taken already.
		if d, err := Domain(domain); err != nil || d != domain {
			return
		}
		list := strings.Split(records, "\n")
		got, err := ParseTXT(list, domain)
		if err != nil {
			return
		}
		if len(MohurRecords(list)) != 1 {
			t.Fatalf("read one of %d records", len(MohurRecords(list)))
		}
		if len(got.Key) != ed25519.PublicKeySize {
			t.Fatalf("a key of %d bytes", len(got.Key))
		}
		host := got.Server
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if host != domain && !strings.HasSuffix(host, "."+domain) {
			t.Fatalf("%q is not under %q", got.Server, domain)
		}
		if again, err := ParseTXT([]string{TXTValue(got.Server, got.Key)}, domain); err != nil || !reflect.DeepEqual(again, got) {
			t.Fatalf("%+v written and read again: %+v, %v", got, again, err)
		}
	})
}

// An organization says of itself what it likes, and signs it. What is taken of
// that is a server under its own domain, whose URL leads there.
func FuzzOrgDoc(f *testing.F) {
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	for _, s := range [][3]string{{"alpha.example", "Alpha LLC", "chat.alpha.example:8443"}, {"alpha.example", "Alpha", "alpha.example"},
		{"alpha.example", " Alpha", "alpha.example"}, {"alpha.example", "Alpha", "evil.example"}, {"alpha.example", "Alpha", "evilalpha.example"}, {"alpha.example", "Alpha", "x@alpha.example"},
		{"127.1", "Alpha", "127.1"}, {"alpha.example", "Alpha", "[::1].alpha.example"}, {"alpha.example", "Alpha", "a.alpha.example:08443"}} {
		f.Add(s[0], s[1], s[2])
	}
	f.Fuzz(func(t *testing.T, domain, name, server string) {
		d := OrgDoc{Domain: domain, Name: name, Server: server, Key: B64(key.Public().(ed25519.PublicKey))}
		SignOrg(&d, key)
		if _, err := d.Check(); err != nil {
			return
		}
		u, err := url.Parse("https://" + server + "/fed/v1/connect")
		if err != nil || u.User != nil || u.Host != server || u.Path != "/fed/v1/connect" || u.Hostname() != domain && !strings.HasSuffix(u.Hostname(), "."+domain) {
			t.Fatalf("the server of %q is %q: %v, %v", domain, server, u, err)
		}
		if n, ok := DisplayName(name); !ok || n != name {
			t.Fatalf("the name of %q is %q", domain, name)
		}
		d.Name += "x"
		if _, err := d.Check(); err == nil {
			t.Fatalf("%q was signed as %q", d.Name, name)
		}
	})
}

var endsInNumber = regexp.MustCompile(`\.([0-9]+|0x[0-9a-f]*)$`)

// Names reach other people's screens, file names and signatures, so each has
// one spelling and no character that hides or reorders another.
func FuzzNames(f *testing.F) {
	for _, s := range []string{"aylin@alpha.example", "Alpha.Example", "bücher.example", "xn--bcher-kva.example", "127.0.0.1", "a..b", "-a.example", "a@b@c.example", "Aylin \u202eM", " Aylin ", "a.example.", "\u3002.example", "127.1", "a.0x7f"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if d, err := Domain(s); err == nil {
			if again, err := Domain(d); err != nil || again != d {
				t.Fatalf("%q is %q, and that is %q, %v", s, d, again, err)
			}
			if strings.Trim(d, "abcdefghijklmnopqrstuvwxyz0123456789-.") != "" || len(d) > 253 || !strings.Contains(d, ".") || net.ParseIP(d) != nil {
				t.Fatalf("%q became %q", s, d)
			}
			// A URL takes a last label that reads as a number for the end of
			// an IPv4 address.
			if endsInNumber.MatchString(d) {
				t.Fatalf("%q became %q", s, d)
			}
		}
		if user, domain, err := Address(s); err == nil && (user+"@"+domain != s || !Username(user)) {
			t.Fatalf("%q read as %q and %q", s, user, domain)
		}
		if name, ok := DisplayName(s); ok {
			if again, ok := DisplayName(name); !ok || again != name {
				t.Fatalf("%q is %q, and that is %q", s, name, again)
			}
			if name == "" || strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || Reorders(r) }) {
				t.Fatalf("%q became %q", s, name)
			}
		}
		if b, err := UnB64(s); err == nil && B64(b) != s {
			t.Fatalf("%q has another spelling, %q", s, B64(b))
		}
	})
}

// What is signed can be split into its fields in one way only: otherwise a
// signature of one statement would be a signature of another.
func FuzzSignedBytes(f *testing.F) {
	f.Add("a", "b", "c", "ab", "", "c")
	f.Add("a", "\x00\x00\x00\x01b", "", "a\x00\x00\x00\x01", "b", "")
	f.Fuzz(func(t *testing.T, a, b, c, x, y, z string) {
		same := a == x && b == y && c == z
		if got := bytes.Equal(SignedBytes(a, b, c), SignedBytes(x, y, z)); got != same {
			t.Fatalf("%q %q %q and %q %q %q: %v", a, b, c, x, y, z, got)
		}
		if bytes.Equal(SignedBytes(a, b), SignedBytes(x, y, z)) {
			t.Fatalf("two fields and three are the same: %q %q and %q %q %q", a, b, x, y, z)
		}
	})
}

// A request's lists are read one element at a time; what is read is what
// reading the whole would give, and never more than allowed.
func FuzzLists(f *testing.F) {
	for _, s := range []string{`["a","b"]`, `null`, `[]`, `[1]`, `["a"] x`, `["a"]]`, `[` + strings.Repeat(`"",`, 7) + `""]`, `[` + strings.Repeat(`"",`, 8) + `""]`, `{"0":"a"}`, `[null]`, " [ \"a\" ] "} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		const most = 8
		got, err := ListOf[string](data, most, true)
		var whole []string
		plain := json.Unmarshal(data, &whole)
		switch {
		case err == nil && (plain != nil || len(got) > most || len(got) != len(whole)):
			t.Fatalf("%q read as %q, whole as %q, %v", data, got, whole, plain)
		case err == nil:
			for i := range got {
				if got[i] != whole[i] {
					t.Fatalf("%q read as %q, whole as %q", data, got, whole)
				}
			}
		case plain == nil && len(whole) <= most:
			t.Fatalf("%q refused: %v", data, err)
		case plain == nil && !errors.Is(err, ErrTooMany):
			t.Fatalf("%q has %d and was refused for another reason: %v", data, len(whole), err)
		}
	})
}

// Everything in an envelope but the ciphertext is checked before it is
// stored or handed on.
func FuzzEnvelope(f *testing.F) {
	id := B64(make([]byte, 16))
	for _, s := range []string{
		`{"to":"aylin@alpha.example","toDevice":1,"type":2,"body":"AA","blobs":["` + id + `"]}`,
		`{"to":"aylin@alpha.example","toDevice":128,"type":3,"body":"AA"}`,
		`{"to":"aylin@alpha.example","toDevice":-1}`, `{"blobs":[1]}`, `{"to":null}`, `[]`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var e Envelope
		if json.Unmarshal(data, &e) != nil || e.CheckShape() != nil {
			return
		}
		body, err := UnB64(e.Body)
		if _, _, bad := Address(e.To); bad != nil || err != nil || len(body) == 0 || len(body) > MaxBody || e.ToDevice < 1 || e.ToDevice > MaxDeviceID || len(e.Blobs) > MaxBlobsPerEnv {
			t.Fatalf("taken: %+v", e)
		}
		if len(e.Blobs) == 0 {
			e.Blobs = nil // no files, written as [] or left out
		}
		raw, err := json.Marshal(e)
		var again Envelope
		if err != nil || json.Unmarshal(raw, &again) != nil || !reflect.DeepEqual(e, again) {
			t.Fatalf("%+v written and read again: %+v", e, again)
		}
	})
}
