package fsservice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
)

// TransactionView admits one view ID of one namespace volume as an endpoint.
// A read-only view may only supply the source of a Link.
type TransactionView struct {
	ID, Volume fsapi.UUID
	ReadOnly   bool
}

// transactionPlanner is the origintxn.Planner of a TransactionService. It
// resolves a claimed request once against the owner RAM view, under the same
// redo planner and Unix policy as the ordinary paths, and publishes the whole
// effect at COMPLETE's cut. The engine calls it from one goroutine at a time.
//
// Install and Publish cannot return an error to the engine. A failure there is
// kept in err; the service must then let no further message out.
type transactionPlanner struct {
	ctx          context.Context
	view         *logicalview.Store
	views        map[fsapi.UUID]TransactionView
	clock        fsapi.Clock
	limits       storage.Limits
	logicalBytes int64
	chain        transactionChain
	cuts         TransactionCuts // TransactionConfig.Cuts, or nil
	active       *activeTransaction
	err          error
}

// transactionChain is what the planner reads back from the sequencer.
type transactionChain interface {
	Cut() *record.SelectedRef
	Frame(record.NormalRef) ([]byte, bool)
}

// activeTransaction is the one request that holds the closure reservation, from
// its Plan until its result is protected.
type activeTransaction struct {
	id          record.TxnID
	reservation *logicalview.TransactionReservation
	change      TransactionChange
	redo        map[fsapi.UUID]record.Redo
	installed   map[fsapi.UUID]bool
	acks        []logicalview.Domain
	// commit: the engine told the planner that COMMIT is decided, by an INSTALL of it that
	// is protected, or by adopting it from an earlier authority. False says nothing.
	commit bool
}

var _ origintxn.Adopter = (*transactionPlanner)(nil)

// transactionClaim is the view identity of a request: the same bytes always
// have the same one, on every node and after every recovery.
func transactionClaim(id record.TxnID) fsapi.UUID { return logicalview.TransactionClaim(id) }

// Plan resolves paths, expectations, permissions, replacement, ancestry and
// capacity. Every refusal leaves the view as it was.
func (p *transactionPlanner) Plan(id record.TxnID, original record.OriginalRequest, credentials record.Credentials) (origintxn.Plan, fsapi.TransactionCode) {
	claim := transactionClaim(id)
	if p.active != nil {
		return origintxn.Plan{}, fsapi.AuthorityUnavailable
	}
	reservation, err := p.view.ReserveTransaction(p.ctx, claim)
	if err != nil {
		return origintxn.Plan{}, admissionCode(err)
	}
	p.active = &activeTransaction{id: id, reservation: reservation, installed: map[fsapi.UUID]bool{}}
	plan, code := p.resolve(p.active, claim, original, credentials)
	if code != fsapi.NoFailure {
		reservation.Discard()
		return origintxn.Plan{}, code
	}
	return plan, fsapi.NoFailure
}

// Adopt holds the view for a transaction that an earlier authority decided. For
// a COMMIT it prepares the effect and closes the view to readers at once: one of
// them may have seen it already. Nothing is resolved or authorized again.
func (p *transactionPlanner) Adopt(id record.TxnID, plan origintxn.Plan, commit bool) error {
	if p.active != nil {
		return fsapi.Busy
	}
	reservation, err := p.view.ReserveTransaction(p.ctx, transactionClaim(id))
	if err != nil {
		return err
	}
	a := &activeTransaction{id: id, reservation: reservation, installed: map[fsapi.UUID]bool{}}
	if !commit {
		p.active = a
		return nil
	}
	a.commit = true
	reservation.Gate()
	images, err := reservation.Images(p.ctx)
	if err != nil {
		return err
	}
	if code := p.prepare(a, newClosureCatalog(images), plan); code != fsapi.NoFailure {
		return fmt.Errorf("%w: the decided effect does not fit the view (code %d)", fsapi.Unavailable, code)
	}
	p.active = a
	return nil
}

// Abandon ends the reservation of an adopted ABORT that gets no slot.
func (p *transactionPlanner) Abandon(id record.TxnID) { p.Release(id, false) }

// Install checks that the engine installs exactly the redo Plan projected.
func (p *transactionPlanner) Install(id record.TxnID, volume fsapi.UUID, redo record.Redo) {
	a := p.active
	if a == nil || a.id != id || a.installed[volume] || !reflect.DeepEqual(a.redo[volume], redo) {
		p.fail(fmt.Errorf("%w: install differs from the prepared transaction", fsapi.Stale))
		return
	}
	a.installed[volume], a.commit = true, true
}

// Publish is the one visibility advance. It takes the evidence from the chain
// itself: the last selected cut must select this request's COMMITTED COMPLETE.
// That cut is the only one of the transaction that anybody may name (show).
func (p *transactionPlanner) Publish(id record.TxnID, generation uint64) {
	if p.err != nil {
		return
	}
	a := p.active
	if a == nil || a.id != id {
		p.fail(fmt.Errorf("%w: publication without a prepared transaction", fsapi.Stale))
		return
	}
	for volume := range a.redo {
		if !a.installed[volume] {
			p.fail(fmt.Errorf("%w: publication without the install of %s", fsapi.Stale, volume))
			return
		}
	}
	publication, err := p.publication(id, generation)
	if err == nil {
		publication.Acks = a.acks
		err = p.show(a, publication)
	}
	if err != nil {
		p.fail(fmt.Errorf("publish transaction: %w", err))
	}
}

// show makes the effect visible at its cut. The cut is noted first: a reader learns it from
// the first reply behind the view's step and may name it at once, and must find it then. A
// cut that the view refused is taken back, for no reader was told of it; the planner has
// failed then, and the gate of the view stays shut.
func (p *transactionPlanner) show(a *activeTransaction, publication logicalview.TransactionPublication) error {
	added := false
	if p.cuts != nil {
		var err error
		if added, err = p.cuts.Note(publication.Cut); err != nil {
			return err
		}
	}
	err := a.reservation.Publish(p.ctx, publication)
	if err != nil && added {
		p.cuts.TakeBack(publication.Cut)
	}
	return err
}

// Discard drops the effect of an aborted request. It ignores any other one.
func (p *transactionPlanner) Discard(id record.TxnID) {
	if a := p.active; p.err == nil && a != nil && a.id == id {
		a.reservation.Discard()
	}
}

// Release ends the reservation of a request whose result is protected. One that
// the engine rejected after Plan still has its effect to drop; a committed one
// must be published already.
func (p *transactionPlanner) Release(id record.TxnID, committed bool) {
	a := p.active
	if p.err != nil || a == nil || a.id != id {
		return
	}
	if !committed {
		a.reservation.Discard()
	}
	if err := a.reservation.Release(); err != nil {
		p.fail(fmt.Errorf("release transaction: %w", err))
		return
	}
	p.active = nil
}

func (p *transactionPlanner) fail(err error) {
	if p.err == nil {
		p.err = err
	}
}

func (p *transactionPlanner) publication(id record.TxnID, generation uint64) (logicalview.TransactionPublication, error) {
	none := logicalview.TransactionPublication{}
	cut := p.chain.Cut()
	if cut == nil {
		return none, fsapi.Unavailable
	}
	selection, s, err := chainFrame[record.SlotSelection](p.chain, cut.Certificate)
	if err != nil {
		return none, err
	}
	complete, c, err := chainFrame[record.TxnComplete](p.chain, s.Grant)
	if err != nil {
		return none, err
	}
	if s.Outcome != 1 || c.ID != id || c.Outcome.Outcome != record.TxnCommitted || c.Outcome.Generation != generation {
		return none, fmt.Errorf("%w: the selected cut is not this transaction's COMPLETE", fsapi.Stale)
	}
	return logicalview.TransactionPublication{Cut: *cut, Complete: complete, Selection: selection}, nil
}

// chainFrame reads one retained frame whose payload must have type T.
func chainFrame[T any](chain transactionChain, ref record.NormalRef) ([]byte, T, error) {
	var none T
	raw, ok := chain.Frame(ref)
	if !ok {
		return nil, none, fmt.Errorf("%w: no %T frame in the chain", fsapi.Unavailable, none)
	}
	rec, err := record.DecodeNormal(raw)
	if err != nil {
		return nil, none, err
	}
	payload, ok := rec.Payload.(T)
	if !ok {
		return nil, none, fmt.Errorf("%w: chain frame holds %T, not %T", fsapi.Stale, rec.Payload, none)
	}
	return raw, payload, nil
}

// closureCatalog is every member's image as one read-only catalog.
type closureCatalog struct {
	imageSource
	combined  storage.Image
	roots     map[fsapi.UUID]fsapi.ObjectID
	positions map[fsapi.UUID]fsapi.Position
	ends      bool // a removed name leaves no trace (storage.Image.NamelessEnd)
}

func newClosureCatalog(images []storage.Image) closureCatalog {
	c := closureCatalog{imageSource: imageSource{objects: map[fsapi.ObjectID]storage.Object{}, entries: map[nameKey]storage.Entry{}},
		roots: map[fsapi.UUID]fsapi.ObjectID{}, positions: map[fsapi.UUID]fsapi.Position{}}
	for _, image := range images {
		c.roots[image.Volume], c.positions[image.Volume] = image.Root, image.Position
		c.ends = c.ends || image.NamelessEnd
		c.combined.Objects = append(c.combined.Objects, image.Objects...)
		c.combined.Entries = append(c.combined.Entries, image.Entries...)
	}
	for _, o := range c.combined.Objects {
		c.objects[o.Attr.Object] = o
	}
	for _, e := range c.combined.Entries {
		c.entries[nameKey{e.Parent, e.Name}] = e
	}
	return c
}

// Stat implements apply.Catalog over the unchanged images. The redo planner
// edits the reference list it gets in place, so each caller owns a copy.
func (c closureCatalog) Stat(_ context.Context, id fsapi.ObjectID) (storage.Object, error) {
	o, ok := c.objects[id]
	if !ok {
		return storage.Object{}, fsapi.NotFound
	}
	o.References = slices.Clone(o.References)
	return o, nil
}

// Lookup implements apply.Catalog over the unchanged images.
func (c closureCatalog) Lookup(_ context.Context, parent fsapi.ObjectID, name string) (storage.Entry, error) {
	e, ok := c.entries[nameKey{parent, name}]
	if !ok || e.Target == nil {
		return storage.Entry{}, fsapi.NotFound
	}
	return e, nil
}

// endpoint is one resolved path: its parent directory and the final name.
type endpoint struct {
	parent storage.Object
	name   string
	entry  storage.Entry
}

func unixCred(c record.Credentials) fsapi.Cred {
	return fsapi.Cred{UID: c.UID, GID: c.GID, Groups: slices.Clone(c.Groups)}
}

func (p *transactionPlanner) resolve(a *activeTransaction, claim fsapi.UUID, r record.OriginalRequest, credentials record.Credentials) (origintxn.Plan, fsapi.TransactionCode) {
	none := origintxn.Plan{}
	link := fsapi.NamespaceOperation(r.Operation) == fsapi.Link
	from, okFrom := p.views[r.Source.View]
	to, okTo := p.views[r.Destination.View]
	if !okFrom || !okTo || from.Volume != r.Source.Volume || to.Volume != r.Destination.Volume {
		return none, fsapi.InvalidInput
	}
	if to.ReadOnly || !link && from.ReadOnly {
		return none, fsapi.ReadOnlyView
	}
	images, err := a.reservation.Images(p.ctx)
	if err != nil {
		return none, admissionCode(err)
	}
	catalog, cred := newClosureCatalog(images), unixCred(credentials)
	source, code := catalog.walk(r.Source, cred)
	if code != fsapi.NoFailure {
		return none, code
	}
	if source.entry.Target == nil {
		return none, fsapi.MissingObject
	}
	object, ok := catalog.objects[*source.entry.Target]
	if !ok {
		return none, fsapi.TransactionIO
	}
	destination, code := catalog.walk(r.Destination, cred)
	if code != fsapi.NoFailure {
		return none, code
	}
	if link && object.Attr.Kind != fsapi.Regular {
		return none, fsapi.UnsupportedOperation
	}
	if catalog.ends && (r.SourceName != nil && r.SourceParent == nil || r.DestinationName != nil && r.DestinationParent == nil) {
		return none, fsapi.UnsupportedOperation // a name that came again begins at revision 1 again: only its directory tells the two apart
	}
	if staleExpectation(r, object, source, destination) {
		return none, fsapi.RevisionConflict
	}
	command := fsapi.Command{Mount: r.Destination.Volume, Operation: fsapi.RenameOp, Parent: source.parent.Attr.Object, Name: source.name, Destination: destination.parent.Attr.Object, NewName: destination.name,
		DestinationMount: r.Destination.Volume, NoReplace: fsapi.ReplacementPolicy(r.Replacement) == fsapi.NoReplace}
	if link {
		command = fsapi.Command{Mount: r.Destination.Volume, Operation: fsapi.LinkOp, Object: object.Attr.Object, Destination: destination.parent.Attr.Object, NewName: destination.name, DestinationMount: r.Destination.Volume}
	}
	authorizations, code := p.authorize(catalog, cred, credentials, command, from.ID, to.ID, object, source, destination)
	if code != fsapi.NoFailure {
		return none, code
	}
	now := p.clock.Now()
	if !now.Valid() {
		return none, fsapi.TransactionIO
	}
	config := planningConfig{root: catalog.roots[r.Destination.Volume], storageLimits: p.limits, logicalBytes: p.logicalBytes, identities: func(context.Context, bool) (fsapi.UUID, fsapi.ObjectID, error) {
		return claim, fsapi.ObjectID{}, nil
	}}
	mutation, err := prepareMutation(p.ctx, cred, command, newPlan(catalog.combined, now), config)
	if err != nil {
		return none, namespaceCode(err)
	}
	plan := transactionPlan(r, object.Attr.Object, *mutation.Mutation, authorizations)
	if code := p.prepare(a, catalog, plan); code != fsapi.NoFailure {
		return none, code
	}
	return plan, fsapi.NoFailure
}

// transactionPlan splits the redo by home and names every participant: the
// anchor, both namespace volumes, both object homes and the home of every edited
// record.
func transactionPlan(r record.OriginalRequest, object fsapi.ObjectID, m record.Mutation, authorizations []record.Authorization) origintxn.Plan {
	out := origintxn.Plan{Intent: m.Intent, Redo: homeRedo(m.Redo), Authorizations: authorizations, Source: object,
		Participants: []fsapi.UUID{r.ID.Session.Anchor, r.Source.Volume, r.Destination.Volume, object.Home}}
	if rename, ok := m.Intent.Arguments.(record.Rename); ok && !rename.Noop && rename.Replaced != nil {
		replaced := *rename.Replaced
		out.Replacement = &replaced
		out.Participants = append(out.Participants, replaced.Home)
	}
	for volume := range out.Redo {
		out.Participants = append(out.Participants, volume)
	}
	slices.SortFunc(out.Participants, compareUUID)
	out.Participants = slices.Compact(out.Participants)
	return out
}

// prepare projects a plan in the view without making it visible.
func (p *transactionPlanner) prepare(a *activeTransaction, catalog closureCatalog, plan origintxn.Plan) fsapi.TransactionCode {
	operations, code := homeOperations(p.ctx, catalog, transactionClaim(a.id), plan)
	if code != fsapi.NoFailure {
		return code
	}
	if err := a.reservation.Prepare(p.ctx, operations); err != nil {
		return admissionCode(err)
	}
	a.redo = map[fsapi.UUID]record.Redo{}
	for _, volume := range plan.Participants {
		a.redo[volume] = plan.Redo[volume]
	}
	a.change = transactionChange(a.id, plan)
	return fsapi.NoFailure
}

// homeOperations is the projection of a plan, one operation for each home it
// changes. Plan, Adopt and the replay of a recovery all use it, so a successor's
// images are those of the authority before it.
func homeOperations(ctx context.Context, catalog closureCatalog, claim fsapi.UUID, plan origintxn.Plan) ([]storage.Operation, fsapi.TransactionCode) {
	var operations []storage.Operation
	for _, volume := range plan.Participants {
		position, member := catalog.positions[volume]
		if !member {
			return nil, fsapi.PlacementConflict
		}
		if position.Sequence == math.MaxUint64 {
			return nil, fsapi.ResourceLimit
		}
		position.Sequence++
		redo := plan.Redo[volume]
		// Like backing apply: a home without an effect uses no slot, but a
		// rename always records one at its object's home.
		if len(redo.Objects)+len(redo.Entries) == 0 && (plan.Intent.Kind != 7 || plan.Source.Home != volume) {
			continue
		}
		op, err := apply.MutationOperation(ctx, catalog, claim, position, record.Mutation{Intent: plan.Intent, Redo: redo})
		if err != nil {
			return nil, namespaceCode(err)
		}
		operations = append(operations, op)
	}
	return operations, fsapi.NoFailure
}

// walk resolves an endpoint from its volume's root. It needs search permission
// on every directory it passes and follows no symlink.
func (c closureCatalog) walk(e record.Endpoint, cred fsapi.Cred) (endpoint, fsapi.TransactionCode) {
	root, ok := c.roots[e.Volume]
	if !ok {
		return endpoint{}, fsapi.PlacementConflict
	}
	dir, ok := c.objects[root]
	if !ok || len(e.Components) == 0 {
		return endpoint{}, fsapi.TransactionIO
	}
	for i, name := range e.Components {
		check := unixCheck{cred: cred, attrs: map[fsapi.ObjectID]fsapi.Attr{dir.Attr.Object: dir.Attr}}
		if check.access(dir.Attr.Object, 1) != nil {
			return endpoint{}, fsapi.AccessDenied
		}
		entry := c.entries[nameKey{dir.Attr.Object, name}]
		if i == len(e.Components)-1 {
			return endpoint{parent: dir, name: name, entry: entry}, fsapi.NoFailure
		}
		if entry.Target == nil {
			return endpoint{}, fsapi.MissingObject
		}
		child, ok := c.objects[*entry.Target]
		switch {
		case !ok:
			return endpoint{}, fsapi.TransactionIO
		case child.Attr.Kind == fsapi.Symlink:
			return endpoint{}, fsapi.InvalidInput
		case child.Attr.Kind != fsapi.Directory:
			return endpoint{}, fsapi.MissingObject
		}
		dir = child
	}
	return endpoint{}, fsapi.TransactionIO
}

// staleExpectation compares the caller's optional expectations. A name's
// revision counts every change of that name, and is zero for a virgin one.
func staleExpectation(r record.OriginalRequest, object storage.Object, source, destination endpoint) bool {
	differs := func(want *uint64, got uint64) bool { return want != nil && *want != got }
	other := func(want *fsapi.ObjectID, got storage.Object) bool { return want != nil && *want != got.Attr.Object }
	return other(r.ExpectedSource, object) || other(r.SourceParentObject, source.parent) || other(r.DestinationParentObject, destination.parent) ||
		differs(r.SourceParent, source.parent.Attr.Revision) || differs(r.SourceName, source.entry.Revision) ||
		differs(r.DestinationParent, destination.parent.Attr.Revision) || differs(r.DestinationName, destination.entry.Revision)
}

// authorize applies the version-one Unix policy to the resolved command, and
// for a Link the source rule: owner, or read and write access, or UID zero. It
// records the endpoint objects it decided on, each under the view it was
// named through; searched ancestors are checked but not recorded.
func (p *transactionPlanner) authorize(catalog closureCatalog, cred fsapi.Cred, credentials record.Credentials, command fsapi.Command, from, to fsapi.UUID, object storage.Object, source, destination endpoint) ([]record.Authorization, fsapi.TransactionCode) {
	input := PermissionContext{Command: command}
	subjects := []struct {
		object storage.Object
		view   fsapi.UUID
	}{{source.parent, from}, {object, from}, {destination.parent, to}}
	if command.Operation == fsapi.LinkOp {
		input.Object = object.Attr.Object
	} else {
		input.Source = object.Attr.Object
	}
	if target := destination.entry.Target; target != nil {
		occupant, ok := catalog.objects[*target]
		if !ok {
			return nil, fsapi.TransactionIO
		}
		input.Replacement = *target
		subjects = append(subjects, struct {
			object storage.Object
			view   fsapi.UUID
		}{occupant, to})
	}
	attrs := map[fsapi.ObjectID]fsapi.Attr{}
	var out []record.Authorization
	for _, s := range subjects {
		if _, seen := attrs[s.object.Attr.Object]; !seen {
			attrs[s.object.Attr.Object] = s.object.Attr
			input.Attributes = append(input.Attributes, s.object.Attr)
		}
		out = append(out, record.Authorization{Object: s.object.Attr.Object, ObjectRevision: s.object.Attr.Revision, View: s.view, PolicyRevision: 1, Credentials: credentials})
	}
	if _, err := (UnixPermissions{view: to}).Check(p.ctx, cred, input); err != nil {
		if errors.Is(err, fsapi.Permission) {
			return nil, fsapi.AccessDenied
		}
		return nil, fsapi.TransactionIO
	}
	check := unixCheck{cred: cred, attrs: attrs}
	if command.Operation == fsapi.LinkOp && cred.UID != object.Attr.UID && check.access(object.Attr.Object, 6) != nil {
		return nil, fsapi.AccessDenied
	}
	slices.SortFunc(out, func(a, b record.Authorization) int {
		if n := compareID(a.Object, b.Object); n != 0 {
			return n
		}
		return compareUUID(a.View, b.View)
	})
	out = slices.CompactFunc(out, func(a, b record.Authorization) bool { return a.Object == b.Object && a.View == b.View })
	return out, fsapi.NoFailure
}

// homeRedo splits a closure redo into each home's private part, keeping order.
func homeRedo(redo record.Redo) map[fsapi.UUID]record.Redo {
	out := map[fsapi.UUID]record.Redo{}
	edit := func(home fsapi.UUID, add func(*record.Redo)) {
		r := out[home]
		add(&r)
		out[home] = r
	}
	for _, e := range redo.Objects {
		edit(e.Object.Home, func(r *record.Redo) { r.Objects = append(r.Objects, e) })
	}
	for _, e := range redo.Entries {
		edit(e.Parent.Home, func(r *record.Redo) { r.Entries = append(r.Entries, e) })
	}
	for _, e := range redo.Ledgers {
		edit(e.Object.Home, func(r *record.Redo) { r.Ledgers = append(r.Ledgers, e) })
	}
	for _, e := range redo.Parents {
		edit(e.Directory.Home, func(r *record.Redo) { r.Parents = append(r.Parents, e) })
	}
	return out
}

func compareUUID(a, b fsapi.UUID) int { return bytes.Compare(a[:], b[:]) }

// admissionCode maps a view refusal before admission.
func admissionCode(err error) fsapi.TransactionCode {
	switch {
	case errors.Is(err, fsapi.NoSpace):
		return fsapi.ResourceLimit
	case errors.Is(err, fsapi.Busy), errors.Is(err, fsapi.Unavailable), errors.Is(err, fsapi.Permission), errors.Is(err, context.Canceled):
		return fsapi.AuthorityUnavailable
	}
	return fsapi.TransactionIO
}

// namespaceCode maps the shared redo planner's errors to the codes decided in
// docs/spec/Transactions.md and internal/txconformance.
func namespaceCode(err error) fsapi.TransactionCode {
	for _, c := range []struct {
		err  fsapi.Errno
		code fsapi.TransactionCode
	}{{fsapi.NotFound, fsapi.MissingObject}, {fsapi.Exists, fsapi.DestinationExists}, {fsapi.IsDirectory, fsapi.DestinationExists}, {fsapi.NotDirectory, fsapi.DestinationExists},
		{fsapi.NotEmpty, fsapi.DirectoryNotEmpty}, {fsapi.Invalid, fsapi.CycleOrRoot}, {fsapi.Busy, fsapi.CycleOrRoot}, {fsapi.NoSpace, fsapi.ResourceLimit}, {fsapi.TooManyLinks, fsapi.ResourceLimit}} {
		if errors.Is(err, c.err) {
			return c.code
		}
	}
	return fsapi.TransactionIO
}
