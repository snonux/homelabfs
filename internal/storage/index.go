package storage

import (
	"context"
	"fmt"
	"maps"
	"math/bits"

	"github.com/google/btree"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/workstats"
)

// The catalog index is in memory only and changes no format (task 7z4,
// storage design step S2). It keeps two things next to the catalog maps:
//
//   - a secondary order of the live names, keyed by (parent, raw name), so a
//     READDIR page and a directory's emptiness check seek instead of scanning
//     and sorting every name in the volume;
//   - running totals of the counts and sizes the budget checks need, so a
//     command does not sum every object.
//
// Both are rebuilt by a full count whenever the maps are loaded wholesale
// (format, open, snapshot restore, projection) and changed in step with every
// applied or projected operation. VerifyIndex compares them with a full
// recount; the service runs it at open and fails closed on a mismatch.

// Bytes is an exact sum of non-negative int64 sizes. 128 bits cannot overflow
// for any catalog the limits admit, so the running total can be decreased
// exactly when an object shrinks or is retired.
type Bytes struct{ Hi, Lo uint64 }

// Add adds a size; negative sizes are rejected by catalog validation first.
func (b Bytes) Add(n int64) Bytes {
	var carry uint64
	b.Lo, carry = bits.Add64(b.Lo, uint64(n), 0)
	b.Hi += carry
	return b
}

// Sub removes a size that an earlier Add counted.
func (b Bytes) Sub(n int64) Bytes {
	var borrow uint64
	b.Lo, borrow = bits.Sub64(b.Lo, uint64(n), 0)
	b.Hi -= borrow
	return b
}

// AtMost reports whether the sum is at most limit; a negative limit admits
// nothing, as an empty-prefix comparison against it would.
func (b Bytes) AtMost(limit int64) bool {
	return limit >= 0 && b.Hi == 0 && b.Lo <= uint64(limit)
}

// Totals are the catalog counts the budget checks and STATFS use. Objects
// counts allocated objects (linked or not), not retired ones; Entries counts
// names including tombstones; Bytes sums Attr.Size over Objects.
type Totals struct {
	Position                            fsapi.Position
	Objects, Retired, Entries, Receipts int
	Bytes                               Bytes
}

func nameKeyLess(a, b entryKey) bool {
	if c := lessID(a.parent, b.parent); c != 0 {
		return c < 0
	}
	return a.name < b.name // Go compares strings bytewise, as ReadDir always sorted.
}

type catalogIndex struct {
	names  *btree.BTreeG[entryKey]
	totals Totals // Position is filled from Store.position when read.
	// opids maps every applied operation ID to its slot, so Apply refuses
	// a reused ID without scanning the receipts (S4a A3).
	opids map[fsapi.UUID]uint64
}

// rebuildIndex counts the whole catalog. Callers hold s.mu or own s alone.
func (s *Store) rebuildIndex() {
	s.index = fullIndex(s)
}

func fullIndex(s *Store) catalogIndex {
	idx := catalogIndex{names: btree.NewG(32, nameKeyLess), opids: make(map[fsapi.UUID]uint64, len(s.receipts))}
	workstats.Visited(len(s.objects) + len(s.entries))
	for _, r := range s.receipts {
		idx.opids[r.ID] = r.Sequence
	}
	for _, o := range s.objects {
		idx.totals.Objects++
		idx.totals.Bytes = idx.totals.Bytes.Add(o.Attr.Size)
	}
	idx.totals.Retired = len(s.retired)
	idx.totals.Entries = len(s.entries)
	idx.totals.Receipts = len(s.receipts)
	for k, e := range s.entries {
		if e.Target != nil {
			idx.names.ReplaceOrInsert(k)
		}
	}
	return idx
}

// advanceIndex moves the index from s's catalog to the overlay's for one
// operation, before the caller merges the overlay. Only the objects and
// names the overlay holds can change, so the work is bounded by the
// operation, not the catalog. receipt is the number of receipts the caller
// adds with the merge (with op's identity in opids).
func (s *Store) advanceIndex(v *overlay, op Operation, receipt int) {
	t := &s.index.totals
	for id, now := range v.objects {
		if o, ok := s.objects[id]; ok {
			t.Objects--
			t.Bytes = t.Bytes.Sub(o.Attr.Size)
		}
		if now != nil {
			t.Objects++
			t.Bytes = t.Bytes.Add(now.Attr.Size)
		}
	}
	for id := range v.retired {
		if _, was := s.retired[id]; !was {
			t.Retired++
		}
	}
	for k, now := range v.entries {
		old, was := s.entries[k]
		t.Entries += 1 - boolInt(was)
		if was && old.Target != nil {
			s.index.names.Delete(k)
		}
		if now.Target != nil {
			s.index.names.ReplaceOrInsert(k)
		}
	}
	t.Receipts += receipt
	if receipt != 0 {
		s.index.opids[op.ID] = op.Position.Sequence
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Totals returns the running catalog totals at the installed position in
// constant time.
func (s *Store) Totals(ctx context.Context) (Totals, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readable(ctx); err != nil {
		return Totals{}, err
	}
	t := s.index.totals
	t.Position = s.position
	return t, nil
}

// VerifyIndex recounts the whole catalog and compares the result with the
// running totals, the secondary name order and the operation IDs. A
// mismatch closes the store's read gate and returns an IO error: the
// service refuses to open on it.
func (s *Store) VerifyIndex(ctx context.Context) (Totals, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readable(ctx); err != nil {
		return Totals{}, err
	}
	full := fullIndex(s)
	same := full.totals == s.index.totals && full.names.Len() == s.index.names.Len() && maps.Equal(full.opids, s.index.opids)
	if same {
		full.names.Ascend(func(k entryKey) bool {
			same = s.index.names.Has(k)
			return same
		})
	}
	if !same {
		s.ready = false
		return Totals{}, fmt.Errorf("%w: running catalog totals or name order differ from a full count", fsapi.IO)
	}
	t := full.totals
	t.Position = s.position
	return t, nil
}

// at checks that the store is readable and still installed at position: a
// plan reads its objects and names lazily, and must not mix two cuts.
func (s *Store) at(ctx context.Context, position fsapi.Position) error {
	if err := s.readable(ctx); err != nil {
		return err
	}
	if s.position != position {
		return fmt.Errorf("%w: catalog advanced while a plan read it", fsapi.Stale)
	}
	return nil
}

// ObjectAt returns a copy of one object at position, linked or not. ok is
// false when no such object is allocated.
func (s *Store) ObjectAt(ctx context.Context, position fsapi.Position, id fsapi.ObjectID) (Object, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.at(ctx, position); err != nil {
		return Object{}, false, err
	}
	o, ok := s.objects[id]
	if !ok {
		return Object{}, false, nil
	}
	return cloneObject(o), true, nil
}

// EntryAt returns one name at position, tombstones included (their revision
// is kept). ok is false for a name never used in parent.
func (s *Store) EntryAt(ctx context.Context, position fsapi.Position, parent fsapi.ObjectID, name string) (Entry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.at(ctx, position); err != nil {
		return Entry{}, false, err
	}
	e, ok := s.entries[entryKey{parent, name}]
	if !ok {
		return Entry{}, false, nil
	}
	return cloneEntry(e), true, nil
}

// NamesAt returns up to limit live names of parent at position, in raw byte
// order, in logarithmic time plus limit.
func (s *Store) NamesAt(ctx context.Context, position fsapi.Position, parent fsapi.ObjectID, limit int) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.at(ctx, position); err != nil {
		return nil, err
	}
	var names []string
	if limit < 1 {
		return names, nil
	}
	s.index.names.AscendGreaterOrEqual(entryKey{parent: parent}, func(k entryKey) bool {
		if k.parent != parent {
			return false
		}
		names = append(names, k.name)
		return len(names) < limit
	})
	return names, nil
}
