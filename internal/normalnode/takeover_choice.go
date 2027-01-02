package normalnode

// What this node chooses for the next authority (L1 to M4, task ad5, T11; docs/spec/Takeover/19-the-successor.md, "The choice
// at both nodes"). Each node of the pair decides from its own disk, behind the digest of S5, and tells the controller digests.
// No frame travels. Nothing here serves, gives a right, or changes the authority of this node.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/storage"
)

// viewSettings are those of this node's roles, which the view of the old authority was made with too.
type viewSettings struct {
	namelessEnd bool
	limits      logicalview.Limits
	// empty gives the volume before slot 1. Nil: only A knew it.
	empty func(context.Context, record.NormalAuthority) (storage.Snapshot, error)
}

func settingsOf(c RoleConfig) viewSettings {
	s := viewSettings{namelessEnd: c.NamelessEnd, limits: c.Limits}
	if b, ok := c.Committed.(EmptyBaseline); ok && b.Shared {
		s.empty = func(ctx context.Context, a record.NormalAuthority) (storage.Snapshot, error) {
			out, _, err := b.BaselineFor(ctx, a)
			return out, err
		}
	}
	return s
}

// choiceEnd is an error that no repeat ends. name is the one that the operator sees.
type choiceEnd struct {
	name    string
	damaged bool
	here    bool // it is about this node, whose name goes behind it
	error
}

func (e *choiceEnd) Unwrap() error { return e.error }

func choiceEnds(name string, err error) error { return &choiceEnd{name: name, error: err} }

func endsHere(name string, err error) error { return &choiceEnd{name: name, here: true, error: err} }

// choice answers ReportSelect, ReportRecover and ReportView. The first writes nothing. An end is an answer too.
func (r *nodeReport) choice(ctx context.Context, what uint8, raw []byte) ([]byte, error) {
	q, err := record.DecodeReportChoice(raw)
	if err == nil && (what == record.ReportSelect) != (q.Agreed == nil) {
		err = errors.New("what both nodes agreed on does not belong to this ask, or is missing")
	}
	if err != nil {
		return nil, fmt.Errorf("what came of the choice cannot be read: %w", err)
	}
	out, err := r.chosen(ctx, what, q)
	if end := r.endOf(err); end != nil {
		return record.EncodeReportChosen(record.ReportChosen{Ends: end.name, Damaged: end.damaged, Why: plainText(end.Error(), 512)})
	}
	if err != nil {
		return nil, err
	}
	return record.EncodeReportChosen(out)
}

// endOf is endOfChoice with the name of this node, if it is about that.
func (r *nodeReport) endOf(err error) *choiceEnd {
	end := endOfChoice(err)
	if end != nil && end.here {
		end = &choiceEnd{name: end.name + ":" + r.self.Node.String(), damaged: end.damaged, error: end.error}
	}
	return end
}

// endOfChoice is err as an end, nil if another try can go well.
func endOfChoice(err error) *choiceEnd {
	end := new(choiceEnd)
	switch {
	case errors.As(err, &end):
		return end
	case errors.Is(err, ErrOtherSurvey):
		return &choiceEnd{name: "survey-changed", here: true, error: err}
	case errors.Is(err, segment.ErrCorrupt) || errors.As(err, new(*record.Error)):
		return &choiceEnd{name: "disk-damaged", here: true, error: err}
	}
	return nil
}

func (r *nodeReport) chosen(ctx context.Context, what uint8, q record.ReportChoice) (record.ReportChosen, error) {
	m, err := r.makes(ctx, what, q)
	if err != nil || what == record.ReportSelect {
		return m.says, err
	}
	if m.says != *q.Agreed {
		return m.says, endsHere("choice-changed", errors.New("this node makes something else of the same survey than what both said before"))
	}
	ref, err := m.kept(r.self)
	if err == nil && ref == nil && what == record.ReportView {
		err = endsHere("no-recovery", errors.New("the recovery that this node wrote for this attempt is not on its disk"))
	}
	if err == nil && what == record.ReportRecover {
		err = r.keepsEvidence(ctx, m)
	}
	if err == nil {
		err = r.holdsEvidence(ctx, m)
	}
	if err == nil && ref == nil {
		ref, err = r.appendsOwn(ctx, m.both, m.recovery)
	}
	m.says.At = ref
	return m.says, err
}

// madeChoice is what this node made of its disk.
type madeChoice struct {
	says     record.ReportChosen
	recovery record.NormalRecovery
	both     bothDisks
	evidence []byte // what the successor begins from, under an authority with transactions alone, as are taken and start
	taken    origintxn.Takeover
	start    *runStart
}

// readsAgain gives the disks of both nodes, if they are still those of S5.
func (r *nodeReport) readsAgain(ctx context.Context, q record.ReportChoice) (b bothDisks, err error) {
	if q.Base != 0 {
		return b, choiceEnds("base", fmt.Errorf("the view begins at slot 1, and not behind slot %d: that base would have to be at both nodes", q.Base))
	}
	if b, err = r.pair(ctx, q.Survey); err == nil && b.sets[0].Reporter() != r.self {
		err = errOtherLaunch
	}
	return b, err
}

// makesOf chooses from b, and gives all but b itself.
func (r *nodeReport) makesOf(ctx context.Context, b bothDisks, q record.ReportChoice) (m madeChoice, err error) {
	if on, err := r.withRuns(); err != nil {
		return m, err
	} else if on {
		return r.makesWithRuns(ctx, b, q)
	}
	s, d, err := r.decides(b, q)
	if err != nil {
		return m, err
	}
	cut := d.Decision().Cut
	recovery, payload, err := s.Recovery(cut)
	switch {
	case errors.Is(err, resolved.ErrTooLarge):
		return m, choiceEnds("recovery-too-large", err)
	case errors.Is(err, resolved.ErrLacks):
		return m, endsHere("recovery-lacks-frames", err)
	case err != nil:
		return m, endsHere("recovery-invalid", err)
	}
	m.recovery = recovery
	m.says.Through, m.says.Recovery = s.Input.Frontier.Through, sha256.Sum256(payload)
	if m.says.Cut, err = resolved.CutDigest(s.Input, cut); err != nil {
		return m, err
	}
	v, err := r.view(ctx, s, d)
	switch {
	case errors.Is(err, ErrNoBase):
		err = endsHere("no-base", err)
	case err != nil && ctx.Err() == nil:
		err = endsHere("no-view", err)
	}
	if err == nil {
		m.says.History, m.says.Ledger = v.Parts()
	}
	return m, err
}

// decides is L1 and L2: the frontier and each slot below it, or the first reason against it.
func (r *nodeReport) decides(b bothDisks, q record.ReportChoice) (s resolved.Survey, d *nextview.Decided, err error) {
	if err = resolved.CheckSuccessor(r.authority, q.Successor, r.promise, [2]record.Launch{b.sets[0].Reporter(), b.sets[1].Reporter()}, r.spare); err != nil {
		return s, d, choiceEnds("successor-authority", err)
	}
	s = resolved.Survey{Old: r.authority, Next: q.Successor, Promise: r.promise, Both: b.Both, Sets: resolved.SortedSets(b.Both, b.sets[0], b.sets[1])}
	if s.Input, err = survey.InputOf(b.Attempt(r.authority, r.promise), b.Reports); err != nil {
		return s, d, err
	}
	if s.Grants, err = nextview.FromDisks(b.Disks); err != nil {
		return s, d, err
	}
	d = nextview.Decide(s.Input)
	return s, d, blocked(d.Decision())
}

// blocked names the first reason against a cut. A contradiction comes before all others.
func blocked(d selection.Decision) error {
	if d.Ready() {
		return nil
	}
	first := d.Blocks[0]
	for _, b := range d.Blocks {
		if b.Reason == selection.ReasonContradiction {
			first = b
			break
		}
	}
	err := fmt.Errorf("slot %d, launch %s: %s: %s (%d reasons in all)", first.Serial, first.Origin.Incarnation, first.Reason, first.Detail, len(d.Blocks))
	switch first.Reason {
	case selection.ReasonContradiction:
		return &choiceEnd{name: "contradiction:" + strconv.FormatUint(first.Serial, 10), damaged: true, error: err}
	case selection.ReasonUnknownFrontier:
		return choiceEnds("frontier", err)
	}
	return choiceEnds("not-selected:"+string(first.Reason), err)
}

// view is the view of the next authority, from slot 1 on, over the empty volume or over what the authority before left. It is not kept: whoever installs builds it again.
func (r *nodeReport) view(ctx context.Context, s resolved.Survey, d *nextview.Decided) (*nextview.View, error) {
	in := nextview.Input{Old: s.Old, NamelessEnd: r.settings.namelessEnd, Limits: r.settings.limits, Verifier: emptyTrust{}, Decided: d, Grants: s.Grants}
	if k := r.base; k != nil {
		files, err := k.view.Inherited().Baseline(ctx, logicalview.Config{Authority: s.Old, Limits: k.limits})
		if err != nil {
			return nil, err
		}
		in.Before, in.Verifier = k.view, k.trust(emptyTrust{}, files)
		digest := k.view.Digest()
		in.Proof = digest[:]
		return nextview.Build(ctx, in)
	}
	if !takeover.First(r.authority) {
		return nil, ErrNoBase
	}
	if r.settings.empty == nil {
		return nil, errors.New("only the lost sequencer knew the root of its empty volume: the clients have to be on at this node (all_origin_client_io)")
	}
	empty, err := r.settings.empty(ctx, r.authority)
	if err != nil {
		return nil, err
	}
	in.Empty = &empty
	return nextview.Build(ctx, in)
}

// emptyTrust takes the empty volume that this node made itself. Each grant names its hash, so nothing is repeated on another
// one. Everything else is refused.
type emptyTrust struct{}

func (emptyTrust) Check(ctx context.Context, c logicalview.Check) error {
	if c.Phase == logicalview.Baseline && len(c.Domains) == 0 {
		return ctx.Err()
	}
	return fmt.Errorf("normalnode: a view for a takeover asks for trust in phase %d", c.Phase)
}

// kept finds the recovery that self wrote for this attempt, nil if there is none. The epoch of the successor was reserved for this
// attempt alone, so those of other attempts, whole or not, are passed over.
func (m madeChoice) kept(self record.Launch) (*record.NormalRef, error) {
	for _, j := range m.both.disk.disk.Journals {
		if j.Stream.Origin != self.Node {
			continue
		}
		for _, raw := range j.Frames {
			at, err := record.PlaceOf(raw) // read decoded it
			if err != nil || at.Kind != record.NormalRecoveryKind {
				continue
			}
			ref := at.Ref(raw)
			f, err := record.DecodeNormal(raw)
			if err != nil {
				return nil, err
			}
			had, ok := f.Payload.(record.NormalRecovery)
			if !ok || had.Authority.Volumes[0].Epoch != m.recovery.Authority.Volumes[0].Epoch {
				continue
			}
			payload, err := record.EncodeNormalRecovery(&had)
			if err != nil {
				return nil, err
			}
			if sha256.Sum256(payload) != m.says.Recovery || ref.Creator != self {
				return nil, endsHere("recovery-differs", fmt.Errorf("frame %d of journal %s is another recovery of this attempt", ref.Sequence, ref.Stream.Journal))
			}
			return &ref, nil
		}
	}
	return nil, nil
}

// appendsOwn puts payload behind all that the journal of this launch has in b, synced, and reads it back.
func (r *nodeReport) appendsOwn(ctx context.Context, b bothDisks, payload any) (*record.NormalRef, error) {
	var before *record.NormalRef
	for _, j := range b.disk.disk.Journals {
		if j.Stream == r.own() {
			last, err := j.Last()
			if err != nil {
				return nil, err
			}
			before = last
		}
	}
	if before == nil {
		return nil, errNoReport
	}
	now := r.now()
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: r.own(), Sequence: before.Sequence + 1, Operation: r.promise.Transition, Creator: r.self,
		Observed: record.Time{Seconds: now.Unix(), Nanoseconds: uint32(now.Nanosecond())}, Payload: payload})
	if err != nil {
		return nil, err
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		return nil, err
	}
	r.memory().look = nil // whatever becomes of the write, the next frame has another place
	if err := r.write(ctx, [][]byte{raw}); err != nil {
		return nil, err
	}
	back, err := r.readFrames(ctx, r.own(), before, ref.Sequence)
	if err == nil && (len(back) != 1 || !bytes.Equal(back[0], raw)) {
		err = fmt.Errorf("%w: the frame reads back as something else", segment.ErrCorrupt)
	}
	return &ref, err
}
