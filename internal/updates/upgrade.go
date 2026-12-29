package updates

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

func sha256Sum(b []byte) [32]byte { return sha256.Sum256(b) }

// unitName is a systemd unit that runs mohurd: mohurd.service, or another
// instance on the same machine such as mohurd-gamma.service.
var unitName = regexp.MustCompile(`^mohurd(-[a-z0-9-]{1,40})?\.service$`)

// ValidUnit reports whether a unit name is one Upgrade may restart.
func ValidUnit(u string) bool { return unitName.MatchString(u) }

// Upgrader replaces this server's binary with the latest signed release.
type Upgrader struct {
	Checker *Checker
	Running string // this binary's version
	Exe     string // the binary to replace
	Arch    string // its processor, as Go names it

	// Units lists the running mohurd units; Restart restarts one and Active
	// reports whether it is running. The command uses systemctl.
	Units   func() ([]string, error)
	Restart func(unit string) error
	Active  func(unit string) bool
	// Settle is how long to wait after a restart before asking; zero is two
	// seconds.
	Settle time.Duration

	Out io.Writer
}

// ErrUpToDate means there is nothing newer to install.
var ErrUpToDate = errors.New("up to date")

func (u *Upgrader) say(format string, args ...any) {
	if u.Out != nil {
		fmt.Fprintf(u.Out, format+"\n", args...)
	}
}

// Run upgrades straight to the latest release: verify the list, verify the
// file, replace the binary in one rename and restart. Nothing older is kept
// or put back: Mohur never goes back to an older release (see
// store.OpenRelease), so a service that does not stay up is named with where
// to see why.
func (u *Upgrader) Run(ctx context.Context) error {
	u.say("Asking GitHub for the latest signed release list…")
	r, err := u.Checker.Latest(ctx)
	if err != nil {
		return err
	}
	// A signature says who made a release, not that it is the newest, so this
	// says what GitHub named and no more (S26).
	if Newer(r.Version, u.Running) {
		return fmt.Errorf("GitHub names %s as its latest release, which is older than %s, the one that runs here. Nothing was installed. Releases are never taken back, so GitHub may be serving an old list: try again later", r.Version, u.Running)
	}
	if r.Version == u.Running {
		u.say("GitHub names %s as its latest release, and it runs here. Nothing to do.", r.Version)
		return ErrUpToDate
	}
	if !IsRelease(u.Running) {
		u.say("This server runs a development build (%s); installing release %s.", u.Running, r.Version)
	}
	name := BinaryName(r.Version, u.Arch)
	if _, ok := r.Hash(name); !ok {
		return fmt.Errorf("release %s has no build for %s", r.Version, u.Arch)
	}
	u.say("Downloading %s and checking it against the signed list…", name)
	data, err := u.Checker.File(ctx, r, name)
	if err != nil {
		return err
	}
	units, err := u.Units()
	if err != nil {
		return fmt.Errorf("listing mohurd services: %w", err)
	}
	for _, unit := range units {
		if !ValidUnit(unit) {
			return fmt.Errorf("refusing to restart %q", unit)
		}
	}
	if err := install(u.Exe, data); err != nil {
		return err
	}
	// Upgrades before this one kept the binary they replaced.
	_ = os.Remove(u.Exe + ".previous")
	if len(units) == 0 {
		u.say("Installed %s. No mohurd service is running; start it with: systemctl start mohurd", r.Version)
		return nil
	}
	if failed := u.restart(units); len(failed) > 0 {
		it := "it"
		if len(failed) > 1 {
			it = "them"
		}
		return fmt.Errorf("%s is installed, and %s did not start with it. Mohur does not go back to an older release: see why with journalctl -u %s -n 50, put that right, and start %s with systemctl start %s",
			r.Version, strings.Join(failed, " and "), strings.Join(failed, " -u "), it, strings.Join(failed, " "))
	}
	u.say("Upgraded to %s.", r.Version)
	return nil
}

// restart restarts every unit, whatever becomes of the ones before it, as each
// is an organization of its own and must not go on with the older release
// (F25). It returns the ones that are not running with the new one.
func (u *Upgrader) restart(units []string) []string {
	settle := u.Settle
	if settle <= 0 {
		settle = 2 * time.Second
	}
	refused := map[string]bool{}
	for _, unit := range units {
		u.say("Restarting %s…", unit)
		refused[unit] = u.Restart(unit) != nil
	}
	time.Sleep(settle)
	var failed []string
	for _, unit := range units {
		if refused[unit] || !u.Active(unit) {
			failed = append(failed, unit)
		} else if len(units) > 1 {
			u.say("%s runs the new release.", unit)
		}
	}
	return failed
}

// install writes data beside exe and renames it over exe, so exe is always a
// whole binary.
func install(exe string, data []byte) error {
	info, err := os.Stat(exe)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not the mohurd binary", exe)
	}
	tmp := exe + ".new"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755) // #nosec G302 G304 -- a program file beside the one it replaces
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o755); err != nil { // #nosec G302 -- a program must be executable
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, exe); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
