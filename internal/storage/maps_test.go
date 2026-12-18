package storage

import (
	"crypto/sha256"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// mapCatalog is a catalog in Go maps (tests only, since S4b B4 removed the
// store's maps): read from a store, or kept by a test as an independent
// model, and checked by the full rules over the maps.
type mapCatalog struct {
	config   Config
	objects  map[fsapi.ObjectID]Object
	entries  map[entryKey]Entry
	pins     map[fsapi.UUID]Pin
	retired  map[fsapi.ObjectID]Descriptor
	receipts map[uint64]Receipt
}

func newMapCatalog(c Config) *mapCatalog {
	return &mapCatalog{config: c, objects: map[fsapi.ObjectID]Object{}, entries: map[entryKey]Entry{},
		pins: map[fsapi.UUID]Pin{}, retired: map[fsapi.ObjectID]Descriptor{}, receipts: map[uint64]Receipt{}}
}

// mapsOf reads the whole catalog of s, through its layers, into maps.
func mapsOf(s *Store) *mapCatalog {
	s.mu.Lock()
	defer s.mu.Unlock()
	image, err := s.catalogImage(func(Object) error { return nil })
	if err != nil {
		panic(fmt.Sprintf("read catalog: %v", err))
	}
	m := newMapCatalog(s.config)
	m.load(image)
	return m
}

func (m *mapCatalog) load(image Image) {
	for _, o := range image.Objects {
		m.objects[o.Attr.Object] = o
	}
	for _, e := range image.Entries {
		m.entries[entryKey{e.Parent, e.Name}] = e
	}
	for _, p := range image.Pins {
		m.pins[p.ID] = p
	}
	for _, d := range image.Retired {
		m.retired[d.Object] = d
	}
	for _, r := range image.Receipts {
		m.receipts[r.Sequence] = r
	}
}

// applyOp moves an independent model by one accepted operation, from the
// operation alone: its afterimages, a reclaim's retirement, its receipt.
func (m *mapCatalog) applyOp(op Operation) {
	if _, dup := m.receipts[op.Position.Sequence]; dup {
		return
	}
	for _, c := range op.Objects {
		m.objects[c.After.Attr.Object] = cloneObject(c.After)
	}
	for _, c := range op.Entries {
		m.entries[entryKey{c.After.Parent, c.After.Name}] = cloneEntry(c.After)
	}
	for _, c := range op.Pins {
		m.pins[c.After.ID] = c.After
	}
	if op.Kind == Reclaim {
		m.retired[op.Object] = m.objects[op.Object].Descriptor
		delete(m.objects, op.Object)
	}
	raw, _ := operationBytes(op)
	m.receipts[op.Position.Sequence] = Receipt{op.Position.Sequence, op.ID, sha256.Sum256(raw)}
}

func (m *mapCatalog) object(id fsapi.ObjectID) (Object, bool) {
	o, ok := m.objects[id]
	return o, ok
}

func (m *mapCatalog) entry(k entryKey) (Entry, bool) {
	e, ok := m.entries[k]
	return e, ok
}

func (m *mapCatalog) retiredAs(id fsapi.ObjectID) (Descriptor, bool) {
	d, ok := m.retired[id]
	return d, ok
}

// liveChildren scans every name: the full rule, independent of any order.
func (m *mapCatalog) liveChildren(dir fsapi.ObjectID, fn func(Entry) bool) {
	for _, e := range m.entries {
		if e.Parent == dir && e.Target != nil && !fn(e) {
			return
		}
	}
}

// validate is the full check of every key over the maps.
func (m *mapCatalog) validate() error {
	if err := checkRoot(m, m.config); err != nil {
		return err
	}
	for id, o := range m.objects {
		if err := checkObject(m, m.config, id, o); err != nil {
			return err
		}
	}
	for _, e := range m.entries {
		if err := checkEntry(m, m.config, e); err != nil {
			return err
		}
	}
	for id, d := range m.retired {
		if err := checkRetired(m, m.config.Volume, id, d); err != nil {
			return err
		}
	}
	for _, p := range m.pins {
		if err := checkPin(m, p); err != nil {
			return err
		}
	}
	return nil
}

// names are the live names of dir, in raw byte order.
func (m *mapCatalog) names(dir fsapi.ObjectID) []string {
	var out []string
	for k, e := range m.entries {
		if k.parent == dir && e.Target != nil {
			out = append(out, k.name)
		}
	}
	slices.Sort(out)
	return out
}

// orphans are the reclaim candidates, in ID order.
func (m *mapCatalog) orphans() []fsapi.ObjectID {
	var out []fsapi.ObjectID
	for id, o := range m.objects {
		if id != m.config.Root && o.Attr.Nlink == 0 && len(o.References) == 0 {
			out = append(out, id)
		}
	}
	slices.SortFunc(out, lessID)
	return out
}

// totals counts the model as the store's running totals count.
func (m *mapCatalog) totals() Totals {
	var t Totals
	t.Objects, t.Retired, t.Entries, t.Receipts, t.Pins = len(m.objects), len(m.retired), len(m.entries), len(m.receipts), len(m.pins)
	for _, e := range m.entries {
		t.Names += boolInt(e.Target != nil)
	}
	t.Removed = t.Entries - t.Names
	for _, p := range m.pins {
		t.ActivePins += boolInt(p.Active)
	}
	for _, o := range m.objects {
		t.Bytes = t.Bytes.Add(o.Attr.Size)
	}
	for _, id := range m.orphans() {
		t.Orphans++
		t.OrphanBytes = t.OrphanBytes.Add(m.objects[id].Attr.Size)
	}
	return t
}
