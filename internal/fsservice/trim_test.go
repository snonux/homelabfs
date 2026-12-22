package fsservice

import (
	"errors"
	"io"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// TestTrimDefaults (S6, B6, B7): Trim is off by default and needs Reuse;
// with Trim on, unset segment and window sizes default to 8 MiB segments
// and a 512 MiB retained journal; explicit values are kept.
func TestTrimDefaults(t *testing.T) {
	f := &fixture{t: t, backend: "os", counter: 40000, base: t.TempDir()}
	setupIn(t, f)
	fixtureConfig := func(string) Config {
		c := f.c
		c.Segment.MaximumBytes, c.Segment.Recovery.Limits.Bytes = 0, 0
		return c
	}
	off := fixtureConfig("sim")
	if off.Storage.Trim {
		t.Fatal("Trim on by default")
	}
	if err := configure(&off); err != nil {
		t.Fatal(err)
	}
	if off.Segment.MaximumBytes != 16<<20 || off.Segment.Recovery.Limits.Bytes != 0 {
		t.Fatalf("Trim off: segment %d, window %d", off.Segment.MaximumBytes, off.Segment.Recovery.Limits.Bytes)
	}
	alone := fixtureConfig("sim")
	alone.Storage.Trim = true
	if err := configure(&alone); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("Trim without Reuse: %v", err)
	}
	on := fixtureConfig("sim")
	on.Storage.Reuse, on.Storage.Trim = true, true
	if err := configure(&on); err != nil {
		t.Fatal(err)
	}
	if on.Segment.MaximumBytes != 8<<20 || on.Segment.Recovery.Limits.Bytes != 512<<20 {
		t.Fatalf("Trim on: segment %d, window %d", on.Segment.MaximumBytes, on.Segment.Recovery.Limits.Bytes)
	}
	set := fixtureConfig("sim")
	set.Storage.Reuse, set.Storage.Trim = true, true
	set.Segment.MaximumBytes, set.Segment.Recovery.Limits.Bytes = 1<<20, 64<<20
	if err := configure(&set); err != nil || set.Segment.MaximumBytes != 1<<20 || set.Segment.Recovery.Limits.Bytes != 64<<20 {
		t.Fatalf("explicit sizes changed: %d %d %v", set.Segment.MaximumBytes, set.Segment.Recovery.Limits.Bytes, err)
	}
}

// TestTrimDropsOperationIDs (S6, B4 and B5; review k55s6 round 1 point 5):
// once the window passes a frame, syncWindow drops its operation ID from
// the service's issued IDs (s.ids), as DropTo drops it from the applied
// history's seen identities. A retry with that ID is then no longer
// refused at issue and reaches the store, whose per-kind preconditions
// refuse it (apply's TestDuplicateAfterTheWindowIsRefused).
func TestTrimDropsOperationIDs(t *testing.T) {
	f := setup(t, "sim")
	f.c.Storage.Reuse, f.c.Storage.Trim = true, true
	f.c.Storage.IntervalBytes = 1 << 10
	f.c.Segment.MaximumBytes = 4 << 10
	f.start()
	h := f.create(f.c.Storage.Root, "window").Handle
	f.writeCommit(h, 0)
	// The operation IDs of the frames journaled so far.
	first := map[fsapi.UUID]uint64{}
	r, err := segment.OpenReader(t.Context(), f.c.Source, f.c.Stream, segment.RecoveryOptions{}, record.Position{Volume: uid(1), Generation: uid(2), Configuration: uid(3), Epoch: 1, Sequence: 1})
	if err != nil {
		t.Fatal(err)
	}
	for {
		e, err := r.Next(t.Context())
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if f.service.ids[e.Record.Header.Operation] {
			first[e.Record.Header.Operation] = e.Reference.Position.Sequence
		}
	}
	_ = r.Close()
	if len(first) == 0 {
		t.Fatal("fixture: no journaled operation ID issued")
	}
	for i := 1; i <= 300; i++ {
		f.writeCommit(h, i)
	}
	st := f.service.Trim()
	if st.Trims == 0 || st.Window == 0 {
		t.Fatalf("no trim: %+v", st)
	}
	f.writeCommit(h, 301) // the worker syncs the window before a journal command
	var kept []fsapi.UUID
	for id, seq := range first {
		if seq > st.Window {
			t.Fatalf("fixture: frame %d above the window %d", seq, st.Window)
		}
		// The create's ID stays: its reservation file carries it, and a
		// restart reads it back from there (task q65).
		if f.service.ids[id] && !f.service.reserved[id] {
			kept = append(kept, id)
		}
	}
	if len(f.service.reserved) != 1 {
		t.Fatalf("%d reservation IDs, want the create's", len(f.service.reserved))
	}
	if len(kept) != 0 {
		t.Fatalf("%d of %d early operation IDs kept after the window passed them (window %d)", len(kept), len(first), f.service.Trim().Window)
	}
}
