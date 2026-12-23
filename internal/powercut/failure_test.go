package powercut

import (
	"context"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// fullDisk is a disk that runs full: a journal write that would end beyond max fails.
// The first borders of these leave no byte of the frame, the later ones a half.
type fullDisk struct {
	storage.Filesystem
	max     *int64
	borders *int
	// undo is what a truncate returns after it has cut, as ZFS at its quota does.
	undo error
	// late: a truncate cuts nothing and fails; the cut comes a while later.
	late time.Duration
}

func (d fullDisk) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := d.Filesystem.Open(ctx, name, flag, perm)
	if err != nil || !strings.HasSuffix(name, ".hfj") {
		return f, err
	}
	return fullFile{f, d}, nil
}

type fullFile struct {
	vfs.File
	d fullDisk
}

func (f fullFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if off+int64(len(p)) <= *f.d.max {
		return f.File.WriteAt(ctx, p, off)
	}
	if *f.d.borders > 0 {
		*f.d.borders--
		return 0, syscall.EDQUOT
	}
	n, _ := f.File.WriteAt(ctx, p[:len(p)/2], off)
	return n, syscall.EDQUOT
}

func (f fullFile) Truncate(ctx context.Context, size int64) error {
	if f.d.late > 0 {
		time.AfterFunc(f.d.late, func() { _ = f.File.Truncate(context.Background(), size) })
		return f.d.undo
	}
	if err := f.File.Truncate(ctx, size); err != nil {
		return err
	}
	return f.d.undo
}

// smallDisk is a fullDisk of max bytes, and what gives it more room, tries times.
func smallDisk(max int64, borders, tries int, undo error) (under func(storage.Filesystem) storage.Filesystem, more func() (bool, error)) {
	under = func(s storage.Filesystem) storage.Filesystem {
		return fullDisk{Filesystem: s, max: &max, borders: &borders, undo: undo}
	}
	return under, func() (bool, error) {
		if tries--; tries < 0 {
			return false, nil
		}
		max += 100 << 10
		return true, nil
	}
}

// TestFillGoesOnAfterABorder: a write that fails between two frames is no sample, so
// the attempt makes room and fails elsewhere, but not for ever.
func TestFillGoesOnAfterABorder(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		borders, tries, earlier int
		inside                  bool
	}{
		{"inside at once", 0, 3, 0, true},
		{"after two borders", 2, 3, 2, true},
		{"never", 9, 3, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := Job{Name: "v", Case: CaseFull, Kind: KindVolume, Dir: filepath.Join(t.TempDir(), "v"), Seed: 5, Fill: true}
			if err := nfsdev.Init(t.Context(), j.Dir, 0o700); err != nil {
				t.Fatal(err)
			}
			under, more := smallDisk(200<<10, tc.borders, tc.tries, syscall.EDQUOT)
			a, err := fillUntilInside(t.Context(), j, more, under)
			if err != nil {
				t.Fatal(err)
			}
			inside, known := a.place()
			if !known || inside != tc.inside || len(a.Earlier) != tc.earlier || a.After == nil || !a.After.Whole() {
				t.Errorf("%+v, after %+v", a, a.After)
			}
			// The file was cut although the undo never came to its next stage.
			if !slices.Equal(a.Stages, []string{"before-undo"}) || a.UndoError != "truncate: "+syscall.EDQUOT.Error() || !strings.HasPrefix(a.WriteError, "write: ") {
				t.Errorf("the undo: %+v", a.WriteFailure)
			}
			r := VerifyFull(t.Context(), j, a)
			a.Full, a.Result = true, &r
			want := Pass
			if !tc.inside {
				want = Inconclusive
			}
			if v := together(JudgeFull([]FullAttempt{a, a, a, a})); v.Verdict != want || !strings.Contains(strings.Join(v.Why, "\n"), "truncate: ") {
				t.Errorf("%+v, want %s", v, want)
			}
		})
	}
}

// TestFillWaitsForALateCut: the writer may repeat its cut in the background. The size at
// the failure is the one before any cut, and the end is the one after it.
func TestFillWaitsForALateCut(t *testing.T) {
	j := Job{Name: "v", Case: CaseFull, Kind: KindVolume, Dir: filepath.Join(t.TempDir(), "v"), Seed: 5, Fill: true}
	if err := nfsdev.Init(t.Context(), j.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	size, none := int64(200<<10), 0
	under := func(s storage.Filesystem) storage.Filesystem {
		return fullDisk{Filesystem: s, max: &size, borders: &none, undo: syscall.EDQUOT, late: 300 * time.Millisecond}
	}
	a, err := fillUntilInside(t.Context(), j, func() (bool, error) { return false, nil }, under)
	if err != nil {
		t.Fatal(err)
	}
	if inside, _ := a.place(); !inside || !a.After.Whole() {
		t.Errorf("%s, after %+v", a.WriteFailure, a.After)
	}
}

// said keeps the writer's lines.
type linesSaid struct {
	mu  sync.Mutex
	all []string
}

func (l *linesSaid) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.all = append(l.all, strings.TrimSpace(string(b)))
	return len(b), nil
}

// wait returns the lines once one of them begins with one of the words.
func (l *linesSaid) wait(t *testing.T, words ...string) []string {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		l.mu.Lock()
		all := slices.Clone(l.all)
		l.mu.Unlock()
		if slices.ContainsFunc(all, func(s string) bool {
			return slices.ContainsFunc(words, func(w string) bool { return strings.HasPrefix(s, w+" ") })
		}) {
			return all
		}
	}
	t.Fatalf("the job said neither of %v", words)
	return nil
}

// TestUndoStopsOnlyInsideAFrame: each of the three points is taken only after a part
// of the failed frame was in the file. If the undo ends early, the job says how.
func TestUndoStopsOnlyInsideAFrame(t *testing.T) {
	for _, tc := range []struct {
		name, point, end, text string
		borders, failures      int
		undo                   error
	}{
		{"before", undoPoints[0], "P", undoPoints[0], 1, 2, nil},
		{"truncated", undoPoints[1], "P", undoPoints[1], 0, 1, nil},
		{"synced", undoPoints[2], "P", undoPoints[2], 1, 2, nil},
		{"only borders", undoPoints[0], "N", "between two frames", 9, 3, nil},
		{"an undo that fails", undoPoints[1], "N", "truncate: " + syscall.EDQUOT.Error(), 0, 1, syscall.EDQUOT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := Job{Name: "undo", Case: CaseUndo, Kind: KindVolume, Dir: filepath.Join(t.TempDir(), "v"), Seed: 5, Fill: true, MinAcks: 1, Point: tc.point}
			if err := nfsdev.Init(t.Context(), j.Dir, 0o700); err != nil {
				t.Fatal(err)
			}
			var said linesSaid
			w := &writer{out: &said, confirmed: map[string]int{"undo": maxFill}, armed: make(chan struct{})}
			w.cond = sync.NewCond(&w.mu)
			close(w.armed)
			w.under, w.more = smallDisk(200<<10, tc.borders, 2, tc.undo)
			// A job that stands at its point stands for ever, as in the lab.
			go func() { _ = w.job(context.Background(), j) }()
			all := said.wait(t, "P", "N")
			last := all[len(all)-1]
			failures := 0
			for _, s := range all {
				if strings.HasPrefix(s, "F undo ") {
					failures++
				}
			}
			if !strings.HasPrefix(last, tc.end+" undo ") || !strings.Contains(last, tc.text) || failures != tc.failures {
				t.Errorf("%d failures, %q", failures, last)
			}
			record := &recorder{round: Round{Jobs: []Job{j}}, acks: &Acks{Writes: map[string][]WriteFailure{}}}
			if err := record.line(all[len(all)-2]); err != nil {
				t.Fatal(err)
			}
			if inside, known := record.acks.Writes["undo"][0].place(); !known || inside != (tc.name != "only borders") {
				t.Errorf("the last failure: %q", all[len(all)-2])
			}
		})
	}
}

// TestFillersDiffer: the attempts of a run begin with different room, and each spare
// gives more of it, a bounded number of times.
func TestFillersDiffer(t *testing.T) {
	seen := map[int64]bool{}
	for k := 1; k <= 5; k++ {
		seen[fillerFor(k)] = true
	}
	if len(seen) != 5 {
		t.Errorf("five attempts have %d fillers", len(seen))
	}
	dir := t.TempDir()
	f, err := newFiller(Job{Dir: dir, Filler: 200 << 10})
	if err != nil {
		t.Fatal(err)
	}
	for want := spares; want > 0; want-- {
		files, _ := filepath.Glob(filepath.Join(dir, "filler-*"))
		if more, err := f.more(); len(files) != 2*(want+1) || !more || err != nil {
			t.Errorf("%v, %v, %v", files, more, err)
		}
	}
	if more, err := f.more(); more || err != nil {
		t.Errorf("more room without a spare: %v", err)
	}
}

// TestSeedsDependOnTheRun: r3 and r4 ran the same scripts in their first rounds. A
// start job still has the script of the volume it starts.
func TestSeedsDependOnTheRun(t *testing.T) {
	seen := map[uint64]string{}
	for _, run := range []string{"power-cut-20270101-r1", "power-cut-20270101-r2"} {
		var left, before uint64
		for n := 1; n <= 24; n++ {
			before = left
			for _, j := range PlanRound(run, "/x", n, n-1, Options{Trim: true, Undo: true}).Jobs {
				if j.Resume {
					if j.Seed != before {
						t.Errorf("%s round %d starts a volume with another script", run, n)
					}
					continue
				}
				if j.Left {
					left = j.Seed
				}
				if other, ok := seen[j.Seed]; ok || j.Seed == 0 || j.Seed>>48 != 0 {
					t.Errorf("%s round %d %s has the seed %d of %q", run, n, j.Name, j.Seed, other)
				}
				seen[j.Seed] = run
			}
		}
	}
	if FullJob("/x/v", "a", 1).Seed == FullJob("/x/v", "b", 1).Seed {
		t.Error("the full case repeats its script")
	}
}
