package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Interpose on the survey's lookup alone, leaving any receiver reopen
// done under the fixture's own context independent of it.
type surveyReadHook struct{}
type surveyHookDisk struct{ segment.Backend }

func (d surveyHookDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if f, ok := ctx.Value(surveyReadHook{}).(func()); ok && strings.HasSuffix(name, "/CURRENT") {
		f()
	}
	return d.Backend.Open(ctx, name, flag, mode)
}

// The authority lease holds the install fixed, but does not own the
// receiver. A new receiver can have the same generation. Nor does an
// empty inventory let us ignore new doubt about our own history.
func TestReviewCutsChangedDuringLookup(t *testing.T) {
	w := newCatchUpWorldWith(t, 9039, CatchUpOptions{Interval: time.Millisecond}, catchUpLimits, func(c *catchUpWorld) {
		j := c.w.nodes[roleA].r.roles.cfg.Journals.(*SharedJournals)
		j.backend = surveyHookDisk{j.backend}
	})
	s := w.svc[roleA]
	s.step(t.Context())
	n := &Node{repl: s.repl}
	n.catchUp.Store(s)
	check := func(action func(), want error) {
		t.Helper()
		calls := 0
		parent := context.WithValue(t.Context(), surveyReadHook{}, func() { calls++; action() })
		ctx, done, err := s.repl.lease.take(parent)
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		if out, err := n.gatedInventory(ctx, w.w.authority); calls != 1 || len(out) != 0 || !errors.Is(err, want) {
			t.Fatalf("%d lookups, %d sources, got %v, want %v", calls, len(out), err, want)
		}
	}
	check(func() {}, nil)
	check(func() {
		old := s.current()
		if err := s.end(); err != nil {
			t.Fatal(err)
		}
		s.step(t.Context())
		if now := s.current(); now == nil || old == now || old.generation != now.generation {
			t.Fatal("expected another receiver under this install")
		}
	}, ErrNotReady)
	check(func() {
		s.mu.Lock()
		s.wasUnknown = true
		s.mu.Unlock()
	}, errOwnWasUnknown)
}

// The source still reports a durable end. An actual read of the last
// covered frame must fail after its file goes missing.
func TestReviewCutsReadCurrentBytes(t *testing.T) {
	w := newCoveredWorld(t, 9040)
	r := w.c.current()
	s := w.covered.Stream
	src, err := r.receiver.Copy(s)
	if err != nil {
		t.Fatal(err)
	}
	out := []CheckpointStream{{Stream: s, Source: src}}
	cuts := []record.SourceCut{{Stream: s, Anchor: 1, Through: w.covered.Sequence, Last: &w.covered}}
	if err := w.c.checkCoveredCopies(t.Context(), r, w.authority, out, cuts); err != nil {
		t.Fatal(err)
	}
	w.copies.drops(w.covered.Sequence, w.covered.Sequence)
	if r.receiver.Status(s).Through < w.covered.Sequence {
		t.Fatal("fixture no longer has the covered extent")
	}
	if err := w.c.checkCoveredCopies(t.Context(), r, w.authority, out, cuts); err == nil {
		t.Fatal("the frame file vanished after open, yet the survey accepted its copy")
	}
}
