package certs

import (
	"crypto/tls"
	"net"
	"strings"
	"testing"
)

// A connection over TLS 1.2 gets only a cipher that encrypts and
// authenticates in one step, with a new key for each connection. One that
// offers nothing else than an older kind gets none, and TLS 1.3 works as
// before.
func TestOnlyModernCiphersAreTaken(t *testing.T) {
	k := newKit(t)
	cert, key := k.issue(80 * day)
	k.write(k.cert, cert)
	k.write(k.key, key)
	config := k.open().TLSConfig()
	shake := func(client *tls.Config) (tls.ConnectionState, error) {
		t.Helper()
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		server := tls.Server(a, config)
		go func() { _ = server.Handshake() }()
		client.InsecureSkipVerify = true // #nosec G402 -- the kit's certificate signs itself
		c := tls.Client(b, client)
		err := c.Handshake()
		return c.ConnectionState(), err
	}
	for _, id := range []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA, tls.TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA, tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA256} {
		if s, err := shake(&tls.Config{MaxVersion: tls.VersionTLS12, CipherSuites: []uint16{id}}); err == nil {
			t.Errorf("%s was taken", tls.CipherSuiteName(s.CipherSuite))
		}
	}
	for _, id := range []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384, tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256} {
		s, err := shake(&tls.Config{MaxVersion: tls.VersionTLS12, CipherSuites: []uint16{id, tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA}})
		if err != nil || s.CipherSuite != id {
			t.Errorf("%s: %s, %v", tls.CipherSuiteName(id), tls.CipherSuiteName(s.CipherSuite), err)
		}
	}
	if s, err := shake(&tls.Config{}); err != nil || s.Version != tls.VersionTLS13 {
		t.Errorf("TLS 1.3: %x, %v", s.Version, err)
	}

	// With an RSA certificate too, which this kit does not make.
	secure := map[uint16]bool{}
	for _, s := range tls.CipherSuites() {
		secure[s.ID] = true
	}
	for _, id := range Suites() {
		name := tls.CipherSuiteName(id)
		if !secure[id] || !strings.HasPrefix(name, "TLS_ECDHE_") || !(strings.Contains(name, "_GCM_") || strings.Contains(name, "_CHACHA20_POLY1305_")) {
			t.Errorf("%s is not one of the modern ones", name)
		}
	}
}
