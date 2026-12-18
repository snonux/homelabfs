package storage

import (
	"bytes"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// The catalog in index records (S4b B3): conversions between the storage
// types and the index's, the typed reads through the layer, and the writes
// that keep the shadow layer in step with the maps.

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
		return Object{}, false, nil
	}
	v, ok, err := l.get(index.Objects, index.AllocationKey(id.Allocation))
	if err != nil || !ok {
		return Object{}, false, err
	}
	r, err := index.DecodeObject(v)
	return fromRecord(r), err == nil, err
}

// entry reads one name: a live name from ent, else a removed one from tomb.
func (l *layered) entry(k entryKey) (Entry, bool, error) {
	if !l.own(k.parent) {
		return Entry{}, false, nil
	}
	key := index.NameKey(k.parent.Allocation, k.name)
	v, ok, err := l.get(index.Entries, key)
	if err != nil {
		return Entry{}, false, err
	}
	if ok {
		r, e := index.DecodeEntry(v)
		target := r.Target
		return Entry{Parent: k.parent, Name: k.name, Revision: r.Revision, Target: &target}, e == nil, e
	}
	if v, ok, err = l.get(index.Tombs, key); err != nil || !ok {
		return Entry{}, false, err
	}
	rev, err := index.DecodeRevision(v)
	return Entry{Parent: k.parent, Name: k.name, Revision: rev}, err == nil, err
}

// names returns up to limit live names of parent after the exclusive
// cursor, in raw byte order: one seek in ent plus the names returned.
func (l *layered) names(parent fsapi.ObjectID, after string, limit int) ([]Entry, error) {
	if !l.own(parent) || limit < 1 {
		return nil, nil
	}
	prefix := index.NameKey(parent.Allocation, "")
	from := index.NameKey(parent.Allocation, after)
	if after != "" {
		from = append(from, 0) // exclusive
	}
	var out []Entry
	var bad error
	err := l.scan(index.Entries, prefix, from, limit, func(k string, v []byte) {
		r, e := index.DecodeEntry(v)
		target := r.Target
		bad = firstErr(bad, e)
		out = append(out, Entry{Parent: parent, Name: k[len(prefix):], Revision: r.Revision, Target: &target})
	})
	return out, firstErr(err, bad)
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
	return Pin{ID: id, Object: r.Object, Generation: r.Generation, Incarnation: r.Incarnation, Active: r.Active}, err == nil, err
}

// pinsOf returns every pin of one object, sorted by pin ID: one seek in
// pinobj plus one read per pin.
func (l *layered) pinsOf(object fsapi.ObjectID) ([]Pin, error) {
	if !l.own(object) {
		return nil, nil
	}
	var ids []fsapi.UUID
	err := l.scan(index.PinsByObject, index.AllocationKey(object.Allocation), nil, int(^uint(0)>>1), func(k string, _ []byte) {
		_, id, _ := index.ParsePairKey([]byte(k))
		ids = append(ids, id)
	})
	out := make([]Pin, 0, len(ids))
	for _, id := range ids {
		p, ok, e := l.pin(id)
		if e == nil && !ok {
			e = fmt.Errorf("%w: pinobj lists a pin the index does not hold", fsapi.IO)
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
		return Descriptor{}, false, nil
	}
	v, ok, err := l.get(index.Retired, index.AllocationKey(id.Allocation))
	if err != nil || !ok {
		return Descriptor{}, false, err
	}
	d, err := index.DecodeDescriptor(v)
	return Descriptor(d), err == nil, err
}

// receipt reads the receipt of one slot.
func (l *layered) receipt(slot uint64) (Receipt, bool, error) {
	v, ok, err := l.get(index.Receipts, index.SlotKey(slot))
	if err != nil || !ok {
		return Receipt{}, false, err
	}
	r, err := index.DecodeReceipt(v)
	return Receipt{Sequence: slot, ID: r.ID, SHA256: r.SHA256}, err == nil, err
}

// operationSlot reads the slot of an applied operation ID.
func (l *layered) operationSlot(id fsapi.UUID) (uint64, bool, error) {
	v, ok, err := l.get(index.OperationIDs, index.UUIDKey(id))
	if err != nil || !ok {
		return 0, false, err
	}
	slot, err := index.ParseSlot(v)
	return slot, err == nil, err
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
		return nil, nil
	case c == 0:
		from = append(index.AllocationKey(after.Allocation), 0)
	}
	var out []fsapi.ObjectID
	err := l.scan(index.Orphans, nil, from, limit, func(k string, _ []byte) {
		var a fsapi.UUID
		copy(a[:], k)
		out = append(out, fsapi.ObjectID{Home: l.volume, Allocation: a})
	})
	return out, err
}

// catalogTotals returns the running totals in the shape of the maps'
// totals (Entries counts live and removed names).
func (l *layered) catalogTotals() Totals {
	r := l.totals.records
	return Totals{Objects: r[index.Objects], Retired: r[index.Retired], Entries: r[index.Entries] + r[index.Tombs], Receipts: r[index.Receipts], Bytes: l.totals.bytes}
}

// mirror writes one merged overlay and its receipt into the current layer,
// key by key, as merge writes them into the maps. Callers hold s.mu.
func (l *layered) mirror(s *Store, ov *overlay, receipt Receipt) {
	for id := range ov.gone {
		l.write(index.Objects, index.AllocationKey(id.Allocation), nil)
		l.write(index.Orphans, index.AllocationKey(id.Allocation), nil)
	}
	for _, o := range ov.objects {
		l.putObject(s, o)
	}
	for _, d := range ov.retired {
		l.write(index.Retired, index.AllocationKey(d.Object.Allocation), index.EncodeDescriptor(index.Descriptor(d)))
	}
	for _, e := range ov.entries {
		l.putEntry(e)
	}
	for _, p := range ov.pins {
		l.putPin(p)
	}
	l.putReceipt(receipt)
}

func (l *layered) putObject(s *Store, o Object) {
	key := index.AllocationKey(o.Attr.Object.Allocation)
	l.write(index.Objects, key, index.EncodeObject(toRecord(o)))
	if s.orphaned(o) {
		l.write(index.Orphans, key, []byte{})
	} else {
		l.write(index.Orphans, key, nil)
	}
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
// (decision P5) is not known to storage at B3; it stays nil.
func (l *layered) putPin(p Pin) {
	l.write(index.Pins, index.UUIDKey(p.ID), index.EncodePin(index.PinRecord{Object: p.Object, Generation: p.Generation, Incarnation: p.Incarnation, Active: p.Active}))
	l.write(index.PinsByObject, index.PairKey(p.Object.Allocation, p.ID), []byte{})
}

func (l *layered) putReceipt(r Receipt) {
	l.write(index.Receipts, index.SlotKey(r.Sequence), index.EncodeReceipt(index.ReceiptRecord{ID: r.ID, SHA256: r.SHA256}))
	l.write(index.OperationIDs, index.UUIDKey(r.ID), index.SlotKey(r.Sequence))
}

// load writes the whole catalog of s into the current layer of an empty
// layered: the shadow of a wholesale load (format, open, restore,
// projection). Callers hold s.mu or own s alone.
func (l *layered) load(s *Store) {
	for _, o := range s.objects {
		l.putObject(s, o)
	}
	for _, d := range s.retired {
		l.write(index.Retired, index.AllocationKey(d.Object.Allocation), index.EncodeDescriptor(index.Descriptor(d)))
	}
	for _, e := range s.entries {
		l.putEntry(e)
	}
	for _, p := range s.pins {
		l.putPin(p)
	}
	for _, r := range s.receipts {
		l.putReceipt(r)
	}
}

// attachLayer gives s a shadow catalog in ix, an empty HFSIDX 2.0 index,
// loaded from the maps now and kept in step from then on (S4b B3; the
// internal constructor of the layer). The maps stay the source of truth.
func (s *Store) attachLayer(ix index.Index) *layered {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cat = newLayered(ix, s.config.Volume)
	s.cat.load(s)
	return s.cat
}

// reloadLayer replaces the shadow after a wholesale load of the maps with
// a fresh one over a new, empty model index, loaded from the maps. Test
// settings of the old shadow (blind, slice) are not carried over.
func (s *Store) reloadLayer() {
	if s.cat == nil {
		return
	}
	s.cat = newLayered(index.NewModelLayout(false, index.V2), s.config.Volume)
	s.cat.load(s)
}
