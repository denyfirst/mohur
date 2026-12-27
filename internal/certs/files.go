package certs

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
)

// Files serves a certificate and its key from files, and reads them again
// when the certificate's file changes, so one renewed by Rootwell, certbot
// or anything else is used without a restart. Changed files that cannot be
// used leave the one before in service, and the reason is told.
type Files struct {
	cert, key string
	log       *slog.Logger
	now       func() time.Time

	mu      sync.Mutex
	served  *tls.Certificate
	modTime time.Time // of the served certificate's file
	checked time.Time
	problem string
	tried   time.Time // when problem was found first
	told    string    // the day the log said that it ends soon
}

// lookEvery is how often the files are looked at, at most.
const lookEvery = time.Minute

// OpenFiles reads the certificate chain and its key, both PEM.
func OpenFiles(cert, key string, log *slog.Logger) (*Files, error) {
	f := &Files{cert: cert, key: key, log: log, now: time.Now}
	if _, err := f.get(); err != nil {
		return nil, err
	}
	return f, nil
}

// TLSConfig serves the certificate.
func (f *Files) TLSConfig() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, CipherSuites: Suites(), GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return f.get() }}
}

// get returns the certificate to serve, after a look at the files when the
// last one is a minute old.
func (f *Files) get() (*tls.Certificate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	if d := now.Sub(f.checked); f.served != nil && d >= 0 && d < lookEvery {
		return f.served, nil
	}
	f.checked = now
	c, mod, err := f.read()
	switch {
	case err != nil && f.served == nil:
		return nil, err
	case err != nil:
		if p := explain(f.cert, f.key, err); p != f.problem {
			f.problem, f.tried = p, now
			f.log.Warn("changed certificate not used", "problem", p, "until", date(f.served.Leaf.NotAfter), "detail", err.Error())
		}
		return f.served, nil
	case c != nil:
		f.served, f.modTime = c, mod
		f.log.Info("own certificate read", "file", f.cert, "until", date(c.Leaf.NotAfter))
	}
	f.problem, f.tried = "", time.Time{}
	return f.served, nil
}

// read reads the files, or returns nil when the certificate's file is the
// one that is served.
func (f *Files) read() (*tls.Certificate, time.Time, error) {
	info, err := os.Stat(f.cert)
	if err != nil {
		return nil, time.Time{}, err
	}
	if f.served != nil && info.ModTime().Equal(f.modTime) {
		return nil, time.Time{}, nil
	}
	c, err := tls.LoadX509KeyPair(f.cert, f.key)
	if err != nil {
		return nil, time.Time{}, err
	}
	if c.Leaf == nil {
		if c.Leaf, err = x509.ParseCertificate(c.Certificate[0]); err != nil {
			return nil, time.Time{}, err
		}
	}
	return &c, info.ModTime(), nil
}

// explain says in plain words why the files are not used.
func explain(cert, key string, err error) string {
	file := cert
	var pe *fs.PathError
	if errors.As(err, &pe) {
		file = pe.Path
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "There is no file " + file + "."
	case errors.Is(err, fs.ErrPermission):
		return "Mohur may not read " + file + "."
	case pe != nil:
		return file + " could not be read."
	case strings.Contains(err.Error(), "private key does not match public key"):
		return "The certificate in " + cert + " and the key in " + key + " do not belong together."
	}
	return cert + " and " + key + " do not hold a certificate and its key as PEM."
}

// State is how the certificate stands, after a look at the files.
func (f *Files) State() State {
	_, _ = f.get()
	f.mu.Lock()
	defer f.mu.Unlock()
	leaf := f.served.Leaf
	return State{From: leaf.NotBefore, Until: leaf.NotAfter, Problem: f.problem, Tried: f.tried, File: f.cert}
}

// Run looks at the files each hour until ctx ends, so what is wrong with
// them is in the log also when no one connects, and says once a day that the
// certificate ends soon.
func (f *Files) Run(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		f.look()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (f *Files) look() {
	s, now := f.State(), f.now()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !s.endsSoon(now) || f.told == date(now) {
		return
	}
	f.told = date(now)
	if !now.Before(s.Until) {
		f.log.Warn("the certificate has ended: no app or partner reaches this server", "file", f.cert, "until", date(s.Until))
		return
	}
	f.log.Warn("the certificate ends soon", "file", f.cert, "until", date(s.Until))
}

func date(t time.Time) string { return t.UTC().Format(time.DateOnly) }
