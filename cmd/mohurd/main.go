// Command mohurd runs one organization's Mohur server: its admin pages, the
// API the desktop app uses, and the federation API partner servers call.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/denyfirst/mohur/internal/autotls"
	"github.com/denyfirst/mohur/internal/backups"
	"github.com/denyfirst/mohur/internal/discover"
	"github.com/denyfirst/mohur/internal/server"
	"github.com/denyfirst/mohur/internal/store"
	"github.com/denyfirst/mohur/internal/updates"
)

// version is set by the release build (-X main.version=vX.Y.Z); anything else
// is a development build, which update checks never call behind.
var version = "dev"

// openStore opens the server's database as this release, which refuses data
// a newer release opened.
func openStore(dataDir, keyFile string) (*store.Store, error) {
	return store.OpenRelease(dataDir, keyFile, version)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "mohurd:", err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "reset-admin":
			return resetAdmin(os.Args[2:])
		case "upgrade":
			return upgrade(os.Args[2:])
		case "restore":
			return restore(os.Args[2:], os.Stdout)
		case "version":
			fmt.Println(version)
			return nil
		}
	}
	var (
		dataDir      = flag.String("data", "/var/lib/mohur", "directory for the database and encrypted files")
		keyFile      = flag.String("instance-key", "/etc/mohur/instance.key", "file holding the 32-byte instance key; created if missing")
		listen       = flag.String("listen", ":443", "HTTPS listen address")
		autoCert     = flag.String("auto-cert", "", "get and renew the TLS certificate for this name from Let's Encrypt; the name must point at this server, with port 443 open")
		certFile     = flag.String("cert", "", "TLS certificate chain (PEM), instead of -auto-cert; re-read when it changes")
		certKeyFile  = flag.String("cert-key", "", "the private key of -cert (PEM)")
		resolver     = flag.String("resolver", "", "DNS server host:port for partner lookups; empty uses the system resolver")
		extraCA      = flag.String("extra-ca", "", "PEM file of extra certificate authorities to trust for partner servers")
		allowPrivate = flag.Bool("allow-private-partners", false, "allow partner servers on private or loopback addresses")
	)
	flag.Usage = func() {
		out := flag.CommandLine.Output()
		fmt.Fprint(out, "Usage: mohurd [options]\n       mohurd reset-admin [-instance-key file]\n       mohurd upgrade\n       mohurd restore [-data dir] [-instance-key file] COPY\n       mohurd version\n\nreset-admin prints a one-time code that lets the admin set a new password\nand authenticator, while the server keeps running.\n\nupgrade installs the latest signed release, as root, after checking its\nsignature and hash, and restarts mohurd. Mohur never goes back to an older\nrelease: one older than the newest that opened the data refuses it.\n\nThe running server copies its database to the backups folder in -data\nevery day and keeps the newest 7, for 7 days at most. restore puts one\nback, as root, while mohurd is stopped; the database it replaces is kept\nwith the copies.\n\nOptions:\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	st, err := openStore(*dataDir, *keyFile)
	if err != nil {
		return err
	}
	defer st.Close()

	cfg := discover.Config{Resolver: *resolver, AllowPrivate: *allowPrivate}
	if *extraCA != "" {
		pem, err := os.ReadFile(*extraCA)
		if err != nil {
			return err
		}
		if cfg.ExtraRoots, err = discover.ParseRoots(pem); err != nil {
			return fmt.Errorf("%s: %w", *extraCA, err)
		}
	}
	disc, err := discover.New(cfg)
	if err != nil {
		return err
	}

	if !st.HasAdmin() {
		if err := announceSetup(os.Stderr, st); err != nil {
			return err
		}
	}

	tlsConfig, renew, err := serverTLS(*autoCert, *certFile, *certKeyFile, st, log)
	if err != nil {
		return err
	}
	srv := server.New(st, disc, log)
	// Update checks ask GitHub only when an admin presses Check now, or daily
	// once an admin turns that on.
	upd := &updates.Service{Checker: &updates.Checker{}, Settings: st, Running: version}
	srv.SetUpdates(upd)
	// A copy of the database every day, in the backups folder beside it.
	bak := &backups.Service{Store: st, Data: *dataDir, KeyFile: *keyFile, Log: log}
	srv.SetBackups(bak)
	hs := &http.Server{
		Addr:              *listen,
		Handler:           srv.Handler(),
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go srv.Run(ctx)
	go upd.Run(ctx)
	go bak.Run(ctx)
	if renew != nil {
		go renew(ctx)
	}
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = hs.Shutdown(shut)
	}()
	log.Info("mohurd listening", "addr", *listen, "version", version)
	if err := hs.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// serverTLS chooses where the certificate comes from: Let's Encrypt, asked by
// mohurd itself and kept renewed, or files the operator keeps renewed.
// Exactly one is given. renew, when not nil, runs while the server does.
func serverTLS(auto, certFile, keyFile string, st *store.Store, log *slog.Logger) (_ *tls.Config, renew func(context.Context), _ error) {
	switch {
	case auto != "" && (certFile != "" || keyFile != ""):
		return nil, nil, errors.New("give -auto-cert, or -cert and -cert-key, not both")
	case auto != "":
		m, err := autotls.New(autotls.Config{Name: auto, Store: st, Log: log})
		if err != nil {
			return nil, nil, fmt.Errorf("-auto-cert: %w", err)
		}
		return m.TLSConfig(), m.Run, nil
	case certFile == "" || keyFile == "":
		return nil, nil, errors.New("give -auto-cert NAME, or -cert and -cert-key")
	}
	certs := &certReloader{certFile: certFile, keyFile: keyFile}
	if _, err := certs.get(); err != nil {
		return nil, nil, fmt.Errorf("TLS certificate: %w", err)
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return certs.get() }}, nil, nil
}

// announceSetup makes a new setup code and says where it is. The code itself
// goes only to a file root can read: what mohurd writes here ends up in the
// journal, which more people may read and whose lines get pasted.
func announceSetup(w io.Writer, st *store.Store) error {
	if _, err := st.NewSetupCode(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "\nMohur is not set up yet. Open this server in a browser and enter the one-time setup code. It works once, for 24 hours, then a new one takes its place; only root can read it:\n\n    sudo cat %s\n\n", st.SetupCodePath())
	return err
}

// certReloader reads the certificate again when its file changes, so a
// renewed certificate (from Rootwell, certbot or anything else) is used
// without a restart.
type certReloader struct {
	certFile, keyFile string
	mu                sync.Mutex
	cert              *tls.Certificate
	modTime           time.Time
	checked           time.Time
}

func (c *certReloader) get() (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cert != nil && time.Since(c.checked) < time.Minute {
		return c.cert, nil
	}
	c.checked = time.Now()
	info, err := os.Stat(c.certFile)
	if err != nil {
		if c.cert != nil {
			return c.cert, nil
		}
		return nil, err
	}
	if c.cert != nil && info.ModTime().Equal(c.modTime) {
		return c.cert, nil
	}
	cert, err := tls.LoadX509KeyPair(c.certFile, c.keyFile)
	if err != nil {
		if c.cert != nil {
			return c.cert, nil
		}
		return nil, err
	}
	c.cert, c.modTime = &cert, info.ModTime()
	return c.cert, nil
}

// resetAdmin prints a one-time code that lets the admin set a new password
// and authenticator from the sign-in page. It reads only the instance key, so
// the server keeps running.
func resetAdmin(args []string) error {
	fs := flag.NewFlagSet("reset-admin", flag.ContinueOnError)
	keyFile := fs.String("instance-key", "/etc/mohur/instance.key", "the instance key file the server uses")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("reset-admin takes no arguments")
	}
	code, err := store.ResetCode(*keyFile, time.Now())
	switch {
	case errors.Is(err, os.ErrPermission):
		return fmt.Errorf("cannot read %s: run this with sudo", *keyFile)
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("no instance key at %s: give the one the server uses with -instance-key", *keyFile)
	case err != nil:
		return err
	}
	fmt.Printf("\nOpen this server's sign-in page, choose \"Forgot your password?\" and enter this code:\n\n    %s\n\nIt works once, within an hour. It lets the admin set a new password and authenticator.\n\n", store.GroupCode(code))
	return nil
}

// restore puts a copy of the database back while mohurd is stopped. The copy
// is checked first, with the instance key the server uses, and the database
// it replaces is kept with the copies.
func restore(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	dataDir := fs.String("data", "/var/lib/mohur", "the data directory the server uses")
	keyFile := fs.String("instance-key", "/etc/mohur/instance.key", "the instance key file the server uses")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("give the copy to put back, such as: sudo mohurd restore /var/lib/mohur/backups/mohur-20261203T101500Z.db")
	}
	if runtime.GOOS == "linux" && os.Geteuid() != 0 {
		return errors.New("restore replaces the server's database: run it with sudo")
	}
	r, err := store.RestoreRelease(fs.Arg(0), *dataDir, *keyFile, time.Now(), version)
	var ke *store.KeyError
	switch {
	case errors.As(err, &ke) && ke.Missing:
		return fmt.Errorf("the instance key %s is missing, so nothing was changed. Put the instance key kept with the copy there (owner root, group mohur, mode 0640), then run this again", *keyFile)
	case errors.Is(err, store.ErrRunning):
		return errors.New("mohurd is running, so nothing was changed. Stop it first: sudo systemctl stop mohurd")
	case errors.Is(err, store.ErrChanged):
		return fmt.Errorf("%s: %w, so nothing was changed. Only this server, with its instance key, makes a copy that checks out: put back another copy, and find out what changed this one", fs.Arg(0), err)
	case errors.Is(err, store.ErrOtherKey):
		return fmt.Errorf("the copy was made with another instance key, so nothing was changed. Put the instance key kept with the copy at %s (owner root, group mohur, mode 0640), then run this again", *keyFile)
	case errors.Is(err, store.ErrNotACopy):
		return fmt.Errorf("%s: %w, so nothing was changed", fs.Arg(0), err)
	case err != nil:
		return err
	}
	fmt.Fprint(out, restoreReport(r))
	return nil
}

// restoreReport says what a restore did and what the operator and the admin
// do next.
func restoreReport(r store.Restored) string {
	var b strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	list := func(names []string) string { return strings.Join(names, ", ") }
	line("")
	line("The copy of %s (%s), made %s, is back in place.", r.Org.Name, r.Org.Domain, r.Made.UTC().Format("2 January 2006 at 15:04 UTC"))
	switch {
	case r.BeforeCopy:
		line("The database it replaced is kept as a copy, %s, which restore takes like any other, until seven days from now.", r.Before)
	case r.Before != "":
		line("The database it replaced could not be read as this organization's, so it is kept as it was, as %s, until seven days from now.", r.Before)
	}
	line("")
	if r.Kept {
		line("The database it replaced was read, so what was taken away since the copy stays away:")
		if len(r.LeftSince) > 0 {
			line("  - People who left since stay gone: %s.", list(r.LeftSince))
		}
		if len(r.Withdrawn) > 0 {
			line("  - Invites withdrawn since stay withdrawn: %s.", list(r.Withdrawn))
		}
		if r.DevicesRemoved > 0 {
			line("  - %d devices removed since stay removed.", r.DevicesRemoved)
		}
		if len(r.Disconnected) > 0 {
			line("  - Partners disconnected since stay disconnected: %s.", list(r.Disconnected))
		}
		if len(r.ConnectedSince) > 0 {
			line("  - Partners connected or asked since the copy are not in it; each is told the connection ended. Connect again on the Partners page: %s.", list(r.ConnectedSince))
		}
		if len(r.Paused) > 0 {
			line("  - Partners whose new key was accepted since wait until the admin accepts it again, on the Partners page: %s.", list(r.Paused))
		}
		line("  - Device numbers go on from where they were, and spent codes stay spent.")
		line("What was added since is not in the copy: people who joined since and computers added since join again with a new invite or code; their app says it is not known and offers Join again. Partners connected since are told the connection ended: connect again.")
	} else {
		line("The database it replaced could not be read (%s), so nothing tells what changed since the copy. Whatever was taken away since is back:", r.Unread)
		line("  - The copy has %d people with %d devices. Anyone removed since, and any device removed since, is back: remove them again on the People page.", r.People, r.Devices)
		if len(r.Partners) > 0 {
			line("  - Partners in the copy: %s. Disconnect again any that was disconnected since.", list(r.Partners))
		}
		line("Device numbers move on by %d, so a device added since is never taken for a new one. People who joined since, and computers added since, join again with a new invite or code; their app says it is not known and offers Join again.", store.RestoreGap)
	}
	if len(r.Invited) > 0 {
		line("")
		line("Every invite in the copy is stopped, since one used since would work again. These people get a new invite, with New invite on the People page: %s.", list(r.Invited))
	}
	if r.AdminReset {
		line("")
		line("The admin's password and authenticator in the copy may be ones replaced or spent since, so they do not work now. Once Mohur runs, make a reset code and give it to the admin, who chooses Forgot your password? on the sign-in page:")
		line("")
		line("    sudo mohurd reset-admin")
	}
	line("")
	line("Start Mohur again:")
	line("")
	line("    sudo systemctl start mohurd")
	line("")
	line("Apps upload new one-time keys by themselves. Reset codes made before now do not work.")
	if r.PreKeys+r.Gone+r.Unknown > 0 {
		line("(%d one-time keys dropped, %d files in transit forgotten, %d unknown files removed.)", r.PreKeys, r.Gone, r.Unknown)
	}
	return b.String()
}

// upgrade installs the latest signed release over this binary and restarts
// every running mohurd service, putting the old binary back if they do not
// come up.
func upgrade(args []string) error {
	if len(args) != 0 {
		return errors.New("upgrade takes no arguments")
	}
	if runtime.GOOS != "linux" {
		return errors.New("upgrade runs on the Linux server")
	}
	if os.Geteuid() != 0 {
		return errors.New("upgrade replaces the server program: run it with sudo")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	u := &updates.Upgrader{
		Checker: &updates.Checker{}, Running: version, Exe: exe, Arch: runtime.GOARCH, Out: os.Stdout,
		Units:   runningUnits,
		Restart: func(unit string) error { return exec.CommandContext(ctx, "systemctl", "restart", unit).Run() }, // #nosec G204 -- unit names are checked by updates.ValidUnit
		Active: func(unit string) bool {
			return exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", unit).Run() == nil // #nosec G204 -- as above
		},
	}
	err = u.Run(ctx)
	if errors.Is(err, updates.ErrUpToDate) {
		return nil
	}
	return err
}

// runningUnits lists the active systemd services named mohurd or mohurd-*.
func runningUnits() ([]string, error) {
	out, err := exec.Command("systemctl", "list-units", "--type=service", "--state=active", "--plain", "--no-legend", "--no-pager", "mohurd*.service").Output()
	if err != nil {
		return nil, err
	}
	var units []string
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) > 0 && updates.ValidUnit(f[0]) {
			units = append(units, f[0])
		}
	}
	return units, nil
}
