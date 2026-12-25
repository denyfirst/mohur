package proto

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
)

func TestDomainNormalizesAndRefuses(t *testing.T) {
	good := map[string]string{"Example.COM": "example.com", " partner.az ": "partner.az", "bücher.de": "xn--bcher-kva.de", "a.b.c.example.com": "a.b.c.example.com"}
	for in, want := range good {
		if got, err := Domain(in); err != nil || got != want {
			t.Errorf("Domain(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	// The last three hold a joiner and end in the middle of a character. The
	// idna package never comes to an end with such a label where it checks
	// joiners before it has refused the broken character (fixed in x/text
	// 0.45.0, whose copy in x/net 0.65.0 is older).
	for _, bad := range []string{"", "localhost", "example.com.", "127.0.0.1", "exa mple.com", "user@example.com", "example.com:443", "https://example.com", "-x.com", "x-.com", strings.Repeat("a", 64) + ".com",
		"\u200d\xe2\x80", "a\u200d\xe2\x80.example.com", "example.a\u200c\xed"} {
		if got, err := Domain(bad); err == nil {
			t.Errorf("Domain(%q) = %q, want refusal", bad, got)
		}
	}
}

// A URL leads such a name to an IPv4 address, or takes it for a wrong one.
// The app refuses the same names (client/test/proto.test.mjs).
func TestDomainRefusesWhatURLsTakeForAnAddress(t *testing.T) {
	for _, bad := range []string{"127.1", "10.1", "0.0000", "0x7f.1", "1.0x7f000001", "example.0x", "example.0XfF", "example.123", "a.b.0", "example.１２３"} {
		if got, err := Domain(bad); err == nil {
			t.Errorf("Domain(%q) = %q, want refusal", bad, got)
		}
		if got, err := ServerName("mohur."+bad, bad); err == nil {
			t.Errorf("ServerName under %q = %q, want refusal", bad, got)
		}
	}
	for _, good := range []string{"127.example", "1.2.3.example", "0x7f.example", "example.0xg", "example.x0", "example.1a", "example.xn--p1ai", "123.az"} {
		if got, err := Domain(good); err != nil || got != good {
			t.Errorf("Domain(%q) = %q, %v", good, got, err)
		}
	}
}

func TestServerMustBeUnderTheDomain(t *testing.T) {
	for _, s := range []string{"example.com", "mohur.example.com", "a.b.example.com:8443"} {
		if _, err := ServerName(s, "example.com"); err != nil {
			t.Errorf("%s refused", s)
		}
	}
	for _, s := range []string{"evil.com", "example.com.evil.com", "notexample.com", "mohur.example.com:0", "mohur.example.com:99999", "mohur.example.com:080", "Mohur.example.com"} {
		if _, err := ServerName(s, "example.com"); err == nil {
			t.Errorf("%s accepted", s)
		}
	}
}

func TestParseTXT(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	rec := TXTValue("mohur.example.com", pub)
	got, err := ParseTXT([]string{"google-site-verification=x", rec}, "example.com")
	if err != nil || got.Server != "mohur.example.com" || !got.Key.Equal(pub) {
		t.Fatalf("ParseTXT = %+v, %v", got, err)
	}
	bad := [][]string{
		nil,
		{rec, rec},
		{"v=mohur1 server=mohur.example.com"},
		{"v=mohur1 key=" + B64(pub)},
		{"v=mohur1 server=mohur.other.com key=" + B64(pub)},
		{"v=mohur1 server=mohur.example.com key=" + B64(pub) + " key=" + B64(pub)},
		{"v=mohur1 server=mohur.example.com key=" + B64(pub[:31])},
		{"v=mohur1 server=mohur.example.com key=" + B64(pub) + "="},
	}
	for _, records := range bad {
		if _, err := ParseTXT(records, "example.com"); err == nil {
			t.Errorf("ParseTXT(%q) accepted", records)
		}
	}
}

// TestParseTXTAsTheAppDoes reads the records the app's own test reads
// (client/test/verify.test.mjs), with K for the key: the app and the server
// must take and refuse the same, or the Domain page says Verified while new
// people are told there is no valid record (C159).
func TestParseTXTAsTheAppDoes(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	withKey := func(r string) string { return strings.ReplaceAll(r, "K", B64(pub)) }
	taken := []string{
		"v=mohur1 server=mohur.example.com key=K",
		"v=mohur1 server=mohur.example.com key=K ",
		"v=mohur1 server=mohur.example.com key=K\t",
		"v=mohur1  server=mohur.example.com \u00a0 key=K\u0085",
		"v=mohur1 server=mohur.example.com key=K =x",
		"v=mohur1 constructor= server=mohur.example.com key=K",
		"v=mohur1 __proto__=x toString= server=mohur.example.com key=K",
		"v=mohur1 = server=mohur.example.com key=K",
		"v=mohur1 server=mohur.example.com key=K next=a=b",
	}
	refused := []string{
		"v=mohur1 =x =y server=mohur.example.com key=K",
		"v=mohur1 server=mohur.example.com key=K\ufeff",
		"v=mohur1 server=mohur.example.com key=K key=K",
		"v=mohur1 server=mohur.example.com server=mohur.example.com key=K",
		"v=mohur1 server=mohur.example.com key=K x",
		"v=mohur1 server=mohur.example.com",
		"v=mohur1 key=K",
		"v=mohur1 server=mohur.example.org key=K",
		"v=mohur1 server=mohur.example.com key=K=",
		"v=mohur1\tserver=mohur.example.com key=K",
		"v=mohur2 server=mohur.example.com key=K",
	}
	for _, r := range taken {
		got, err := ParseTXT([]string{"google-site-verification=x", withKey(r)}, "example.com")
		if err != nil || got.Server != "mohur.example.com" || !got.Key.Equal(pub) {
			t.Errorf("ParseTXT(%q) = %+v, %v", r, got, err)
		}
	}
	for _, r := range refused {
		if _, err := ParseTXT([]string{withKey(r)}, "example.com"); err == nil {
			t.Errorf("ParseTXT(%q) accepted", r)
		}
	}
}

func TestDeviceCertificateCheck(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	other, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	auth, _, _ := ed25519.GenerateKey(rand.Reader)
	ik := make([]byte, 33)
	_, _ = rand.Read(ik)
	ik[0] = 5
	c := DeviceCert{Address: "aylin@example.com", Name: "Aylin", Device: 1, IdentityKey: B64(ik), AuthKey: B64(auth), Issued: 1700000000}
	SignDevice(&c, priv)
	if err := c.Check(pub, "example.com"); err != nil {
		t.Fatalf("genuine certificate: %v", err)
	}
	if c.Check(other, "example.com") == nil {
		t.Error("certificate accepted under another organization's key")
	}
	if c.Check(pub, "other.com") == nil {
		t.Error("certificate accepted for another domain")
	}
	// The other organization signs a certificate for an address in ours.
	stolen := c
	SignDevice(&stolen, otherPriv)
	if stolen.Check(other, "other.com") == nil {
		t.Error("certificate for an address outside the signer's domain accepted")
	}
	for name, change := range map[string]func(*DeviceCert){
		"address":  func(d *DeviceCert) { d.Address = "nigar@example.com" },
		"name":     func(d *DeviceCert) { d.Name = "Nigar" },
		"device":   func(d *DeviceCert) { d.Device = 2 },
		"identity": func(d *DeviceCert) { d.IdentityKey = B64(append([]byte{5}, make([]byte, 32)...)) },
		"auth":     func(d *DeviceCert) { d.AuthKey = B64(other) },
		"issued":   func(d *DeviceCert) { d.Issued++ },
	} {
		d := c
		change(&d)
		if d.Check(pub, "example.com") == nil {
			t.Errorf("changed %s still verifies", name)
		}
	}
}

// A departure verifies only under its organization's key, for an address in
// its domain, unchanged, and never as a device certificate or the other way.
func TestDepartureCheck(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	other, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	d := Departure{Address: "aylin@example.com", Name: "Aylin Məmmədova", Left: 1700000000}
	SignDeparture(&d, priv)
	if err := d.Check(pub, "example.com"); err != nil {
		t.Fatalf("genuine departure: %v", err)
	}
	if d.Check(other, "example.com") == nil {
		t.Error("departure accepted under another organization's key")
	}
	if d.Check(pub, "other.com") == nil {
		t.Error("departure accepted for another domain")
	}
	stolen := d
	SignDeparture(&stolen, otherPriv)
	if stolen.Check(other, "other.com") == nil {
		t.Error("departure for an address outside the signer's domain accepted")
	}
	for name, change := range map[string]func(*Departure){
		"address":  func(d *Departure) { d.Address = "nigar@example.com" },
		"name":     func(d *Departure) { d.Name = "Nigar" },
		"left":     func(d *Departure) { d.Left++ },
		"no time":  func(d *Departure) { d.Left = 0; SignDeparture(d, priv) },
		"bad name": func(d *Departure) { d.Name = "Aylin\nM"; SignDeparture(d, priv) },
		"bad addr": func(d *Departure) { d.Address = "Aylin@example.com"; SignDeparture(d, priv) },
		"no sig":   func(d *Departure) { d.Sig = "" },
		"bad sig":  func(d *Departure) { d.Sig = "!" },
	} {
		c := d
		change(&c)
		if c.Check(pub, "example.com") == nil {
			t.Errorf("departure with %s still verifies", name)
		}
	}
	// The same fields signed as a device certificate's are not a departure.
	cross := d
	cross.Sig = Sign(priv, ContextDevice, cross.fields()...)
	if cross.Check(pub, "example.com") == nil {
		t.Error("a signature under another context verifies as a departure")
	}
}

func TestSignedBytesAreUnambiguous(t *testing.T) {
	a := SignedBytes("ctx", "ab", "c")
	b := SignedBytes("ctx", "a", "bc")
	if string(a) == string(b) {
		t.Fatal("different fields gave the same bytes")
	}
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	sig := Sign(priv, ContextOrg, "x")
	if Verify(priv.Public().(ed25519.PublicKey), sig, ContextDevice, "x") {
		t.Fatal("a signature verified under another context")
	}
}

func TestFingerprintIsTheSameOnBothSides(t *testing.T) {
	a, _, _ := ed25519.GenerateKey(rand.Reader)
	b, _, _ := ed25519.GenerateKey(rand.Reader)
	if Fingerprint(a, b) != Fingerprint(b, a) || len(strings.Fields(Fingerprint(a, b))) != 12 {
		t.Fatalf("fingerprint %q / %q", Fingerprint(a, b), Fingerprint(b, a))
	}
}

// Device numbers run from 1 to MaxDeviceID, the range the apps' Signal
// library takes: a certificate or an envelope past it is refused.
func TestDeviceNumbersStopAtTheLast(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	auth, _, _ := ed25519.GenerateKey(rand.Reader)
	ik := make([]byte, 33)
	_, _ = rand.Read(ik)
	ik[0] = 5
	for device, ok := range map[uint32]bool{MaxDeviceID: true, MaxDeviceID + 1: false} {
		c := DeviceCert{Address: "aylin@example.com", Name: "Aylin", Device: device, IdentityKey: B64(ik), AuthKey: B64(auth), Issued: 1700000000}
		SignDevice(&c, priv)
		if err := c.Check(pub, "example.com"); (err == nil) != ok {
			t.Errorf("a signed certificate for device %d: %v", device, err)
		}
		e := Envelope{To: "aylin@example.com", ToDevice: device, Type: TypeWhisper, Body: B64([]byte("sealed"))}
		if err := e.CheckShape(); (err == nil) != ok {
			t.Errorf("an envelope for device %d: %v", device, err)
		}
	}
}
