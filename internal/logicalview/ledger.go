package logicalview

import (
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// ledger is what a view knows for good: every operation ID that was ever reserved
// and every object that was ever allocated, with the operation it was allocated for.
// Both are sorted and compact. There is no way to take an entry out: a forgotten ID
// would let a repeated request act twice, and a forgotten object ID could be given out
// again. So a full ledger ends all writing (Limits.Ledger).
//
// Where operations have rows (Config.namesObjects) tops has the highest ID of each row, and all up to it are
// known (record.Operations). ids has only those in state 1 or 2 then, and an object that has the ID of its operation is in
// no list (docs/spec/Transactions/23-no-end-of-the-ledger.md).
type ledger struct {
	ids     []RecoveryIdentity   // by ID
	objects []RecoveryAllocation // by object; the baseline's own have no claim
	tops    *record.Operations   // nil without rows
	entered int                  // with rows: the changes of this view whose answer A keeps (Answers), and those since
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

// newLedger takes a permanent ledger's whole room at once, so that it never grows. With rows it has few entries, and that
// room is not taken.
func newLedger(l Limits, rows bool) ledger {
	if rows {
		return ledger{tops: record.NewOperations(true)}
	}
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

// Answers is how many of the changes of this view A still keeps an answer for, which is what bounds them with rows (operations). The caller
// has A's stream lock, so none is on its way from here to that table but the open one.
func (s *Store) Answers(kept int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ledger.tops == nil {
		return
	}
	if s.pending != nil || s.transaction != nil {
		kept++
	}
	s.ledger.entered = kept
}

// state is 0 for an ID that was never reserved, 1 for a reserved one, 2 for one with a
// claim in the view and 3 for a retired one.
func (l *ledger) state(id fsapi.UUID) uint8 {
	if i, ok := l.find(id); ok {
		return l.ids[i].State
	}
	if l.tops != nil && l.tops.Has(id) {
		return 3
	}
	return 0
}

// put enters id, or moves it on. No state goes back. With rows all lower IDs of its row are known from then on: one that
// comes late is refused, as its node gave it up before it asked for id.
func (l *ledger) put(id fsapi.UUID, state uint8) {
	i, ok := l.find(id)
	if l.tops != nil {
		if !ok && l.tops.Has(id) {
			return // retired
		}
		if !ok {
			l.entered++
			l.tops.Add(id)
		}
		if state == 3 {
			if ok {
				l.ids = slices.Delete(l.ids, i, i+1)
			}
			return
		}
	}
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
	if l.tops != nil && l.state(object.Allocation) != 0 {
		return object.Allocation, true // or that operation made no object, and then no other may have its ID either
	}
	return fsapi.UUID{}, false
}

// use enters an allocated object. An entry that exists stays as it is.
func (l *ledger) use(object fsapi.ObjectID, claim fsapi.UUID) {
	if l.tops != nil && object.Allocation == claim {
		return // put has entered its operation
	}
	if i, ok := l.findObject(object); !ok {
		l.objects = slices.Insert(l.objects, i, RecoveryAllocation{Object: object, Claim: claim})
	}
}

// full reports whether either part is at limit. Then every mutation is refused, also
// one that would need no object.
func (l *ledger) full(limit int) bool { return l.operations() >= limit || len(l.objects) >= limit }

// ledgerFull is ledger.full and, with rows, whether the files have limit objects: the next view has them all in its
// baseline, and would not open with more. A delete is refused then too, which alone could give room. The room of the view's memory is full long
// before: a daemon's view has 512 KiB at the most, and an object takes over 1 KiB there.
func (s *Store) ledgerFull(limit int) bool { return s.ledger.full(limit) || s.objects() >= limit }

// objects is how many objects count against the limit. With rows those that ended do not: their operations are in the rows.
func (s *Store) objects() (n int) {
	if s.ledger.tops == nil || s.selected == nil {
		return len(s.ledger.objects)
	}
	for _, x := range s.selected.images {
		n += len(x.Image.Objects) + len(x.Image.Retired)
	}
	return n
}

// operations is what counts of the IDs against the limit: each one, and with rows the rows, or those that came since the
// view was made and whose answer A still keeps (Answers), whichever is more. The latter is for that memory (normalnode/answers.go).
func (l *ledger) operations() int {
	if l.tops == nil {
		return len(l.ids)
	}
	return max(l.tops.Len(), l.entered)
}

// export puts a copy of the ledger into state, each vector in ascending order and as
// large as it must be: a checkpoint takes it under A's stream lock. With rows it has the highest ID of each row, retired if
// it is in no other state, and what is in another state.
func (l *ledger) export(state *RecoveryState) {
	owned := 0
	for _, o := range l.objects {
		if o.Claim.Valid() {
			owned++
		}
	}
	state.Identities = slices.Concat(l.ids)
	if l.tops != nil {
		for _, id := range l.tops.List() {
			if _, ok := l.find(id); !ok {
				state.Identities = append(state.Identities, RecoveryIdentity{ID: id, State: 3})
			}
		}
		slices.SortFunc(state.Identities, func(a, b RecoveryIdentity) int { return compareID(a.ID, b.ID) })
	}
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
func restoreLedger(state RecoveryState, claims map[fsapi.UUID]Claim, limits Limits, rows bool) (ledger, error) {
	l := newLedger(limits, rows)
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
	if l.tops != nil {
		for _, id := range l.ids {
			l.tops.Add(id.ID)
		}
		l.ids = slices.DeleteFunc(l.ids, func(id RecoveryIdentity) bool { return id.State == 3 })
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
// each. Where operations have rows, IDs is ledger.operations, and Objects is what the files have now.
// WithoutEffect are the slots of this view that were granted and then declined: they keep their entry although nothing was done.
type LedgerUse struct {
	IDs, Objects, Limit, WithoutEffect int
	// Renewed is whether the next view begins with room again, as it takes over one ID for each row.
	Renewed bool
}

// Percent is that of the fuller part. 100 means that every mutation is refused.
func (u LedgerUse) Percent() int { return max(u.IDs, u.Objects) * 100 / u.Limit }

// Ledger returns the use of the ledger.
func (s *Store) Ledger() LedgerUse {
	s.mu.Lock()
	defer s.mu.Unlock()
	return LedgerUse{IDs: s.ledger.operations(), Objects: s.objects(), Limit: s.config.Limits.ledger(), WithoutEffect: s.declined, Renewed: s.ledger.tops != nil}
}
