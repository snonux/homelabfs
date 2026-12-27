package fsservice

import (
	"maps"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

func reviewSplitHistory(t *testing.T) (TransactionRecovery, []int) {
	t.Helper()
	in, indexes := archivedOrigins(t)
	in.Evidence.ReplayArchive = true
	for _, i := range indexes {
		j := &in.Evidence.Journals[i]
		j.Frames = j.Frames[1:]
	}
	if _, err := RecoverTransactions(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	return in, indexes
}

func TestReviewArchiveOriginsDiskProof(t *testing.T) {
	in, indexes := reviewSplitHistory(t)
	a := in.Evidence.Predecessors[0]
	for _, idx := range indexes {
		j := in.Evidence.Journals[idx]
		k := slices.IndexFunc(in.Evidence.Witnesses, func(w origintxn.Witness) bool {
			return w.Disk.Node == j.Node && w.Authority == in.Evidence.Checkpoint.Manifest.Authority
		})
		if k < 0 {
			t.Fatal("no disk witness for a replayed origin")
		}
		trial := in
		trial.Evidence.Witnesses = append(slices.Clone(in.Evidence.Witnesses), in.Evidence.Witnesses[k])
		requireArchiveRefusal(t, trial)
		trial.Evidence.Witnesses = slices.Clone(in.Evidence.Witnesses)
		trial.Evidence.Witnesses[k].Disk.Mark = "incomplete"
		requireArchiveRefusal(t, trial)
		trial.Evidence.Witnesses[k] = in.Evidence.Witnesses[k]
		trial.Evidence.Witnesses[k].Authority[0] ^= 1
		requireArchiveRefusal(t, trial)

		// The memory holder still offers the exact missing suffix.
		holder := a.Sequencer
		if j.Node == holder.Node {
			holder = a.OwnerPartner
		}
		trial = in
		held := origintxn.Equivalent{Missing: j.Node, Holder: holder, Authority: in.Evidence.Checkpoint.Manifest.Authority, Frames: j.Frames}
		trial.Evidence.Equivalents = append(slices.Clone(in.Evidence.Equivalents), held)
		trial.Evidence.Journals = slices.Clone(in.Evidence.Journals)
		trial.Evidence.Journals[idx].Frames = j.Frames[1:]
		requireArchiveRefusal(t, trial)
	}
}

// Neither success at joining the prefixes nor an untouched matching
// witness removes any of the later checkpoint checks.
func TestReviewArchiveOriginsCheckpoint(t *testing.T) {
	in, _ := reviewSplitHistory(t)
	cp := *in.Evidence.Checkpoint
	trial := in
	trial.Evidence.Archives = maps.Clone(in.Evidence.Archives)
	trial.Evidence.Archives[record.ArtifactRef{}] = []byte{1}
	requireArchiveRefusal(t, trial)
	trial = in
	cp.Mixed.Highest = slices.Clone(cp.Mixed.Highest)
	cp.Mixed.Highest[0].Serial++
	if _, err := record.EncodeMixedClosureCheckpoint(cp); err != nil {
		t.Fatalf("changed facts must still encode, %v", err)
	}
	trial.Evidence.Checkpoint = &cp
	requireArchiveRefusal(t, trial)
	for _, a := range in.Evidence.Checkpoint.Manifest.Archive {
		if a.First > in.Evidence.ArchiveThrough[a.Stream] {
			trial = in
			trial.Evidence.Archives = maps.Clone(in.Evidence.Archives)
			raw := trial.Evidence.Archives[a.Artifact]
			trial.Evidence.Archives[a.Artifact] = raw[:len(raw)-1]
			requireArchiveRefusal(t, trial)
			return
		}
	}
	t.Fatal("need a listed archive after a replayed prefix")
}
