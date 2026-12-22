package certs

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io/fs"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// What a certificate asks of the admin follows the days left, or the share of
// its life for a short one, and what stands in the way of a newer one.
func TestWhatACertificateAsksOfTheAdmin(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	const hour = time.Hour
	for _, c := range []struct {
		why        string
		life, left time.Duration
		want       string
	}{
		{"a year, a month left", 365 * day, 30 * day, Fine},
		{"a year, two weeks left", 365 * day, 14 * day, Fine},
		{"a year, less than two weeks left", 365 * day, 14*day - hour, Warn},
		{"a year, a week left", 365 * day, 7 * day, Warn},
		{"a year, less than a week left", 365 * day, 7*day - hour, Bad},
		{"90 days, two weeks left", 90 * day, 14 * day, Fine},
		{"90 days, 13 left", 90 * day, 13 * day, Warn},
		{"90 days, 6 left", 90 * day, 6 * day, Bad},
		{"40 days, 10 left", 40 * day, 10 * day, Fine},
		{"40 days, 9 left", 40 * day, 9 * day, Warn},
		{"40 days, 4 left", 40 * day, 4 * day, Bad},
		{"six days, new", 6 * day, 6 * day, Fine},
		{"six days, two left", 6 * day, 2 * day, Fine},
		{"six days, 35 hours left", 6 * day, 35 * hour, Warn},
		{"six days, 17 hours left", 6 * day, 17 * hour, Bad},
		{"a day, new", day, day, Fine},
		{"a day, five hours left", day, 5 * hour, Warn},
		{"a day, two hours left", day, 2 * hour, Bad},
		{"ends now", 90 * day, 0, Bad},
		{"ended", 90 * day, -day, Bad},
	} {
		s := State{From: now.Add(c.left - c.life), Until: now.Add(c.left)}
		if got := s.Attention(now); got != c.want {
			t.Errorf("own, %s: %q, want %q", c.why, got, c.want)
		}
		s.Auto, s.Renew = true, now.Add(hour)
		if got := s.Attention(now); got != c.want {
			t.Errorf("automatic, %s: %q, want %q", c.why, got, c.want)
		}
	}

	good := State{From: now.Add(-61 * day), Until: now.Add(29 * day)}
	for _, c := range []struct {
		why    string
		change func(*State)
		want   string
	}{
		{"nothing", func(*State) {}, Fine},
		{"none yet", func(s *State) { *s = State{Auto: true, Problem: "Port 443 is closed."} }, Bad},
		{"a renewal that is due", func(s *State) { s.Auto, s.Renew = true, now }, Fine},
		{"a renewal that failed today", func(s *State) { s.Auto, s.Renew, s.Problem = true, now.Add(-day), "Port 443 is closed." }, Fine},
		{"a renewal more than a day late", func(s *State) { s.Auto, s.Renew = true, now.Add(-day-time.Second) }, Warn},
		{"changed files that are not used", func(s *State) { s.Problem = "There is no file x." }, Warn},
		{"one that is not kept", func(s *State) { s.Auto, s.Renew, s.Unkept = true, now.Add(day), true }, Warn},
		{"late, and nearly over", func(s *State) { s.Auto, s.Renew, s.Until = true, now.Add(-20*day), now.Add(3*day) }, Bad},
	} {
		s := good
		if c.change(&s); s.Attention(now) != c.want {
			t.Errorf("%s: %q, want %q", c.why, s.Attention(now), c.want)
		}
	}
}

type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) { b.mu.Lock(); defer b.mu.Unlock(); return b.b.Write(p) }

func (b *buffer) count(what string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Count(b.b.String(), what)
}

// kit is a certificate in files, and the clock it is looked at with.
type kit struct {
	t         *testing.T
	cert, key string
	now       time.Time
	serial    int64
	written   time.Time
	logs      buffer
}

func newKit(t *testing.T) *kit {
	dir := t.TempDir()
	return &kit{t: t, cert: filepath.Join(dir, "fullchain.pem"), key: filepath.Join(dir, "privkey.pem"), now: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC), written: time.Now()}
}

// issue returns a certificate valid for left more, and its key, as PEM.
func (k *kit) issue(left time.Duration) (cert, key []byte) {
	k.t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		k.t.Fatal(err)
	}
	k.serial++
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(k.serial), Subject: pkix.Name{CommonName: "mohur.example.test"}, DNSNames: []string{"mohur.example.test"},
		NotBefore: k.now.Add(left - 90*day), NotAfter: k.now.Add(left)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		k.t.Fatal(err)
	}
	kd, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		k.t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd})
}

// write changes a file, at a time of its own.
func (k *kit) write(file string, v []byte) {
	k.t.Helper()
	k.written = k.written.Add(time.Second)
	if err := os.WriteFile(file, v, 0o600); err != nil {
		k.t.Fatal(err)
	}
	if err := os.Chtimes(file, k.written, k.written); err != nil {
		k.t.Fatal(err)
	}
}

func (k *kit) open() *Files {
	k.t.Helper()
	f, err := OpenFiles(k.cert, k.key, slog.New(slog.NewTextHandler(&k.logs, nil)))
	if err != nil {
		k.t.Fatal(err)
	}
	f.now = func() time.Time { return k.now }
	f.checked = k.now
	return f
}

// serves checks which certificate a connection gets.
func (k *kit) serves(f *Files, when string, serial int64) {
	k.t.Helper()
	c, err := f.TLSConfig().GetCertificate(&tls.ClientHelloInfo{ServerName: "mohur.example.test"})
	if err != nil || len(c.Certificate) != 1 || c.PrivateKey == nil {
		k.t.Fatalf("%s: %+v, %v", when, c, err)
	}
	// The bytes that are sent, not what was parsed of them.
	if sent, err := x509.ParseCertificate(c.Certificate[0]); err != nil || sent.SerialNumber.Int64() != serial {
		k.t.Fatalf("%s: %v, %v; want certificate %d", when, sent, err, serial)
	}
}

// A renewed certificate is used within a minute. One that cannot be used
// leaves the one before in service, and the pages and the log say why, the
// log once (C88).
func TestChangedFilesAreUsedOrTheReasonIsTold(t *testing.T) {
	k := newKit(t)
	c1, k1 := k.issue(80 * day)
	k.write(k.cert, c1)
	k.write(k.key, k1)
	f := k.open()
	k.serves(f, "at the start", 1)
	if s := f.State(); s.Auto || s.Problem != "" || !s.Until.Equal(k.now.Add(80*day)) || !s.From.Equal(k.now.Add(-10*day)) || s.File != k.cert || s.Attention(k.now) != Fine {
		t.Fatalf("at the start: %+v", s)
	}

	c2, k2 := k.issue(85 * day)
	k.write(k.cert, c2)
	k.now = k.now.Add(59 * time.Second)
	k.serves(f, "within the minute", 1)
	k.now = k.now.Add(time.Second)
	k.serves(f, "with the old key", 1)
	tried := k.now
	for range 3 {
		k.now = k.now.Add(time.Hour)
		if s := f.State(); !strings.Contains(s.Problem, "do not belong together") || !strings.Contains(s.Problem, k.key) || !s.Tried.Equal(tried) || !s.Until.Equal(tried.Add(-time.Minute).Add(80*day)) || s.Attention(k.now) != Warn {
			t.Fatalf("a key that does not fit: %+v", s)
		}
	}
	if n := k.logs.count("changed certificate not used"); n != 1 {
		t.Fatalf("the log says it %d times", n)
	}
	k.write(k.key, k2)
	k.now = k.now.Add(time.Minute)
	k.serves(f, "with its key", 2)
	if s := f.State(); s.Problem != "" || !s.Tried.IsZero() || s.Attention(k.now) != Fine {
		t.Fatalf("with its key: %+v", s)
	}

	for _, c := range []struct {
		why, want string
		do        func()
	}{
		{"text", "do not hold a certificate and its key as PEM", func() { k.write(k.cert, []byte("not a certificate")) }},
		{"no key", "There is no file " + k.key, func() { k.write(k.cert, c1); _ = os.Remove(k.key) }},
		{"no certificate", "There is no file " + k.cert, func() { _ = os.Remove(k.cert) }},
	} {
		c.do()
		k.now = k.now.Add(time.Minute)
		k.serves(f, c.why, 2)
		if s := f.State(); !strings.Contains(s.Problem, c.want) {
			t.Fatalf("%s: %+v", c.why, s)
		}
	}
	// The clock going back holds nothing up.
	k.write(k.cert, c1)
	k.write(k.key, k1)
	k.now = k.now.Add(-30 * day)
	k.serves(f, "after the clock went back", 1)
	if n := k.logs.count("own certificate read"); n != 3 {
		t.Fatalf("the log names %d certificates, want 3", n)
	}
}

func TestFilesThatHoldNoCertificateDoNotStartTheServer(t *testing.T) {
	k := newKit(t)
	c1, k1 := k.issue(80 * day)
	_, k2 := k.issue(80 * day)
	log := slog.New(slog.DiscardHandler)
	for why, do := range map[string]func(){
		"nothing":     func() {},
		"no key":      func() { k.write(k.cert, c1) },
		"another key": func() { k.write(k.cert, c1); k.write(k.key, k2) },
		"swapped":     func() { k.write(k.cert, k1); k.write(k.key, c1) },
	} {
		_, _ = os.Remove(k.cert), os.Remove(k.key)
		if do(); true {
			if _, err := OpenFiles(k.cert, k.key, log); err == nil {
				t.Errorf("%s: taken", why)
			}
		}
	}
}

func TestWhyFilesAreNotUsedIsSaidPlainly(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{&fs.PathError{Op: "open", Path: "/etc/mohur/tls/key.pem", Err: fs.ErrPermission}, "Mohur may not read /etc/mohur/tls/key.pem."},
		{&fs.PathError{Op: "stat", Path: "/c.pem", Err: fs.ErrNotExist}, "There is no file /c.pem."},
		{&fs.PathError{Op: "read", Path: "/c.pem", Err: errors.New("input/output error")}, "/c.pem could not be read."},
		{errors.New("tls: private key does not match public key"), "The certificate in /c.pem and the key in /k.pem do not belong together."},
		{errors.New("tls: failed to find any PEM data in certificate input"), "/c.pem and /k.pem do not hold a certificate and its key as PEM."},
	} {
		if got := explain("/c.pem", "/k.pem", c.err); got != c.want {
			t.Errorf("%v: %q", c.err, got)
		}
	}
}

// The log says once a day that the certificate ends soon, and that it has
// ended, whether or not anyone connects.
func TestTheLogSaysDailyThatACertificateEnds(t *testing.T) {
	k := newKit(t)
	c1, k1 := k.issue(16 * day)
	k.write(k.cert, c1)
	k.write(k.key, k1)
	synctest.Test(t, func(t *testing.T) {
		f := k.open()
		start := time.Now()
		f.now = func() time.Time { return k.now.Add(time.Since(start)) }
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); f.Run(ctx) }()
		time.Sleep(2*day - time.Minute)
		if n := k.logs.count("ends soon"); n != 0 {
			t.Errorf("said %d times with two weeks left", n)
		}
		time.Sleep(14 * day)
		if n := k.logs.count("the certificate ends soon"); n < 14 || n > 15 {
			t.Errorf("said %d times in the last 14 days", n)
		}
		if n := k.logs.count("has ended"); n != 0 {
			t.Errorf("said to have ended %d times before its end", n)
		}
		time.Sleep(3 * day)
		if n := k.logs.count("the certificate has ended"); n < 3 || n > 4 {
			t.Errorf("said to have ended %d times in three days", n)
		}
		stop()
		<-done
	})
}
