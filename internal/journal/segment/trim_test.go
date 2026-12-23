package segment

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Storage step S6 (T2): TrimClosed unlinks closed segments behind a SEAL
// floor only when the successor OPEN names it, and a trimmed journal
// reopens anchored at that floor.

// trimStream writes n records into a stream of several segments and
// returns it with its recovery.
func trimStream(t *testing.T, n int) (*vfs.Simulator, Stream, Recovery) {
	t.Helper()
	s := testStream(1)
	sim := simulator(t, vfs.Config{}, s)
	w := mustWriter(t, sim, s, testOptions(s))
	for range n {
		mustAppend(t, w, s)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := Recover(context.Background(), sim, s, RecoveryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Segments) < 4 {
		t.Fatalf("want at least 4 segments, got %d", len(r.Segments))
	}
	return sim, s, r
}

func segmentFiles(t *testing.T, b Backend, s Stream) []string {
	t.Helper()
	names, err := discover(context.Background(), b, s.Directory(), Limits{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, n := range names {
		out = append(out, n.base)
	}
	return out
}

func TestTrimClosedUnlinksThroughFloor(t *testing.T) {
	ctx := context.Background()
	sim, s, r := trimStream(t, 12)
	floor := *r.Segments[1].Seal
	var hits []string
	fail := func(name string) error { hits = append(hits, name); return nil }
	removed, err := TrimClosed(ctx, sim, s, Limits{}, floor, fail)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 2 || removed[0].Name != r.Segments[0].Name || removed[1].Name != r.Segments[1].Name {
		t.Fatalf("removed %+v", removed)
	}
	want := []string{"trim-before-unlink", "trim-unlinked", "trim-dir-synced", "trim-before-unlink", "trim-unlinked", "trim-dir-synced"}
	if !slices.Equal(hits, want) {
		t.Fatalf("hits %v", hits)
	}
	if _, err := Recover(ctx, sim, s, RecoveryOptions{}); err == nil {
		t.Fatal("unanchored recovery of a trimmed journal accepted")
	}
	anchored := RecoveryOptions{PreviousSeal: &floor, Trimmed: true}
	got, err := Recover(ctx, sim, s, anchored)
	if err != nil {
		t.Fatal(err)
	}
	if got.Segments[0].Open.First != floor.Position.Sequence+1 {
		t.Fatalf("first retained %d", got.Segments[0].Open.First)
	}
	if first, err := FirstRetained(ctx, sim, s, Limits{}); err != nil || first != floor.Position.Sequence+1 {
		t.Fatalf("FirstRetained %d %v", first, err)
	}
	again, err := TrimClosed(ctx, sim, s, Limits{}, floor, nil)
	if err != nil || len(again) != 0 {
		t.Fatalf("repeated trim: %v %v", again, err)
	}
}

// TestTrimClosedRefusals: a floor that is no SEAL on disk, a SEAL whose
// successor OPEN does not name it, and the newest SEAL with no successor
// unlink nothing.
func TestTrimClosedRefusals(t *testing.T) {
	ctx := context.Background()
	sim, s, r := trimStream(t, 12)
	before := segmentFiles(t, sim, s)
	inside := *r.Segments[1].Seal
	inside.Position.Sequence--
	forged := *r.Segments[1].Seal
	forged.SHA256[0] ^= 1
	zero := *r.Segments[1].Seal
	zero.Position.Sequence = 0
	for name, floor := range map[string]record.FrameRef{"inside": inside, "forged": forged, "zero": zero} {
		if _, err := TrimClosed(ctx, sim, s, Limits{}, floor, nil); err == nil {
			t.Fatalf("%s floor accepted", name)
		}
		if got := segmentFiles(t, sim, s); !slices.Equal(got, before) {
			t.Fatalf("%s floor unlinked %v", name, got)
		}
	}

	sealed, next := sealedStream(t, s, 12)
	files := segmentFiles(t, sealed, s)
	entries := readAll(t, sealed, s)
	last := entries[len(entries)-1].Reference
	if last.Position.Sequence != next-1 {
		t.Fatal("sealed stream does not end in its SEAL")
	}
	_, err := TrimClosed(ctx, sealed, s, Limits{}, last, nil)
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("newest SEAL without successor: %v", err)
	}
	if got := segmentFiles(t, sealed, s); !slices.Equal(got, files) {
		t.Fatalf("newest SEAL floor unlinked %v", got)
	}
}

// TestTrimLeftoversSkippedWhenAnchored: a trim cut short after its first
// unlink leaves closed segments at or below the floor; anchored recovery
// with Trimmed skips them, without Trimmed it refuses.
func TestTrimLeftoversSkippedWhenAnchored(t *testing.T) {
	ctx := context.Background()
	sim, s, r := trimStream(t, 12)
	floor := *r.Segments[2].Seal
	stop := errors.New("crash")
	removed, err := TrimClosed(ctx, sim, s, Limits{}, floor, func(name string) error {
		if name == "trim-dir-synced" {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || len(removed) != 1 {
		t.Fatalf("cut short: %v %v", removed, err)
	}
	if _, err := Recover(ctx, sim, s, RecoveryOptions{PreviousSeal: &floor}); err == nil {
		t.Fatal("leftover segments accepted without Trimmed")
	}
	got, err := Recover(ctx, sim, s, RecoveryOptions{PreviousSeal: &floor, Trimmed: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Segments[0].Open.First != floor.Position.Sequence+1 {
		t.Fatalf("first retained %d", got.Segments[0].Open.First)
	}
	// A floor inside a retained segment straddles it.
	mid := *r.Segments[2].Seal
	mid.Position.Sequence--
	if _, err := Recover(ctx, sim, s, RecoveryOptions{PreviousSeal: &mid, Trimmed: true}); err == nil {
		t.Fatal("straddling anchor accepted")
	}
	removed, err = TrimClosed(ctx, sim, s, Limits{}, floor, nil)
	if err != nil || len(removed) != 2 {
		t.Fatalf("finishing trim: %v %v", removed, err)
	}
}

// TestWriterReleased: the writer stops counting the frames, bytes and
// segments a trim removed.
func TestWriterReleased(t *testing.T) {
	ctx := context.Background()
	s := testStream(1)
	sim := simulator(t, vfs.Config{}, s)
	w := mustWriter(t, sim, s, testOptions(s))
	for range 12 {
		mustAppend(t, w, s)
	}
	if err := w.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	r, err := Recover(ctx, sim, s, RecoveryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	before := w.Usage()
	floor := *r.Segments[1].Seal
	removed, err := TrimClosed(ctx, sim, s, Limits{}, floor, nil)
	if err != nil {
		t.Fatal(err)
	}
	w.Released(removed)
	after := w.Usage()
	if after.Segments != before.Segments-2 || after.Frames != before.Frames-int64(floor.Position.Sequence) || after.Bytes != before.Bytes-removed[0].Size-removed[1].Size {
		t.Fatalf("usage before %+v after %+v", before, after)
	}
	mustAppend(t, w, s)
	if err := w.Flush(ctx); err != nil {
		t.Fatal(err)
	}
}

// TestWriterCountsLeftovers: files below the anchor count in the usage and
// against the limits, as in every discovery, until a trim unlinks them.
func TestWriterCountsLeftovers(t *testing.T) {
	ctx := context.Background()
	sim, s, r := trimStream(t, 12)
	floor := *r.Segments[1].Seal
	var bytes int64
	for _, seg := range r.Segments {
		bytes += seg.Size
	}
	o := testOptionsFrom(s, 100)
	o.Recovery.PreviousSeal, o.Recovery.Trimmed = &floor, true
	o.Recovery.Limits.Segments = len(r.Segments)
	// Leftovers that leave no room for a SEAL do not refuse the start.
	tight := o
	tight.Recovery.Limits.Bytes = bytes + 1
	if err := mustWriter(t, sim, s, tight).Close(); err != nil {
		t.Fatal(err)
	}
	w := mustWriter(t, sim, s, o)
	if u := w.Usage(); u.Segments != len(r.Segments) || u.Bytes != bytes {
		t.Fatalf("usage %+v, on disk %d files of %d bytes", u, len(r.Segments), bytes)
	}
	var err error
	for i := 0; err == nil && i < 100; i++ {
		_, err = w.Append(ctx, testRecord(s))
	}
	if !errors.Is(err, ErrLimit) || len(segmentFiles(t, sim, s)) != len(r.Segments) {
		t.Fatalf("append at the limit: %v, files %v", err, segmentFiles(t, sim, s))
	}
	before := w.Usage()
	removed, err := TrimClosed(ctx, sim, s, o.Recovery.Limits, floor, nil)
	if err != nil || len(removed) != 2 {
		t.Fatalf("trim: %v %v", removed, err)
	}
	w.Released(removed)
	if u := w.Usage(); u.Segments != before.Segments-2 || u.Bytes != before.Bytes-removed[0].Size-removed[1].Size || u.Frames != before.Frames {
		t.Fatalf("usage before %+v after %+v", before, u)
	}
	mustAppend(t, w, s)
}

// TestSegmentUnlinksAreTrimAndAbandonedOnly (S6, plan 6.1): the only
// unlinks of journal files in this package are TrimClosed's, behind a
// verified floor, and recovery's removal of an abandoned rotation file. The
// v3 source unlinks only superseded anchors, which are not journal bytes.
func TestSegmentUnlinksAreTrimAndAbandonedOnly(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"trim.go": 1, "recovery.go": 1, "origin_source_compact.go": 1}
	got := map[string]int{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(raw), ".Unlink("); n != 0 {
			got[name] = n
		}
	}
	if !maps.Equal(got, want) {
		t.Fatalf("unlinks %v, want %v", got, want)
	}
}

// callRecorder records the unlinks and directory syncs a trim makes.
type callRecorder struct {
	Backend
	calls []string
}

func (c *callRecorder) Unlink(ctx context.Context, p string) error {
	c.calls = append(c.calls, "unlink "+filepath.Base(p))
	return c.Backend.Unlink(ctx, p)
}

func (c *callRecorder) SyncDir(ctx context.Context, p string) error {
	c.calls = append(c.calls, "syncdir")
	return c.Backend.SyncDir(ctx, p)
}

// TestTrimClosedSyncsAfterEachUnlink (S6, plan 4 item 2; review k55s6
// round 1 point 3, mutant T03): T2 unlinks the oldest segment first and
// syncs the directory after each unlink, before the next, so a power cut
// never makes a later unlink durable without an earlier one.
func TestTrimClosedSyncsAfterEachUnlink(t *testing.T) {
	sim, s, r := trimStream(t, 12)
	rec := &callRecorder{Backend: sim}
	if _, err := TrimClosed(context.Background(), rec, s, Limits{}, *r.Segments[2].Seal, nil); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, seg := range r.Segments[:3] {
		want = append(want, "unlink "+filepath.Base(seg.Name), "syncdir")
	}
	if !slices.Equal(rec.calls, want) {
		t.Fatalf("backend calls %q, want %q", rec.calls, want)
	}
}
