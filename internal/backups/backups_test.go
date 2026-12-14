package backups

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/store"
)

var start = time.Date(2026, 12, 3, 4, 0, 0, 0, time.UTC)

type lab struct {
	*Service
	at  time.Time
	log bytes.Buffer
}

// newLab is a server's data directory and its backups, with a clock the
// test moves. set says whether setup has finished.
func newLab(t *testing.T, set bool) *lab {
	t.Helper()
	dir := t.TempDir()
	keyFile := filepath.Join(t.TempDir(), "instance.key")
	st, err := store.Open(dir, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if set {
		setUp(t, st)
	}
	l := &lab{at: start}
	l.Service = &Service{Store: st, Data: dir, KeyFile: keyFile, Log: slog.New(slog.NewTextHandler(&l.log, nil))}
	l.now = func() time.Time { return l.at }
	l.free = func(string) (uint64, bool) { return 1 << 40, true }
	return l
}

func setUp(t *testing.T, st *store.Store) {
	t.Helper()
	code, err := st.NewSetupCode()
	if err != nil {
		t.Fatal(err)
	}
	seed := store.NewSeed()
	if _, err := st.FinishSetup(store.Setup{Code: code, OrgName: "Alpha LLC", Domain: "alpha.e2e.test", Server: "mohur.alpha.e2e.test",
		Username: "admin", Password: "a long enough admin password", Seed: seed, TOTP: store.TOTP(seed, time.Now().Add(-30*time.Second))}); err != nil {
		t.Fatal(err)
	}
}

func (l *lab) names(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(l.Dir())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func (l *lab) mustMake(t *testing.T) Copy {
	t.Helper()
	c, err := l.Make()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A copy is made once setup has finished and then once a day, checks out as
// a copy of this server, and only the server's account can read it.
func TestACopyIsMadeOnceSetupIsDoneAndThenDaily(t *testing.T) {
	empty := newLab(t, false)
	if empty.Due() {
		t.Fatal("a copy is due before setup")
	}

	l := newLab(t, true)
	if !l.Due() {
		t.Fatal("no copy is due after setup")
	}
	c := l.mustMake(t)
	path := filepath.Join(l.Data, "backups", c.Name)
	if info, err := os.Stat(path); err != nil || c.Name != "mohur-20261203T040000Z.db" || !c.At.Equal(start) || c.Size != info.Size() {
		t.Fatalf("made %+v: %v, %v", c, info, err)
	}
	o, err := l.Store.CheckCopy(path)
	if err != nil || o.Domain != "alpha.e2e.test" {
		t.Fatalf("the copy checks out as %+v, %v", o, err)
	}
	if runtime.GOOS != "windows" {
		for p, want := range map[string]os.FileMode{l.Dir(): 0o700 | os.ModeDir, path: 0o600} {
			if info, err := os.Stat(p); err != nil || info.Mode() != want {
				t.Fatalf("%s: %v, %v; want %v", p, info.Mode(), err, want)
			}
		}
	}
	if !strings.Contains(l.log.String(), "backup copy made") {
		t.Fatalf("the log: %s", l.log.String())
	}

	l.at = start.Add(Every - time.Second)
	if l.Due() {
		t.Fatal("a second copy is due within a day")
	}
	l.at = start.Add(Every)
	if !l.Due() {
		t.Fatal("no copy is due after a day")
	}
	// The clock was two days ahead when that copy was made, and is right
	// again: the copy named after now does not stop the copies until then.
	l.at = start.Add(-48 * time.Hour)
	if !l.Due() {
		t.Fatal("a copy named after now stops the copies")
	}
	l.mustMake(t)
	l.at = start.Add(-48*time.Hour + Every - time.Second)
	if l.Due() {
		t.Fatal("a second copy is due within a day of the right clock")
	}
	l.at = start.Add(-48*time.Hour + Every)
	if !l.Due() {
		t.Fatal("no copy is due a day later, with a copy named after now")
	}
}

// The newest seven copies are kept. Other files in the folder are not
// copies, and are left alone.
func TestTheNewestSevenCopiesAreKept(t *testing.T) {
	l := newLab(t, true)
	if err := os.MkdirAll(l.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	others := []string{"notes.txt", "mohur-yesterday.db", "mohur-20200101T000000Z.db.gz"}
	for _, name := range others {
		if err := os.WriteFile(filepath.Join(l.Dir(), name), []byte("the operator's"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var made []string
	for i := range Keep + 2 {
		l.at = start.Add(time.Duration(i) * Every)
		made = append(made, l.mustMake(t).Name)
	}
	copies, err := l.List()
	if err != nil || len(copies) != Keep {
		t.Fatalf("%d copies kept, %v", len(copies), err)
	}
	for i, c := range copies {
		if want := made[len(made)-1-i]; c.Name != want {
			t.Fatalf("copy %d is %s, want %s", i, c.Name, want)
		}
	}
	for _, name := range others {
		if _, err := os.Stat(filepath.Join(l.Dir(), name)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	st := l.State()
	if st.Count != Keep || st.Newest == nil || st.Newest.Name != made[len(made)-1] || st.Keep != Keep || st.Folder != l.Dir() || st.KeyFile != l.KeyFile || st.Failed != nil {
		t.Fatalf("state %+v", st)
	}
}

// A copy never takes the place of another; the attempt is a failure the
// Server page shows, and the copy already there stays as it was.
func TestACopyNeverReplacesAnother(t *testing.T) {
	l := newLab(t, true)
	c := l.mustMake(t)
	path := filepath.Join(l.Dir(), c.Name)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := l.Store.Invite("murad", "Murad"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Make(); err == nil {
		t.Fatal("a second copy took the same name")
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("the copy changed: %v", err)
	}
	st := l.State()
	if st.Failed == nil || !strings.HasPrefix(st.Failed.Reason, "The copy cannot take its name") || !st.Failed.At.Equal(start) {
		t.Fatalf("state %+v", st.Failed)
	}
	if got := l.names(t); len(got) != 1 {
		t.Fatalf("the folder holds %v", got)
	}
	if !strings.Contains(l.log.String(), "no backup copy made") {
		t.Fatalf("the log: %s", l.log.String())
	}

	l.at = start.Add(Every)
	l.mustMake(t)
	if st := l.State(); st.Failed != nil || st.Count != 2 {
		t.Fatalf("after a copy that worked: %+v", st)
	}
}

// A copy that does not check out is removed and is a failure, as is one
// that would leave the disk too full. Copies cut short by a stop are
// removed by the next copy.
func TestOnlyAWholeCopyIsKept(t *testing.T) {
	l := newLab(t, true)
	if err := os.MkdirAll(l.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	cut := filepath.Join(l.Dir(), partial+"0123456789abcdef")
	if err := os.WriteFile(cut, []byte("half a copy"), 0o600); err != nil {
		t.Fatal(err)
	}

	l.copyTo = func(dir *os.Root, name string, made time.Time) (int64, error) {
		n, err := l.Store.MakeCopy(dir, name, made)
		if err != nil {
			return 0, err
		}
		f, err := dir.OpenFile(name, os.O_WRONLY, 0)
		if err != nil {
			return 0, err
		}
		defer f.Close()
		return n / 2, f.Truncate(n / 2)
	}
	if _, err := l.Make(); err == nil {
		t.Fatal("half a copy was kept")
	}
	if st := l.State(); st.Failed == nil || st.Failed.Reason != "The copy did not check out and was removed" {
		t.Fatalf("state %+v", st.Failed)
	}
	if got := l.names(t); len(got) != 0 {
		t.Fatalf("the folder holds %v", got)
	}

	l.copyTo = nil
	size := uint64(l.Store.Size()) // #nosec G115 -- never negative
	l.free = func(string) (uint64, bool) { return 2*size + 512<<20 - 1, true }
	if _, err := l.Make(); err == nil {
		t.Fatal("a copy was made on a full disk")
	}
	if st := l.State(); st.Failed == nil || !strings.HasPrefix(st.Failed.Reason, "There is not enough room on the disk") {
		t.Fatalf("state %+v", st.Failed)
	}
	if got := l.names(t); len(got) != 0 {
		t.Fatalf("the folder holds %v", got)
	}
	l.free = func(string) (uint64, bool) { return 2*size + 512<<20, true }
	l.mustMake(t)
}

// The copies go only into a folder of the data directory, never through a
// link or into a file in its place.
func TestCopiesGoOnlyIntoTheirFolder(t *testing.T) {
	l := newLab(t, true)
	if err := os.WriteFile(l.Dir(), []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Make(); err == nil {
		t.Fatal("a copy was made into a file")
	}
	if st := l.State(); st.Failed == nil || st.Failed.Reason != l.Dir()+" is not a folder" {
		t.Fatalf("state %+v", st.Failed)
	}
	if b, err := os.ReadFile(l.Dir()); err != nil || string(b) != "not a folder" {
		t.Fatalf("the file changed: %q, %v", b, err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	if err := os.Remove(l.Dir()); err != nil {
		t.Fatal(err)
	}
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, l.Dir()); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Make(); err == nil {
		t.Fatal("a copy was made through a link")
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Fatalf("the link's target holds %d files", len(entries))
	}
}

// On Linux the room left on the disk is known, so a full disk is seen.
func TestTheFreeRoomIsKnownOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the room is known only on Linux, where Mohur runs")
	}
	if room, known := freeSpace(t.TempDir()); !known || room == 0 {
		t.Fatalf("free room %d, known %v", room, known)
	}
	if _, known := freeSpace("/no/such/folder"); known {
		t.Fatal("the room of a folder that does not exist is known")
	}
}

// The Server page never waits for a copy being made.
func TestThePageNeverWaitsForACopy(t *testing.T) {
	l := newLab(t, true)
	making, done := make(chan struct{}), make(chan struct{})
	l.copyTo = func(dir *os.Root, name string, made time.Time) (int64, error) {
		close(making)
		<-done
		return l.Store.MakeCopy(dir, name, made)
	}
	made := make(chan error, 1)
	go func() {
		_, err := l.Make()
		made <- err
	}()
	<-making
	shown := make(chan State, 1)
	go func() { shown <- l.State() }()
	select {
	case st := <-shown:
		if st.Count != 0 || st.Failed != nil {
			t.Errorf("while the first copy is made: %+v", st)
		}
	case <-time.After(5 * time.Second):
		t.Error("the page waited for a copy")
	}
	close(done)
	if err := <-made; err != nil {
		t.Fatal(err)
	}
	if st := l.State(); st.Count != 1 {
		t.Fatalf("after the copy: %+v", st)
	}
}

// After an upgrade, the newest copy may be one made before copies were
// sealed, which restore refuses: a sealed copy is made at once.
func TestACopyWithNoSealIsReplacedAtOnce(t *testing.T) {
	l := newLab(t, true)
	if err := os.MkdirAll(l.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	live, err := os.ReadFile(filepath.Join(l.Data, "mohur.db"))
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(l.Dir(), "mohur-"+start.Add(-time.Hour).Format(stamp)+".db")
	if err := os.WriteFile(old, live, 0o600); err != nil {
		t.Fatal(err)
	}
	if !l.Due() {
		t.Fatal("a copy with no seal, an hour old, stops the copies")
	}
	l.mustMake(t)
	if l.Due() {
		t.Fatal("a copy is due after a sealed one")
	}
	if _, err := l.Store.CheckCopy(old); err == nil {
		t.Fatal("a copy with no seal checks out")
	}
}
