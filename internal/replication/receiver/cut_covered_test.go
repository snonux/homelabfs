package receiver

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Task 9d5, slice 6c5b, condition 6: a closure checkpoint is this node's word about a copy
// too, and no cut end is set aside against it, or while nobody can read it.

var errNoStore = errors.New("the store cannot be read")

// covers opens the receiver again with a closure checkpoint that covers ref, or that cannot
// be read. It returns how often it was asked for.
func (l *lab) covers(ref *record.NormalRef, fails error) (asked int) {
	l.t.Helper()
	cfg := l.rcv.cfg
	cfg.Covered = func(_ context.Context, s record.OriginStream) (*record.NormalRef, error) {
		asked++
		if ref != nil && ref.Stream != s {
			l.t.Fatalf("asked for %v", s)
		}
		return ref, fails
	}
	r, err := Open(l.t.Context(), cfg)
	if err != nil {
		l.t.Fatal(err)
	}
	l.rcv = r
	return asked
}

func TestCutEndAndAClosureCheckpoint(t *testing.T) {
	const size = 60
	seal := sealOf(t, twoEach, 1)
	frame := func(t *testing.T) (*lab, *foreign) {
		l, f := cutLab(t, 3, twoEach)
		put(t, l.sim, copyFile(f.stream, 4), f.frames[3][:size], true)
		return l, f
	}
	sealed := func(t *testing.T) (*lab, *foreign) {
		l, f := cutLab(t, 4, twoEach)
		put(t, l.sim, sealFile(f.stream, 1), seal[:size], true)
		return l, f
	}
	at := func(n int) func(f *foreign) *record.NormalRef {
		return func(f *foreign) *record.NormalRef { r := f.ref(n); return &r }
	}
	none := func(*foreign) *record.NormalRef { return nil }
	another := func(f *foreign) *record.NormalRef {
		r, err := record.NormalReference(swapped(f, 3))
		if err != nil {
			t.Fatal(err)
		}
		return &r
	}
	for name, c := range map[string]struct {
		cut    func(t *testing.T) (*lab, *foreign)
		whole  int
		covers func(f *foreign) *record.NormalRef
		fails  error
		reason string // of the refusal, or empty; "lost" if it opens as lost
	}{
		"frame, covered":                        {frame, 3, at(4), nil, "lost"},
		"frame, the one before is covered":      {frame, 3, at(3), nil, ""},
		"frame, nothing is covered":             {frame, 3, none, nil, ""},
		"frame, another one before was covered": {frame, 3, another, nil, "not the one that this node confirmed"},
		"frame, the store cannot be read":       {frame, 3, none, errNoStore, errNoStore.Error()},
		"seal, a frame behind it is covered":    {sealed, 4, at(5), nil, "this node confirmed frames behind it, up to frame 5"},
		"seal, all frames are covered":          {sealed, 4, at(4), nil, ""},
		"seal, another frame was covered":       {sealed, 4, another, nil, "not the one that this node confirmed"},
		"seal, the store cannot be read":        {sealed, 4, none, errNoStore, errNoStore.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			l, f := c.cut(t)
			before := treeOf(t, l.sim, "replica-v3")
			_, today := segment.OpenRollingOriginSource(t.Context(), l.rcv.copies, f.stream, twoEach)
			// One question to the store for each open. A store that failed is asked once more, by the second
			// look that decides whether a trace is due: one failed read is no damage (REVIEW-cl5-8.md, U2).
			want := 1
			if c.fails != nil {
				want = 2
			}
			if asked := l.covers(c.covers(f), c.fails); asked != want {
				t.Errorf("asked %d times, want %d", asked, want)
			}
			if c.reason == "lost" {
				l.lostAsItIs(f, LostCopy{Stream: f.stream, Through: 3, Confirmed: 4, Cut: true}, before)
				return
			}
			if c.reason != "" {
				l.refusedAsToday(f, today, before)
				if err := l.rcv.streams[f.stream].err; !strings.Contains(err.Error(), c.reason) {
					t.Fatalf("%v; want %q", err, c.reason)
				}
				return
			}
			rest := f.frames[3][:size]
			if c.whole == 4 {
				rest = seal[:size]
			}
			goesOn(t, l, f, c.whole, rest)
		})
	}
}

// The closure checkpoint does not take the place of the receiver's own word: both must hold.
func TestCutEndNeedsBothWords(t *testing.T) {
	l, f := cutLab(t, 3, twoEach)
	l.flush() // names frame 3
	put(t, l.sim, copyFile(f.stream, 3), swapped(f, 3), true)
	put(t, l.sim, copyFile(f.stream, 4), f.frames[3][:60], true)
	before := treeOf(t, l.sim, "replica-v3")
	_, today := segment.OpenRollingOriginSource(t.Context(), l.rcv.copies, f.stream, twoEach)
	for _, n := range []int{2, 3} {
		ref := f.ref(n)
		if n == 3 {
			var err error
			if ref, err = record.NormalReference(swapped(f, 3)); err != nil {
				t.Fatal(err)
			}
		}
		l.covers(&ref, nil)
		l.refusedAsToday(f, today, before)
	}
	// The other way round: the own word holds, and the closure checkpoint has the cut frame.
	l, f = cutLab(t, 3, twoEach)
	l.flush()
	put(t, l.sim, copyFile(f.stream, 4), f.frames[3][:60], true)
	before = treeOf(t, l.sim, "replica-v3")
	ref := f.ref(4)
	l.covers(&ref, nil)
	l.lostAsItIs(f, LostCopy{Stream: f.stream, Through: 3, Confirmed: 4, Cut: true}, before)
	// Both are in the way: frame 4 is missing, and frame 2 is not the confirmed one. That is
	// damage, not only a loss.
	l, f = cutLab(t, 3, twoEach)
	put(t, l.sim, copyFile(f.stream, 4), f.frames[3][:60], true)
	cfg := l.rcv.cfg
	wrong, err := record.NormalReference(swapped(f, 2))
	if err != nil {
		t.Fatal(err)
	}
	before = treeOf(t, l.sim, "replica-v3")
	l.rcv.streams[f.stream].highest = []record.NormalRef{ref}
	c := l.rcv.streams[f.stream]
	l.rcv.cfg.Covered = func(context.Context, record.OriginStream) (*record.NormalRef, error) { return &wrong, nil }
	if _, _, err := l.rcv.openCut(t.Context(), c); !errors.Is(err, segment.ErrNotCutOff) || errors.Is(err, segment.ErrCutConfirmed) || c.held != nil {
		t.Fatalf("%v, held %v", err, c.held)
	}
	l.rcv.cfg = cfg
	if !maps.Equal(before, treeOf(t, l.sim, "replica-v3")) {
		t.Fatal("the disk was changed")
	}
}

// A whole copy, and one with damage that is no cut end, open or fail as before without a
// look at the store.
func TestOnlyACutEndAsksForTheClosureCheckpoint(t *testing.T) {
	l, f := cutLab(t, 3, twoEach)
	if asked := l.covers(nil, errNoStore); asked != 0 || l.rcv.Status(f.stream).State != StateOK {
		t.Fatalf("a whole copy: asked %d times, %+v", asked, l.rcv.Status(f.stream))
	}
	put(t, l.sim, copyFile(f.stream, 4), f.frames[1][:150], true) // the beginning of another frame
	// The open still does not ask. The questions are the second look's, which decides whether the disk gets
	// a trace: a last file that is no cut write, behind whole frames, is spared only if nothing confirms it
	// (REVIEW-cl5-8.md, U5). Here the store fails, also when it is asked once more, since one failed read is
	// nothing whoever asks first (REVIEW-cl5-9.md, W2). So the trace is made.
	if asked := l.covers(nil, errNoStore); asked != 2 || l.rcv.Status(f.stream).State != StateFailed {
		t.Fatalf("other damage: asked %d times, %+v", asked, l.rcv.Status(f.stream))
	}
	if _, err := l.sim.Stat(t.Context(), lostRoot); err != nil {
		t.Fatalf("the store cannot say that nobody confirmed the last file, and there is no trace: %v", err)
	}
}
