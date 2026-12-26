package origintxn

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Compare the two independent checks on the same sealed view. A listed
// empty journal can carry an obligation even though it has no frame to archive.
func TestReviewMixedRetainedBoundaries(t *testing.T) {
	w := mixedWorld(t)
	v := mixedView(t, w)
	in := w.input(w.next(w.la, w.lb))
	in.OwnWrites, in.OthersWrites = true, true
	sealMixedView(t, v, in.Witnesses)
	r, err := Recover(in)
	if err != nil {
		t.Fatal(err)
	}
	var full, empty closure.Stream
	for _, s := range v.Streams {
		if full.Anchor == 0 || s.Through() > full.Through() {
			full = s
		}
		if s.Through() == 0 {
			empty = s
		}
	}
	if full.Through() < 2 || empty.Anchor != 1 {
		t.Fatal("need both an empty stream and one with two frames")
	}
	meta := mixedMeta()
	ref := meta.Baseline
	ref.Name = "first"
	first := record.ArchiveRef{Stream: full.Stream, First: 1, Last: full.Through() - 1, Artifact: ref}
	ref.Name = "last"
	last := record.ArchiveRef{Stream: full.Stream, FirstIndex: 1, LastIndex: 1, First: full.Through(), Last: full.Through(), Artifact: ref}
	meta.Archive = []record.ArchiveRef{first, last}
	meta.Pins = []record.RetentionPin{{Category: 1, Stream: full.Stream, From: 1}, {Category: 11, Stream: empty.Stream, From: 1}}
	checkRetainedVerdict(t, v, in, r, meta, "")
	meta.Archive[1].Last++
	checkRetainedVerdict(t, v, in, r, meta, closure.RuleArchive)
	meta.Archive = []record.ArchiveRef{{Stream: empty.Stream, First: 1, Last: 1, Artifact: ref}}
	checkRetainedVerdict(t, v, in, r, meta, closure.RuleArchive)
	meta.Archive = nil
	meta.Pins[1].Stream.Configuration[0] ^= 1
	checkRetainedVerdict(t, v, in, r, meta, closure.RulePins)
}

func checkRetainedVerdict(t *testing.T, v closure.View, in RecoverInput, r *Recovered, meta closure.Meta, want closure.Rule) {
	t.Helper()
	facts := r.CheckpointFacts(v.Cut)
	cp, err := closure.CaptureMixed(v, meta, facts)
	if want != "" {
		var refusal *closure.Refusal
		if !errors.As(err, &refusal) || refusal.Rule != want {
			t.Fatalf("capture should refuse under %s, got %v", want, err)
		}
		cp, err = closure.CaptureMixed(v, mixedMeta(), facts)
		cp.Manifest.Archive, cp.Manifest.Pins = meta.Archive, meta.Pins
	}
	if err != nil {
		t.Fatal(err)
	}
	raw, err := record.EncodeMixedClosureCheckpoint(cp)
	if err != nil {
		t.Fatal(err)
	}
	got, err := record.DecodeMixedClosureCheckpoint(raw)
	if err != nil {
		t.Fatal(err)
	}
	in.Checkpoint = &got
	recovered, err := Recover(in)
	if want == "" {
		if err != nil || recovered.Baseline() != r.Baseline() {
			t.Fatalf("closed interval and pin for empty stream: %v", err)
		}
	} else if !errors.Is(err, ErrContradiction) {
		t.Fatalf("capture refused under %s, recovery returned %v", want, err)
	}
}
