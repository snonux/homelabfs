package fsservice

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func (s *Service) execute(ctx context.Context, cred fsapi.Cred, c fsapi.Command) (fsapi.Result, error) {
	original := c.Clone()
	if err := s.check(ctx); err != nil {
		return fsapi.Result{}, s.block(err)
	}
	if c.Mount != s.config.Storage.Volume {
		return fsapi.Result{}, fsapi.CrossDevice
	}
	if (c.Operation == fsapi.RenameOp || c.Operation == fsapi.LinkOp) && c.DestinationMount != c.Mount {
		return fsapi.Result{}, fsapi.CrossDevice
	}
	for _, id := range []fsapi.ObjectID{c.Object, c.Parent, c.Destination} {
		if id.Valid() && id.Home != c.Mount {
			return fsapi.Result{}, fsapi.Unsupported
		}
	}
	if c.Required != (fsapi.Position{}) {
		p := s.selection.Through.Position
		required := c.Required
		p.Sequence = 0
		required.Sequence = 0
		if p != required {
			return fsapi.Result{}, fsapi.Stale
		}
		if c.Required.Sequence > s.selection.Through.Position.Sequence {
			return fsapi.Result{}, fsapi.Unavailable
		}
	}
	if (c.Generation.Valid() && c.Generation != s.config.Workspace.ID) || ((c.Handle != 0 || c.DirectoryRevision != 0) && !c.Generation.Valid()) {
		return fsapi.Result{}, fsapi.Stale
	}
	if c.Handle != 0 {
		h, ok := s.handles[c.Handle]
		if !ok {
			return fsapi.Result{}, fsapi.Stale
		}
		if c.Object.Valid() && c.Object != h.object {
			return fsapi.Result{}, fsapi.Stale
		}
		c.Object = h.object
		if c.Operation == fsapi.Read && h.flags.Access == fsapi.WriteOnly || (c.Operation == fsapi.Write || c.Operation == fsapi.Truncate) && h.flags.Access == fsapi.ReadOnly {
			return fsapi.Result{}, fsapi.Permission
		}
		if c.Operation == fsapi.Write && h.flags.Append {
			o, err := s.applied.Store.Stat(ctx, c.Object)
			if err != nil {
				return fsapi.Result{}, err
			}
			c.Offset = o.Attr.Size
		}
	}
	if c.Operation != fsapi.Truncate && c.TruncateTimes != (fsapi.TruncateTimes{}) {
		return fsapi.Result{}, fsapi.Invalid
	}
	// Task 7z4 (storage design S2): the plan reads the objects and names the
	// command names from the applied store on demand, and its budgets from the
	// store's running totals. No export: the work does not grow with the
	// catalog. A failure of the store while the plan reads it blocks serving,
	// as a failed export did.
	p, err := storePlan(ctx, s.applied.Store, s.config.Clock.Now())
	if err != nil {
		return fsapi.Result{}, s.block(err)
	}
	result, err := s.executePlanned(ctx, cred, original, c, p)
	var failed sourceError
	if errors.As(err, &failed) {
		return fsapi.Result{}, s.block(err)
	}
	return result, err
}

func (s *Service) executePlanned(ctx context.Context, cred fsapi.Cred, original, c fsapi.Command, p *plan) (fsapi.Result, error) {
	if !p.now.Valid() {
		return fsapi.Result{}, fsapi.Invalid
	}
	err := s.permissions(ctx, cred, original, c, p)
	if err != nil {
		return fsapi.Result{}, err
	}
	result := fsapi.Result{Position: s.selection.Through.Position}
	if observed, handled, err := observeCommitted(ctx, c, p, p.totals, s.applied.Store, s.config.Limits, s.config.Storage.Limits); handled {
		observed.Position = result.Position
		var failure observationIO
		if errors.As(err, &failure) {
			return observed, s.block(err)
		}
		return observed, err
	}
	switch c.Operation {
	case fsapi.Lookup:
		parent, err := p.directory(c.Parent)
		if err != nil {
			return result, err
		}
		id := c.Parent
		switch c.Name {
		case ".":
		case "..":
			id = parent.Parent.Object
		default:
			if err = validName(c.Name); err != nil {
				return result, err
			}
			entry, err := p.entry(c.Parent, c.Name)
			if err != nil {
				return result, err
			}
			if entry.Target == nil {
				return result, fsapi.NotFound
			}
			id = *entry.Target
		}
		if id.Home != c.Mount {
			return result, fsapi.Unsupported
		}
		o, err := p.object(id)
		if err != nil {
			return result, err
		}
		if !c.Unreferenced {
			if err = s.acquire(ctx, id, true, nil, needOf(c)); err != nil {
				return result, err
			}
		}
		result.Attr = &o.Attr
	case fsapi.Open:
		if err = c.Flags.Validate(); err != nil {
			return result, err
		}
		if c.Flags.Create || c.Flags.Exclusive {
			return result, fsapi.Invalid
		}
		o, err := p.object(c.Object)
		if err != nil {
			return result, err
		}
		if o.Attr.Kind == fsapi.Symlink {
			return result, fsapi.Unsupported
		}
		if o.Attr.Kind == fsapi.Directory && c.Flags.Access != fsapi.ReadOnly {
			return result, fsapi.IsDirectory
		}
		if len(s.handles) >= s.config.Limits.Handles {
			return result, fsapi.NoSpace
		}
		if c.Flags.Truncate {
			tc := c
			tc.Operation = fsapi.Truncate
			tc.Size = 0
			if _, err = s.mutate(ctx, cred, tc, p); err != nil {
				return result, err
			}
			o, err = s.applied.Store.Stat(ctx, c.Object)
			if err != nil {
				return result, err
			}
		}
		if err = s.acquire(ctx, c.Object, false, &c.Flags, needOf(c)); err != nil {
			return result, err
		}
		result.Handle = s.nextHandle
		result.Attr = &o.Attr
	case fsapi.Sync:
		if !c.Durability.Valid() {
			return result, fsapi.Invalid
		}
		o, err := p.object(c.Object)
		if err != nil {
			return result, err
		}
		if (c.Durability == fsapi.DirectoryDurability) != (o.Attr.Kind == fsapi.Directory) {
			return result, fsapi.Invalid
		}
		// Every earlier command is already protected and applied. A conservative
		// per-volume barrier includes them all, without fabricating BARRIER evidence.
		if err = s.flushSource(ctx); err != nil {
			return result, s.block(err)
		}
	case fsapi.TryLock, fsapi.WaitLock, fsapi.GetLock, fsapi.Unlock, fsapi.CancelLock, fsapi.DescriptorClose, fsapi.ProcessExit, fsapi.SessionExit:
		return s.lockCommand(c)
	case fsapi.Reap:
		// With an object, only that one is offered (task 265: a front end
		// whose last reference of an orphan ended); without, every orphan.
		if c.Object.Valid() {
			err = s.reap(ctx, c.Object)
		} else {
			err = s.sweep(ctx)
		}
		if err != nil {
			return result, err
		}
	case fsapi.Release:
		h, ok := s.handles[c.Handle]
		if !ok {
			return result, fsapi.Stale
		}
		if err = s.closeLocks(c, h.object); err != nil {
			return result, err
		}
		if err = s.drop(ctx, h.object, false, 1); err != nil {
			return result, err
		}
		delete(s.handles, c.Handle)
		if err = s.reap(ctx, h.object); err != nil {
			return result, err
		}
	case fsapi.Forget:
		if err = s.drop(ctx, c.Object, true, c.Count); err != nil {
			return result, err
		}
		if err = s.reap(ctx, c.Object); err != nil {
			return result, err
		}
	default:
		return s.mutate(ctx, cred, c, p)
	}
	result.Position = s.selection.Through.Position
	return result, nil
}
func (s *Service) permissions(ctx context.Context, cred fsapi.Cred, original, resolved fsapi.Command, p *plan) error {
	return checkPermissions(ctx, s.config.Permissions, cred, original, resolved, p)
}
func checkPermissions(ctx context.Context, policy PermissionPolicy, cred fsapi.Cred, original, resolved fsapi.Command, p *plan) error {
	if policy == nil {
		return nil
	} // Explicit validation profile only.
	input := PermissionContext{Command: original.Clone(), Object: resolved.Object, Handle: resolved.Handle != 0}
	if e, err := p.entry(original.Parent, original.Name); err != nil {
		return err
	} else if e.Target != nil {
		input.Source = *e.Target
	}
	if e, err := p.entry(original.Destination, original.NewName); err != nil {
		return err
	} else if e.Target != nil {
		input.Replacement = *e.Target
	}
	set := map[fsapi.ObjectID]bool{}
	for _, id := range []fsapi.ObjectID{input.Object, original.Parent, original.Destination, input.Source, input.Replacement} {
		if id.Valid() {
			set[id] = true
		}
	}
	attrs := make([]fsapi.Attr, 0, len(set))
	for id := range set {
		o, err := p.object(id)
		if errors.Is(err, fsapi.NotFound) {
			continue
		}
		if err != nil {
			return err
		}
		attrs = append(attrs, o.Attr)
	}
	slices.SortFunc(attrs, func(a, b fsapi.Attr) int { return compareID(a.Object, b.Object) })
	input.Attributes = slices.Clone(attrs)
	decision, err := policy.Check(ctx, cred.Clone(), input)
	if err != nil {
		return err
	}
	if !decision.View.Valid() || decision.Revision == 0 {
		return fsapi.Permission
	}
	groups := slices.Clone(cred.Groups)
	slices.Sort(groups)
	groups = slices.Compact(groups)
	if len(groups) > 1024 {
		return fsapi.Invalid
	}
	for _, a := range attrs {
		p.authorizations = append(p.authorizations, record.Authorization{Object: a.Object, ObjectRevision: a.Revision, View: decision.View, PolicyRevision: decision.Revision, Credentials: record.Credentials{UID: cred.UID, GID: cred.GID, Groups: slices.Clone(groups)}})
	}
	return nil
}

// onlyReads reports a command that may ask for a reference without a pin.
func onlyReads(c fsapi.Command) bool {
	return c.Operation == fsapi.Lookup || c.Operation == fsapi.Open && c.Flags.Access == fsapi.ReadOnly && !c.Flags.Truncate
}

// pinNeed is what a new reference needs of its object's durable pin.
type pinNeed uint8

const (
	pinned       pinNeed = iota // no reference without it
	pinnedIfRoom                // a reader: goes without it on a full history (task xc5)
	unpinned                    // the caller asked for none (Command.Unpinned, task 3d5)
)

// needOf is the need of a lookup or open that is no create.
func needOf(c fsapi.Command) pinNeed {
	switch {
	case c.Unpinned:
		return unpinned
	case c.Operation == fsapi.Open && c.Flags.Access == fsapi.ReadOnly:
		return pinnedIfRoom
	}
	return pinned
}

// acquire adds a lookup reference of id, an open handle with flags, or both.
func (s *Service) acquire(ctx context.Context, id fsapi.ObjectID, lookup bool, flags *fsapi.OpenFlags, need pinNeed) error {
	if lookup && s.lookupCount >= uint64(s.config.Limits.Lookups) || flags != nil && (len(s.handles) >= s.config.Limits.Handles || s.nextHandle == fsapi.OpenHandle(math.MaxUint64)) {
		return fsapi.NoSpace
	}
	life, err := s.referenced(ctx, id, need)
	if err != nil {
		return err
	}
	if lookup {
		life.lookups++
		s.lookupCount++
	}
	if flags != nil {
		s.nextHandle++
		s.handles[s.nextHandle] = handle{object: id, flags: *flags}
		life.handles++
	}
	return nil
}

// referenced returns the lifetime of id in this serving generation for one
// more reference, and registers it for the first. Every object but the volume
// root first journals a HandlePin: a conservative pin covers lookup and open
// obligations together. The root's lifetime is pinless (pinlessLifetime).
//
// A reader for whose pin there is no room goes without it (task xc5,
// docs/spec/Durability/04-reads-of-a-full-history.md), or a full volume could
// not be read. The lifetime alone keeps the object while this generation
// serves, and nothing it names outlives the generation. Without a reclaim
// policy it would be as safe, since nothing is ever reclaimed; the reader is
// refused there only to keep the controlled views, which run without one,
// exactly as they were. The next reference that needs the pin tries for it
// again.
//
// A caller that asked for no pin (Command.Unpinned, task 3d5) gets none, room
// or not, and uses the one that is there.
func (s *Service) referenced(ctx context.Context, id fsapi.ObjectID, need pinNeed) (*lifetime, error) {
	life := s.lifetimes[id]
	if life != nil && (!life.unpinned || need == unpinned) {
		return life, nil
	}
	next := &lifetime{}
	switch {
	case s.pinlessLifetime(id):
	case need == unpinned:
		next.unpinned = true
	default:
		var err error
		next.pin, err = s.pin(ctx, id)
		full := errors.Is(err, fsapi.NoSpace) && s.State() == Serving
		next.unpinned = full && need == pinnedIfRoom && s.config.Reclamation != nil
		if err != nil && !next.unpinned {
			return nil, err
		}
	}
	if life != nil {
		next.lookups, next.handles = life.lookups, life.handles
		s.unpinned--
	}
	if next.unpinned {
		s.unpinned++
	}
	s.lifetimes[id] = next
	return next, nil
}

// pin journals a HandlePin of id. Each pin command gets its own operation
// UUID; it never aliases the creating COMMIT.
func (s *Service) pin(ctx context.Context, id fsapi.ObjectID) (fsapi.UUID, error) {
	if err := s.pinRoom(); err != nil {
		return fsapi.UUID{}, err
	}
	if err := s.admitDisk(ctx, standingLine, diskCost{bytes: commandDisk}); err != nil {
		return fsapi.UUID{}, err
	}
	op, err := s.newUUID()
	if err != nil {
		return fsapi.UUID{}, err
	}
	pin, err := s.newUUID()
	if err != nil {
		s.unused(op)
		return fsapi.UUID{}, err
	}
	undo, err := s.oweCitation(op, id)
	if err != nil {
		s.unused(op, pin)
		return fsapi.UUID{}, err
	}
	if err = s.protect(ctx, op, s.pinOf(pin, id)); err != nil {
		undo()
		s.unused(op, pin)
		return fsapi.UUID{}, err
	}
	return pin, nil
}

// pinRoom admits one more pin of this serving generation (storage step S4a,
// decision P15 in docs/design/Storage-core-S4-plan.md 8). Limits.Pins
// bounds the active pins this generation holds: one per lifetime that is
// not pinless. It is checked before the pin's frame is journaled, so the
// lookup, open or create that needs the pin gets NoSpace and nothing is
// written. Released pins, and pins of earlier generations (which cannot
// grow and end only by a fenced reclaim), are recorded but not limited:
// counting them would refuse every lookup of a reopened volume. No count
// is checked when a pin is applied or replayed (decision P3).
func (s *Service) pinRoom() error {
	limit := s.config.Storage.Limits.Pins
	if limit == 0 {
		limit = 4096
	}
	if s.heldPins() >= limit {
		return fsapi.NoSpace // active pins of this serving generation at Limits.Pins
	}
	return nil
}

// heldPins is the number of active pins of this serving generation: its
// lifetimes but the root's and those of readers without a pin.
func (s *Service) heldPins() int {
	held := len(s.lifetimes) - s.unpinned
	if s.lifetimes[s.config.Storage.Root] != nil {
		held--
	}
	return held
}

// pinlessLifetime reports the objects whose references journal no
// HandlePin/HandleRelease: only the volume root (task z94). A pin exists
// only to keep a referenced object from being reaped once unlinked, and the
// root is never reaped (reap skips it unconditionally) and cannot be
// unlinked (it has no parent entry). Its pin records therefore had no
// consumer, yet each moved the journal and the source cut: every guest
// process opens both mount roots, so under the controlled views the first
// root OPEN and last root RELEASE of each process moved the cut under every
// domain's observation leases, whose next acquisitions then hit the
// expected-target mismatch and recalled all domains (zq3-r14 R14-1). The
// in-memory lookup/handle counts are kept exactly as for any object.
// Journals written before this change may still hold active root pins;
// nothing releases them and they count toward the catalog's pin limit, a
// leak that predates the change and only affects existing lab journals.
func (s *Service) pinlessLifetime(id fsapi.ObjectID) bool {
	return id == s.config.Storage.Root
}

// drop releases count references of id; the last one journals the
// HandleRelease of its pin, except for a pinless lifetime and one that never
// got a pin.
func (s *Service) drop(ctx context.Context, id fsapi.ObjectID, lookup bool, count uint64) error {
	life := s.lifetimes[id]
	if life == nil || count == 0 {
		return fsapi.Stale
	}
	remainingLookups, remainingHandles := life.lookups, life.handles
	if lookup {
		if count > remainingLookups {
			return fsapi.Invalid
		}
		remainingLookups -= count
	} else {
		if count != 1 || remainingHandles == 0 {
			return fsapi.Stale
		}
		remainingHandles--
	}
	last := remainingLookups == 0 && remainingHandles == 0
	if last && life.unpinned {
		delete(s.lifetimes, id)
		s.unpinned--
	} else if last && !s.pinlessLifetime(id) {
		op, err := s.newUUID()
		if err != nil {
			return err
		}
		if err = s.protect(ctx, op, s.releaseOf(life.pin, id)); err != nil {
			return err
		}
		delete(s.lifetimes, id)
	} else {
		life.lookups = remainingLookups
		life.handles = remainingHandles
	}
	if lookup {
		s.lookupCount -= count
	}
	return nil
}
func validName(name string) error {
	if len(name) > 255 {
		return fsapi.NameTooLong
	}
	if name == "" || name == "." || name == ".." || name == ".homelabfs-control-v1" || strings.ContainsAny(name, "/\x00") {
		return fsapi.Invalid
	}
	return nil
}
