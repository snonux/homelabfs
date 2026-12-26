package fsservice

import (
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// Keep the full witness independently of the bytes offered for replay.
// Include the sequencer's ledger on disk just as checkpointWitness does.
func replayJournal(t *testing.T) (TransactionRecovery, record.OriginStream, int) {
	t.Helper()
	in, v, h := archiveView(t)
	for _, s := range v.Streams {
		if len(s.Frames) < 7 {
			continue
		}
		i := slices.IndexFunc(in.Evidence.Journals, func(j origintxn.Journal) bool { return j.Node == s.Stream.Origin })
		if i < 0 {
			t.Fatal("missing journal")
		}
		j := &in.Evidence.Journals[i]
		j.Frames = slices.Clone(s.Frames)
		for _, other := range v.Streams {
			if other.Stream.Origin == j.Node && other.Stream != s.Stream {
				j.Frames = append(j.Frames, other.Frames...)
			}
		}
		refs, data := mixedArchiveInstances(t, v, s, 2)
		m := look5cCheckpoint(h.Baseline()).Manifest
		meta := closure.Meta{Checkpoint: m.Checkpoint, Baseline: m.Baseline, Catalog: m.Catalog, Payload: m.Payload, Ledgers: m.Ledgers, Archive: refs}
		cp, err := closure.CaptureMixed(v, meta, h.recovered.CheckpointFacts(v.Cut))
		if err != nil {
			t.Fatal(err)
		}
		in.Evidence.Checkpoint, in.Evidence.Archives = &cp, data
		in.Evidence.ArchiveThrough = map[record.OriginStream]uint64{s.Stream: 4}
		return in, s.Stream, i
	}
	t.Fatal("missing long stream")
	return in, record.OriginStream{}, 0
}

func TestMixedCheckpointReplayArchive(t *testing.T) {
	in, stream, i := replayJournal(t)
	full, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	fullFrames := in.Evidence.Journals[i].Frames
	in.Evidence.ReplayArchive = true
	for _, end := range []int{2, 4, 6} {
		in.Evidence.ArchiveThrough[stream] = uint64(end)
		j := &in.Evidence.Journals[i]
		j.Frames = fullFrames[end:]
		before := slices.Clone(j.Frames)
		got, err := RecoverTransactions(t.Context(), in)
		if err != nil {
			t.Fatalf("through %d: %v", end, err)
		}
		if got.Baseline() != full.Baseline() || !reflect.DeepEqual(got.images, full.images) ||
			!reflect.DeepEqual(got.recovered.Effects(), full.recovered.Effects()) {
			t.Fatalf("through %d: replay differs", end)
		}
		if !reflect.DeepEqual(j.Frames, before) {
			t.Fatal("caller journal changed")
		}
	}
}

func TestMixedCheckpointReplayRefusesOverlapAndHoles(t *testing.T) {
	in, stream, i := replayJournal(t)
	in.Evidence.ReplayArchive = true
	j := &in.Evidence.Journals[i]
	full := j.Frames
	for name, frames := range map[string][][]byte{
		"overlap": full, "short overlap": full[3:], "first hole": full[5:],
		"missing": nil, "duplicate": slices.Concat(full[4:5], full[4:]),
		"reordered": slices.Concat(full[5:6], full[4:5], full[6:]),
	} {
		t.Run(name, func(t *testing.T) {
			j.Frames = frames
			requireArchiveRefusal(t, in)
		})
	}
	j.Frames = full[4:]
	for _, request := range []map[record.OriginStream]uint64{nil, {}, {stream: 0}, {stream: 3}, {stream: 4, {}: 1}} {
		in.Evidence.ArchiveThrough = request
		requireArchiveRefusal(t, in)
	}
}
