package rollback

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// takes is a whole takeover of what is active, up to its activation. Each node that is told keeps it.
func (w *world) takes(attempt byte, before record.NormalAuthority, a, b record.Launch, told ...int) record.NormalAuthority {
	w.t.Helper()
	return w.takesBy(id(attempt), []record.Hash{{attempt}}, before, a, b, told...)
}

func (w *world) takesBy(attempt record.UUID, fences []record.Hash, before record.NormalAuthority, a, b record.Launch, told ...int) record.NormalAuthority {
	t := w.t
	t.Helper()
	controller := must[*coord.MemoryClient](t)(w.memory.Connect(coord.Controller))
	policy := must[coord.Snapshot](t)(w.etcd.GetPolicy(t.Context()))
	grant := must[coord.Allocation](t)(w.etcd.GetGrant(t.Context(), id(5)))
	was := must[coord.ActivationRecord](t)(w.etcd.GetActivation(t.Context(), id(5)))
	var earlier []record.UUID
	if x, err := w.etcd.GetReservation(t.Context(), id(5)); err == nil {
		earlier = []record.UUID{x.Reservation.Attempt}
	}
	r := must[coord.AttemptRecord](t)(controller.Reserve(t.Context(), coord.ReserveRequest{Attempt: attempt, Controller: coord.Launch(b), Trigger: coord.TriggerSequencer,
		Members: []coord.MemberRevision{{Volume: id(5), Revision: grant.Revision}}, Predecessors: []string{hexOf(hashOf(t, before))}, PolicyRevision: policy.Revision, Supersedes: earlier}))
	h := r.Attempt.Reserved[0].History
	next := before
	next.Volumes = slices.Clone(next.Volumes)
	next.Volumes[0].Epoch, next.Volumes[0].Configuration, next.Sequencer, next.OwnerPartner = h.Epoch, h.Configuration, a, b
	next.FenceLineage = sorted(append(slices.Clone(before.FenceLineage), fences...))
	must[coord.ActivatedClosure](t)(controller.Activate(t.Context(), coord.ActivateRequest{Attempt: attempt, Authority: hexOf(hashOf(t, next)), Manifest: hexOf(record.Hash{0xb1}), Sequencer: coord.Launch(a), Partner: coord.Launch(b),
		Activations: []coord.MemberRevision{{Volume: id(5), Revision: was.Revision}}}))
	now := must[coord.ActivationRecord](t)(w.etcd.GetActivation(t.Context(), id(5)))
	for _, i := range told {
		s := &w.old[i].statement
		x := record.SeenActivation{Attempt: attempt, Authority: hashOf(t, next), Manifest: record.Hash{0xb1}, Revision: uint64(now.Revision), Sequencer: a, Partner: b, Lineage: []record.Hash{hashOf(t, before)}} //nolint:gosec // above 0
		if s.Kept != nil {
			x.Lineage = append(x.Lineage, s.Kept.Lineage...)
		}
		s.Kept, s.Authorities, s.Epoch = &x, append(s.Authorities, bytesOf(t, next)), h.Epoch
	}
	return next
}

// lostDisk: node 2, the sequencer, lost its disk. B and C took the volume over, and node 2 came back with an empty one.
func lostDisk(t *testing.T) (w *world, next record.NormalAuthority) {
	w = newWorld(t)
	b, c := w.set.OwnerPartner, record.Launch{Node: id(4), Incarnation: id(33)}
	join := func(under record.NormalAuthority, l record.Launch, at ...int) {
		for _, i := range at {
			w.old[i].statement.Joined = append(w.old[i].statement.Joined, StatedJoin{hashOf(t, under), l})
		}
	}
	join(w.set, w.set.Sequencer, 1)
	join(w.set, b, 1, 2)
	join(w.set, c, 1, 2)
	next = w.takes(71, w.set, b, c, 1, 2)
	came := &w.old[0].statement
	came.Launches, came.Authorities, came.Epoch, came.Committed = []record.UUID{id(35)}, [][]byte{bytesOf(t, next)}, 2, nil
	came.Streams = nil
	join(next, b, 1, 2)
	join(next, c, 1, 2)
	join(next, record.Launch{Node: id(2), Incarnation: id(35)}, 0, 1)
	return w, next
}

// The launch of a disk that is lost is over if a finished takeover ended all that it had a right under. The plan says so openly.
func TestALaunchOfALostDiskIsOver(t *testing.T) {
	t.Run("one takeover", func(t *testing.T) {
		w, next := lostDisk(t)
		a := w.approved(w.input(id(60)))
		s := must[Summary](t)(Summarize(a.Planned))
		if want := []record.Launch{w.set.Sequencer}; !slices.Equal(s.Fenced, want) || strings.Contains(s.Confirm, "gone") {
			t.Fatalf("%+v", s)
		}
		active := hashOf(t, next)
		for _, f := range lossOf(t, a).Former {
			if f.Launch == w.set.Sequencer && f.Attestation != active {
				t.Fatalf("%+v", f)
			}
		}
		if _, err := w.ends(a, nil); err != nil {
			t.Fatal(err)
		}
		w.over(a)
	})
	second := func(t *testing.T) *world {
		w, next := lostDisk(t)
		b, c := &w.old[1].statement, record.Launch{Node: id(4), Incarnation: id(33)}
		w.takes(72, next, c, record.Launch{Node: id(2), Incarnation: id(35)}, 0, 2)
		w.old[0].statement.Kept = w.old[2].statement.Kept
		b.Launches = append(b.Launches, id(36)) // B came back with its disk
		return w
	}
	t.Run("two takeovers", func(t *testing.T) {
		w := second(t)
		a := w.approved(w.input(id(60)))
		if s := must[Summary](t)(Summarize(a.Planned)); len(s.Fenced) != 1 || s.Fenced[0].Incarnation != id(31) {
			t.Fatalf("%+v", s.Fenced)
		}
		if _, err := w.ends(a, nil); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("two takeovers, and nobody kept the first", func(t *testing.T) {
		w := second(t)
		w.old[0].statement.Kept, w.old[2].statement.Kept = nil, nil
		_, err := MakePlan(t.Context(), w.etcd, w.input(id(60)))
		wants(t, "the first authority", err, fsapi.NotFound)
	})
	t.Run("C", func(t *testing.T) { // it was started again before the takeover, and only a join record knows the launch before
		w, _ := lostDisk(t)
		x := StatedJoin{hashOf(t, w.set), record.Launch{Node: id(4), Incarnation: id(37)}}
		w.old[1].statement.Joined = append(w.old[1].statement.Joined, x)
		s := must[Summary](t)(Summarize(must[Planned](t)(MakePlan(t.Context(), w.etcd, w.input(id(60))))))
		if !slices.Contains(s.Fenced, x.Launch) {
			t.Fatalf("%+v", s.Fenced)
		}
	})
}

// Whatever else such a launch had, or could have had, keeps the plan from being made.
func TestALaunchOfALostDiskThatIsNotOver(t *testing.T) {
	lost := record.Launch{Node: id(2), Incarnation: id(31)}
	for name, change := range map[string]func(w *world, active record.NormalAuthority){
		"it joined the active authority": func(w *world, active record.NormalAuthority) {
			w.old[1].statement.Joined = append(w.old[1].statement.Joined, StatedJoin{hashOf(w.t, active), lost})
		},
		"it joined an unknown authority": func(w *world, _ record.NormalAuthority) {
			w.old[1].statement.Joined = append(w.old[1].statement.Joined, StatedJoin{record.Hash{0x99}, lost})
		},
		"a stored successor names it": func(w *world, _ record.NormalAuthority) {
			a := w.takenOver(7)
			a.OwnerPartner = lost
			w.old[1].statement.Authorities = append(w.old[1].statement.Authorities, bytesOf(w.t, a))
		},
		"it wrote a journal under an unknown authority": func(w *world, _ record.NormalAuthority) {
			x := w.old[1].statement.Streams[0]
			last := *x.Last
			x.Stream.Epoch, last.Stream.Epoch, x.Last = 7, 7, &last
			w.old[1].statement.Streams = append(w.old[1].statement.Streams, x)
		},
		"it wrote a journal under the active authority": func(w *world, active record.NormalAuthority) {
			x := w.old[1].statement.Streams[0]
			last := *x.Last
			x.Stream.Epoch, x.Stream.Configuration = active.Volumes[0].Epoch, active.Volumes[0].Configuration
			last.Stream, x.Last = x.Stream, &last
			w.old[1].statement.Streams = append(w.old[1].statement.Streams, x)
		},
		"the last launch of the disk": func(w *world, _ record.NormalAuthority) { w.old[0].statement.Launches = []record.UUID{id(38)} },
	} {
		t.Run(name, func(t *testing.T) {
			w, active := lostDisk(t)
			change(w, active)
			_, err := MakePlan(t.Context(), w.etcd, w.input(id(60)))
			wants(t, "the launch", err, fsapi.NotFound)
		})
	}
	t.Run("no takeover", func(t *testing.T) { // a launch that only a join record names holds the plan before L2
		w := newWorld(t)
		w.old[1].statement.Joined = []StatedJoin{{hashOf(t, w.set), record.Launch{Node: id(4), Incarnation: id(37)}}}
		_, err := MakePlan(t.Context(), w.etcd, w.input(id(60)))
		wants(t, "a launch that joined", err, fsapi.NotFound)
	})
}

// dies is the disk of node 2 behind L2. all takes the new directory of the first rollback too.
func (w *world) dies(all bool) {
	w.old[0].gone = true
	w.abandons()
	if all {
		w.old = slices.DeleteFunc(w.old, func(d *oldDirectory) bool { return d.statement.Node == id(2) && !d.gone })
	}
}

func (w *world) without(first Approved, transition record.UUID, supersedes ...record.UUID) PlanInput {
	in := w.input(transition, supersedes...)
	in.Gone, in.Replaced = id(2), first.Planned
	return in
}

// A disk dies behind L2, alone or with the new directory beside it. The next rollback goes to its end without them, on the word of a person.
func TestADiskThatDiesBehindTheReservation(t *testing.T) {
	for _, stop := range []string{"L2 behind", string(StepView), "L7 before"} {
		for name, all := range map[string]bool{"the old directory": false, "the whole host": true} {
			t.Run(stop+", "+name, func(t *testing.T) {
				w := newWorld(t)
				first := w.approved(w.in)
				w.stopsAt(first, stop)
				w.dies(all)
				in := w.without(first, id(62), id(60))
				p := must[Planned](t)(MakePlan(t.Context(), w.etcd, in))
				s := must[Summary](t)(Summarize(p))
				usual, word, ok := strings.Cut(s.Confirm, " and the disk of ")
				if !ok || word != id(2).String()+" is gone" {
					t.Fatalf("%q", s.Confirm)
				}
				if _, err := Approve(p, usual, admin.Peer{UID: 1}, [32]byte{1}); err == nil {
					t.Fatal("the usual text was enough")
				}
				second := w.approved(in)
				if p := lossOf(t, second); len(p.Preserve) != 2 {
					t.Fatalf("%+v", p.Preserve)
				}
				lost := w.dir
				w.dir += "-2"
				if all { // and once more, with the plan that knew of it already
					w.stopsAt(second, string(StepRecord))
					w.abandons()
					w.old = slices.DeleteFunc(w.old, func(d *oldDirectory) bool { return d.statement.Node == id(2) && !d.gone })
					second = w.approved(w.without(second, id(63), id(62)))
					w.dir += "-3"
				}
				if _, err := w.ends(second, nil); err != nil {
					t.Fatal(err)
				}
				w.over(second)
				w.dir = lost
				_, err := w.goes(first, nil)
				wants(t, "the first one", err, ErrBeginAgain)
			})
		}
	}
}

// The word of a person is taken for one node, for what the superseded plan knew, and behind its L2 alone.
func TestWhatIsNotTakenForGone(t *testing.T) {
	for name, c := range map[string]struct {
		stop   string
		change func(w *world, first Approved, in *PlanInput)
		want   error
	}{
		"nothing is superseded": {"", func(_ *world, _ Approved, in *PlanInput) { in.Supersedes = nil }, coord.ErrLossHold},
		"the plan of another rollback": {"", func(w *world, _ Approved, in *PlanInput) {
			in.Replaced = must[Planned](w.t)(MakePlan(w.t.Context(), registryOf(w), newWorld(w.t).input(id(66))))
		}, fsapi.NotFound},
		"other terms": {"", func(w *world, _ Approved, in *PlanInput) { in.Replaced.Terms = []byte("x") }, fsapi.Stale},
		"no plan":     {"", func(_ *world, _ Approved, in *PlanInput) { in.Replaced = Planned{} }, nil},
		"a second node": {"", func(w *world, _ Approved, in *PlanInput) {
			in.Statements = slices.DeleteFunc(in.Statements, func(s Statement) bool { return s.Launches[0] == id(33) })
			restated(in)
		}, fsapi.NotFound},
		"another statement": {"", func(w *world, _ Approved, in *PlanInput) {
			in.Statements[0].Epoch++
			restated(in)
		}, nil},
		"a node without a directory in it": {"", func(_ *world, _ Approved, in *PlanInput) { in.Gone = id(9) }, fsapi.NotFound},
		"a new directory behind the commit": {"L7 behind", func(w *world, _ Approved, in *PlanInput) {
			in.Statements = slices.DeleteFunc(in.Statements, func(s Statement) bool { return s.Launches[0] == id(41) })
			restated(in)
		}, fsapi.Unsupported},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			first := w.approved(w.in)
			stop := c.stop
			if stop == "" {
				stop = string(StepView)
			}
			w.stopsAt(first, stop)
			w.dies(false)
			in := w.without(first, id(62), id(60))
			if name == "another statement" { // it is no longer known as gone, and the new directory is there
				c.change(w, first, &in)
				_, err := MakePlan(t.Context(), w.etcd, in)
				wants(t, name, err, fsapi.NotFound)
				return
			}
			must[Planned](t)(MakePlan(t.Context(), w.etcd, in)) // without the change
			c.change(w, first, &in)
			_, err := MakePlan(t.Context(), w.etcd, in)
			if !errors.Is(err, ErrNoPlan) || c.want != nil && !errors.Is(err, c.want) {
				t.Fatalf("%v, want %v", err, c.want)
			}
		})
	}
	t.Run("etcd is from before L2", func(t *testing.T) {
		w := newWorld(t)
		early := w.memory.SaveRevision()
		first := w.approved(w.in)
		w.stopsAt(first, string(StepView))
		w.dies(false)
		if err := w.memory.RestoreRevision(early); err != nil {
			t.Fatal(err)
		}
		_, err := MakePlan(t.Context(), w.etcd, w.without(first, id(62), id(60)))
		wants(t, "etcd is from before L2", err, fsapi.NotFound)
	})
}

// registryOf is an etcd that has no rollback yet.
func registryOf(w *world) Registry { return newWorld(w.t).etcd }
