package activation

import (
	"bytes"
	"context"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// localDurable (SELECTING -> LOCAL_DURABLE): select every scope closure
// from its full all-origin survey (l.31-41), store the outputs, sync each
// closure's Selection and E_IMPORT bodies on the designated node, then CAS
// with the Selections as evidence. Any blocked closure keeps the whole
// attempt waiting: the scope names exactly the closures to recover.
func (c *Controller) localDurable(ctx context.Context, v view, g registry.Guard) error {
	r, err := c.record(ctx, v.plan.Transition)
	if err != nil {
		return err
	}
	if r.Closures == nil {
		out, err := c.selectAll(ctx, v)
		if err != nil {
			return err
		}
		if err := c.confirmGuard(ctx, g); err != nil {
			return err
		}
		r.Closures = out
		if err := c.cfg.Steps.Save(ctx, r); err != nil {
			return err
		}
	}
	objs := make([][]byte, 0, len(r.Closures))
	for _, im := range r.Closures {
		if err := c.cfg.Local.SyncImports(ctx, im); err != nil {
			return fmt.Errorf("activation: local sync of closure %x: %w", im.Closure[:4], err)
		}
		objs = append(objs, im.Selection)
	}
	return c.advance(ctx, v, g, objs, nil)
}

func (c *Controller) selectAll(ctx context.Context, v view) ([]Imports, error) {
	var fences []em.ObjectRef
	for _, e := range v.ctl.Evidence {
		if e.Kind == em.KindLaunchEvidence {
			fences = append(fences, e)
		}
	}
	if len(fences) == 0 {
		return nil, fmt.Errorf("%w: SELECTING record cites no launch evidence", ErrExclusion)
	}
	out := make([]Imports, 0, len(v.plan.Scope.Closures))
	for _, k := range v.plan.Scope.Closures {
		im, err := c.selectClosure(ctx, v, k, fences)
		if err != nil {
			return nil, err
		}
		out = append(out, im)
	}
	return out, nil
}

// selectClosure runs selection.Select over the closure's survey. The
// plan's old launches are positively excluded by the verified evidence the
// SELECTING record cites, so they join the survey's exclusions; every
// surveyed origin must be one of the plan's fenced origins (D6).
func (c *Controller) selectClosure(ctx context.Context, v view, k em.ClosureKey, fences []em.ObjectRef) (Imports, error) {
	in, err := c.cfg.Survey.Survey(ctx, v.plan, k)
	if err != nil {
		return Imports{}, fmt.Errorf("%w: closure %x: %w", ErrSurvey, k.Closure[:4], err)
	}
	if err := checkOrigins(v.plan, in); err != nil {
		return Imports{}, err
	}
	for _, l := range v.plan.OldLaunches {
		in.Excluded = append(in.Excluded, record.Launch{Node: record.UUID(l.Node), Incarnation: record.UUID(l.Incarnation)})
	}
	d := selection.Select(in)
	if !d.Ready() {
		return Imports{}, c.blocked(v, k, d)
	}
	return buildImports(v, k, in, d, fences)
}

// checkOrigins: every listed origin lifetime and grant origin is a plan
// origin, so the plan fenced it.
func checkOrigins(p em.Plan, in selection.Input) error {
	nodes := make([]record.Launch, 0, len(in.Origins)+len(in.Grants))
	nodes = append(nodes, in.Origins...)
	for _, g := range in.Grants {
		nodes = append(nodes, g.Origin)
	}
	for _, l := range nodes {
		if !slices.Contains(p.Origins, em.UUID(l.Node)) {
			return fmt.Errorf("%w: origin %x is not a plan origin", ErrSurvey, l.Node[:4])
		}
	}
	return nil
}

// buildImports turns a selected cut into the closure's Selection object and
// one E_IMPORT per slot with an exact durable choice, in slot order: a
// COMMIT is adopted, a DECLINE resolves NO_EFFECT (D5). A closed-absence
// slot has no choice to import; the Selection's histories carry it.
func buildImports(v view, k em.ClosureKey, in selection.Input, d selection.Decision, fences []em.ObjectRef) (Imports, error) {
	sel := em.Selection{Plan: v.planRef, Control: v.ref, Closure: k, Fences: fences}
	for _, h := range v.plan.Predecessors3 {
		if slices.Contains(k.Volumes, h.Volume) {
			sel.Histories3 = append(sel.Histories3, h)
		}
	}
	imports, err := slotImports(&sel, in, d)
	if err != nil {
		return Imports{}, err
	}
	obj, err := em.EncodeSelectionObject(sel, em.Minor21)
	if err != nil {
		return Imports{}, fmt.Errorf("%w: selection object: %w", ErrSurvey, err)
	}
	selRef, err := registry.ObjectRefOf(obj)
	if err != nil {
		return Imports{}, err
	}
	out := Imports{Transition: v.plan.Transition, Closure: k.Closure, Selection: obj}
	for _, b := range imports {
		b.Selection = selRef
		if err := checkImport(b); err != nil {
			return Imports{}, err
		}
		out.Records = append(out.Records, b)
	}
	return out, nil
}

// slotImports fills the Selection's proofs and dependencies from the cut
// and returns the E_IMPORT bodies in slot order, without their Selection
// ref (the Selection object is encoded after them).
func slotImports(sel *em.Selection, in selection.Input, d selection.Decision) ([]em.EImport, error) {
	choices := map[record.NormalRef]selection.Choice{}
	for _, ch := range in.Choices {
		choices[ch.Ref] = ch
	}
	var out []em.EImport
	for _, s := range d.Cut {
		sel.Dependencies = append(sel.Dependencies, normal3(s.Grant))
		if s.Choice == nil {
			continue
		}
		ch, ok := choices[*s.Choice]
		if !ok {
			return nil, fmt.Errorf("%w: slot %d choice not in the survey", ErrSurvey, s.Serial)
		}
		deps := []em.RecordRef{normal3(s.Grant)}
		for _, f := range ch.Fragments {
			deps = append(deps, normal3(f))
		}
		sel.NormalProofs = append(sel.NormalProofs, normal3(ch.Ref))
		out = append(out, em.EImport{Original: normal3(ch.Ref), Dependencies: sortRecordRefs(deps)})
	}
	sel.NormalProofs = sortRecordRefs(sel.NormalProofs)
	sel.Dependencies = sortRecordRefs(sel.Dependencies)
	return out, nil
}

func normal3(r record.NormalRef) em.RecordRef {
	return em.RecordRef{Encoding: em.EncodingNormal3, Protection: em.ProtectionNormal, Normal: r}
}

// sortRecordRefs orders normal3 refs by their set key (OriginStream,
// sequence) and drops exact duplicates.
func sortRecordRefs(refs []em.RecordRef) []em.RecordRef {
	key := func(r em.RecordRef) []byte {
		b, err := r.Encode(em.Minor21)
		if err != nil || len(b) < 2+112 {
			return b
		}
		return b[2 : 2+112]
	}
	slices.SortFunc(refs, func(a, b em.RecordRef) int { return bytes.Compare(key(a), key(b)) })
	return slices.CompactFunc(refs, func(a, b em.RecordRef) bool { return a == b })
}

// checkImport is the D5 shape of a 2.1 E_IMPORT: a normal3 OriginChoice,
// SlotSelection or NormalResult original whose dependencies hold the
// origin's OriginFragment of the same stream, citing a Selection object.
func checkImport(b em.EImport) error {
	if b.Original.Encoding != em.EncodingNormal3 || b.Selection.Kind != em.KindSelection {
		return fmt.Errorf("%w: E_IMPORT original encoding %d selection kind %d", ErrSurvey, b.Original.Encoding, b.Selection.Kind)
	}
	switch b.Original.Normal.Kind {
	case record.NormalChoiceKind, record.NormalSelectionKind, record.NormalResultKind:
	default:
		return fmt.Errorf("%w: E_IMPORT of normal3 kind %d", ErrSurvey, b.Original.Normal.Kind)
	}
	if err := em.CheckRecordRefSet(b.Dependencies, em.Minor21); err != nil {
		return fmt.Errorf("%w: %w", ErrSurvey, err)
	}
	for _, d := range b.Dependencies {
		if d.Normal.Kind == record.NormalFragmentKind && d.Normal.Stream == b.Original.Normal.Stream {
			return nil
		}
	}
	return fmt.Errorf("%w: E_IMPORT without the origin's OriginFragment", ErrSurvey)
}
