package logicalview

import (
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// ledger is what a view knows for good: every operation ID that was ever reserved
// and every object that was ever allocated, with the operation it was allocated for.
// Both are sorted and compact. There is no way to take an entry out: a forgotten ID
// would let a repeated request act twice, and a forgotten object ID could be given out
// again. So a full ledger ends all writing (Limits.Ledger).
type ledger struct {
	ids     []RecoveryIdentity   // by ID
	objects []RecoveryAllocation // by object; the baseline's own have no claim
}

// Bytes of one ID and one object together, for the arena: in the ledger, in the copy
// that a checkpoint takes, and at most in the JSON of a recovery state.
const (
	ledgerBytes     = 17 + 48
	ledgerCopyBytes = 17 + 48 + 32
	ledgerJSONBytes = 480
)

// ledger is the bound of the IDs, and of the objects.
func (l Limits) ledger() int {
	if l.Ledger > 0 {
		return l.Ledger
	}
	return l.Identities
}

// newLedger takes a permanent ledger's whole room at once, so that it never grows.
func newLedger(l Limits) ledger {
	if l.Ledger == 0 {
		return ledger{}
	}
	return ledger{ids: make([]RecoveryIdentity, 0, l.Ledger), objects: make([]RecoveryAllocation, 0, l.Ledger)}
}

func (l *ledger) find(id fsapi.UUID) (int, bool) {
	return slices.BinarySearchFunc(l.ids, id, func(e RecoveryIdentity, id fsapi.UUID) int { return compareID(e.ID, id) })
}

func (l *ledger) findObject(id fsapi.ObjectID) (int, bool) {
	return slices.BinarySearchFunc(l.objects, id, func(e RecoveryAllocation, id fsapi.ObjectID) int { return compareObject(e.Object, id) })
}

// state is 0 for an ID that was never reserved, 1 for a reserved one, 2 for one with a
// claim in the view and 3 for a retired one.
func (l *ledger) state(id fsapi.UUID) uint8 {
	if i, ok := l.find(id); ok {
		return l.ids[i].State
	}
	return 0
}

// put enters id, or moves it on. No state goes back.
func (l *ledger) put(id fsapi.UUID, state uint8) {
	i, ok := l.find(id)
	if !ok {
		l.ids = slices.Insert(l.ids, i, RecoveryIdentity{ID: id})
	}
	l.ids[i].State = max(l.ids[i].State, state)
}

// claimOf returns the operation that object was allocated for, and whether the object
// was ever allocated.
func (l *ledger) claimOf(object fsapi.ObjectID) (fsapi.UUID, bool) {
	if i, ok := l.findObject(object); ok {
		return l.objects[i].Claim, true
	}
	return fsapi.UUID{}, false
}

// use enters an allocated object. An entry that exists stays as it is.
func (l *ledger) use(object fsapi.ObjectID, claim fsapi.UUID) {
	if i, ok := l.findObject(object); !ok {
		l.objects = slices.Insert(l.objects, i, RecoveryAllocation{Object: object, Claim: claim})
	}
}

// full reports whether either part is at limit. Then every mutation is refused, also
// one that would need no object.
func (l *ledger) full(limit int) bool { return len(l.ids) >= limit || len(l.objects) >= limit }

// export puts a copy of the ledger into state, each vector in ascending order and as
// large as it must be: a checkpoint takes it under A's stream lock.
func (l *ledger) export(state *RecoveryState) {
	owned := 0
	for _, o := range l.objects {
		if o.Claim.Valid() {
			owned++
		}
	}
	state.Identities = slices.Concat(l.ids)
	state.Used, state.Allocations = slices.Grow(state.Used, len(l.objects)), slices.Grow(state.Allocations, owned)
	for _, o := range l.objects {
		state.Used = append(state.Used, o.Object)
		if o.Claim.Valid() {
			state.Allocations = append(state.Allocations, o)
		}
	}
}

// restoreLedger builds the ledger of state and checks it against claims, the claims of
// state. A claim whose ID is retired is not live again: a checkpoint carries it, the
// view does not need it, and it leaves claims. Only a permanent ledger can say so.
func restoreLedger(state RecoveryState, claims map[fsapi.UUID]Claim, limits Limits) (ledger, error) {
	l := newLedger(limits)
	for _, id := range state.Identities {
		if !id.ID.Valid() || id.State < 1 || id.State > 3 {
			return l, fsapi.Invalid
		}
		l.ids = append(l.ids, id)
	}
	slices.SortFunc(l.ids, func(a, b RecoveryIdentity) int { return compareID(a.ID, b.ID) })
	for _, object := range state.Used {
		if !object.Valid() {
			return l, fsapi.Invalid
		}
		l.objects = append(l.objects, RecoveryAllocation{Object: object})
	}
	slices.SortFunc(l.objects, func(a, b RecoveryAllocation) int { return compareObject(a.Object, b.Object) })
	for i := 1; i < len(l.ids); i++ {
		if l.ids[i].ID == l.ids[i-1].ID {
			return l, fsapi.Invalid
		}
	}
	for i := 1; i < len(l.objects); i++ {
		if l.objects[i].Object == l.objects[i-1].Object {
			return l, fsapi.Invalid
		}
	}
	for _, a := range state.Allocations {
		i, ok := l.findObject(a.Object)
		if !ok || l.state(a.Claim) == 0 || l.objects[i].Claim.Valid() {
			return l, fsapi.Stale
		}
		l.objects[i].Claim = a.Claim
	}
	return l, l.settle(state.Pending, claims, limits)
}

// settle holds IDs and claims to each other, and takes the retired claims out.
func (l *ledger) settle(open *RecoveryPending, claims map[fsapi.UUID]Claim, limits Limits) error {
	for id, c := range claims {
		switch state := l.state(id); {
		case state == 2:
		case state == 3 && limits.Ledger > 0 && c.Evidence != nil && (open == nil || open.Claim != id):
			delete(claims, id)
		default:
			return fsapi.Stale
		}
	}
	if limits.Ledger == 0 {
		return nil
	}
	for _, e := range l.ids {
		if _, ok := claims[e.ID]; e.State == 2 && !ok {
			return fsapi.Stale // its claim is lost: the view would give up what it cannot show
		}
	}
	return nil
}

// LedgerUse is how much of its ledger a view has used. IDs and Objects have the limit
// each. WithoutEffect are the slots of this view that were granted and then declined:
// they keep their entry although nothing was done.
type LedgerUse struct{ IDs, Objects, Limit, WithoutEffect int }

// Percent is that of the fuller part. 100 means that every mutation is refused.
func (u LedgerUse) Percent() int { return max(u.IDs, u.Objects) * 100 / u.Limit }

// Ledger returns the use of the ledger.
func (s *Store) Ledger() LedgerUse {
	s.mu.Lock()
	defer s.mu.Unlock()
	return LedgerUse{IDs: len(s.ledger.ids), Objects: len(s.ledger.objects), Limit: s.config.Limits.ledger(), WithoutEffect: s.declined}
}
