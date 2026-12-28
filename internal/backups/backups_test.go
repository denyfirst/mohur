package backups

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/store"
)

var start = time.Date(2026, 12, 3, 4, 0, 0, 0, time.UTC)

type lab struct {
	*Service
	at  time.Time
	ran time.Duration // how long the server has run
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
	l.Service.ran = func() time.Duration { return l.ran }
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

func (l *lab) copies(t *testing.T) []string {
	t.Helper()
	copies, err := l.List()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range copies {
		out = append(out, c.Name)
	}
	return out
}

func at(t time.Time) string { return store.CopyName(t) }

// What is deleted from the server stays in copies for seven days at most: a
// copy goes once it is seven days old, on every attempt, one that makes no
// copy too, and every hour while no copy is due.
func TestCopiesGoOnceSevenDaysOldEvenWhenNoneCanBeMade(t *testing.T) {
	l := newLab(t, true)
	for i := range 3 {
		l.at = start.Add(time.Duration(i) * Every)
		l.mustMake(t)
	}
	l.free = func(string) (uint64, bool) { return 1 << 20, true }
	l.at = start.Add(Keep * Every)
	if _, err := l.Make(); err == nil {
		t.Fatal("a copy was made on a full disk")
	}
	if got, want := l.copies(t), []string{at(start.Add(2 * Every)), at(start.Add(Every))}; !slices.Equal(got, want) {
		t.Fatalf("after an attempt that failed: %v, want %v", got, want)
	}
	if !strings.Contains(l.log.String(), "removed=1") {
		t.Fatalf("the log: %s", l.log.String())
	}
	l.at = start.Add(Every + Keep*Every - time.Second)
	l.Prune()
	if got := l.copies(t); len(got) != 2 {
		t.Fatalf("a copy went before it was seven days old: %v", got)
	}
	l.at = start.Add(Every + Keep*Every)
	l.Prune()
	if got, want := l.copies(t), []string{at(start.Add(2 * Every))}; !slices.Equal(got, want) {
		t.Fatalf("a copy seven days old is kept: %v", got)
	}
	if !strings.Contains(l.log.String(), "old backup copies removed") {
		t.Fatalf("the log: %s", l.log.String())
	}

	// Run removes them when it looks, while a copy is not due.
	l.free = func(string) (uint64, bool) { return 1 << 40, true }
	l.at = start.Add(Every + Keep*Every + 12*time.Hour)
	l.mustMake(t)
	l.at = start.Add(2*Every + Keep*Every)
	if l.Due() {
		t.Fatal("a copy is due within a day of the last")
	}
	l.tick()
	if got, want := l.copies(t), []string{at(start.Add(Every + Keep*Every + 12*time.Hour))}; !slices.Equal(got, want) {
		t.Fatalf("after Run looked: %v, want %v", got, want)
	}
}

// Copies made while the clock ran ahead do not count for the seven and are
// shown apart. Once a copy is made with the clock right, and they stayed
// named after now while the server ran for a day, they go, as they would
// otherwise outlast seven days. While they are the only copies, they stay.
func TestCopiesNamedAfterNowGoADayAfterTheClockIsRight(t *testing.T) {
	l := newLab(t, true)
	ahead := start.Add(30 * Every)
	for i := range Keep + 1 {
		l.at = ahead.Add(time.Duration(i) * time.Hour)
		l.mustMake(t)
	}
	if got := l.copies(t); len(got) != Keep {
		t.Fatalf("%d copies made within a day are kept, want %d", len(got), Keep)
	}
	l.at = start
	if st := l.State(); st.Count != 0 || st.Ahead != Keep || st.Newest != nil {
		t.Fatalf("with the clock right again: %+v", st)
	}
	l.free = func(string) (uint64, bool) { return 1 << 20, true }
	if _, err := l.Make(); err == nil {
		t.Fatal("a copy was made on a full disk")
	}
	l.ran += 2 * aheadFor
	l.Prune()
	if got := l.copies(t); len(got) != Keep {
		t.Fatalf("with no copy named before now, the copies named after it went: %v", got)
	}
	l.free = func(string) (uint64, bool) { return 1 << 40, true }
	c := l.mustMake(t)
	if got := l.copies(t); !slices.Equal(got, []string{c.Name}) {
		t.Fatalf("after a copy with the clock right: %v", got)
	}
	if st := l.State(); st.Count != 1 || st.Ahead != 0 || st.Newest == nil || st.Newest.Name != c.Name {
		t.Fatalf("the page then: %+v", st)
	}
}

// A server that starts with its clock behind sees every copy it has named
// after now. It makes one, but the others and the database a restore replaced
// stay, and count again once the clock is set (F8).
func TestCopiesStayWhenTheServerStartsWithItsClockBehind(t *testing.T) {
	l := newLab(t, true)
	var made []string
	for i := range Keep {
		l.at = start.Add(time.Duration(i) * Every)
		made = append([]string{l.mustMake(t).Name}, made...)
	}
	replaced := filepath.Join(l.Dir(), store.ReplacedName(l.at))
	if err := os.WriteFile(replaced, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	right := l.at.Add(time.Hour)
	stay := func(when string, want ...string) {
		t.Helper()
		if got := l.copies(t); !slices.Equal(got, want) {
			t.Fatalf("%s: %v, want %v", when, got, want)
		}
		if _, err := os.Stat(replaced); err != nil {
			t.Fatalf("%s: the replaced database: %v", when, err)
		}
	}

	l.at = start.Add(-365 * Every)
	l.tick()
	behind := at(l.at)
	stay("at the first look", append(slices.Clone(made), behind)...)
	if st := l.State(); st.Count != 1 || st.Ahead != Keep {
		t.Fatalf("the page with the clock behind: %+v", st)
	}
	for range 23 {
		l.at, l.ran = l.at.Add(time.Hour), l.ran+time.Hour
		l.tick()
	}
	stay("23 hours later", append(slices.Clone(made), behind)...)

	// The clock is set: the copy named a year ago goes, and the seven count.
	l.at, l.ran = right, l.ran+time.Hour
	l.tick()
	stay("with the clock set", made...)
	if st := l.State(); st.Count != Keep || st.Ahead != 0 || st.Newest == nil || st.Newest.Name != made[0] {
		t.Fatalf("the page with the clock set: %+v", st)
	}

	// Behind again, the day begins again, and ends with the copies going.
	l.at = start.Add(-365 * Every)
	l.tick()
	l.ran += aheadFor - time.Second
	l.Prune()
	stay("behind again", append(slices.Clone(made), behind)...)
	l.ran += time.Second
	l.Prune()
	if got := l.copies(t); !slices.Equal(got, []string{behind}) {
		t.Fatalf("a day named after now: %v", got)
	}
	if _, err := os.Stat(replaced); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a replaced database a day named after now: %v", err)
	}
}

// Copies named after now take no place among the newest seven, so none named
// before now goes for them.
func TestCopiesNamedAfterNowTakeNoPlaceOfTheSeven(t *testing.T) {
	l := newLab(t, true)
	l.at = start.Add(30 * Every)
	ahead := l.mustMake(t).Name
	want := []string{ahead}
	for i := range Keep {
		l.at = start.Add(time.Duration(i) * Every)
		want = slices.Insert(want, 1, l.mustMake(t).Name)
	}
	if got := l.copies(t); !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

// The database a restore replaced and could not read as this organization's
// is kept as it was for seven days, and goes after, as copies do. Files the
// copies' names do not match stay.
func TestADatabaseARestoreReplacedGoesAfterSevenDays(t *testing.T) {
	l := newLab(t, true)
	l.mustMake(t)
	replaced := filepath.Join(l.Dir(), store.ReplacedName(start))
	second := strings.TrimSuffix(replaced, ".db") + "-2.db"
	notes := filepath.Join(l.Dir(), "replaced-notes.db")
	third := strings.TrimSuffix(replaced, ".db") + "-100.db"
	for _, p := range []string{replaced, second, notes, third} {
		if err := os.WriteFile(p, []byte("kept as it was"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	l.at = start.Add(Keep*Every - time.Second)
	l.Prune()
	if _, err := os.Stat(replaced); err != nil {
		t.Fatalf("the replaced database went before seven days: %v", err)
	}
	l.at = start.Add(Keep * Every)
	ahead := filepath.Join(l.Dir(), store.ReplacedName(l.at.Add(Every)))
	if err := os.WriteFile(ahead, []byte("kept while the clock ran ahead"), 0o600); err != nil {
		t.Fatal(err)
	}
	l.mustMake(t)
	if _, err := os.Stat(ahead); err != nil {
		t.Fatalf("a replaced database named after now went at once: %v", err)
	}
	l.ran += aheadFor
	l.Prune()
	for _, p := range []string{replaced, second, ahead} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s is kept: %v", filepath.Base(p), err)
		}
	}
	for _, p := range []string{notes, third} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s, not a replaced database, went: %v", filepath.Base(p), err)
		}
	}
}
