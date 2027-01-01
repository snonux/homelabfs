package logicalview

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// The IDs and objects that go over to the view of the next authority (successor.go).

// Remembers wants the ledger to have what g used, a grant of a slot that the fold began behind:
// its ID, each object that it made, as made by it, and each other one that it names. What the
// ledger lacks could be given out again.
func (f *Fold) Remembers(g record.NormalGrant) error {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	l := &f.s.ledger
	if l.state(g.Operation) == 0 {
		return fmt.Errorf("%w: its operation %v is not in the ledger", fsapi.Stale, g.Operation)
	}
	for _, o := range g.Result.Objects {
		if _, known := l.claimOf(o); !known {
			return fmt.Errorf("%w: its object %v is not in the ledger", fsapi.Stale, o)
		}
	}
	for _, o := range g.Mutation.Redo.Objects {
		claim, known := l.claimOf(o.Object)
		if !known || o.ExpectedRevision == 0 && claim != g.Operation {
			return fmt.Errorf("%w: its object %v is not in the ledger, or as made by %v", fsapi.Stale, o.Object, claim)
		}
	}
	return nil
}

// Unite is in with every ID and object that other has too. Two nodes can know different ones of
// one history: A retires the ID of a write that it staged and then never granted, and only its
// checkpoint says so. More of them is always safe. But an object with two makers is of two
// histories. The limits are those of the next view: what does not fit there is an error.
func (in Inherited) Unite(other Inherited, limits Limits) (Inherited, error) {
	made := in.makers()
	for o, claim := range other.makers() {
		if had, ok := made[o]; ok && had != claim {
			return Inherited{}, fmt.Errorf("%w: the object %v was made by %v and by %v", fsapi.Stale, o, had, claim)
		}
		made[o] = claim
	}
	all := ledger{ids: slices.Concat(in.Identities, other.Identities)}
	for i := range all.ids {
		all.ids[i].State = 3
	}
	slices.SortFunc(all.ids, func(a, b RecoveryIdentity) int { return compareID(a.ID, b.ID) })
	all.ids = slices.Compact(all.ids)
	for o, claim := range made {
		all.objects = append(all.objects, RecoveryAllocation{Object: o, Claim: claim})
	}
	slices.SortFunc(all.objects, func(a, b RecoveryAllocation) int { return compareObject(a.Object, b.Object) })
	if limit := limits.WithDefaults().ledger(); len(all.ids) > limit || len(all.objects) > limit {
		return Inherited{}, fmt.Errorf("%w: %d IDs and %d objects, and the ledger has room for %d", fsapi.NoSpace, len(all.ids), len(all.objects), limit)
	}
	var state RecoveryState
	all.export(&state)
	in.Identities, in.Used, in.Allocations = state.Identities, state.Used, state.Allocations
	_, err := restoreLedger(in.state(), nil, limits, false)
	return in, err
}

// makers are the objects with the operation that made each, or none for those of the baseline.
func (in Inherited) makers() map[fsapi.ObjectID]fsapi.UUID {
	made := make(map[fsapi.ObjectID]fsapi.UUID, len(in.Used))
	for _, o := range in.Used {
		made[o] = fsapi.UUID{}
	}
	for _, a := range in.Allocations {
		made[a.Object] = a.Claim
	}
	return made
}

// LedgerHash is the name of all IDs and objects of in.
func (in Inherited) LedgerHash() record.Hash {
	h := sha256.New()
	_, _ = h.Write([]byte("HOMELABFS-SUCCESSOR-LEDGER/1\x00"))
	_ = binary.Write(h, binary.BigEndian, [3]uint64{uint64(len(in.Identities)), uint64(len(in.Used)), uint64(len(in.Allocations))})
	for _, id := range in.Identities {
		_, _ = h.Write(append(id.ID[:], id.State))
	}
	for _, o := range in.Used {
		_, _ = h.Write(append(o.Home[:], o.Allocation[:]...))
	}
	for _, a := range in.Allocations {
		_, _ = h.Write(append(append(a.Object.Home[:], a.Object.Allocation[:]...), a.Claim[:]...))
	}
	return record.Hash(h.Sum(nil))
}
