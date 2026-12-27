package certs

import "crypto/tls"

// Suites are the TLS 1.2 ciphers Mohur's server takes: those that encrypt
// and authenticate in one step (AEAD), with a new key for each connection.
// Go would also take older ones that authenticate apart from encrypting
// (CBC), for clients nobody here has. TLS 1.3 has only ciphers of the first
// kind, and Go does not let them be chosen.
func Suites() []uint16 {
	return []uint16{
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
		tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
	}
}
