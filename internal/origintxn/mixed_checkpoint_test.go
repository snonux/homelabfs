package origintxn

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Slice 5c of r15 (part 10 of the transactions, items 4 and 5): a checkpoint of a
// mixed chain, and a recovery that starts at it.

func mixedMeta() closure.Meta {
	var id record.UUID
	id[0] = 1
	return closure.Meta{Checkpoint: id, Baseline: record.ArtifactRef{Name: "baseline", Length: 1, SHA256: record.Hash{0xb0}, ChunkSize: record.ClosureChunkSize, ChunkRoot: record.Hash{0xb1}},
		Catalog: record.Hash{0xc0}, Payload: record.Hash{0xd0}, Ledgers: record.Hash{0xe0}}
}

// mixedView is the durable history of w as a capture sees it, at the last selected slot.
// A's frames live in the sequencer; the origins' in their journals.
func mixedView(t *testing.T, w *world) closure.View {
	t.Helper()
	recovery, graph, err := w.seq.Graph()
	if err != nil || recovery.Selected == nil {
		t.Fatalf("graph: %v", err)
	}
	v := closure.View{Authority: w.a, Cut: *recovery.Selected}
	by := map[record.OriginStream][][]byte{}
	add := func(raw []byte) {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		by[r.Stream] = append(by[r.Stream], raw)
	}
	for _, raw := range graph {
		add(raw)
	}
	for _, l := range w.nodes() {
		for _, raw := range w.logs[l].durable {
			add(raw)
		}
	}
	for _, n := range w.a.Admitted {
		for _, vol := range w.a.Volumes {
			s := w.journals(n, vol.Volume)
			frames := uniqueFrames(by[s])
			slices.SortFunc(frames, func(a, b []byte) int {
				ra, _ := record.DecodeNormal(a)
				rb, _ := record.DecodeNormal(b)
				return int(ra.Sequence) - int(rb.Sequence)
			})
			v.Streams = append(v.Streams, closure.Stream{Stream: s, Anchor: 1, Frames: frames})
		}
	}
	return v
}

func uniqueFrames(in [][]byte) [][]byte {
	seen := map[string]bool{}
	var out [][]byte
	for _, raw := range in {
		if seen[string(raw)] {
			continue
		}
		seen[string(raw)] = true
		out = append(out, raw)
	}
	return out
}

func mixedWorld(t *testing.T) *world {
	t.Helper()
	w, _ := orderedWorld(t)
	w.ready(w.lw)
	w.settle()
	w.submit(w.lw, 1)
	w.settle()
	return w
}

func mixedRecover(t *testing.T, w *world) (*Recovered, RecoverInput) {
	t.Helper()
	v := mixedView(t, w)
	w.crash(w.la)
	in := w.input(w.next(w.la, w.lb))
	in.OwnWrites, in.OthersWrites = true, true
	sealMixedView(t, v, in.Witnesses)
	r, err := Recover(in)
	if err != nil {
		t.Fatalf("recover the mixed chain: %v", err)
	}
	return r, in
}

// A capture of a finished mixed chain maps every slot, phase grants included, and
// carries what a recovery from it needs. Ordinary capture must still refuse it.
func TestCaptureCarriesAMixedChain(t *testing.T) {
	w := mixedWorld(t)
	v := mixedView(t, w)
	if _, err := closure.Capture(v, mixedMeta()); err == nil {
		t.Fatal("ordinary capture emitted a mixed chain without the 3.5 envelope")
	}
	r, _ := mixedRecover(t, w)
	mixed, err := closure.CaptureMixed(v, mixedMeta(), r.CheckpointFacts(v.Cut))
	m := mixed.Manifest
	if err != nil {
		t.Fatalf("a capture of a mixed chain: %v", err)
	}
	if m.Cut != v.Cut || len(m.Slots) != int(v.Cut.Slot.Serial) {
		t.Fatalf("cut %+v, %d slots", m.Cut, len(m.Slots))
	}
	phase := 0
	for _, s := range m.Slots {
		if s.Grant.Kind != record.NormalGrantKind {
			phase++
		}
	}
	if phase == 0 {
		t.Fatal("the chain has no phase slot")
	}
}

// A capture inside a run is refused: a run holds the closure until it ends.
func TestCaptureInsideARunIsRefused(t *testing.T) {
	w, _ := orderedWorld(t)
	w.ready(w.lw)
	w.settle()
	w.submit(w.lw, 1) // issued, not settled: the run is open
	_, err := closure.CaptureMixed(mixedView(t, w), mixedMeta(), record.MixedChain{})
	if err == nil {
		t.Fatal("captured inside a run")
	}
	if !strings.Contains(err.Error(), "run") && !strings.Contains(err.Error(), "phase") {
		t.Fatalf("inside a run: %v", err)
	}
}

// A mixed capture is HFSNOBJ 3.5 and carries the history digest, the answers and the
// open transactions. A 3.0 object of the same chain is no 5c checkpoint.
func TestAMixedCheckpointIsVersion35(t *testing.T) {
	w := mixedWorld(t)
	v := mixedView(t, w)
	r, _ := mixedRecover(t, w)
	meta := mixedMeta()
	meta.History = r.Baseline()
	mixed, err := closure.CaptureMixed(v, meta, r.CheckpointFacts(v.Cut))
	if err != nil {
		t.Fatalf("mixed capture: %v", err)
	}
	raw, err := record.EncodeMixedClosureCheckpoint(mixed)
	if err != nil {
		t.Fatal(err)
	}
	if raw[11] != 5 {
		t.Fatalf("minor %d, want 5", raw[11])
	}
	if _, err := record.DecodeClosureCheckpoint(raw); err == nil {
		t.Fatal("a 3.0 reader took a 5c checkpoint")
	}
	back, err := record.DecodeMixedClosureCheckpoint(raw)
	if err != nil || back.Mixed.History != r.Baseline() || back.Mixed.Place != mixed.Manifest.Cut {
		t.Fatalf("round trip: %v %+v", err, back.Mixed)
	}
	if _, err := record.DecodeClosureCheckpoint(raw); err == nil {
		t.Fatal("a 3.0 reader took the mixed object")
	}
}

// A checkpoint of a build before 5c is no base for a recovery of a mixed chain.
func TestACheckpointBefore5cIsNoMixedBase(t *testing.T) {
	w := mixedWorld(t)
	v := mixedView(t, w)
	r, in := mixedRecover(t, w)
	mixed, err := closure.CaptureMixed(v, mixedMeta(), r.CheckpointFacts(v.Cut))
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	in.Checkpoint = &record.MixedClosureCheckpoint{Manifest: mixed.Manifest}
	_, err = Recover(in)
	if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "before 5c") {
		t.Fatalf("a 3.0 checkpoint as mixed base: %v", err)
	}
}

// A recovery that is offered a proven 5c checkpoint has the same history as one that
// reads from the first baseline.
func TestRecoveryFromAMixedCheckpoint(t *testing.T) {
	w := mixedWorld(t)
	v := mixedView(t, w)
	full, in := mixedRecover(t, w)
	meta := mixedMeta()
	meta.History = full.Baseline()
	mixed, err := closure.CaptureMixed(v, meta, full.CheckpointFacts(v.Cut))
	if err != nil {
		t.Fatalf("mixed capture: %v", err)
	}
	in.Checkpoint = &mixed
	got, err := Recover(in)
	if err != nil {
		t.Fatalf("from the checkpoint: %v", err)
	}
	if got.Baseline() != full.Baseline() || got.Generation() != full.Generation() || len(got.Effects()) != len(full.Effects()) {
		t.Fatalf("from checkpoint baseline %x generation %d effects %d; full %x %d %d",
			got.Baseline(), got.Generation(), len(got.Effects()), full.Baseline(), full.Generation(), len(full.Effects()))
	}
}

// Negative: a checkpoint whose history digest is not the recovered one is refused.
func TestAMixedCheckpointOfAnotherHistoryIsRefused(t *testing.T) {
	w := mixedWorld(t)
	v := mixedView(t, w)
	full, in := mixedRecover(t, w)
	meta := mixedMeta()
	meta.History = full.Baseline()
	mixed, err := closure.CaptureMixed(v, meta, full.CheckpointFacts(v.Cut))
	if err != nil {
		t.Fatal(err)
	}
	mixed.Mixed.History[0] ^= 0xff
	in.Checkpoint = &mixed
	if _, err := Recover(in); !errors.Is(err, ErrContradiction) {
		t.Fatalf("another history: %v", err)
	}
}

// The usual simulator witnesses contain only slot evidence. For a checkpoint
// the holder has synced its acceptance frames too. Include the whole durable
// stream and check every frame in the original witness against it.
func sealMixedView(t *testing.T, v closure.View, witnesses []Witness) {
	t.Helper()
	for i := range witnesses {
		disk := &witnesses[i].Disk
		for _, s := range v.Streams {
			if s.Stream.Origin != disk.Node || len(s.Frames) == 0 {
				continue
			}
			idx := slices.IndexFunc(disk.Ends, func(e selection.End) bool { return e.Stream == s.Stream })
			if idx < 0 {
				idx = len(disk.Ends)
				disk.Ends = append(disk.Ends, selection.End{Stream: s.Stream, First: 1, Frames: map[uint64]record.NormalRef{}})
			}
			e := &disk.Ends[idx]
			for _, raw := range s.Frames {
				ref, err := record.NormalReference(raw)
				if err != nil {
					t.Fatal(err)
				}
				if got, ok := e.Frames[ref.Sequence]; ok && got != ref {
					t.Fatal("capture differs from sealed journal")
				}
				e.Frames[ref.Sequence] = ref
				e.Through = max(e.Through, ref.Sequence)
			}
		}
	}
}
