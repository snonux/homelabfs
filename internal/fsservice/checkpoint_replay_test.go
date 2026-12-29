package fsservice

import (
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// Keep the full witness independently of the bytes offered for replay.
// Include the sequencer's ledger on disk just as checkpointWitness does.
func replayJournal(t *testing.T) (TransactionRecovery, record.OriginStream, int) {
	t.Helper()
	return replayJournalOf(t, openTx(t, nil, nil))
}

// replayJournalOf is the same at the end of the present authority of f.
func replayJournalOf(t *testing.T, f *txFixture) (TransactionRecovery, record.OriginStream, int) {
	t.Helper()
	in, v, h := archiveViewOf(t, f)
	for _, s := range v.Streams {
		if len(s.Frames) < 7 {
			continue
		}
		i := slices.IndexFunc(in.Evidence.Journals, func(j origintxn.Journal) bool { return j.Node == s.Stream.Origin })
		if i < 0 {
			t.Fatal("missing journal")
		}
		j := &in.Evidence.Journals[i]
		j.Frames = append(ofEarlier(t, v.Authority, j.Frames), s.Frames...)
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

// ofEarlier are the frames of the authorities before a.
func ofEarlier(t *testing.T, a record.NormalAuthority, frames [][]byte) (out [][]byte) {
	t.Helper()
	for _, raw := range frames {
		ref, err := record.NormalReference(raw)
		if err != nil {
			t.Fatal(err)
		}
		if ref.Stream.Epoch < a.Volumes[0].Epoch {
			out = append(out, raw)
		}
	}
	return out
}

func TestMixedCheckpointReplayArchive(t *testing.T) {
	in, stream, i := replayJournal(t)
	replayArchived(t, in, stream, i, 0)
}

// The archives of a later authority stand for its journal alone: the one before it is read
// from the journals as ever.
func TestLaterCheckpointReplayArchive(t *testing.T) {
	f := openTx(t, nil, nil)
	if got := wait(t, f.Execute(f.request(7, fsapi.Link, one("d/f"), two("earlier"), txconformance.User, nil))); got.State != fsapi.Committed {
		t.Fatal(got)
	}
	checkpointAtEnd(t, f)
	in, stream, i := replayJournalOf(t, f)
	if n := len(in.Evidence.Predecessors); n != 2 || in.Evidence.Checkpoint.Manifest.Authority == in.Evidence.Witnesses[0].Authority {
		t.Fatalf("%d authorities, the checkpoint is of the first", n)
	}
	earlier := len(ofEarlier(t, in.Evidence.Predecessors[1], in.Evidence.Journals[i].Frames))
	replayArchived(t, in, stream, i, earlier)
	in.Evidence.ReplayArchive = true
	at := stream
	at.Epoch--
	in.Evidence.ArchiveThrough = map[record.OriginStream]uint64{at: 2}
	requireArchiveRefusal(t, in)
}

// replayArchived takes frames of the stream, which begins at start in the journal, from its
// archive.
func replayArchived(t *testing.T, in TransactionRecovery, stream record.OriginStream, i, start int) {
	t.Helper()
	full, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	fullFrames := in.Evidence.Journals[i].Frames
	in.Evidence.ReplayArchive = true
	for _, end := range []int{2, 4, 6} {
		in.Evidence.ArchiveThrough[stream] = uint64(end)
		j := &in.Evidence.Journals[i]
		j.Frames = slices.Concat(fullFrames[:start], fullFrames[start+end:])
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
