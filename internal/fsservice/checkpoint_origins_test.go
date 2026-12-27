package fsservice

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// Split two independent disks at whole instance boundaries. Keep
// each origin's remaining streams beside its own suffix.
func archivedOrigins(t *testing.T) (TransactionRecovery, []int) {
	t.Helper()
	in, v, h := archiveView(t)
	m := look5cCheckpoint(h.Baseline()).Manifest
	meta := closure.Meta{Checkpoint: m.Checkpoint, Baseline: m.Baseline, Catalog: m.Catalog, Payload: m.Payload, Ledgers: m.Ledgers}
	in.Evidence.Archives = map[record.ArtifactRef][]byte{}
	in.Evidence.ArchiveThrough = map[record.OriginStream]uint64{}
	var indexes []int
	for _, s := range v.Streams {
		i := slices.IndexFunc(in.Evidence.Journals, func(j origintxn.Journal) bool { return j.Node == s.Stream.Origin })
		if i < 0 || len(s.Frames) < 2 || slices.Contains(indexes, i) {
			continue
		}
		refs, data := mixedArchiveInstances(t, v, s, 1)
		meta.Archive = append(meta.Archive, refs...)
		maps.Copy(in.Evidence.Archives, data)
		in.Evidence.ArchiveThrough[s.Stream] = 1
		j := &in.Evidence.Journals[i]
		j.Frames = slices.Clone(s.Frames)
		for _, other := range v.Streams {
			if other.Stream.Origin == j.Node && other.Stream != s.Stream {
				j.Frames = append(j.Frames, other.Frames...)
			}
		}
		indexes = append(indexes, i)
		if len(indexes) == 2 {
			break
		}
	}
	if len(indexes) != 2 {
		t.Fatal("need two independent archive sources")
	}
	cp, err := closure.CaptureMixed(v, meta, h.recovered.CheckpointFacts(v.Cut))
	if err != nil {
		t.Fatal(err)
	}
	in.Evidence.Checkpoint = &cp
	return in, indexes
}

func TestMixedCheckpointReplayOrigins(t *testing.T) {
	in, indexes := archivedOrigins(t)
	full, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	journals := slices.Clone(in.Evidence.Journals)
	in.Evidence.ReplayArchive = true
	for _, i := range indexes {
		in.Evidence.Journals[i].Frames = journals[i].Frames[1:]
	}
	got, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if got.Baseline() != full.Baseline() || !reflect.DeepEqual(got.images, full.images) ||
		!reflect.DeepEqual(got.recovered.Effects(), full.recovered.Effects()) {
		t.Fatal("reconstructed histories disagree")
	}
	for _, i := range indexes {
		j := &in.Evidence.Journals[i]
		if !reflect.DeepEqual(j.Frames, journals[i].Frames[1:]) {
			t.Fatal("caller suffix changed")
		}
		for _, bad := range [][][]byte{nil, journals[i].Frames, journals[i].Frames[2:]} {
			j.Frames = bad
			requireArchiveRefusal(t, in)
		}
		j.Frames = journals[i].Frames[1:]
	}
}
