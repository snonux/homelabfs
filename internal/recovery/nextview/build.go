package nextview

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/storage"
)

// ErrNotSelected: the survey has blocks, so there is no cut and nothing to build.
var ErrNotSelected = errors.New("nextview: the history of the old authority is not selected")

// Input is one authority with all that was found of it. Of Empty, Before and Checkpoint exactly one
// is given: the files before slot 1, what the authority before Old left to it, or the state at Survey.Base.
type Input struct {
	Old         record.NormalAuthority
	NamelessEnd bool // the key all_origin_nameless_end of this node
	// Limits are those of the views of this closure. With smaller ones than A had, a write
	// that A acknowledged may not fit, and then there is no view.
	Limits     logicalview.Limits
	Empty      *storage.Snapshot
	Before     *View              // Old came of a takeover: its slot 1 follows the last one of Before
	Checkpoint *baseline.Baseline // with the reader of its claims (ClaimsFrom)
	// Verifier decides whether Empty, Before or Checkpoint is that of Old, with Proof, as for every
	// other view. About the slots after it Survey and Grants decide.
	Verifier logicalview.Verifier
	Proof    []byte
	Survey   selection.Input
	Grants   Grants
	// Decided is what Decide made of Survey, for a caller who needs the cut too. Then Build takes the survey from there and not
	// the one above. Nil: Build decides itself.
	Decided *Decided
}

// Decided is a survey with what was selected from it. Only Decide makes one, so a cut comes with its own survey and its
// blocks, and Build looks at them.
type Decided struct {
	survey   selection.Input
	decision selection.Decision
}

// Decide selects the cut of in. Nobody may change in, nor what this gives, before Build is done.
func Decide(in selection.Input) *Decided { return &Decided{in, selection.Select(in)} }

// Decision is the cut, or the blocks against one.
func (d *Decided) Decision() selection.Decision { return d.decision }

// Build repeats every decided write of in.Old and returns what the next authority begins
// with. The cut is of selection.Select, here or in Decide, so that no caller can hand in a cut whose
// blocks nobody looked at. An error leaves nothing behind.
func Build(ctx context.Context, in Input) (*View, error) {
	if in.Decided != nil {
		in.Survey = in.Decided.survey
	}
	if on, _ := in.Old.Runs(); on { // only origintxn repeats those
		return nil, fmt.Errorf("%w: the old authority has them", ErrTransactions)
	}
	hash, err := in.ofOld()
	if err != nil {
		return nil, err
	}
	if in.Decided == nil {
		in.Decided = Decide(in.Survey)
	}
	d := in.Decided.decision
	if !d.Ready() {
		return nil, fmt.Errorf("%w: %v", ErrNotSelected, d.Blocks)
	}
	rolledBack := in.Before != nil && in.Before.rolledBack
	b := builder{in: in, hash: hash, slots: d.Cut, view: &View{old: in.Old, before: in.Before, through: in.Survey.Base, checkpoint: in.Checkpoint, answers: map[record.UUID]Answer{}, rolledBack: rolledBack}, certificates: map[record.NormalRef]record.NormalRef{}}
	for _, s := range slices.Backward(in.Survey.Selections) { // the first one of each grant stays
		b.certificates[s.Grant] = s.Ref
	}
	if err := b.start(ctx); err != nil {
		return nil, err
	}
	defer b.fold.Close()
	for i := range b.slots {
		if err := b.slot(ctx, i); err != nil {
			return nil, fmt.Errorf("nextview: slot %d: %w", b.slots[i].Serial, err)
		}
	}
	return b.finish(ctx)
}

// ofOld returns the hash of in.Old, and refuses the survey of another authority. Over the same
// disks that one has no slot and no block, so the history would look empty.
func (in Input) ofOld() (record.Hash, error) {
	hash, err := record.NormalAuthorityHash(in.Old)
	if err == nil && (in.Survey.Authority != hash || !slices.Equal(in.Survey.Admitted, in.Old.Admitted)) {
		err = fmt.Errorf("nextview: %w: the survey is of authority %x and not of the old one, %x", fsapi.Stale, in.Survey.Authority[:6], hash[:6])
	}
	return hash, err
}

type builder struct {
	in    Input
	hash  record.Hash
	slots []selection.Slot
	fold  *logicalview.Fold
	view  *View
	// certificates are those that the disks have, by their grant.
	certificates map[record.NormalRef]record.NormalRef
	// What the grant of the next slot must name.
	baseline record.Hash         // zero after a checkpoint, until its first grant
	previous *record.SelectedRef // nil before slot 1
}

// start opens a private view at the base, which nobody else can use up or keep open.
func (b *builder) start(ctx context.Context) error {
	in := b.in
	starts := 0
	for _, given := range []bool{in.Empty != nil, in.Before != nil, in.Checkpoint != nil} {
		if given {
			starts++
		}
	}
	if starts != 1 || in.Verifier == nil || in.Grants == nil || len(in.Old.Volumes) != 1 {
		return fmt.Errorf("nextview: %w: one volume, one start, its verifier and the grants are needed", fsapi.Invalid)
	}
	var says *bool
	switch {
	case in.Checkpoint != nil:
		on := in.Checkpoint.NamelessEnd()
		says = &on
	case in.Before != nil:
		says = &in.Before.inherited.NamelessEnd
	}
	err := CheckSetting(in.Old, says, in.NamelessEnd)
	if err != nil {
		return err
	}
	c := logicalview.Config{Authority: in.Old, Verifier: in.Verifier, Limits: in.Limits, NamelessEnd: in.NamelessEnd}
	if c.Budget, err = in.Limits.PrivateBudget(); err != nil {
		return err
	}
	if _, err = rand.Read(c.Generation[:]); err != nil {
		return err
	}
	var v *logicalview.Store
	switch {
	case in.Checkpoint != nil:
		v, err = b.atCheckpoint(ctx, c)
	case in.Before != nil:
		v, err = b.behind(ctx, c)
	default:
		v, err = b.atEmpty(ctx, c)
	}
	if err != nil {
		return err
	}
	if b.fold, err = logicalview.NewFold(v); err != nil {
		return errors.Join(err, v.Close())
	}
	return b.covers()
}

func (b *builder) atEmpty(ctx context.Context, c logicalview.Config) (*logicalview.Store, error) {
	if b.in.Survey.Base != 0 {
		return nil, fmt.Errorf("nextview: %w: the slots begin after slot %d, and no checkpoint is given", fsapi.Stale, b.in.Survey.Base)
	}
	var err error
	if b.baseline, err = logicalview.BaselineHash(*b.in.Empty, c.Limits.WithDefaults().Storage); err != nil {
		return nil, err
	}
	c.Baseline = []storage.Snapshot{*b.in.Empty}
	return logicalview.New(ctx, c)
}

// behind opens the view that Old itself began with. Each grant of Old names these files, in Old's epoch, so a Before of another
// history ends at slot 1; if Old has no slot at all, only Verifier knows.
func (b *builder) behind(ctx context.Context, c logicalview.Config) (*logicalview.Store, error) {
	if b.in.Survey.Base != 0 {
		return nil, fmt.Errorf("nextview: %w: the slots begin after slot %d, and no checkpoint is given", fsapi.Stale, b.in.Survey.Base)
	}
	files, err := b.in.Before.inherited.Baseline(ctx, c)
	if err != nil {
		return nil, err
	}
	if b.baseline, err = logicalview.BaselineHash(files, c.Limits.WithDefaults().Storage); err != nil {
		return nil, err
	}
	return b.in.Before.Succeed(ctx, c, b.in.Proof)
}

func (b *builder) atCheckpoint(ctx context.Context, c logicalview.Config) (*logicalview.Store, error) {
	k := b.in.Checkpoint.Cut
	switch {
	case !b.in.Checkpoint.Ranged():
		return nil, fmt.Errorf("nextview: %w", baseline.ErrNeedsLedger)
	case k.Slot.Authority != b.hash || k.Slot.Sequencer != b.in.Old.Sequencer:
		return nil, fmt.Errorf("nextview: %w: a checkpoint of another authority", fsapi.Stale)
	case k.Slot.Serial != b.in.Survey.Base:
		return nil, fmt.Errorf("nextview: %w: the slots begin after slot %d, and the checkpoint is at slot %d", fsapi.Stale, b.in.Survey.Base, k.Slot.Serial)
	}
	if err := b.in.Checkpoint.EachClaim(ctx, b.adopted); err != nil {
		return nil, fmt.Errorf("nextview: the checkpoint: %w", err)
	}
	b.previous, b.view.cut = &k, &k
	c.Baseline = []storage.Snapshot{b.in.Checkpoint.Snapshot}
	return b.in.Checkpoint.Restore(ctx, c, b.in.Proof)
}

// adopted wants the seal of A in the survey for each claim that another launch of the origin's node vouches for. The view takes
// any launch of that node and leaves the proof to its verifier (logicalview.Store). Here the disks have it, so nobody is asked
// to have looked at them. A claim of an earlier authority stays as the checkpoint has it: the survey is of the one that ends.
func (b *builder) adopted(c logicalview.Claim) error {
	g := c.Stage
	if g.Slot.Authority != b.hash {
		return nil
	}
	if c.Evidence == nil {
		return fmt.Errorf("%w: slot %d has no evidence", fsapi.Unavailable, g.Slot.Serial)
	}
	for _, s := range c.Evidence.Sources {
		if s.Stream != g.Origin || s.Holder.Node != g.OriginLaunch.Node || s.Holder == g.OriginLaunch {
			continue
		}
		if !slices.ContainsFunc(b.in.Survey.Adoptions, func(a selection.Adoption) bool {
			return a.By.Holds(g.Slot, g.OriginLaunch, s.Holder)
		}) {
			return fmt.Errorf("%w: slot %d is of launch %s, and launch %s vouches for it without a seal on these disks", fsapi.Stale, g.Slot.Serial, g.OriginLaunch.Incarnation, s.Holder.Incarnation)
		}
	}
	return nil
}

// covers wants the checkpoint to have what the disks still show of the slots up to it: their
// IDs and objects, and at its own slot the same certificate. A checkpoint that lacks one is of
// another history, and an ID or object that it does not know could be used twice.
func (b *builder) covers() (err error) {
	defer func() {
		if err != nil {
			b.fold.Close()
		}
	}()
	for _, g := range b.in.Survey.Grants {
		if g.Serial > b.in.Survey.Base {
			continue
		}
		raw, err := grantAt(b.in.Grants, g.Ref)
		if err != nil {
			return fmt.Errorf("nextview: slot %d: %w", g.Serial, err)
		}
		if err := b.fold.Remembers(raw); err != nil {
			return fmt.Errorf("nextview: the checkpoint is not of slot %d: %w", g.Serial, err)
		}
		if cut := b.certificate(g.Ref, g.Serial); g.Serial == b.in.Survey.Base && cut != nil && *cut != *b.previous {
			return fmt.Errorf("nextview: %w: slot %d has another certificate than the checkpoint", fsapi.Stale, g.Serial)
		}
	}
	return nil
}

// certificate is the one that a disk has of the grant ref. Select took no second one.
func (b *builder) certificate(ref record.NormalRef, serial uint64) *record.SelectedRef {
	is, ok := b.certificates[ref]
	if !ok {
		return nil
	}
	return &record.SelectedRef{Slot: record.OrderedSlot{Authority: b.hash, Sequencer: b.in.Old.Sequencer, Serial: serial}, Certificate: is}
}

func (b *builder) slot(ctx context.Context, i int) error {
	s := b.slots[i]
	if s.Serial != b.view.through+1 {
		return fmt.Errorf("%w: slot %d must follow", fsapi.Stale, b.view.through+1)
	}
	g, err := grantAt(b.in.Grants, s.Grant)
	if err != nil {
		return err
	}
	if err := b.follows(s, g); err != nil {
		return err
	}
	cut, err := b.cut(i)
	if err != nil {
		return err
	}
	stage, err := fsservice.GrantedStage(ctx, b.fold.Image(), s.Grant, g)
	if err != nil {
		return err
	}
	if err := b.fold.Apply(ctx, logicalview.Decided{Stage: stage, Cut: cut, NoEffect: s.Outcome == selection.OutcomeNoEffect}); err != nil {
		return err
	}
	b.previous, b.view.cut, b.view.through = cut, cut, s.Serial
	b.view.answer(s, g)
	return nil
}

// follows holds g to the authority, to its slot and to the slot before it.
func (b *builder) follows(s selection.Slot, g record.NormalGrant) error {
	hash, err := record.NormalAuthorityHash(g.Authority)
	if err != nil {
		return err
	}
	if b.baseline == (record.Hash{}) {
		b.baseline = g.Baseline
	}
	switch {
	case hash != b.hash || g.Slot != record.OrderedSlot{Authority: b.hash, Sequencer: b.in.Old.Sequencer, Serial: s.Serial}:
		return fmt.Errorf("%w: a grant of another authority or slot", fsapi.Stale)
	case g.Baseline != b.baseline:
		return fmt.Errorf("%w: it was written on other files than these", fsapi.Stale)
	case (g.Predecessor == nil) != (b.previous == nil) || g.Predecessor != nil && *g.Predecessor != *b.previous:
		return fmt.Errorf("%w: it does not follow the slot before it", fsapi.Stale)
	}
	return nil
}

// cut is the certificate of slot number i. The next grant names it, also if no disk has it any
// more, so only the last slot can be without: A may have ended before it wrote one.
func (b *builder) cut(i int) (*record.SelectedRef, error) {
	held := b.certificate(b.slots[i].Grant, b.slots[i].Serial)
	if i+1 == len(b.slots) {
		return held, nil
	}
	next, err := grantAt(b.in.Grants, b.slots[i+1].Grant)
	if err != nil {
		return nil, fmt.Errorf("the slot after it: %w", err)
	}
	named := next.Predecessor
	if named == nil || held != nil && *held != *named {
		return nil, fmt.Errorf("%w: the slot after it names another certificate", fsapi.Stale)
	}
	return named, nil
}
