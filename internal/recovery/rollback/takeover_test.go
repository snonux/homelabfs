package rollback

import (
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
)

// A takeover has reserved the volume and can never end, as with an etcd that was restored from the middle of it. The plan wants it by name, and then
// L2 takes its reservation. It made no new directories, so no more statements are wanted.
func TestATakeoverThatCanNeverEnd(t *testing.T) {
	w := newWorld(t)
	controller := must[*coord.MemoryClient](t)(w.memory.Connect(coord.Controller))
	policy := must[coord.Snapshot](t)(w.etcd.GetPolicy(t.Context()))
	grant := must[coord.Allocation](t)(w.etcd.GetGrant(t.Context(), id(5)))
	x := must[coord.AttemptRecord](t)(controller.Reserve(t.Context(), coord.ReserveRequest{Attempt: id(80), Controller: coord.Launch{Node: id(4), Incarnation: id(33)}, Trigger: coord.TriggerSequencer,
		Members: []coord.MemberRevision{{Volume: id(5), Revision: grant.Revision}}, Predecessors: []string{hexOf(hashOf(t, w.set))}, PolicyRevision: policy.Revision}))

	_, err := MakePlan(t.Context(), w.etcd, w.in)
	wants(t, "without its name", err, coord.ErrRediscover)
	_, err = MakePlan(t.Context(), w.etcd, w.input(id(60), id(80), id(81)))
	wants(t, "with the name of nothing", err, fsapi.NotFound)

	w.in = w.input(id(60), id(80))
	a := w.approved(w.in)
	must[Progress](t)(w.ends(a, nil))
	if got, old := must[coord.Allocation](t)(w.etcd.GetGrant(t.Context(), id(5))).Grant.History.Epoch, x.Attempt.Reserved[0].History.Epoch; got <= old {
		t.Errorf("epoch %d, and the takeover has %d", got, old)
	}
	w.over(a)
}

// The answers and IDs of transactions are in no checkpoint that a rollback reads.
func TestNoRollbackOfAVolumeWithTransactions(t *testing.T) {
	a := newWorld(t).set
	a.ManifestSHA256 = record.RunsManifest()
	_, err := nextview.Restored(t.Context(), a, baseline.Baseline{}, logicalview.Limits{})
	wants(t, "a set with transactions", err, nextview.ErrTransactions)
}
