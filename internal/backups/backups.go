// Package backups makes the running server's daily copies of its database,
// in the backups folder of its data directory, and keeps the newest seven,
// for seven days at most.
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
	// Keep is how many copies are kept, and for how many days at most.
	Keep = 7
	// Every is how often a copy is made.
	Every = 24 * time.Hour
	// Folder is the folder in the data directory that holds the copies.
	Folder = store.CopiesFolder
	// minFree is the room a copy must leave on the disk, besides as much
	// again as the database, so the database itself can always grow.
	minFree = 512 << 20

	// aheadFor is how long a file must stay named after now, while the server
	// runs, before it goes.
	aheadFor = 24 * time.Hour

	firstLook = time.Minute // after a start
	look      = time.Hour   // after that, and after a failure
	partial   = store.PartialPrefix
	stamp     = "20060102T150405Z"
)

var (
	copyName = regexp.MustCompile(`^mohur-([0-9]{8}T[0-9]{6}Z)\.db$`)
	// replacedName is a database a restore replaced, kept as a sealed copy or
	// as it was (see store.Restore). It is none of the daily copies. Restores
	// in one second add -2 to -99.
	replacedName = regexp.MustCompile(`^replaced-([0-9]{8}T[0-9]{6}Z)(?:-[1-9][0-9]?)?\.db$`)
)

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

// State is what the Server page shows. Count and Newest are of the copies
// named before now; Ahead counts those named after now: made while the clock
// ran ahead, or it is behind now. Those go once they stayed so (aheadFor).
type State struct {
	Folder  string   `json:"folder"`
	KeyFile string   `json:"keyFile"`
	Keep    int      `json:"keep"`
	Count   int      `json:"count"`
	Ahead   int      `json:"ahead"`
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
	ran    func() time.Duration

	making sync.Mutex // one copy at a time
	// ahead is, for each file named after now, how long this server had run
	// when it was first seen so. making guards it.
	ahead map[string]time.Duration
	// failed is apart from making, so the page never waits for a copy.
	failed atomic.Pointer[Failure]
}

func (s *Service) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

var started = time.Now()

// running is how long this server has run, by a clock no one sets.
func (s *Service) running() time.Duration {
	if s.ran != nil {
		return s.ran()
	}
	return time.Since(started)
}

// Dir is the folder that holds the copies.
func (s *Service) Dir() string { return filepath.Join(s.Data, Folder) }

// Run makes a copy whenever one is due, and removes what is past keeping
// every time it looks, until ctx ends.
func (s *Service) Run(ctx context.Context) {
	wait := firstLook
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		s.tick()
		wait = look
	}
}

// tick is what Run does each time it looks.
func (s *Service) tick() {
	if s.Due() {
		_, _ = s.Make()
	} else {
		s.Prune()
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
func (s *Service) List() ([]Copy, error) { return s.scan(copyName) }

// scan returns the files in the folder whose names name matches, newest
// first by name.
func (s *Service) scan(name *regexp.Regexp) ([]Copy, error) {
	entries, err := os.ReadDir(s.Dir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Copy
	for _, e := range entries {
		m := name.FindStringSubmatch(e.Name())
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
	if copies, err := s.List(); err == nil {
		now := s.clock()
		for i, c := range copies {
			switch {
			case c.At.After(now):
				st.Ahead++
			case st.Newest == nil:
				st.Newest = &copies[i]
				fallthrough
			default:
				st.Count++
			}
		}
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

// Make makes a copy now, then removes what is past keeping, whether the copy
// was made or not.
func (s *Service) Make() (Copy, error) {
	s.making.Lock()
	defer s.making.Unlock()
	c, err := s.make()
	removed := s.prune()
	if err != nil {
		reason := err.Error()
		var f *failure
		if errors.As(err, &f) {
			reason = f.reason
		}
		s.failed.Store(&Failure{At: s.clock().UTC(), Reason: reason})
		s.Log.Warn("no backup copy made", "reason", reason, "detail", err.Error(), "removed", removed)
		return Copy{}, err
	}
	s.failed.Store(nil)
	s.Log.Info("backup copy made", "copy", filepath.Join(s.Dir(), c.Name), "size", c.Size, "removed", removed)
	return c, nil
}

// Prune removes what is past keeping, as Make does after each copy.
func (s *Service) Prune() {
	s.making.Lock()
	defer s.making.Unlock()
	if removed := s.prune(); removed > 0 {
		s.Log.Info("old backup copies removed", "removed", removed)
	}
}

// prune removes what the folder must no longer hold, by the names' times,
// and returns how many files went. What is deleted from the server stays in
// copies for Keep days at most, whether new copies can be made or not:
//   - a copy, or a database a restore replaced, named Keep days ago or more;
//   - copies past the newest Keep, of those named before now;
//   - every copy or replaced database named after now, which would outlast
//     Keep days, once a copy is named before now and it stayed so while the
//     server ran for aheadFor.
//
// A server whose clock is behind when it starts sees every copy it has named
// after now, and makes one named before them all. So they do not go at once
// (F8): the clock is set right long before aheadFor has passed.
func (s *Service) prune() int {
	root, err := s.folder(false)
	if err != nil {
		return 0
	}
	defer root.Close()
	copies, err := s.List()
	if err != nil {
		return 0
	}
	replaced, err := s.scan(replacedName)
	if err != nil {
		return 0
	}
	now, ran := s.clock(), s.running()
	right := slices.ContainsFunc(copies, func(c Copy) bool { return !c.At.After(now) })
	ahead := map[string]time.Duration{}
	for _, c := range slices.Concat(copies, replaced) {
		if c.At.After(now) {
			since, seen := s.ahead[c.Name]
			if !seen {
				since = ran
			}
			ahead[c.Name] = since
		}
	}
	s.ahead = ahead
	gone := func(c Copy) bool {
		if since, is := ahead[c.Name]; is {
			return right && ran-since >= aheadFor
		}
		return !now.Before(c.At.Add(Keep * Every))
	}
	removed, kept := 0, 0
	for _, c := range copies {
		if gone(c) || kept == Keep {
			if root.Remove(c.Name) == nil {
				removed++
			}
			continue
		}
		if !c.At.After(now) {
			kept++
		}
	}
	for _, c := range replaced {
		if gone(c) && root.Remove(c.Name) == nil {
			removed++
		}
	}
	return removed
}

// folder opens the folder of copies, made first if create says so. A link in
// its place is refused.
func (s *Service) folder(create bool) (*os.Root, error) {
	dir := s.Dir()
	data, err := os.OpenRoot(s.Data)
	if err != nil {
		return nil, &failure{"The data directory cannot be opened", err}
	}
	defer data.Close()
	switch info, err := data.Lstat(Folder); {
	case errors.Is(err, fs.ErrNotExist) && create:
		if err := data.Mkdir(Folder, 0o700); err != nil {
			return nil, &failure{"The folder " + dir + " cannot be made", err}
		}
	case err != nil:
		return nil, &failure{"The folder " + dir + " cannot be read", err}
	case !info.IsDir():
		return nil, &failure{dir + " is not a folder", nil}
	}
	root, err := data.OpenRoot(Folder)
	if err != nil {
		return nil, &failure{"The folder " + dir + " cannot be opened", err}
	}
	return root, nil
}

func (s *Service) make() (Copy, error) {
	dir := s.Dir()
	root, err := s.folder(true)
	if err != nil {
		return Copy{}, err
	}
	defer root.Close()
	sweep(root)

	size := s.Store.Size()
	free := s.free
	if free == nil {
		free = store.FreeSpace
	}
	if room, known := free(dir); known && room < uint64(2*size)+minFree { // #nosec G115 -- a database's size is never negative
		return Copy{}, &failure{fmt.Sprintf("There is not enough room on the disk: %s is free, a copy needs %s, and %s must stay free after it", mib(room), mib(uint64(size)), mib(uint64(size)+minFree)), nil} // #nosec G115 -- as above
	}

	now := s.clock().UTC()
	name := store.CopyName(now)
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return Copy{}, &failure{"No random name could be made", err}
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
		return Copy{}, &failure{"The copy cannot be written", err}
	}
	// Read back after the sync, this most likely comes from memory: it
	// proves what the file holds, not the disk under it.
	if _, err := s.Store.CheckCopy(filepath.Join(dir, tmp)); err != nil {
		return Copy{}, &failure{"The copy did not check out and was removed", err}
	}
	if err := root.Link(tmp, name); err != nil {
		return Copy{}, &failure{"The copy cannot take its name " + name, err}
	}
	syncDir(root)
	return Copy{Name: name, At: now.Truncate(time.Second), Size: n}, nil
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
