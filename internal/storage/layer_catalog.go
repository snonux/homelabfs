package storage

import (
	"bytes"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// The catalog in index records (S4b): conversions between the storage types
// and the index's, the typed reads through the layer, the merge of one
// command's overlay into the current layer, and wholesale loads.

func toRecord(o Object) index.ObjectRecord {
	r := index.ObjectRecord{Descriptor: index.Descriptor(o.Descriptor), Attr: o.Attr, Text: slices.Clone(o.Text), LedgerRevision: o.LedgerRevision}
	for _, ref := range o.References {
		r.References = append(r.References, index.Reference(ref))
	}
	if o.Parent != nil {
		p := index.Parent(*o.Parent)
		r.Parent = &p
	}
	if len(r.Text) == 0 {
		r.Text = nil
	}
	return r
}

func fromRecord(r index.ObjectRecord) Object {
	o := Object{Descriptor: Descriptor(r.Descriptor), Attr: r.Attr, Text: r.Text, LedgerRevision: r.LedgerRevision}
	for _, ref := range r.References {
		o.References = append(o.References, Reference(ref))
	}
	if r.Parent != nil {
		p := Parent(*r.Parent)
		o.Parent = &p
	}
	return o
}

// own refuses an ID of another home: every key of the catalog buckets is an
// allocation of this volume.
func (l *layered) own(id fsapi.ObjectID) bool { return id.Home == l.volume }

// object reads one allocated object.
func (l *layered) object(id fsapi.ObjectID) (Object, bool, error) {
	if !l.own(id) {
		return Object{}, false, l.err
	}
	v, ok, err := l.get(index.Objects, index.AllocationKey(id.Allocation))
	if err != nil || !ok {
		return Object{}, false, err
	}
	r, err := index.DecodeObject(v)
	return fromRecord(r), err == nil, l.fail(err)
}

// entry reads one name: a live name from ent, else a removed one from tomb.
func (l *layered) entry(k entryKey) (Entry, bool, error) {
	if !l.own(k.parent) {
		return Entry{}, false, l.err
	}
	key := index.NameKey(k.parent.Allocation, k.name)
	v, ok, err := l.get(index.Entries, key)
	if err != nil {
		return Entry{}, false, err
	}
	if ok {
		r, e := index.DecodeEntry(v)
		target := r.Target
		return Entry{Parent: k.parent, Name: k.name, Revision: r.Revision, Target: &target}, e == nil, l.fail(e)
	}
	if v, ok, err = l.get(index.Tombs, key); err != nil || !ok {
		return Entry{}, false, err
	}
	rev, err := index.DecodeRevision(v)
	return Entry{Parent: k.parent, Name: k.name, Revision: rev}, err == nil, l.fail(err)
}

// names calls fn for up to limit live names of parent after the exclusive
// cursor, in raw byte order, until fn returns false: one seek in ent plus
// the names visited.
func (l *layered) names(parent fsapi.ObjectID, after string, limit int, fn func(Entry) bool) error {
	if !l.own(parent) || limit < 1 {
		return l.err
	}
	prefix := index.NameKey(parent.Allocation, "")
	from := index.NameKey(parent.Allocation, after)
	if after != "" {
		from = append(from, 0) // exclusive
	}
	var bad error
	err := l.scan(index.Entries, prefix, from, limit, func(k string, v []byte) bool {
		r, e := index.DecodeEntry(v)
		if e != nil {
			bad = e
			return false
		}
		target := r.Target
		return fn(Entry{Parent: parent, Name: k[len(prefix):], Revision: r.Revision, Target: &target})
	})
	return firstErr(err, l.fail(bad))
}

func firstErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// pin reads one pin, active or released.
func (l *layered) pin(id fsapi.UUID) (Pin, bool, error) {
	v, ok, err := l.get(index.Pins, index.UUIDKey(id))
	if err != nil || !ok {
		return Pin{}, false, err
	}
	r, err := index.DecodePin(v)
	return Pin{ID: id, Object: r.Object, Generation: r.Generation, Incarnation: r.Incarnation, Active: r.Active}, err == nil, l.fail(err)
}

// pinsOf returns every pin of one object, sorted by pin ID: one seek in
// pinobj plus one read per pin.
func (l *layered) pinsOf(object fsapi.ObjectID) ([]Pin, error) {
	if !l.own(object) {
		return nil, l.err
	}
	var ids []fsapi.UUID
	err := l.scan(index.PinsByObject, index.AllocationKey(object.Allocation), nil, maxInt, func(k string, _ []byte) bool {
		_, id, _ := index.ParsePairKey([]byte(k))
		ids = append(ids, id)
		return true
	})
	out := make([]Pin, 0, len(ids))
	for _, id := range ids {
		p, ok, e := l.pin(id)
		if e == nil && !ok {
			e = l.fail(fmt.Errorf("%w: pinobj lists a pin the index does not hold", fsapi.IO))
		}
		if err = firstErr(err, e); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, err
}

// retiredAs reads one retired descriptor.
func (l *layered) retiredAs(id fsapi.ObjectID) (Descriptor, bool, error) {
	if !l.own(id) {
		return Descriptor{}, false, l.err
	}
	v, ok, err := l.get(index.Retired, index.AllocationKey(id.Allocation))
	if err != nil || !ok {
		return Descriptor{}, false, err
	}
	d, err := index.DecodeDescriptor(v)
	return Descriptor(d), err == nil, l.fail(err)
}

// receipt reads the receipt of one slot.
func (l *layered) receipt(slot uint64) (Receipt, bool, error) {
	v, ok, err := l.get(index.Receipts, index.SlotKey(slot))
	if err != nil || !ok {
		return Receipt{}, false, err
	}
	r, err := index.DecodeReceipt(v)
	return Receipt{Sequence: slot, ID: r.ID, SHA256: r.SHA256}, err == nil, l.fail(err)
}

// operationSlot reads the slot of an applied operation ID.
func (l *layered) operationSlot(id fsapi.UUID) (uint64, bool, error) {
	v, ok, err := l.get(index.OperationIDs, index.UUIDKey(id))
	if err != nil || !ok {
		return 0, false, err
	}
	slot, err := index.ParseSlot(v)
	return slot, err == nil, l.fail(err)
}

// orphans returns up to limit reclaim candidates after the exclusive
// cursor, in ID order: one seek in orph plus limit.
func (l *layered) orphans(after fsapi.ObjectID, limit int) ([]fsapi.ObjectID, error) {
	// IDs order by home, then allocation; every orphan has this volume's
	// home, so a cursor of a lower home starts at the first, of a higher
	// home past the last.
	var from []byte
	switch c := bytes.Compare(after.Home[:], l.volume[:]); {
	case c > 0:
		return nil, l.err
	case c == 0:
		from = append(index.AllocationKey(after.Allocation), 0)
	}
	var out []fsapi.ObjectID
	err := l.scan(index.Orphans, nil, from, limit, func(k string, _ []byte) bool {
		var a fsapi.UUID
		copy(a[:], k)
		out = append(out, fsapi.ObjectID{Home: l.volume, Allocation: a})
		return true
	})
	return out, err
}

// catalogTotals returns the running totals of the whole catalog.
func (l *layered) catalogTotals() Totals {
	r := l.totals.records
	return Totals{Objects: r[index.Objects], Retired: r[index.Retired], Entries: r[index.Entries] + r[index.Tombs],
		Names: r[index.Entries], Removed: r[index.Tombs], Receipts: r[index.Receipts], Pins: r[index.Pins],
		ActivePins: l.totals.activePins, Orphans: r[index.Orphans], Bytes: l.totals.bytes, OrphanBytes: l.totals.orphanBytes}
}

// mergeOverlay writes one checked overlay and its receipt into the current
// layer: the command's delta (design W6, W7).
func (l *layered) mergeOverlay(ov *overlay, receipt Receipt) {
	for id := range ov.gone {
		l.write(index.Objects, index.AllocationKey(id.Allocation), nil)
		l.write(index.Orphans, index.AllocationKey(id.Allocation), nil)
	}
	for _, o := range ov.objects {
		l.putObject(o)
	}
	for _, d := range ov.retired {
		l.putRetired(d)
	}
	for _, e := range ov.entries {
		l.putEntry(e)
	}
	for _, k := range ov.unnamed {
		key := index.NameKey(k.parent.Allocation, k.name)
		l.write(index.Entries, key, nil)
		l.write(index.Tombs, key, nil)
	}
	for _, p := range ov.pins {
		l.putPin(p)
	}
	l.putReceipt(receipt)
}

// orphaned reports whether o is a reclaim candidate: allocated, no link,
// no reference, not the root.
func (l *layered) orphaned(o Object) bool {
	return o.Attr.Object != l.root && o.Attr.Nlink == 0 && len(o.References) == 0
}

func (l *layered) putObject(o Object) {
	key := index.AllocationKey(o.Attr.Object.Allocation)
	l.write(index.Objects, key, index.EncodeObject(toRecord(o)))
	if l.orphaned(o) {
		l.write(index.Orphans, key, []byte{})
	} else {
		l.write(index.Orphans, key, nil)
	}
}

func (l *layered) putRetired(d Descriptor) {
	l.write(index.Retired, index.AllocationKey(d.Object.Allocation), index.EncodeDescriptor(index.Descriptor(d)))
}

// putEntry writes a live name to ent and removes its tombstone, or a
// removed name to tomb and removes its live record.
func (l *layered) putEntry(e Entry) {
	key := index.NameKey(e.Parent.Allocation, e.Name)
	if e.Target != nil {
		l.write(index.Entries, key, index.EncodeEntry(index.EntryRecord{Revision: e.Revision, Target: *e.Target}))
		l.write(index.Tombs, key, nil)
		return
	}
	l.write(index.Tombs, key, index.EncodeRevision(e.Revision))
	l.write(index.Entries, key, nil)
}

// putPin writes a pin and its pinobj key. The release frame reference
// (decision P5) is not known to storage at S4b; it stays nil.
func (l *layered) putPin(p Pin) {
	l.write(index.Pins, index.UUIDKey(p.ID), index.EncodePin(index.PinRecord{Object: p.Object, Generation: p.Generation, Incarnation: p.Incarnation, Active: p.Active}))
	l.write(index.PinsByObject, index.PairKey(p.Object.Allocation, p.ID), []byte{})
}

func (l *layered) putReceipt(r Receipt) {
	l.write(index.Receipts, index.SlotKey(r.Sequence), index.EncodeReceipt(index.ReceiptRecord{ID: r.ID, SHA256: r.SHA256}))
	l.write(index.OperationIDs, index.UUIDKey(r.ID), index.SlotKey(r.Sequence))
}

// loadImage writes a whole image's catalog into the current layer of an
// empty layered (format, open, restore, projection). Duplicate keys are
// refused. Payloads and position are the caller's.
func (l *layered) loadImage(image Image) error {
	for _, o := range image.Objects {
		if _, dup, _ := l.object(o.Attr.Object); dup || !l.own(o.Attr.Object) {
			return fsapi.Invalid
		}
		l.putObject(o)
	}
	for _, e := range image.Entries {
		if _, dup, _ := l.entry(entryKey{e.Parent, e.Name}); dup || !l.own(e.Parent) {
			return fsapi.Invalid
		}
		l.putEntry(e)
	}
	for _, p := range image.Pins {
		if _, dup, _ := l.pin(p.ID); dup || !l.own(p.Object) {
			return fsapi.Invalid
		}
		l.putPin(p)
	}
	for _, d := range image.Retired {
		if _, dup, _ := l.retiredAs(d.Object); dup || !l.own(d.Object) {
			return fsapi.Invalid
		}
		l.putRetired(d)
	}
	for _, r := range image.Receipts {
		l.putReceipt(r)
	}
	return l.err
}

// Readers of the store's catalog (catalogReader). A failed index read
// counts as "absent" here and is kept in the layer's sticky error, which
// every caller checks before it trusts the result (Apply refuses, the
// store blocks).

func (s *Store) object(id fsapi.ObjectID) (Object, bool) {
	o, ok, _ := s.cat.object(id)
	return o, ok
}

func (s *Store) entry(k entryKey) (Entry, bool) {
	e, ok, _ := s.cat.entry(k)
	return e, ok
}

func (s *Store) retiredAs(id fsapi.ObjectID) (Descriptor, bool) {
	d, ok, _ := s.cat.retiredAs(id)
	return d, ok
}

func (s *Store) pinAt(id fsapi.UUID) (Pin, bool) {
	p, ok, _ := s.cat.pin(id)
	return p, ok
}

// liveChildren calls fn for every live name of dir, in name order, until fn
// returns false: one seek in ent plus the names visited.
func (s *Store) liveChildren(dir fsapi.ObjectID, fn func(Entry) bool) {
	_ = s.cat.names(dir, "", maxInt, fn)
}

// hasLiveChild reports whether dir holds a live name: one seek.
func (s *Store) hasLiveChild(dir fsapi.ObjectID) bool {
	found := false
	s.liveChildren(dir, func(Entry) bool { found = true; return false })
	return found
}

// catalogErr is the layer's sticky error, as the error of a catalog check.
func (s *Store) catalogErr() error { return s.cat.err }
