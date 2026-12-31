package rollback

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// A takeover that never ended is named twice (--supersede TK --supersede TK) beside a rollback that is given up. The new directory of C of that
// rollback has no statement. C has no launch in etcd, so only the count of the statements finds it.
func TestRv2ATakeoverNamedTwice(t *testing.T) {
	w := newWorld(t)
	controller := must[*coord.MemoryClient](t)(w.memory.Connect(coord.Controller))
	policy := must[coord.Snapshot](t)(w.etcd.GetPolicy(t.Context()))
	grant := must[coord.Allocation](t)(w.etcd.GetGrant(t.Context(), id(5)))
	must[coord.AttemptRecord](t)(controller.Reserve(t.Context(), coord.ReserveRequest{Attempt: id(80), Controller: coord.Launch{Node: id(4), Incarnation: id(33)}, Trigger: coord.TriggerSequencer,
		Members: []coord.MemberRevision{{Volume: id(5), Revision: grant.Revision}}, Predecessors: []string{hexOf(hashOf(t, w.set))}, PolicyRevision: policy.Revision}))

	w.in = w.input(id(60), id(80))
	w.stopsAt(w.approved(w.in), string(StepView))
	w.abandons()
	c := w.old[5]
	w.old = slices.Delete(w.old, 5, 6)
	_, err := MakePlan(t.Context(), w.etcd, w.input(id(62), id(60), id(80)))
	wants(t, "each name once", err, fsapi.NotFound)

	w.in = w.input(id(62), id(60), id(80), id(80))
	p, err := MakePlan(t.Context(), w.etcd, w.in)
	if err == nil {
		t.Errorf("the plan passes over the directory of launch %s on C, with %d directories", c.statement.Launches[0], len(must[Summary](t)(Summarize(p)).Directories))
		return
	}
	wants(t, "one name twice", err, fsapi.NotFound)
}

// A rollback ended, its volume formed and served, its A lost the disk, B and C took it over and A came back empty. All that A's lost launch had a right
// under is over by that takeover. Then a person goes back to the old set once more.
func TestRv2ALostDiskOfAFinishedRollback(t *testing.T) {
	w := newWorld(t)
	first := w.approved(w.in)
	must[Progress](t)(w.ends(first, nil))
	next := must[*bound](t)(bind(first.Plan, first.Terms, first.View)).next
	w.abandons()
	for _, d := range w.old[3:] {
		d.statement.Slots, d.statement.Epoch, d.statement.Committed = []StatedSlot{{hashOf(t, next), 11}}, next.Volumes[0].Epoch, []record.Hash{hashOf(t, next)}
		d.statement.Generations = append(d.statement.Generations, id(6))
	}
	c := record.Launch{Node: id(4), Incarnation: w.old[5].statement.Launches[0]}
	after := w.takes(71, next, next.OwnerPartner, c, 4, 5)
	came := &w.old[3].statement
	came.Launches, came.Authorities, came.Slots, came.Committed = []record.UUID{id(39)}, [][]byte{bytesOf(t, after)}, nil, nil

	served := []record.Hash{hashOf(t, next), hashOf(t, after)}
	in := w.input(id(62), id(60))
	in.Served = served
	if _, err := MakePlan(t.Context(), w.etcd, in); err != nil {
		t.Errorf("the plan: %v", err)
	} else { // with a cure it goes to its end
		w.dir += "-2"
		second := w.approved(in)
		must[Progress](t)(w.ends(second, nil))
		w.over(second)
		return
	}
	in.Gone, in.Replaced = id(2), first.Planned
	_, err := MakePlan(t.Context(), w.etcd, in)
	t.Logf("with --gone: %v", err)
	w.old = w.old[3:] // a way round that no text names: say nothing of the first rollback and of the directories that it shut
	in = w.input(id(62))
	in.Served = served
	_, err = MakePlan(t.Context(), w.etcd, in)
	t.Logf("without the old directories: %v", err)
}

// The takeover that a plan names finishes between the plan and L2, or behind L2.
func TestRv2ANamedTakeoverThatActivates(t *testing.T) {
	for _, behind := range []bool{false, true} {
		w := newWorld(t)
		controller := must[*coord.MemoryClient](t)(w.memory.Connect(coord.Controller))
		policy := must[coord.Snapshot](t)(w.etcd.GetPolicy(t.Context()))
		grant := must[coord.Allocation](t)(w.etcd.GetGrant(t.Context(), id(5)))
		was := must[coord.ActivationRecord](t)(w.etcd.GetActivation(t.Context(), id(5)))
		must[coord.AttemptRecord](t)(controller.Reserve(t.Context(), coord.ReserveRequest{Attempt: id(80), Controller: coord.Launch{Node: id(4), Incarnation: id(33)}, Trigger: coord.TriggerSequencer,
			Members: []coord.MemberRevision{{Volume: id(5), Revision: grant.Revision}}, Predecessors: []string{hexOf(hashOf(t, w.set))}, PolicyRevision: policy.Revision}))
		a := w.approved(w.input(id(60), id(80)))
		if behind {
			w.stopsAt(a, "L2 behind")
		}
		_, active := controller.Activate(t.Context(), coord.ActivateRequest{Attempt: id(80), Authority: hexOf(record.Hash{0xaa}), Manifest: hexOf(record.Hash{0xb1}), Sequencer: coord.Launch(w.set.OwnerPartner),
			Partner: coord.Launch{Node: id(4), Incarnation: id(33)}, Activations: []coord.MemberRevision{{Volume: id(5), Revision: was.Revision}}})
		_, err := w.ends(a, nil)
		t.Logf("behind L2 %t: activate %v; run %v", behind, active, err)
		if behind != (active != nil) || behind != (err == nil) {
			t.Error("both got through, or neither")
		}
	}
}

// The same slip hides a whole volume that served: etcd was restored to before the first rollback, and no statement of its new directories is there.
func TestRv2ATakeoverNamedTwiceHidesAVolume(t *testing.T) {
	w := newWorld(t)
	controller := must[*coord.MemoryClient](t)(w.memory.Connect(coord.Controller))
	policy := must[coord.Snapshot](t)(w.etcd.GetPolicy(t.Context()))
	grant := must[coord.Allocation](t)(w.etcd.GetGrant(t.Context(), id(5)))
	must[coord.AttemptRecord](t)(controller.Reserve(t.Context(), coord.ReserveRequest{Attempt: id(80), Controller: coord.Launch{Node: id(4), Incarnation: id(33)}, Trigger: coord.TriggerSequencer,
		Members: []coord.MemberRevision{{Volume: id(5), Revision: grant.Revision}}, Predecessors: []string{hexOf(hashOf(t, w.set))}, PolicyRevision: policy.Revision}))
	early := w.memory.SaveRevision()
	must[Progress](t)(w.ends(w.approved(w.input(id(60), id(80))), nil))
	w.abandons()
	w.old = w.old[:3]
	if err := w.memory.RestoreRevision(early); err != nil {
		t.Fatal(err)
	}
	_, err := MakePlan(t.Context(), w.etcd, w.input(id(62), id(60), id(80)))
	wants(t, "each name once", err, fsapi.NotFound)
	p, err := MakePlan(t.Context(), w.etcd, w.input(id(62), id(60), id(80), id(80)))
	if err == nil {
		t.Errorf("a plan without a word about the volume that rollback %s made; the text to type: %q", id(60), must[Summary](t)(Summarize(p)).Confirm)
		return
	}
	wants(t, "one name twice", err, fsapi.NotFound)
}
