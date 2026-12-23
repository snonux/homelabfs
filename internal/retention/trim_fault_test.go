package retention

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// fullOpenInstance makes the next append roll: frame 9 fills instance 2, so a
// trim's release frame also writes that instance's seal.
func (f *trimFixture) fullOpenInstance() {
	f.t.Helper()
	if _, err := f.src.Append(f.ctx, trimFrame(f.t, 9)); err != nil {
		f.t.Fatal(err)
	}
}

// One failed step (create, half a write, sync, rename, unlink, directory
// sync) or a cancellation before it never leaves a stream that does not open,
// live or after a crash, and the retry finishes the trim (review 105, B1).
func TestTrimFailedOrCanceledStepStaysOpenable(t *testing.T) {
	for _, mode := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
		for _, crash := range []bool{false, true} {
			for _, cancel := range []bool{false, true} {
				steps := 0
				for k := 0; ; k++ {
					if !failOneStep(t, mode, crash, cancel, k) {
						break
					}
					steps++
				}
				if steps < 30 {
					t.Fatalf("only %d steps exercised", steps)
				}
			}
		}
	}
}

// failOneStep reports false when the trim has fewer than k+1 steps.
func failOneStep(t *testing.T, mode vfs.LossMode, crash, cancel bool, k int) bool {
	t.Helper()
	f := newTrimFixture(t, mode)
	f.fullOpenInstance()
	faulty := newFaultFS(f.sim, -1)
	faulty.once = true
	ctx, stop := context.WithCancel(f.ctx)
	defer stop()
	seen, armed := 0, false
	if cancel {
		faulty.before = func() {
			if armed && seen == k {
				stop()
			}
			seen++
		}
	}
	f.src = f.open(faulty)
	*faulty.ops, armed, seen = nil, true, 0
	if !cancel {
		*faulty.left = k
	}
	res, err := Trim(ctx, f.config(faulty))
	armed = false
	reached := cancel && ctx.Err() != nil || !cancel && *faulty.left == -1
	if !reached {
		return false
	}
	if cancel && err != nil && !errors.Is(err, context.Canceled) || !cancel && !errors.Is(err, errInjected) {
		t.Fatalf("mode %v crash %v step %d: %v", mode, crash, k, err)
	}
	if !res.Changed { // the caller goes on without a reopen
		if _, err := f.src.Append(f.ctx, trimFrame(t, nextSequence(f.src))); err != nil {
			t.Fatalf("step %d: unchanged source refuses an append: %v", k, err)
		}
	}
	if _, err := f.sim.Stat(f.ctx, trimSpool); err == nil && !crash && !res.Changed {
		if left := f.list(trimSpool); len(left) != 0 {
			t.Fatalf("step %d: spool files left: %v", k, left)
		}
	}
	if crash {
		f.sim.Crash()
	}
	f.src = f.open(f.sim)
	if crash {
		f.sim.Crash()
		f.src = f.open(f.sim)
	}
	if _, err := f.trim(); err != nil {
		t.Fatalf("mode %v crash %v step %d: retry: %v", mode, crash, k, err)
	}
	f.src = f.open(f.sim)
	if as := f.src.Anchors(); len(as) != 1 || as[0].First != 7 || len(f.src.LowerInstances()) != 0 || f.src.Remnant() {
		t.Fatalf("step %d: anchors %+v, lower %v", k, as, f.src.LowerInstances())
	}
	return true
}

// A damaged anchor still fails closed: only an unpublished one is retried.
func TestTrimDamagedAnchorStaysCorrupt(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	if _, err := f.trim(); err != nil {
		t.Fatal(err)
	}
	name := segment.OriginDirectory(trimStream) + "/" + segment.OriginAnchorName(2)
	file, err := f.sim.Open(f.ctx, name, 2, 0) // O_RDWR
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(file.Truncate(f.ctx, 0), file.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := segment.OpenRollingOriginSource(f.ctx, f.sim, trimStream, f.limit); !errors.Is(err, segment.ErrCorrupt) {
		t.Fatalf("empty anchor: %v", err)
	}
}

// The release that needs one anchor too many is refused before anything is
// written, and one that needs no new anchor is not (review 105, B2).
func TestTrimRefusesAnchorBeyondBound(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	f.limit.Anchors = 1
	f.src = f.open(f.sim)
	faulty := newFaultFS(f.sim, -1)
	faulty.before = func() {
		if n := len(*faulty.ops); n > 0 && strings.HasPrefix((*faulty.ops)[n-1], "unlink ") {
			*faulty.left = 0
		}
	}
	if _, err := Trim(f.ctx, f.config(faulty)); !errors.Is(err, errInjected) {
		t.Fatal(err)
	}
	f.src = f.open(f.sim)
	if _, err := f.trim(); err != nil { // finishes under the existing anchor
		t.Fatal(err)
	}
	f.src = f.open(f.sim)
	for n := uint64(10); n <= 13; n++ {
		if _, err := f.src.Append(f.ctx, trimFrame(t, n)); err != nil {
			t.Fatal(err)
		}
	}
	f.leases.floors, f.leases.cover = floors(nil), 13
	rec := newFaultFS(f.sim, -1)
	if _, err := Trim(f.ctx, f.config(rec)); !errors.Is(err, ErrAnchors) || len(*rec.ops) != 0 {
		t.Fatalf("%v after %q", err, *rec.ops)
	}
	if s := f.open(f.sim); nextSequence(s) != 14 {
		t.Fatal("release frame written")
	}
}

// What a new lifetime exposes after an attempt ended at any step, without a
// machine crash, is still there after a crash: frames, seals and anchors
// (review 105 round 2, B5).
func TestTrimExposedFilesSurviveCrash(t *testing.T) {
	kinds := map[string]bool{}
	for k := 0; ; k++ {
		f := newTrimFixture(t, vfs.Lose)
		f.fullOpenInstance()
		faulty := newFaultFS(f.sim, -1)
		f.src = f.open(faulty)
		*faulty.left, *faulty.ops = k, nil
		_, err := Trim(f.ctx, f.config(faulty))
		if err == nil {
			break
		}
		renamed := ""
		for _, op := range *faulty.ops {
			switch {
			case strings.HasPrefix(op, "rename "):
				renamed = op[strings.LastIndex(op, ".")+1:]
			case op == "create "+trimIntentDir+"/reclaim-"+uid(0x91).String():
				renamed = ""
			}
		}
		kinds[renamed] = true
		exposed := f.open(f.sim)
		f.sim.Crash()
		after := f.open(f.sim)
		if !slices.Equal(after.Instances(), exposed.Instances()) || !slices.Equal(after.Anchors(), exposed.Anchors()) ||
			!slices.Equal(after.LowerInstances(), exposed.LowerInstances()) {
			t.Errorf("step %d (last renamed %q): exposed %v anchors %d, after the crash %v anchors %d", k, renamed,
				exposed.Instances(), len(exposed.Anchors()), after.Instances(), len(after.Anchors()))
		}
	}
	if !kinds["seal"] || !kinds["hfsn"] || !kinds["anchor"] {
		t.Fatalf("not every published file was the last one: %v", kinds)
	}
}

// unknownRename returns an error from the first rename to a name with suffix,
// after doing it when done is set.
type unknownRename struct {
	segment.Backend
	suffix string
	done   bool
	hit    *bool
}

func (b unknownRename) Rename(ctx context.Context, from, to string) error {
	if *b.hit || !strings.HasSuffix(to, b.suffix) {
		return b.Backend.Rename(ctx, from, to)
	}
	*b.hit = true
	if b.done {
		if err := b.Backend.Rename(ctx, from, to); err != nil {
			return err
		}
	}
	return errInjected
}

// A rename that reports an error may have happened: the source must not go on
// with its old view, and a retry after a reopen finishes the trim (review 105
// round 2, M1).
func TestTrimRenameWithUnknownOutcome(t *testing.T) {
	for _, suffix := range []string{".seal", ".hfsn", ".anchor"} {
		for _, done := range []bool{false, true} {
			for _, crash := range []bool{false, true} {
				f := newTrimFixture(t, vfs.Lose)
				f.fullOpenInstance()
				hit := false
				b := unknownRename{Backend: f.sim, suffix: suffix, done: done, hit: &hit}
				f.src = f.open(b)
				res, err := Trim(f.ctx, f.config(b))
				if !hit || !errors.Is(err, errInjected) || errors.Is(err, segment.ErrNotPublished) || !res.Changed {
					t.Fatalf("%s done %v: changed %v, %v", suffix, done, res.Changed, err)
				}
				if suffix != ".anchor" {
					if _, err := f.src.Append(f.ctx, trimFrame(t, nextSequence(f.src))); err == nil {
						t.Fatalf("%s done %v: the source still appends", suffix, done)
					}
				}
				if crash {
					f.sim.Crash()
				}
				f.src = f.open(f.sim)
				if _, err := f.trim(); err != nil {
					t.Fatalf("%s done %v crash %v: retry: %v", suffix, done, crash, err)
				}
				f.sim.Crash()
				if s := f.open(f.sim); len(s.Anchors()) != 1 || len(s.LowerInstances()) != 0 {
					t.Fatalf("%s done %v crash %v: anchors %+v lower %v", suffix, done, crash, s.Anchors(), s.LowerInstances())
				}
			}
		}
	}
}

// A spool file of another attempt under the same name is neither used nor
// removed (M2).
func TestTrimKeepsForeignSpoolFile(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	if err := f.sim.Mkdir(f.ctx, trimSpool, 0o700); err != nil {
		t.Fatal(err)
	}
	name := "tmp-" + uid(0x91).String() + "-release"
	if err := writeExclusive(f.ctx, f.sim, trimSpool, name, []byte("other")); err != nil {
		t.Fatal(err)
	}
	if res, err := f.trim(); !errors.Is(err, fs.ErrExist) || !errors.Is(err, segment.ErrNotPublished) || res.Changed {
		t.Fatalf("changed %v, %v", res.Changed, err)
	}
	if left := f.list(trimSpool); !slices.Equal(left, []string{name}) {
		t.Fatalf("spool holds %v", left)
	}
}

// A stream takes any number of releases when its anchors are compacted
// between them: the bound counts anchors, not releases (task ib5).
func TestTrimPastAnchorBound(t *testing.T) {
	for _, compact := range []bool{false, true} {
		f := newTrimFixture(t, vfs.Lose)
		f.limit.Anchors = 2
		f.src = f.open(f.sim)
		trims := 0
		for ; trims < 6; trims++ {
			f.leases.floors, f.leases.cover = floors(nil), nextSequence(f.src)-1
			_, err := f.trim()
			if errors.Is(err, ErrAnchors) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			f.src = f.open(f.sim)
			if compact {
				if _, err := f.src.CompactAnchors(f.ctx); err != nil {
					t.Fatal(err)
				}
			}
			for range 4 {
				if _, err := f.src.Append(f.ctx, trimFrame(t, nextSequence(f.src))); err != nil {
					t.Fatal(err)
				}
			}
		}
		if want := map[bool]int{false: 2, true: 6}[compact]; trims != want {
			t.Fatalf("compact %v: %d trims, want %d", compact, trims, want)
		}
		f.sim.Crash()
		f.open(f.sim)
	}
}
