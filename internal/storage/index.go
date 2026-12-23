package storage

import (
	"context"
	"fmt"
	"math/bits"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// Running totals of the catalog (task 7z4, storage design step S2; since
// S4b kept by the interval layer, layer.go): the counts and sizes the
// budget checks need, so a command does not sum every object. A wholesale
// load (format, open, restore, projection) counts them as it writes the
// layer; every applied operation moves them. VerifyIndex compares them
// with a full recount; the service runs it at open and fails closed on a
// mismatch.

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
// counts allocated objects (linked or not, orphans included), not retired
// ones; Names counts live names, Removed the removed names (tombstones),
// Entries both; Pins counts every pin, ActivePins the active ones; Orphans
// and OrphanBytes are the reclaim candidates; Bytes sums Attr.Size over
// Objects.
type Totals struct {
	Position                            fsapi.Position
	Objects, Retired, Entries, Receipts int
	Names, Removed, Pins, ActivePins    int
	Orphans                             int
	Bytes, OrphanBytes                  Bytes
}

// ImageTotals counts an image as the store counts its catalog.
func ImageTotals(image Image) Totals {
	t := Totals{Position: image.Position, Objects: len(image.Objects), Retired: len(image.Retired), Entries: len(image.Entries),
		Receipts: len(image.Receipts), Pins: len(image.Pins)}
	for _, o := range image.Objects {
		t.Bytes = t.Bytes.Add(o.Attr.Size)
		if o.Attr.Object != image.Root && o.Attr.Nlink == 0 && len(o.References) == 0 {
			t.Orphans++
			t.OrphanBytes = t.OrphanBytes.Add(o.Attr.Size)
		}
	}
	for _, e := range image.Entries {
		t.Names += boolInt(e.Target != nil)
	}
	t.Removed = t.Entries - t.Names
	for _, p := range image.Pins {
		t.ActivePins += boolInt(p.Active)
	}
	return t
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
	t := s.cat.catalogTotals()
	t.Position = s.position
	return t, s.cat.err
}

// Committed is the catalog as the last committed checkpoint record holds
// it (S4b): what status reports. Released pins are Pins - ActivePins;
// Entries is Names + Removed.
type Committed struct {
	Epoch  uint64
	Clean  bool
	Totals Totals
	// Through is the journal mark the record names (S5, A2): the last
	// selected frame whose changes the record's catalog holds.
	Through index.Mark
	// Floor and NextFloor are the record's journal floor and next floor
	// (S6): frames at or below Floor may be unlinked; none (zero) while
	// nothing is trimmed.
	Floor, NextFloor index.Mark
}

// PayloadsSynced is the journal frame that the last cut named whose payload
// files C1 synced: what a command wrote whose COMMIT is at or below it is
// durable, also before the index names that cut. 0: no commit of this open
// store came so far. The power-cut test (o55) compares it with a lost block.
func (s *Store) PayloadsSynced() uint64 { return s.payloadsSynced.Load() }

// Committed returns the last committed checkpoint record without the
// store mutex (status never waits for storage); ok is false before the
// first commit of this index.
func (s *Store) Committed() (Committed, bool) {
	rec := s.committed.Load()
	if rec == nil {
		return Committed{}, false
	}
	t := rec.Totals
	n := func(v uint64) int { return int(v) }
	return Committed{Epoch: rec.Epoch, Clean: rec.Clean, Through: rec.Through, Floor: rec.Floor, NextFloor: rec.NextFloor, Totals: Totals{Objects: n(t.Objects), Retired: n(t.Retired),
		Entries: n(t.Names + t.Removed), Receipts: n(t.Receipts), Names: n(t.Names), Removed: n(t.Removed), Pins: n(t.Pins),
		ActivePins: n(t.ActivePins), Orphans: n(t.Orphans), Bytes: Bytes(t.LogicalBytes), OrphanBytes: Bytes(t.OrphanBytes)}}, true
}

// VerifyIndex is the index part of the background pass run to the end
// (plan 2.2): it commits what the layer holds, recounts the index alone
// against the checkpoint record (checkIndex) and compares the running
// totals and set digests with the record. A mismatch closes the store's
// read gate and returns an IO error: the service refuses to open on it.
func (s *Store) VerifyIndex(ctx context.Context) (Totals, error) {
	for range 3 {
		if err := s.flushLayer(ctx, false); err != nil {
			return Totals{}, err
		}
		s.mu.Lock()
		if s.cat.job == nil && s.cat.current.keys == 0 {
			defer s.mu.Unlock()
			return s.verifyCommitted(ctx)
		}
		s.mu.Unlock() // a writer slipped in: commit again
	}
	return Totals{}, fmt.Errorf("%w: index kept changing during verification", fsapi.Busy)
}

// verifyCommitted checks an index that holds the whole catalog: s.mu is
// held, the layer is empty and no commit runs.
func (s *Store) verifyCommitted(ctx context.Context) (Totals, error) {
	if err := s.readable(ctx); err != nil {
		return Totals{}, err
	}
	rec, err := checkIndex(s.idx, s.config.Volume, s.config.Root, nil)
	if err == nil && (recordTotals(s.cat.totals) != rec.Totals || payloadless(s.cat.digests) != payloadless(rec.Digests)) {
		err = fmt.Errorf("%w: running catalog totals or set digests differ from checkpoint record %d", fsapi.IO, rec.Epoch)
	}
	if err != nil {
		s.ready = false
		return Totals{}, s.cat.fail(err)
	}
	t := s.cat.catalogTotals()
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
	return s.cat.object(id)
}

// EntryAt returns one name at position, tombstones included (their revision
// is kept). ok is false for a name never used in parent.
func (s *Store) EntryAt(ctx context.Context, position fsapi.Position, parent fsapi.ObjectID, name string) (Entry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.at(ctx, position); err != nil {
		return Entry{}, false, err
	}
	return s.cat.entry(entryKey{parent, name})
}

// NamesAt returns up to limit live names of parent at position, in raw byte
// order: one seek in ent plus limit.
func (s *Store) NamesAt(ctx context.Context, position fsapi.Position, parent fsapi.ObjectID, limit int) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.at(ctx, position); err != nil {
		return nil, err
	}
	var names []string
	err := s.cat.names(parent, "", limit, func(e Entry) bool { names = append(names, e.Name); return true })
	return names, err
}

// Pin returns one pin by ID, active or released: one index read.
func (s *Store) Pin(ctx context.Context, id fsapi.UUID) (Pin, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readable(ctx); err != nil {
		return Pin{}, false, err
	}
	return s.cat.pin(id)
}

// PinsOf returns every pin of one object, active or released, sorted by pin
// ID as in an exported image: one seek in pinobj plus the object's pins.
func (s *Store) PinsOf(ctx context.Context, object fsapi.ObjectID) ([]Pin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readable(ctx); err != nil {
		return nil, err
	}
	out, err := s.cat.pinsOf(object)
	if out == nil && err == nil {
		out = []Pin{}
	}
	return out, err
}

// Orphans returns up to limit reclaim candidates (allocated, no link, no
// reference, not the root) after the exclusive cursor, in ID order: one
// seek in orph plus limit. A zero cursor starts at the first.
func (s *Store) Orphans(ctx context.Context, after fsapi.ObjectID, limit int) ([]fsapi.ObjectID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readable(ctx); err != nil {
		return nil, err
	}
	if limit < 1 {
		return nil, fsapi.Invalid
	}
	return s.cat.orphans(after, limit)
}
