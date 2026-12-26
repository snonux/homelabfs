package fsservice

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// The first two archives of one source each hold two frames. The other
// source rolls after one frame, so the two requested ends cannot trade places.
func reviewR15Archives(t *testing.T) (origintxn.RecoverInput, record.ArchiveRef, record.ArchiveRef, record.ArchiveRef) {
	t.Helper()
	in, v, h := archiveView(t)
	var a, b closure.Stream
	for _, s := range v.Streams {
		if len(s.Frames) > len(a.Frames) {
			b, a = a, s
		} else if len(s.Frames) > len(b.Frames) {
			b = s
		}
	}
	if len(a.Frames) < 5 || len(b.Frames) < 2 {
		t.Fatalf("need two streams, got %d and %d frames", len(a.Frames), len(b.Frames))
	}
	a.Frames = a.Frames[:5]
	pair, raw := mixedArchiveInstances(t, v, a, 2)
	single, data := mixedArchive(t, v, b)
	if len(pair) != 2 || pair[0].Last != 2 || pair[1].Last != 4 || single.Last != 1 || single.Stream == pair[0].Stream {
		t.Fatal("unexpected archive layout")
	}
	raw[single.Artifact] = data
	m := look5cCheckpoint(h.Baseline()).Manifest
	meta := closure.Meta{Checkpoint: m.Checkpoint, Baseline: m.Baseline, Catalog: m.Catalog, Payload: m.Payload, Ledgers: m.Ledgers,
		Archive: []record.ArchiveRef{pair[1], single, pair[0]}}
	cp, err := closure.CaptureMixed(v, meta, h.recovered.CheckpointFacts(v.Cut))
	if err != nil {
		t.Fatal(err)
	}
	ev := in.Evidence
	ev.Checkpoint, ev.Archives = &cp, raw
	return ev, pair[0], pair[1], single
}

func TestReviewR15CoverageSeparateEnds(t *testing.T) {
	in, a, _, b := reviewR15Archives(t)
	in.ArchiveThrough = map[record.OriginStream]uint64{a.Stream: 4, b.Stream: 1}
	if _, err := origintxn.Recover(in); err != nil {
		t.Fatalf("independent boundaries: %v", err)
	}
	for _, request := range []map[record.OriginStream]uint64{
		{a.Stream: 1, b.Stream: 1}, // an actual boundary, but only on b
		{a.Stream: 2, b.Stream: 2}, // only a has this instance
		{a.Stream: 1, b.Stream: 4}, // correct aggregate and count, swapped sources
	} {
		in.ArchiveThrough = request
		if got, err := origintxn.Recover(in); got != nil || !errors.Is(err, origintxn.ErrContradiction) {
			t.Fatalf("accepted %v: %v", request, err)
		}
	}
}

func TestReviewR15CoverageAllListedBytes(t *testing.T) {
	in, a, later, b := reviewR15Archives(t)
	in.ArchiveThrough = map[record.OriginStream]uint64{a.Stream: 2}
	if _, err := origintxn.Recover(in); err != nil {
		t.Fatal(err)
	}
	for _, x := range []record.ArchiveRef{later, b} {
		trial := in
		trial.Archives = maps.Clone(in.Archives)
		raw := slices.Clone(trial.Archives[x.Artifact])
		raw[len(raw)-1] ^= 1
		trial.Archives[x.Artifact] = raw
		if got, err := origintxn.Recover(trial); got != nil || !errors.Is(err, origintxn.ErrContradiction) {
			t.Fatalf("ignored bytes outside requested prefix %s: %v", x.Artifact.Name, err)
		}
	}
}

func TestReviewR15CoverageNeedsOwnEnd(t *testing.T) {
	in, a, _, b := reviewR15Archives(t)
	in.ArchiveThrough = map[record.OriginStream]uint64{a.Stream: 4, b.Stream: 1}
	if _, err := origintxn.Recover(in); err != nil {
		t.Fatal(err)
	}
	for i := range in.Witnesses {
		d := &in.Witnesses[i].Disk
		if d.Node != b.Stream.Origin {
			continue
		}
		for j, end := range d.Ends {
			if end.Stream != b.Stream {
				continue
			}
			d.Ends = slices.Delete(slices.Clone(d.Ends), j, j+1)
			if got, err := origintxn.Recover(in); got != nil || err == nil {
				t.Fatal("archives replaced their own sealed journal end")
			}
			return
		}
	}
	t.Fatal("missing original sealed end")
}
