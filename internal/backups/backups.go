// Package backups makes the running server's daily copies of its database,
// in the backups folder of its data directory, and keeps the newest seven.
//
// A copy holds every record of the database at one moment, read in one
// transaction while the server keeps working, and is sealed with a key from
// the instance key (see store.MakeCopy). It is written under a temporary
// name, checked as `mohurd restore` will check it, and only then given its
// name, by a link that never replaces a copy. A copy cut short leaves only a
// temporary file, which the next copy removes.
package backups

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/denyfirst/mohur/internal/store"
)

const (
	// Keep is how many copies are kept.
	Keep = 7
	// Every is how often a copy is made.
	Every = 24 * time.Hour
	// Folder is the folder in the data directory that holds the copies.
	Folder = "backups"
	// minFree is the room a copy must leave on the disk, besides as much
	// again as the database, so the database itself can always grow.
	minFree = 512 << 20

	firstLook = time.Minute // after a start
	look      = time.Hour   // after that, and after a failure
	partial   = ".mohur-partial-"
	stamp     = "20060102T150405Z"
)

var copyName = regexp.MustCompile(`^mohur-([0-9]{8}T[0-9]{6}Z)\.db$`)

// Copy is one copy in the folder.
type Copy struct {
	Name string    `json:"name"`
	At   time.Time `json:"at"`
	Size int64     `json:"size"`
}

// Failure is why the last attempt made no copy.
type Failure struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
}

// State is what the Server page shows.
type State struct {
	Folder  string   `json:"folder"`
	KeyFile string   `json:"keyFile"`
	Keep    int      `json:"keep"`
	Count   int      `json:"count"`
	Newest  *Copy    `json:"newest,omitempty"`
	Failed  *Failure `json:"failed,omitempty"`
}

// Service makes the copies of one server's database.
type Service struct {
	Store   *store.Store
	Data    string // the data directory, which holds the database
	KeyFile string // the instance key's file, which the page names
	Log     *slog.Logger

	// Tests only.
	now    func() time.Time
	free   func(dir string) (uint64, bool)
	copyTo func(dir *os.Root, name string, made time.Time) (int64, error)

	making sync.Mutex // one copy at a time
	// failed is apart from making, so the page never waits for a copy.
	failed atomic.Pointer[Failure]
}

func (s *Service) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// Dir is the folder that holds the copies.
func (s *Service) Dir() string { return filepath.Join(s.Data, Folder) }

// Run makes a copy whenever one is due, until ctx ends.
func (s *Service) Run(ctx context.Context) {
	wait := firstLook
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if s.Due() {
			_, _ = s.Make()
		}
		wait = look
	}
}

// Due reports whether a copy should be made now: there is an organization
// to keep, and no sealed copy of the last day. Copies named after now, made
// while the clock ran ahead, do not count: they would stop the copies until
// then. Nor does a copy made before copies were sealed, which restore
// refuses: after an upgrade, a sealed copy is made at once.
func (s *Service) Due() bool {
	if !s.Store.HasAdmin() {
		return false
	}
	copies, err := s.List()
	if err != nil {
		return true
	}
	now := s.clock()
	for _, c := range copies {
		if !c.At.After(now) {
			return !now.Before(c.At.Add(Every)) || !store.Sealed(filepath.Join(s.Dir(), c.Name))
		}
	}
	return true
}

// List returns the copies in the folder, newest first. Other files are left
// out.
func (s *Service) List() ([]Copy, error) {
	entries, err := os.ReadDir(s.Dir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Copy
	for _, e := range entries {
		m := copyName.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() {
			continue
		}
		at, err := time.Parse(stamp, m[1])
		if err != nil {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, Copy{Name: e.Name(), At: at, Size: info.Size()})
	}
	slices.SortFunc(out, func(a, b Copy) int { return b.At.Compare(a.At) })
	return out, nil
}

// State is what the Server page shows.
func (s *Service) State() State {
	st := State{Folder: s.Dir(), KeyFile: s.KeyFile, Keep: Keep}
	if copies, err := s.List(); err == nil && len(copies) > 0 {
		st.Count, st.Newest = len(copies), &copies[0]
	}
	st.Failed = s.failed.Load()
	return st
}

// failure is a reason for the Server page and the log, in plain words, with
// the error behind it.
type failure struct {
	reason string
	err    error
}

func (f *failure) Error() string {
	if f.err == nil {
		return f.reason
	}
	return f.reason + ": " + f.err.Error()
}

func (f *failure) Unwrap() error { return f.err }

// Make makes a copy now, then removes copies past the newest Keep.
func (s *Service) Make() (Copy, error) {
	s.making.Lock()
	defer s.making.Unlock()
	c, removed, err := s.make()
	if err != nil {
		reason := err.Error()
		var f *failure
		if errors.As(err, &f) {
			reason = f.reason
		}
		s.failed.Store(&Failure{At: s.clock().UTC(), Reason: reason})
		s.Log.Warn("no backup copy made", "reason", reason, "detail", err.Error())
		return Copy{}, err
	}
	s.failed.Store(nil)
	s.Log.Info("backup copy made", "copy", filepath.Join(s.Dir(), c.Name), "size", c.Size, "removed", removed)
	return c, nil
}

func (s *Service) make() (Copy, int, error) {
	dir := s.Dir()
	data, err := os.OpenRoot(s.Data)
	if err != nil {
		return Copy{}, 0, &failure{"The data directory cannot be opened", err}
	}
	defer data.Close()
	switch info, err := data.Lstat(Folder); {
	case errors.Is(err, fs.ErrNotExist):
		if err := data.Mkdir(Folder, 0o700); err != nil {
			return Copy{}, 0, &failure{"The folder " + dir + " cannot be made", err}
		}
	case err != nil:
		return Copy{}, 0, &failure{"The folder " + dir + " cannot be read", err}
	case !info.IsDir():
		return Copy{}, 0, &failure{dir + " is not a folder", nil}
	}
	root, err := data.OpenRoot(Folder)
	if err != nil {
		return Copy{}, 0, &failure{"The folder " + dir + " cannot be opened", err}
	}
	defer root.Close()
	sweep(root)

	size := s.Store.Size()
	free := s.free
	if free == nil {
		free = freeSpace
	}
	if room, known := free(dir); known && room < uint64(2*size)+minFree { // #nosec G115 -- a database's size is never negative
		return Copy{}, 0, &failure{fmt.Sprintf("There is not enough room on the disk: %s is free, a copy needs %s, and %s must stay free after it", mib(room), mib(uint64(size)), mib(uint64(size)+minFree)), nil} // #nosec G115 -- as above
	}

	now := s.clock().UTC()
	name := "mohur-" + now.Format(stamp) + ".db"
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return Copy{}, 0, &failure{"No random name could be made", err}
	}
	tmp := partial + hex.EncodeToString(random)
	defer func() { _ = root.Remove(tmp) }() // gone once linked; removed if anything failed
	makeCopy := s.copyTo
	if makeCopy == nil {
		makeCopy = s.Store.MakeCopy
	}
	// bbolt syncs every transaction it commits, the seal's last.
	n, err := makeCopy(root, tmp, now)
	if err != nil {
		return Copy{}, 0, &failure{"The copy cannot be written", err}
	}
	// Read back after the sync, this most likely comes from memory: it
	// proves what the file holds, not the disk under it.
	if _, err := s.Store.CheckCopy(filepath.Join(dir, tmp)); err != nil {
		return Copy{}, 0, &failure{"The copy did not check out and was removed", err}
	}
	if err := root.Link(tmp, name); err != nil {
		return Copy{}, 0, &failure{"The copy cannot take its name " + name, err}
	}
	syncDir(root)

	removed := 0
	copies, err := s.List()
	if err == nil && len(copies) > Keep {
		for _, c := range copies[Keep:] {
			if root.Remove(c.Name) == nil {
				removed++
			}
		}
	}
	return Copy{Name: name, At: now.Truncate(time.Second), Size: n}, removed, nil
}

// sweep removes copies cut short.
func sweep(root *os.Root) {
	d, err := root.Open(".")
	if err != nil {
		return
	}
	entries, err := d.ReadDir(-1)
	_ = d.Close()
	if err != nil {
		return
	}
	for _, e := range entries {
		if len(e.Name()) > len(partial) && e.Name()[:len(partial)] == partial && e.Type().IsRegular() {
			_ = root.Remove(e.Name())
		}
	}
}

func syncDir(root *os.Root) {
	if d, err := root.Open("."); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

func mib(n uint64) string { return fmt.Sprintf("%d MiB", (n+(1<<20)-1)>>20) }
