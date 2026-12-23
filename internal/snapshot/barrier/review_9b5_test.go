package barrier

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Tests of the t15 durability review, round 2 (R2-R4; task 9b5).

// orderLog records the order of pin installs and gate opens.
type orderLog struct{ seen []string }

type orderGate struct {
	*fakeGate
	o *orderLog
}

func (g orderGate) Open(ctx context.Context, c record.UUID) error {
	g.o.seen = append(g.o.seen, "open")
	return g.fakeGate.Open(ctx, c)
}

type orderPins struct {
	*testPins
	o *orderLog
}

func (p orderPins) SetPins(set record.UUID, pins []retention.Pin) error {
	p.o.seen = append(p.o.seen, "pins")
	return p.testPins.SetPins(set, pins)
}

// held brings set to B4.
func (w *world) held(set record.UUID) {
	w.t.Helper()
	w.start(set)
	if st, err := w.m.Advance(w.ctx); err != nil || st.Phase != "HELD" {
		w.t.Fatalf("advance: %+v %v", st, err)
	}
}

// R2: recovery installs every set's pins before it reopens admission. While
// they cannot be installed, Open fails and the gate that outlived the last
// machine stays closed.
func TestRecoverInstallsPinsBeforeTheReopen(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.held(set)
	w.pins = &testPins{fail: 1}
	opens := w.gate.opens
	if _, err := Open(w.ctx, w.m.log, w.config()); err == nil || !w.gate.closed || w.gate.opens != opens {
		t.Fatalf("open without pins: %v, gate closed %v, opens %d", err, w.gate.closed, w.gate.opens)
	}
	o := &orderLog{}
	cfg := w.config()
	cfg.Gate, cfg.Pins = orderGate{w.gate, o}, orderPins{w.pins, o}
	if _, err := Open(w.ctx, w.m.log, cfg); err != nil || w.gate.closed || !slices.Equal(o.seen, []string{"pins", "open"}) {
		t.Fatalf("open: %v, gate closed %v, order %v", err, w.gate.closed, o.seen)
	}
}

// R2: a restart abort that cannot be written still leaves the pins held, so
// retention trims nothing while the caller retries.
func TestRecoverHoldsPinsWithoutTheAbort(t *testing.T) {
	w := newWorld(t, 1)
	w.held(id(0x51))
	want := snapshotPins(w.pins.Pins())
	w.pins = &testPins{}
	w.log().f = &faultFile{File: w.log().f, failSync: 1}
	if _, err := Open(w.ctx, w.m.log, w.config()); !errors.Is(err, errFault) || !w.gate.closed {
		t.Fatalf("open: %v, gate closed %v", err, w.gate.closed)
	}
	if got := snapshotPins(w.pins.Pins()); got != want || want == 0 {
		t.Fatalf("%d pins after the failed open, want %d", got, want)
	}
}

// R3: an abort installs its pins before it reopens admission, and a failed
// install does not keep the pause.
func TestAbortTriesPinsBeforeTheReopen(t *testing.T) {
	for _, fail := range []int{0, 1} {
		w := newWorld(t, 1)
		set := id(0x51)
		w.held(set)
		o := &orderLog{}
		w.m.cfg.Gate, w.m.cfg.Pins = orderGate{w.gate, o}, orderPins{w.pins, o}
		w.pins.fail = fail
		_, err := w.m.Abort(w.ctx, set, snapshot.ReasonOperator)
		if errors.Is(err, errPins) != (fail > 0) || w.gate.closed || !slices.Equal(o.seen, []string{"pins", "open"}) {
			t.Fatalf("fail %d: %v, gate closed %v, order %v", fail, err, w.gate.closed, o.seen)
		}
	}
}

// R3: the driver retries failed pins before a pending reopen.
func TestServiceAdvanceTriesPinsBeforeTheReopen(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.held(set)
	if _, err := w.m.Abort(w.ctx, set, snapshot.ReasonOperator); err != nil {
		t.Fatal(err)
	}
	o := &orderLog{}
	s := &Service{m: w.m, now: w.config().Now, report: func(string, error) {}, lock: make(chan struct{}, 1), run: t.Context(),
		pins: orderPins{w.pins, o}, failed: map[record.UUID][]retention.Pin{set: nil}, views: map[record.UUID]view{}}
	w.m.cfg.Gate, w.m.reopen = orderGate{w.gate, o}, true
	if s.advance() || !slices.Equal(o.seen, []string{"pins", "open"}) {
		t.Fatalf("order %v", o.seen)
	}
}

// R4: an entry whose sync failed can be read back complete by the next
// process. What that process then acts on must survive a power loss.
func TestOpenLogSyncsWhatItReplays(t *testing.T) {
	sim := newSim(t, 1, vfs.Lose)
	l, err := OpenLog(t.Context(), sim, "barrier.log", stream(nodeA))
	if err != nil {
		t.Fatal(err)
	}
	l.f = &faultFile{File: l.f, failSync: 1}
	if _, err := l.Append(t.Context(), launch(nodeA), 24, []byte("body")); !errors.Is(err, errFault) {
		t.Fatalf("append: %v", err)
	}
	for _, step := range []func(){func() {}, sim.Crash} {
		step()
		if l, err = OpenLog(t.Context(), sim, "barrier.log", stream(nodeA)); err != nil || len(l.Entries()) != 1 {
			t.Fatalf("reopen: %v, %d entries, want 1", err, len(l.Entries()))
		}
	}
}

// syncFaultFS fails the next syncs of every file it opens.
type syncFaultFS struct {
	vfs.FS
	fail int
}

func (f *syncFaultFS) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	file, err := f.FS.Open(ctx, name, flags, mode)
	return &faultFile{File: file, failSync: f.fail}, err
}

// R4: a log whose replay cannot be synced does not open.
func TestOpenLogRefusesAnUnsyncedReplay(t *testing.T) {
	sim := newSim(t, 1, vfs.Lose)
	if _, err := OpenLog(t.Context(), sim, "barrier.log", stream(nodeA)); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenLog(t.Context(), &syncFaultFS{FS: sim, fail: 1}, "barrier.log", stream(nodeA)); !errors.Is(err, errFault) {
		t.Fatalf("open: %v", err)
	}
}
