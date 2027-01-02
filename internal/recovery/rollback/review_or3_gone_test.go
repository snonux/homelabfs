package rollback

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// rvPartnerGone: the partner's disk (node 3, launch 32) died. The node has a new one that was started once (launch 36). The sequencer's launch ended.
func rvPartnerGone(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	join := StatedJoin{hashOf(t, w.set), w.set.OwnerPartner}
	w.old[0].statement.Joined, w.old[2].statement.Joined = []StatedJoin{join}, []StatedJoin{join}
	s := &w.old[1].statement
	s.Launches, s.Streams, s.Slots, s.Committed = []record.UUID{id(36)}, nil, nil, nil
	return w
}

func rvGone(w *world, transition record.UUID, supersedes ...record.UUID) PlanInput {
	in := w.input(transition, supersedes...)
	in.Gone = id(3)
	return in
}

func TestRvGoneGoesToItsEnd(t *testing.T) {
	w := rvPartnerGone(t)
	_, err := MakePlan(t.Context(), w.etcd, w.input(id(60)))
	wants(t, "without the word", err, fsapi.NotFound)
	a := w.approved(rvGone(w, id(60)))
	s := must[Summary](t)(Summarize(a.Planned))
	if !strings.HasSuffix(s.Confirm, " and the disk of "+id(3).String()+" is gone") || len(s.Directories) != 4 {
		t.Fatalf("%+v", s)
	}
	for _, d := range s.Directories {
		if d.gone() && (!slices.Equal(d.Launches, []record.UUID{id(32)}) || d.Node != id(3)) {
			t.Fatalf("%+v", d)
		}
	}
	if _, err := w.ends(a, nil); err != nil {
		t.Fatal(err)
	}
	w.over(a)
}

// Each place where the lost node could be, or have been, the one who decides.
func TestRvGoneWithAnotherAuthority(t *testing.T) {
	lost := record.Launch{Node: id(3), Incarnation: id(32)}
	for name, x := range map[string]struct {
		a    func(w *world) record.NormalAuthority
		want error
	}{
		"a stored successor that it leads": {func(w *world) record.NormalAuthority {
			a := w.takenOver(7)
			a.Sequencer, a.OwnerPartner = lost, record.Launch{Node: id(4), Incarnation: id(33)}
			return a
		}, fsapi.NotFound},
		"a stored successor that it is the partner of": {func(w *world) record.NormalAuthority {
			a := w.takenOver(7)
			a.Sequencer, a.OwnerPartner = record.Launch{Node: id(4), Incarnation: id(33)}, lost
			return a
		}, nil},
		"the same, and nobody has the launch that leads": {func(w *world) record.NormalAuthority {
			a := w.takenOver(7)
			a.Sequencer, a.OwnerPartner = record.Launch{Node: id(4), Incarnation: id(99)}, lost
			return a
		}, fsapi.NotFound},
	} {
		t.Run(name, func(t *testing.T) {
			w := rvPartnerGone(t)
			w.old[2].statement.Authorities = append(w.old[2].statement.Authorities, bytesOf(t, x.a(w)))
			_, err := MakePlan(t.Context(), w.etcd, rvGone(w, id(60)))
			wants(t, name, err, x.want)
		})
	}
	t.Run("a join under an authority that nobody has", func(t *testing.T) {
		w := rvPartnerGone(t)
		w.old[2].statement.Joined = append(w.old[2].statement.Joined, StatedJoin{record.Hash{0x99}, lost})
		_, err := MakePlan(t.Context(), w.etcd, rvGone(w, id(60)))
		wants(t, "unknown", err, fsapi.NotFound)
	})
	t.Run("the third node too", func(t *testing.T) {
		w := rvPartnerGone(t)
		w.old[0].statement.Joined = append(w.old[0].statement.Joined, StatedJoin{hashOf(t, w.set), record.Launch{Node: id(4), Incarnation: id(37)}})
		_, err := MakePlan(t.Context(), w.etcd, rvGone(w, id(60)))
		wants(t, "two", err, fsapi.NotFound)
	})
}

// A takeover is under way when the plan is made. It cannot commit any more behind L2, and a plan from before its commit does not run.
func TestRvGoneBesideATakeover(t *testing.T) {
	reserve := func(w *world) (*coord.MemoryClient, func() error) {
		controller := must[*coord.MemoryClient](t)(w.memory.Connect(coord.Controller))
		policy, grant := must[coord.Snapshot](t)(w.etcd.GetPolicy(t.Context())), must[coord.Allocation](t)(w.etcd.GetGrant(t.Context(), id(5)))
		c := coord.Launch(record.Launch{Node: id(4), Incarnation: id(33)})
		r := must[coord.AttemptRecord](t)(controller.Reserve(t.Context(), coord.ReserveRequest{Attempt: id(71), Controller: c, Trigger: coord.TriggerSequencer,
			Members: []coord.MemberRevision{{Volume: id(5), Revision: grant.Revision}}, Predecessors: []string{hexOf(hashOf(t, w.set))}, PolicyRevision: policy.Revision}))
		was := must[coord.ActivationRecord](t)(w.etcd.GetActivation(t.Context(), id(5)))
		h, next := r.Attempt.Reserved[0].History, w.set
		next.Volumes = slices.Clone(next.Volumes)
		next.Volumes[0].Epoch, next.Volumes[0].Configuration = h.Epoch, h.Configuration
		next.Sequencer, next.OwnerPartner = record.Launch(c), w.set.OwnerPartner
		return controller, func() error {
			_, err := controller.Activate(t.Context(), coord.ActivateRequest{Attempt: id(71), Authority: hexOf(hashOf(t, next)), Manifest: hexOf(record.Hash{0xb1}), Sequencer: c, Partner: coord.Launch(next.OwnerPartner),
				Activations: []coord.MemberRevision{{Volume: id(5), Revision: was.Revision}}})
			return err
		}
	}
	w := rvPartnerGone(t)
	_, commits := reserve(w)
	_, err := MakePlan(t.Context(), w.etcd, rvGone(w, id(60)))
	wants(t, "a takeover that nobody named", err, coord.ErrRediscover)
	a := w.approved(rvGone(w, id(60), id(71)))
	w.stopsAt(a, "L2 behind")
	if err := commits(); err == nil {
		t.Fatal("the takeover committed behind L2")
	}
	if _, err := w.ends(a, nil); err != nil {
		t.Fatal(err)
	}
	w.over(a)

	w = rvPartnerGone(t)
	_, commits = reserve(w)
	a = w.approved(rvGone(w, id(60), id(71)))
	if err := commits(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.ends(a, nil); err == nil {
		t.Fatal("the plan ran behind the commit of the takeover")
	}
}

// The rollback is given up behind its L2 and begun again with its plan. The new disk of the lost node still has to have a statement. What the rollback
// before made on it can be gone too, and then the plan says so.
func TestRvGoneBegunAgain(t *testing.T) {
	again := func(t *testing.T, drop byte, joined bool) (w *world, in PlanInput) {
		w = rvPartnerGone(t)
		if joined {
			w.old[2].statement.Joined = append(w.old[2].statement.Joined, StatedJoin{hashOf(t, w.set), record.Launch{Node: id(3), Incarnation: id(36)}})
		}
		first := w.approved(rvGone(w, id(60)))
		w.stopsAt(first, string(StepView))
		w.abandons()
		w.old = slices.DeleteFunc(w.old, func(d *oldDirectory) bool { return d.statement.Launches[0] == id(drop) })
		in = rvGone(w, id(62), id(60))
		_, err := MakePlan(t.Context(), w.etcd, in)
		wants(t, "without the plan", err, fsapi.Invalid)
		in.Replaced = first.Planned
		return w, in
	}
	t.Run("all", func(t *testing.T) {
		w, in := again(t, 0, false)
		second := w.approved(in)
		w.dir += "-2"
		if _, err := w.ends(second, nil); err != nil {
			t.Fatal(err)
		}
		w.over(second)
	})
	t.Run("the new directory is gone", func(t *testing.T) {
		w, in := again(t, 42, false)
		s := must[Summary](t)(Summarize(must[Planned](t)(MakePlan(t.Context(), w.etcd, in))))
		if !slices.ContainsFunc(s.Directories, func(d Directory) bool { return d.gone() && slices.Contains(d.Launches, id(42)) }) {
			t.Errorf("%+v", s.Directories)
		}
	})
	t.Run("no statement of the new disk, which joined", func(t *testing.T) {
		w, in := again(t, 36, true)
		_, err := MakePlan(t.Context(), w.etcd, in)
		wants(t, "a join names it", err, fsapi.NotFound)
	})
	t.Run("no statement of the new disk", func(t *testing.T) {
		w, in := again(t, 36, false)
		if _, err := MakePlan(t.Context(), w.etcd, in); err == nil {
			t.Error("a plan is made without a word about launch 36, whose directory is there and is not shut")
		}
	})
}

// Etcd is from before the L2 of an earlier rollback. Only the marks of the shut know that one, so nothing can be compared with
// its plan: such a plan is refused, and the word alone is taken. What that rollback made on the lost node needs its statement all the same.
func TestRvGoneWithAnOlderEtcd(t *testing.T) {
	w := rvPartnerGone(t)
	early := w.memory.SaveRevision()
	first := w.approved(rvGone(w, id(60)))
	w.stopsAt(first, string(StepView))
	w.abandons()
	if err := w.memory.RestoreRevision(early); err != nil {
		t.Fatal(err)
	}
	in := rvGone(w, id(62), id(60))
	in.Replaced = first.Planned
	_, err := MakePlan(t.Context(), w.etcd, in)
	wants(t, "with the plan that etcd does not know", err, fsapi.NotFound)
	in.Replaced = Planned{}
	all := w.old
	w.old = slices.DeleteFunc(slices.Clone(all), func(d *oldDirectory) bool { return slices.Contains(d.statement.Launches, id(42)) })
	_, err = MakePlan(t.Context(), w.etcd, rvGone(w, id(62), id(60)))
	wants(t, "a new directory of then has no statement", err, fsapi.NotFound)
	w.old = all
	second := w.approved(in)
	w.dir += "-2"
	if _, err := w.ends(second, nil); err != nil {
		t.Fatal(err)
	}
	w.over(second)
}

// The new disk of the node was made by disk-fill, which records the launch of the lost disk in it (behind the commit of a takeover that served nobody,
// internal/daemoncli: TestRvFill/B and B2). That launch also wrote a journal under the authority before, of which the fill brings nothing. Another node has
// a copy. The statement says so, and the plan leaves it out. One that the fill did bring has to be there. And nothing is gone:
// the lost launch is in the statement of the new disk, so the word of a person is refused.
func TestRvGoneFilledDisk(t *testing.T) {
	for name, x := range map[string]struct {
		gone    bool
		brought string // under which authority the journals of these IDs were brought
		want    error
	}{"no word": {}, "gone": {gone: true, want: fsapi.NotFound}, "brought, and lost since": {brought: "set", want: fsapi.Stale},
		"brought under the authority of now": {brought: "next"}, // a launch has the same ID of its journal under each
		"of one that nobody has":             {brought: "?", want: fsapi.Stale}} {
		t.Run(name, func(t *testing.T) {
			w, next := lostDisk(t)
			under := map[string]record.Hash{"set": hashOf(t, w.set), "next": hashOf(t, next), "?": {0x77}}[x.brought]
			w.old[0].statement.Launches = []record.UUID{id(31), id(35)} // 31 is that of the lost disk
			w.old[0].statement.Kept = w.old[1].statement.Kept
			fill := &StatedFill{Launches: []record.UUID{id(31)}}
			if x.brought != "" {
				for _, s := range append(slices.Clone(w.old[1].statement.Streams), w.old[2].statement.Streams...) {
					fill.Journals = append(fill.Journals, StatedBrought{under, s.Stream.Journal})
				}
			}
			w.old[0].statement.Filled = fill
			in := w.input(id(60))
			if x.gone {
				in.Gone = id(2)
			}
			_, err := MakePlan(t.Context(), w.etcd, in)
			wants(t, name, err, x.want)
		})
	}
}

// The volume went back once and served, and then the partner of the restored authority is lost with its disk. takeover-base --new-disk is refused there, so
// the new disk is one that was started without any authority.
func TestRvGoneBehindARollback(t *testing.T) {
	w := newWorld(t)
	first := w.approved(w.in)
	if _, err := w.ends(first, nil); err != nil {
		t.Fatal(err)
	}
	w.over(first)
	next := must[*bound](t)(bind(first.Plan, first.Terms, first.View)).next
	lost := w.fresh[1].launch
	w.abandons()
	w.old = w.old[3:]
	for _, d := range w.old {
		if d.statement.Node == lost.Node {
			d.statement.Launches, d.statement.Authorities = []record.UUID{id(90)}, nil
			continue
		}
		v := next.Volumes[0]
		stream := record.OriginStream{Cluster: id(1), Volume: id(5), Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: next.Sequencer.Node, Journal: id(91)}
		last := record.NormalRef{Stream: stream, Sequence: 40, Creator: next.Sequencer, Kind: record.NormalSelectionKind, SHA256: record.Hash{40}}
		d.statement.Streams = []StatedStream{{Stream: stream, Copy: d.statement.Node != next.Sequencer.Node, Last: &last}}
		d.statement.Joined = []StatedJoin{{hashOf(t, next), lost}}
		d.statement.Committed = []record.Hash{hashOf(t, next)}
	}
	in := rvGone(w, id(62))
	_, err := MakePlan(t.Context(), w.etcd, in)
	wants(t, "it served, and nobody says so", err, fsapi.Stale)
	in.Served = []record.Hash{hashOf(t, next)}
	second := w.approved(in)
	w.dir += "-2"
	if _, err := w.ends(second, nil); err != nil {
		t.Fatal(err)
	}
	w.over(second)
}
