package fsservice

import (
	"bytes"
	"context"
	"math"
	"slices"
	"sort"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/workstats"
)

type nameKey struct {
	parent fsapi.ObjectID
	name   string
}
type plan struct {
	authorizations []record.Authorization
	source         catalogSource
	// totals are the source's catalog totals before this plan's changes.
	totals storage.Totals
	// objects and entries cache what the plan read from source, plus its own
	// changes. original keeps the source state of every object read, so the
	// budget check can apply the plan's size changes to the running totals.
	objects  map[fsapi.ObjectID]storage.Object
	original map[fsapi.ObjectID]storage.Object
	created  map[fsapi.ObjectID]bool
	before   map[fsapi.ObjectID]storage.Object
	changed  map[fsapi.ObjectID]storage.Object
	entries  map[nameKey]storage.Entry
	inSource map[nameKey]storage.Entry
	newNames map[nameKey]bool
	edits    []record.EntryEdit
	now      fsapi.Timestamp
}

// catalogSource is what a plan reads on demand: single objects and names,
// and up to limit live names of a directory (task 7z4). Lookups are
// logarithmic for the store source; names is logarithmic plus limit.
type catalogSource interface {
	object(fsapi.ObjectID) (storage.Object, bool, error)
	entry(fsapi.ObjectID, string) (storage.Entry, bool, error)
	names(fsapi.ObjectID, int) ([]string, error)
}

func emptyPlan(source catalogSource, totals storage.Totals, now fsapi.Timestamp) *plan {
	return &plan{source: source, totals: totals, objects: make(map[fsapi.ObjectID]storage.Object), original: make(map[fsapi.ObjectID]storage.Object), created: make(map[fsapi.ObjectID]bool), before: make(map[fsapi.ObjectID]storage.Object), changed: make(map[fsapi.ObjectID]storage.Object), entries: make(map[nameKey]storage.Entry), inSource: make(map[nameKey]storage.Entry), newNames: make(map[nameKey]bool), now: now}
}

// newPlan plans over a whole exported image: the controlled and logical
// paths, which still capture images. It indexes every object and name once.
func newPlan(image storage.Image, now fsapi.Timestamp) *plan {
	src := imageSource{objects: make(map[fsapi.ObjectID]storage.Object, len(image.Objects)), entries: make(map[nameKey]storage.Entry, len(image.Entries)), live: make(map[fsapi.ObjectID][]string)}
	workstats.Visited(len(image.Objects) + len(image.Entries))
	for _, o := range image.Objects {
		src.objects[o.Attr.Object] = o
	}
	for _, e := range image.Entries {
		src.entries[nameKey{e.Parent, e.Name}] = e
		if e.Target != nil {
			src.live[e.Parent] = append(src.live[e.Parent], e.Name)
		}
	}
	// Counted by ID and name key, as the former plan's maps counted them (a
	// combined logical image could repeat neither, but the count is exact).
	t := storage.Totals{Position: image.Position, Objects: len(src.objects), Retired: len(image.Retired), Entries: len(src.entries), Receipts: len(image.Receipts)}
	for _, o := range src.objects {
		t.Bytes = t.Bytes.Add(o.Attr.Size)
	}
	return emptyPlan(src, t, now)
}

// countImage counts one image as the store counts its catalog.
func countImage(image storage.Image) storage.Totals {
	workstats.Visited(len(image.Objects))
	t := storage.Totals{Position: image.Position, Objects: len(image.Objects), Retired: len(image.Retired), Entries: len(image.Entries), Receipts: len(image.Receipts)}
	for _, o := range image.Objects {
		t.Bytes = t.Bytes.Add(o.Attr.Size)
	}
	return t
}

type imageSource struct {
	objects map[fsapi.ObjectID]storage.Object
	entries map[nameKey]storage.Entry
	live    map[fsapi.ObjectID][]string
}

func (s imageSource) object(id fsapi.ObjectID) (storage.Object, bool, error) {
	o, ok := s.objects[id]
	return o, ok, nil
}
func (s imageSource) entry(parent fsapi.ObjectID, name string) (storage.Entry, bool, error) {
	e, ok := s.entries[nameKey{parent, name}]
	return e, ok, nil
}
func (s imageSource) names(id fsapi.ObjectID, limit int) ([]string, error) {
	names := s.live[id]
	return names[:min(limit, len(names))], nil
}

// verifyCatalogIndex is the open-time full recount (a variable so a test can
// present a mismatching count).
var verifyCatalogIndex = (*storage.Store).VerifyIndex

// storePlan plans against the applied store at its installed position,
// reading only the objects and names the command names (task 7z4). The
// totals come from the store's running totals; no export, no full pass.
func storePlan(ctx context.Context, store *storage.Store, now fsapi.Timestamp) (*plan, error) {
	totals, err := store.Totals(ctx)
	if err != nil {
		return nil, err
	}
	return emptyPlan(storeSource{ctx: ctx, store: store, at: totals.Position}, totals, now), nil
}

type storeSource struct {
	ctx   context.Context
	store *storage.Store
	at    fsapi.Position
}

// sourceError marks a failure of the store itself while a plan read it. It
// blocks serving, as a failed export did.
type sourceError struct{ error }

func (e sourceError) Unwrap() error { return e.error }

func (s storeSource) object(id fsapi.ObjectID) (storage.Object, bool, error) {
	workstats.Visited(1)
	o, ok, err := s.store.ObjectAt(s.ctx, s.at, id)
	if err != nil {
		return o, false, sourceError{err}
	}
	return o, ok, nil
}
func (s storeSource) entry(parent fsapi.ObjectID, name string) (storage.Entry, bool, error) {
	workstats.Visited(1)
	e, ok, err := s.store.EntryAt(s.ctx, s.at, parent, name)
	if err != nil {
		return e, false, sourceError{err}
	}
	return e, ok, nil
}
func (s storeSource) names(id fsapi.ObjectID, limit int) ([]string, error) {
	names, err := s.store.NamesAt(s.ctx, s.at, id, limit)
	workstats.Visited(1 + len(names))
	if err != nil {
		return nil, sourceError{err}
	}
	return names, nil
}

func (p *plan) object(id fsapi.ObjectID) (storage.Object, error) {
	if o, ok := p.objects[id]; ok {
		return o, nil
	}
	o, ok, err := p.source.object(id)
	if err != nil {
		return o, err
	}
	if !ok {
		return o, fsapi.NotFound
	}
	p.objects[id] = o
	p.original[id] = o
	return o, nil
}

// add records an object the plan creates.
func (p *plan) add(o storage.Object) {
	p.objects[o.Attr.Object] = o
	p.created[o.Attr.Object] = true
}
func (p *plan) directory(id fsapi.ObjectID) (storage.Object, error) {
	o, err := p.object(id)
	if err != nil {
		return o, err
	}
	if o.Attr.Kind != fsapi.Directory {
		return o, fsapi.NotDirectory
	}
	if o.Attr.Nlink == 0 {
		return o, fsapi.NotFound
	}
	return o, nil
}
func (p *plan) entry(parent fsapi.ObjectID, name string) (storage.Entry, error) {
	k := nameKey{parent, name}
	if e, ok := p.entries[k]; ok {
		return e, nil
	}
	e, ok, err := p.source.entry(parent, name)
	if err != nil {
		return storage.Entry{}, err
	}
	if !ok {
		return storage.Entry{Parent: parent, Name: name}, nil
	}
	p.entries[k] = e
	p.inSource[k] = e
	return e, nil
}
func (p *plan) touch(id fsapi.ObjectID) (storage.Object, error) {
	if o, ok := p.changed[id]; ok {
		return o, nil
	}
	old, err := p.object(id)
	if err != nil {
		return old, err
	}
	if old.Attr.Revision == math.MaxUint64 {
		return old, fsapi.NoSpace
	}
	p.before[id] = old
	o := old
	o.References = slices.Clone(old.References)
	if old.Parent != nil {
		v := *old.Parent
		o.Parent = &v
	}
	o.Attr.Revision++
	o.Attr.Ctime = p.now
	p.save(o)
	return o, nil
}
func (p *plan) save(o storage.Object) { p.changed[o.Attr.Object] = o; p.objects[o.Attr.Object] = o }
func (p *plan) alterName(parent fsapi.ObjectID, name string, target *fsapi.ObjectID) error {
	old, err := p.entry(parent, name)
	if err != nil {
		return err
	}
	if old.Revision == math.MaxUint64 {
		return fsapi.NoSpace
	}
	after := storage.Entry{Parent: parent, Name: name, Revision: old.Revision + 1, Target: target}
	if old.Target != nil {
		if err := p.reference(*old.Target, storage.Reference{Parent: parent, Name: name, Revision: old.Revision}, false); err != nil {
			return err
		}
	}
	if target != nil {
		if err := p.reference(*target, storage.Reference{Parent: parent, Name: name, Revision: after.Revision}, true); err != nil {
			return err
		}
	}
	par, err := p.touch(parent)
	if err != nil {
		return err
	}
	par.Attr.Mtime = p.now
	p.save(par)
	k := nameKey{parent, name}
	if _, ok := p.inSource[k]; !ok {
		p.newNames[k] = true
	}
	p.entries[k] = after
	p.edits = append(p.edits, record.EntryEdit{Parent: parent, Name: name, Before: record.EntryState{Revision: old.Revision, Target: old.Target}, After: record.EntryState{Revision: after.Revision, Target: target}})
	return nil
}
func (p *plan) reference(id fsapi.ObjectID, ref storage.Reference, add bool) error {
	o, err := p.touch(id)
	if err != nil {
		return err
	}
	before := p.before[id]
	if o.LedgerRevision == before.LedgerRevision {
		if o.LedgerRevision == math.MaxUint64 {
			return fsapi.NoSpace
		}
		o.LedgerRevision++
	}
	if add {
		o.References = append(o.References, ref)
	} else {
		n := slices.Index(o.References, ref)
		if n < 0 {
			return fsapi.Stale
		}
		o.References = slices.Delete(o.References, n, n+1)
	}
	if o.Attr.Kind != fsapi.Directory {
		o.Attr.Nlink = uint64(len(o.References))
	} else if add {
		revision := uint64(1)
		if before.Parent != nil {
			if before.Parent.Revision == math.MaxUint64 {
				return fsapi.NoSpace
			}
			revision = before.Parent.Revision + 1
		}
		o.Parent = &storage.Parent{Revision: revision, Object: ref.Parent, EntryRevision: ref.Revision}
	}
	p.save(o)
	return nil
}
func (p *plan) dirLinks(parent fsapi.ObjectID, delta int) error {
	o, err := p.touch(parent)
	if err != nil {
		return err
	}
	if delta < 0 {
		if o.Attr.Nlink < uint64(-delta) {
			return fsapi.Invalid
		}
		o.Attr.Nlink -= uint64(-delta)
	} else {
		if o.Attr.Nlink > math.MaxUint64-uint64(delta) {
			return fsapi.NoSpace
		}
		o.Attr.Nlink += uint64(delta)
	}
	p.save(o)
	return nil
}

// empty reports whether directory id has no live name: the plan's own
// names first, then the source's secondary order, skipping the names this
// plan removed. The work is bounded by the plan's own changes.
func (p *plan) empty(id fsapi.ObjectID) (bool, error) {
	removed := map[string]bool{}
	for k, e := range p.entries {
		if k.parent != id {
			continue
		}
		if e.Target != nil {
			return false, nil
		}
		if old, ok := p.inSource[k]; ok && old.Target != nil {
			removed[k.name] = true
		}
	}
	names, err := p.source.names(id, len(removed)+1)
	if err != nil {
		return false, err
	}
	for _, name := range names {
		if !removed[name] {
			return false, nil
		}
	}
	return true, nil
}
func (p *plan) finish(kind uint16, args any) (record.Mutation, error) {
	redo := record.Redo{Entries: p.edits}
	for id, o := range p.changed {
		old := p.before[id]
		// New objects are touched while attaching their first name; their selected
		// revision is one, not an update of the unpublished temporary descriptor.
		if old.Attr.Object == (fsapi.ObjectID{}) {
			o.Attr.Revision = 1
			p.save(o)
		}
		edit := record.ObjectEdit{Object: id, ExpectedRevision: old.Attr.Revision, After: metadata(o)}
		redo.Objects = append(redo.Objects, edit)
		if o.LedgerRevision != old.LedgerRevision {
			ledger := record.LedgerEdit{Object: id, ExpectedRevision: old.LedgerRevision, ResultingRevision: o.LedgerRevision, ExpectedNlink: uint64(len(old.References)), ResultingNlink: uint64(len(o.References))}
			for _, r := range old.References {
				if !slices.Contains(o.References, r) {
					ledger.Remove = append(ledger.Remove, reference(r))
				}
			}
			for _, r := range o.References {
				if !slices.Contains(old.References, r) {
					ledger.Add = append(ledger.Add, reference(r))
				}
			}
			sortReferences(ledger.Remove)
			sortReferences(ledger.Add)
			redo.Ledgers = append(redo.Ledgers, ledger)
		}
		if o.Parent != nil && (old.Parent == nil || *old.Parent != *o.Parent) {
			e := record.ParentEdit{Directory: id, After: parent(*o.Parent)}
			if old.Parent != nil {
				v := parent(*old.Parent)
				e.Before = &v
			}
			redo.Parents = append(redo.Parents, e)
		}
	}
	sort.Slice(redo.Objects, func(i, j int) bool { return compareID(redo.Objects[i].Object, redo.Objects[j].Object) < 0 })
	sort.Slice(redo.Ledgers, func(i, j int) bool { return compareID(redo.Ledgers[i].Object, redo.Ledgers[j].Object) < 0 })
	sort.Slice(redo.Parents, func(i, j int) bool { return compareID(redo.Parents[i].Directory, redo.Parents[j].Directory) < 0 })
	sort.Slice(redo.Entries, func(i, j int) bool {
		a, b := redo.Entries[i], redo.Entries[j]
		if n := compareID(a.Parent, b.Parent); n != 0 {
			return n < 0
		}
		return wireNameLess(a.Name, b.Name)
	})
	return record.Mutation{Intent: record.Intent{Kind: kind, Arguments: args, SelectedMetadata: slices.Clone(redo.Objects)}, Redo: redo, Authorizations: p.authorizations}, nil
}
func metadata(o storage.Object) record.Metadata {
	a := o.Attr
	return record.Metadata{Revision: a.Revision, Type: uint8(a.Kind), UID: a.UID, GID: a.GID, Mode: a.Mode, Size: uint64(a.Size), Nlink: a.Nlink, Atime: a.Atime, Mtime: a.Mtime, Ctime: a.Ctime, SymlinkText: slices.Clone(o.Text)}
}
func parent(p storage.Parent) record.ParentState {
	return record.ParentState{Revision: p.Revision, Parent: p.Object, ParentEntryRevision: p.EntryRevision}
}
func reference(r storage.Reference) record.Reference {
	return record.Reference{Parent: r.Parent, Name: r.Name, EntryRevision: r.Revision}
}
func compareID(a, b fsapi.ObjectID) int {
	if n := bytes.Compare(a.Home[:], b.Home[:]); n != 0 {
		return n
	}
	return bytes.Compare(a.Allocation[:], b.Allocation[:])
}
func wireNameLess(a, b string) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}
func sortReferences(refs []record.Reference) {
	sort.Slice(refs, func(i, j int) bool {
		a, b := refs[i], refs[j]
		if n := compareID(a.Parent, b.Parent); n != 0 {
			return n < 0
		}
		return wireNameLess(a.Name, b.Name)
	})
}
