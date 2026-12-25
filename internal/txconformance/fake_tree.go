package txconformance

import (
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// fakePlan is the fake's resolved binding for one claim. Codes chosen here
// follow the decided mapping in this package's README.
type fakePlan struct {
	op                   fsapi.NamespaceOperation
	srcParent, dstParent fsapi.ObjectID
	srcName, dstName     string
	object               fsapi.ObjectID
	replaced             *fsapi.ObjectID
	noop, sourceRemoved  bool
	participants         []fsapi.UUID
}

func splitPath(p string) []string { return strings.Split(p, "/") }

// allowed applies Unix owner/group/other bits; bits is a mask of r=4, w=2, x=1.
func allowed(o *fakeObject, cred fsapi.Cred, bits uint16) bool {
	switch {
	case cred.UID == 0:
		return true
	case cred.UID == o.uid:
		return o.mode>>6&bits == bits
	case cred.GID == o.gid || slices.Contains(cred.Groups, o.gid):
		return o.mode>>3&bits == bits
	}
	return o.mode&bits == bits
}

// parentOf walks every intermediate component from the volume root. A nil
// cred skips search-permission checks (seeding only).
func (f *Fake) parentOf(volume fsapi.UUID, components []string, cred *fsapi.Cred) (*fakeObject, string, fsapi.TransactionCode) {
	root, ok := f.roots[volume]
	if !ok {
		return nil, "", fsapi.InvalidInput
	}
	dir := f.objects[root]
	for i, name := range components {
		if cred != nil && !allowed(dir, *cred, 1) {
			return nil, "", fsapi.AccessDenied
		}
		if i == len(components)-1 {
			return dir, name, fsapi.NoFailure
		}
		child, ok := f.objects[dir.entries[name]]
		switch {
		case !ok:
			return nil, "", fsapi.MissingObject
		case child.kind == fsapi.Symlink:
			return nil, "", fsapi.InvalidInput
		case child.kind != fsapi.Directory:
			return nil, "", fsapi.MissingObject
		}
		dir = child
	}
	return nil, "", fsapi.InvalidInput
}

// plan resolves a protected claim into a binding or a rejection code.
func (f *Fake) plan(spec fsapi.TransactionSpec, cred fsapi.Cred) (fakePlan, fsapi.TransactionCode) {
	check := f.bugs&BugSkipPermissions == 0
	src, okSrc := f.views[spec.Source.View]
	dst, okDst := f.views[spec.Destination.View]
	if !okSrc || !okDst || src.volume != spec.Source.Volume || dst.volume != spec.Destination.Volume {
		return fakePlan{}, fsapi.InvalidInput
	}
	if check && (dst.readOnly || spec.Operation == fsapi.Rename && src.readOnly) {
		return fakePlan{}, fsapi.ReadOnlyView
	}
	var walker *fsapi.Cred
	if check {
		walker = &cred
	}
	srcParent, srcName, code := f.parentOf(spec.Source.Volume, spec.Source.Components, walker)
	if code != fsapi.NoFailure {
		return fakePlan{}, code
	}
	object, ok := f.objects[srcParent.entries[srcName]]
	if !ok {
		return fakePlan{}, fsapi.MissingObject
	}
	dstParent, dstName, code := f.parentOf(spec.Destination.Volume, spec.Destination.Components, walker)
	if code != fsapi.NoFailure {
		return fakePlan{}, code
	}
	p := fakePlan{op: spec.Operation, srcParent: srcParent.id, dstParent: dstParent.id, srcName: srcName, dstName: dstName, object: object.id}
	if code := f.admissible(spec, cred, check, &p); code != fsapi.NoFailure {
		return fakePlan{}, code
	}
	p.participants = participants(spec, p)
	return p, fsapi.NoFailure
}

// admissible checks type, expectations, permissions, replacement and ancestry.
func (f *Fake) admissible(spec fsapi.TransactionSpec, cred fsapi.Cred, check bool, p *fakePlan) fsapi.TransactionCode {
	object, srcParent, dstParent := f.objects[p.object], f.objects[p.srcParent], f.objects[p.dstParent]
	existing, exists := f.objects[dstParent.entries[p.dstName]]
	if spec.Operation == fsapi.Link && object.kind != fsapi.Regular {
		return fsapi.UnsupportedOperation
	}
	if f.stale(spec, object, srcParent, dstParent, existing) {
		return fsapi.RevisionConflict
	}
	if check {
		if !allowed(dstParent, cred, 3) || spec.Operation == fsapi.Rename && !allowed(srcParent, cred, 3) {
			return fsapi.AccessDenied
		}
		if spec.Operation == fsapi.Link && cred.UID != object.uid && !allowed(object, cred, 6) {
			return fsapi.AccessDenied
		}
	}
	if exists {
		switch {
		case spec.Operation == fsapi.Link || spec.Replacement == fsapi.NoReplace:
			return fsapi.DestinationExists
		case existing.id == object.id:
			p.noop = true
			return fsapi.NoFailure
		case (existing.kind == fsapi.Directory) != (object.kind == fsapi.Directory):
			return fsapi.DestinationExists
		case len(existing.entries) > 0:
			return fsapi.DirectoryNotEmpty
		}
		replaced := existing.id
		p.replaced = &replaced
	}
	if object.kind == fsapi.Directory && f.contains(object, dstParent.id) {
		return fsapi.CycleOrRoot
	}
	return fsapi.NoFailure
}

func (f *Fake) stale(spec fsapi.TransactionSpec, object, srcParent, dstParent, existing *fakeObject) bool {
	destinationName := uint64(0)
	if existing != nil {
		destinationName = existing.revision
	}
	mismatch := func(want fsapi.ExpectedRevision, got uint64) bool { return want.Set && want.Value != got }
	other := func(want fsapi.ExpectedObject, got *fakeObject) bool { return want.Set && want.Value != got.id }
	return other(spec.ExpectedSource, object) || other(spec.SourceParentObject, srcParent) || other(spec.DestinationParentObject, dstParent) ||
		mismatch(spec.SourceParent, srcParent.revision) || mismatch(spec.SourceName, object.revision) ||
		mismatch(spec.DestinationParent, dstParent.revision) || mismatch(spec.DestinationName, destinationName)
}

// contains reports whether target is dir or lies beneath it.
func (f *Fake) contains(dir *fakeObject, target fsapi.ObjectID) bool {
	if dir.id == target {
		return true
	}
	for _, child := range dir.entries {
		if o := f.objects[child]; o.kind == fsapi.Directory && f.contains(o, target) {
			return true
		}
	}
	return false
}

// participants are the anchor, both endpoint volumes and every touched home.
func participants(spec fsapi.TransactionSpec, p fakePlan) []fsapi.UUID {
	all := []fsapi.UUID{spec.ID.Session.Anchor, spec.Source.Volume, spec.Destination.Volume, p.object.Home}
	if p.replaced != nil {
		all = append(all, p.replaced.Home)
	}
	var unique []fsapi.UUID
	for _, volume := range all {
		if !slices.Contains(unique, volume) {
			unique = append(unique, volume)
		}
	}
	return unique
}

// install applies a decided plan atomically and publishes one generation.
func (f *Fake) install(claim *fakeClaim) fsapi.TransactionOutcome {
	p := &claim.plan
	if !p.noop {
		f.removeSource(p)
		dstParent := f.objects[p.dstParent]
		if p.replaced != nil {
			delete(dstParent.entries, p.dstName)
			f.unlinkObject(*p.replaced)
		}
		dstParent.entries[p.dstName] = p.object
		dstParent.revision++
		object := f.objects[p.object]
		object.revision++
		if p.op == fsapi.Link {
			object.nlink++
		}
	}
	f.visible++
	return f.receipt(claim)
}

// removeSource removes a rename's source entry once.
func (f *Fake) removeSource(p *fakePlan) {
	if p.op != fsapi.Rename || p.noop || p.sourceRemoved {
		return
	}
	p.sourceRemoved = true
	srcParent := f.objects[p.srcParent]
	delete(srcParent.entries, p.srcName)
	srcParent.revision++
}

func (f *Fake) pinned(object fsapi.ObjectID) bool {
	for _, h := range f.handles {
		if h.object == object {
			return true
		}
	}
	return false
}

// unlinkObject drops one name; the object lives on while handles pin it.
func (f *Fake) unlinkObject(id fsapi.ObjectID) {
	o := f.objects[id]
	o.nlink--
	f.reclaim(o)
}

func (f *Fake) reclaim(o *fakeObject) {
	if o.nlink > 0 || f.pinned(o.id) && f.bugs&BugPrematureReclaim == 0 {
		return
	}
	delete(f.objects, o.id)
	delete(f.locks, o.id)
	for _, cache := range f.caches {
		delete(cache, o.id)
	}
}
