package sshsig

import (
	"bytes"
	"testing"
)

// The key signed one list for one purpose, and no change to the signature,
// the list or the purpose makes another one of it.
func FuzzSignature(f *testing.F) {
	key, err := ParseKey(vectorKey)
	if err != nil {
		f.Fatal(err)
	}
	f.Add([]byte(vectorMessage), []byte(vectorSig), "file")
	f.Add([]byte(vectorMessage), bytes.ReplaceAll([]byte(vectorSig), []byte("\n"), []byte("\r\n")), "file")
	f.Add([]byte(vectorMessage+"x"), []byte(vectorSig), "file")
	f.Add([]byte(vectorMessage), []byte(vectorSig), "git")
	f.Add([]byte(vectorMessage), []byte(begin+"\n"+end+"\n"), "file")
	f.Fuzz(func(t *testing.T, message, armored []byte, namespace string) {
		if Verify(key, namespace, message, armored) == nil && (string(message) != vectorMessage || namespace != "file") {
			t.Fatalf("%q verifies for %q", message, namespace)
		}
	})
}

// A key is read whole or not at all, and has one spelling.
func FuzzKey(f *testing.F) {
	for _, s := range []string{vectorKey, vectorKey + " ", vectorKey[:40], "", "AAAA"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if k, err := ParseKey(s); err == nil && (len(k.pub) != 32 || !bytes.HasSuffix(k.blob, k.pub) || len(k.blob) != 51) {
			t.Fatalf("%q read as %x, %x", s, k.blob, k.pub)
		}
	})
}
