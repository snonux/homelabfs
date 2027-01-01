//go:build linux

package coord

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// What L2 took into a real etcd, L7 can commit, also beside a policy of nearly 1 MiB. L7 comes when the old disks are shut.
func TestReviewManyCommitFitsWhereTheBeginningDid(t *testing.T) {
	f := startEtcd(t).fixture(t)
	p := policy(f.operator.cluster)
	size := func() int { return len(must[[]byte](t)(json.Marshal(p))) }
	one := size()
	for i := uint32(1); size() < 1_030_000; {
		for range 20 {
			v := p.Registry.Volumes[0]
			v.ID = id(9)
			binary.BigEndian.PutUint32(v.ID[1:], i)
			v.History.Generation[1], v.History.Configuration[1] = 7, 7
			binary.BigEndian.PutUint32(v.History.Generation[2:], i)
			binary.BigEndian.PutUint32(v.History.Configuration[2:], i)
			p.Registry.Volumes = append(p.Registry.Volumes, v)
			i++
		}
	}
	slices.SortFunc(p.Registry.Volumes, func(a, b cluster.Volume) int { return slices.Compare(a.ID[:], b.ID[:]) })
	t.Logf("the policy has %d bytes, and %d without the other %d volumes", size(), one, len(p.Registry.Volumes)-1)
	if _, err := register(t, f, p, firstOf(p)); err != nil {
		t.Fatal(err)
	}
	q := planned(t, f, 41, 51)
	for i := 0; len(q.Predecessors) < MaxRolledBack; i++ {
		q.Predecessors = append(q.Predecessors, fmt.Sprintf("%064x", i+1))
	}
	slices.Sort(q.Predecessors)
	r, err := f.both.BeginRollback(t.Context(), q)
	if err != nil {
		t.Logf("L2 refuses, and nothing is shut: %v", err)
		return
	}
	if _, err := f.both.CommitRollback(t.Context(), commitOf(r)); err != nil {
		t.Errorf("L2 went through, and L7 never does: %v", err)
	}
}

// Only a rollback has more than 32 predecessors. An attempt of a takeover with 33 is neither reserved nor read.
func TestReviewManyATakeoverHasNoMoreThanBefore(t *testing.T) {
	a := Attempt{Format: 1, Cluster: id(1), Attempt: id(2), Controller: Launch{id(3), id(4)}, Trigger: TriggerRollback, Members: []fsapi.UUID{id(5)}, PolicyRevision: 1,
		Reserved: []MemberReservation{{Volume: id(5), ExpectedGrant: 1, History: cluster.History{Generation: id(6), Configuration: id(7), Epoch: 1, CoordinatorTerm: 1}}}}
	for i := range MaxClosureMembers + 1 {
		a.Predecessors = append(a.Predecessors, fmt.Sprintf("%064x", i+1))
	}
	if err := a.validate(); err != nil {
		t.Errorf("a rollback: %v", err)
	}
	r := ReserveRequest{Attempt: id(2), Controller: a.Controller, Members: []MemberRevision{{id(5), 1}}, Predecessors: a.Predecessors, PolicyRevision: 1}
	for _, trigger := range []Trigger{TriggerSequencer, TriggerPartner, TriggerCold} {
		a.Trigger, r.Trigger = trigger, trigger
		if a.validate() == nil || r.validate() == nil {
			t.Errorf("trigger %d has %d predecessors", trigger, len(a.Predecessors))
		}
		less := r
		if less.Predecessors = r.Predecessors[:MaxClosureMembers]; less.validate() != nil {
			t.Errorf("trigger %d: %v", trigger, less.validate())
		}
	}
}

// A plan that begins again behind 32 others reads the attempts of all of them at once, each with every authority that it ended.
func TestReviewManyBeginsAgainBehindLargeOnes(t *testing.T) {
	f := startEtcd(t).fixture(t)
	registered(t, f)
	var earlier []byte
	for n := range byte(MaxClosureMembers + 1) {
		q := planned(t, f, 41+n, 101+n, earlier...)
		q.History.Configuration[1] = 7 // planned has n+100, which a byte does not hold here
		for i := 0; len(q.Predecessors) < MaxRolledBack; i++ {
			q.Predecessors = append(q.Predecessors, fmt.Sprintf("%064x", i+1))
		}
		slices.Sort(q.Predecessors)
		if _, err := f.both.BeginRollback(t.Context(), q); err != nil {
			t.Fatalf("behind %d others: %v", n, err)
		}
		earlier = append(earlier, 41+n)
	}
}
