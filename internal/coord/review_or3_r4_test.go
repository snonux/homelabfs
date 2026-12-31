package coord

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

func rvMemory(t *testing.T) (fixture, *Memory) {
	m, op, ctl := firstMemory(t)
	d := must[*MemoryClient](t)(m.Connect(Daemon))
	return fixture{operator: op.Client, controller: ctl.Client, daemon: d.Client, both: op.Client}, m
}

// L2 takes 32 predecessors, and L7 needs them and the seed in a lineage of at most 32.
func TestRvL2ThatNoL7CanEnd(t *testing.T) {
	f, _ := rvMemory(t)
	registered(t, f)
	q := planned(t, f, 41, 51)
	for i := byte(0); len(q.Predecessors) < 32; i++ {
		if h := hash(0x10 + i); !slices.Contains(q.Predecessors, h) {
			q.Predecessors = append(q.Predecessors, h)
		}
	}
	slices.Sort(q.Predecessors)
	r, err := f.both.BeginRollback(t.Context(), q)
	if err != nil {
		return // it refuses what L7 could not commit
	}
	_, err = f.both.CommitRollback(t.Context(), commitOf(r))
	if err != nil {
		t.Errorf("L2 took it, L7 never can: %v", err)
	}
}

// etcd goes back to between the Reserve and the Activate of a takeover that finished long ago. Its controller is gone. A rollback is the way out that the design names.
func TestRvRestoredIntoATakeover(t *testing.T) {
	f, m := rvMemory(t)
	registered(t, f)
	must[AttemptRecord](t)(f.controller.Reserve(t.Context(), reserveNow(t, f, 60)))
	old := m.SaveRevision()
	must[ActivatedClosure](t)(f.controller.Activate(t.Context(), activateNow(t, f, 60)))
	if err := m.RestoreRevision(old); err != nil {
		t.Fatal(err)
	}
	// Without its name the plan may not know of a takeover that still runs, so that stays refused.
	for _, supersedes := range [][]byte{nil, {60}} {
		q := planned(t, f, 41, 51, supersedes...)
		q.Predecessors = append(q.Predecessors, hash(60))
		slices.Sort(q.Predecessors)
		q.History.Epoch = 9
		_, err := f.both.BeginRollback(t.Context(), q)
		if supersedes == nil {
			wants(t, "a takeover that the plan does not name", err, ErrRediscover)
		} else if err != nil {
			t.Errorf("supersedes %v: %v", supersedes, err)
		}
	}
}

// Behind L2 a disk is lost before L3 (no statement, no mark). Who can still change the volume, or any volume? No other way than a second rollback
// is wanted: the old disks may be shut in part, so whoever went on with them would go on without some.
func TestRvNobodyGoesOnBehindL2(t *testing.T) {
	f, _ := rvMemory(t)
	registered(t, f)
	held := begin(t, f, 41, 51)
	s := must[Snapshot](t)(f.daemon.GetPolicy(t.Context()))
	_, err := f.controller.Reserve(t.Context(), reserveNow(t, f, 61, id(41)))
	wants(t, "a takeover", err, ErrLossHold)
	p := s.Policy
	p.LossHold = nil
	p.Registry.Revision++
	_, err = f.operator.PutPolicy(t.Context(), s.Revision, p)
	wants(t, "a policy without the hold", err, ErrLossHold)
	p.Mode, p.EmergencyGeneration, p.ServingNode = Emergency, id(70), id(3)
	_, err = f.operator.PutPolicy(t.Context(), s.Revision, p)
	wants(t, "an emergency", err, ErrLossHold)
	_, err = f.both.BeginRollback(t.Context(), planned(t, f, 42, 52))
	wants(t, "a rollback that does not name the first", err, ErrLossHold)
	// The one way that exists: a plan that supersedes, in which a person says that the disk is lost. It takes the hold and the reservation.
	next := begin(t, f, 42, 52, 41)
	s = must[Snapshot](t)(f.daemon.GetPolicy(t.Context()))
	if x := gateLook(t, f.daemon).Reservation; s.Policy.LossHold.Transition != id(42) || x.Reservation.Attempt != id(42) {
		t.Fatalf("%+v, %+v", s.Policy.LossHold, x)
	}
	_, err = f.both.CommitRollback(t.Context(), commitOf(held))
	wants(t, "L7 of the first", err, ErrRollbackSuperseded)
	must[Rollback](t)(f.both.CommitRollback(t.Context(), commitOf(next)))
	takeover(t, f, 61, id(42))
}

// More generations than one plan can name.
func TestRvThe33rdGeneration(t *testing.T) {
	f, _ := rvMemory(t)
	registered(t, f)
	var last []byte
	for i := byte(0); i < 40; i++ {
		q := planned(t, f, 100+i, 200+i, last...)
		var ended []fsapi.UUID
		for g := byte(0); g < i; g++ {
			ended = append(ended, id(200+g))
		}
		q.Ended = append(ended, id(6))
		slices.SortFunc(q.Ended, func(a, b fsapi.UUID) int { return slices.Compare(a[:], b[:]) })
		q.History.Configuration = id(50 + i)
		if _, err := f.both.BeginRollback(t.Context(), q); err != nil {
			t.Fatalf("attempt %d with all the generations that the disks know: %v", i+1, err)
		}
		last = []byte{100 + i}
	}
}

// A policy file of before the rollback, with a higher registry revision, comes behind L7: it is refused, as no takeover could reserve under it.
func TestRvAnOldPolicyBehindL7(t *testing.T) {
	f, _ := rvMemory(t)
	_, before := registered(t, f)
	must[Rollback](t)(f.both.CommitRollback(t.Context(), commitOf(begin(t, f, 41, 51))))
	s := must[Snapshot](t)(f.daemon.GetPolicy(t.Context()))
	p := before.Policy
	p.Registry.Revision++
	_, err := f.operator.PutPolicy(t.Context(), s.Revision, p)
	wants(t, "a policy of the generation before", err, ErrOtherGeneration)
	p = s.Policy
	p.Registry.Revision++
	must[Snapshot](t)(f.operator.PutPolicy(t.Context(), s.Revision, p))
	takeover(t, f, 61, id(41))
}
