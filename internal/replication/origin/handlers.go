package origin

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func refused(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrRefused}, args...)...)
}

// decode returns one verified creator frame, its exact ref and payload type.
func decode[T any](frame []byte) (record.NormalRecord, record.NormalRef, T, error) {
	var zero T
	r, err := record.DecodeNormal(frame)
	if err != nil {
		return r, record.NormalRef{}, zero, refused("%v", err)
	}
	p, ok := r.Payload.(T)
	if !ok {
		return r, record.NormalRef{}, zero, refused("unexpected %T", r.Payload)
	}
	ref, err := record.NormalReference(frame)
	if err != nil {
		return r, record.NormalRef{}, zero, refused("%v", err)
	}
	return r, ref, p, nil
}

// HandleGrant checks A's grant against this origin's own request, payload and
// the installed authority, then stages it. A duplicate of the staged grant is
// a no-op; any other grant for the op is refused. A grant for a cancelled op
// is staged and DECLINEd, never committed. One of a slot that is over (late) is
// dropped, also if its operation ID is in use again: it is no answer to that.
func (o *Origin) HandleGrant(ctx context.Context, frame []byte) error {
	r, ref, g, err := decode[record.NormalGrant](frame)
	if err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	leave, err := o.enter()
	if err != nil {
		return err
	}
	defer leave()
	op := o.ops[g.Operation]
	switch {
	case (op == nil || op.grant.Slot != g.Slot) && o.late(g.Slot):
		return o.checkGrantee(r, g)
	case op == nil:
		return refused("grant for unknown operation")
	case op.refused:
		return refused("grant for a denied operation")
	case op.grantFrame != nil && bytes.Equal(op.grantFrame, frame):
		return nil
	case op.grantFrame != nil || (op.state != Submitted && op.state != Cancelled):
		return refused("second grant for operation")
	}
	if err := o.checkGrant(op, r, g); err != nil {
		return err
	}
	if err := o.takeRoom(op); err != nil { // given back when A withdrew the request
		return err
	}
	op.grantFrame, op.grantRef, op.grant = append([]byte(nil), frame...), ref, g
	o.grants[ref] = op
	err = o.stage(ctx, op)
	if errors.Is(err, ErrFull) && op.fragment.Sequence == 0 {
		// Not staged: the redelivered grant must be taken as the first.
		delete(o.grants, ref)
		op.grantFrame, op.grantRef, op.grant = nil, record.NormalRef{}, record.NormalGrant{}
	}
	return err
}

// checkGrantee checks who issued a grant and to whom: installed authority,
// O's own stream and launch, and M.
func (o *Origin) checkGrantee(r record.NormalRecord, g record.NormalGrant) error {
	a := o.cfg.Authority
	h, err := record.NormalAuthorityHash(g.Authority)
	switch {
	case err != nil || h != o.hash || g.Slot.Authority != o.hash:
		return refused("grant authority is not the installed authority")
	case r.Creator != a.Sequencer || g.Slot.Sequencer != a.Sequencer:
		return refused("grant not issued by the installed sequencer")
	case g.Origin != o.cfg.Stream || g.OriginLaunch != o.cfg.Launch || g.Recipient != o.m:
		return refused("grant origin/recipient binding")
	}
	return nil
}

// checkGrant is O's independent check: that of checkGrantee, and the exact
// claim and payload it submitted. DecodeNormal has already bound the redo's
// intent to the granted document.
func (o *Origin) checkGrant(op *operation, r record.NormalRecord, g record.NormalGrant) error {
	if err := o.checkGrantee(r, g); err != nil {
		return err
	}
	if g.Document.Class != 2 || g.Document.Internal == nil {
		return refused("grant document class")
	}
	internal := *g.Document.Internal
	internal.Intent.SelectedMetadata = nil
	claim := record.Request{Operation: g.Operation, Origin: g.Origin, Document: record.RequestDocument{Class: 2, Internal: &internal}, Credentials: g.Credentials}
	canon, err := o.canonical(claim)
	if err != nil || !bytes.Equal(canon, op.request) {
		return refused("grant claim differs from the submitted request")
	}
	return nil
}

// lookup returns the staged op an A/M frame refers to, or nil without an error
// for an unknown grant of a slot that is over (late).
func (o *Origin) lookup(grant record.NormalRef, slot record.OrderedSlot) (*operation, error) {
	op := o.grants[grant]
	if op == nil && o.late(slot) {
		return nil, nil
	}
	if op == nil || slot != op.grant.Slot {
		return nil, refused("frame for unknown grant/slot")
	}
	return op, nil
}

// HandleAcceptance consumes M's PREPARED (1), CHOICE (2) or RESULT (3)
// acceptance. Only a matching PREPARED_ACCEPT on a staged, uncancelled op
// leads to COMMIT; a late one after DECLINE changes nothing, and neither does
// one of a slot that is over.
func (o *Origin) HandleAcceptance(ctx context.Context, frame []byte) error {
	_, ref, p, err := decode[record.MemoryAcceptance](frame)
	if err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	leave, err := o.enter()
	if err != nil {
		return err
	}
	defer leave()
	op, err := o.lookup(p.Grant, p.Slot)
	if err != nil {
		return err
	}
	if p.Origin != o.cfg.Stream || p.Recipient != o.m { // checkGrant: M is the grant's
		return refused("acceptance origin/recipient binding")
	}
	if op == nil {
		return nil
	}
	switch p.Phase {
	case 1:
		if op.state == Staged && !op.cancelled {
			return o.choose(ctx, op, choiceCommit, &ref)
		}
	case 2:
		if op.choice == nil || p.Target != *op.choice {
			return refused("CHOICE acceptance for another choice")
		}
		op.commitAccept = &ref
	case 3:
		if op.resultRef == nil || p.Target != *op.resultRef {
			return refused("RESULT acceptance for another result")
		}
		op.resultAccept = &ref
		o.maybeReply(op)
	}
	return nil
}

// HandleSelection checks A's selection certificate against O's own durable
// choice, then durably records the grant's fixed result for that outcome. One
// of a slot that is over is dropped, unless it contradicts what is known of it.
func (o *Origin) HandleSelection(ctx context.Context, frame []byte) error {
	_, ref, p, err := decode[record.SlotSelection](frame)
	if err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	leave, err := o.enter()
	if err != nil {
		return err
	}
	defer leave()
	op, err := o.lookup(p.Grant, p.Slot)
	if err != nil {
		return err
	}
	if op == nil {
		if !o.lateCut(record.SelectedRef{Slot: p.Slot, Certificate: ref}) {
			return refused("another selection for a published slot")
		}
		return nil
	}
	if op.selected != nil {
		if op.selected.Certificate == ref {
			return nil
		}
		return refused("second selection for slot")
	}
	if err := o.checkSelection(op, p); err != nil {
		return err
	}
	value := op.grant.Result
	if p.Outcome == choiceDecline {
		value = op.grant.NoEffectResult
	}
	selected := record.SelectedRef{Slot: p.Slot, Certificate: ref}
	result, err := o.write(ctx, op, record.NormalResult{Grant: op.grantRef, Selected: selected, Value: value})
	if result.Sequence == 0 { // not durable: refused encoding or uncertain sync
		return err
	}
	op.selected, op.result, op.resultRef, op.state = &selected, value, &result, Resulted
	o.maybeReply(op)
	return err
}

func (o *Origin) checkSelection(op *operation, p record.SlotSelection) error {
	switch {
	case op.choice == nil || p.Choice != *op.choice:
		return refused("selection without this origin's durable choice")
	case p.Outcome != op.choiceKind:
		return refused("selection outcome contradicts the durable choice")
	case op.commitAccept != nil && p.Acceptance != *op.commitAccept:
		return refused("selection names another CHOICE acceptance")
	case !samePredecessor(p.Predecessor, op.grant.Predecessor):
		return refused("selection predecessor differs from the grant")
	}
	for _, v := range p.Volumes {
		if v == o.cfg.Stream.Volume {
			return nil
		}
	}
	return refused("selection misses the origin volume")
}

func samePredecessor(a, b *record.SelectedRef) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

// HandlePublished verifies PUBLISHED from the installed sequencer on the
// current session. It stays pending until O holds the certificate, its own
// durable result and RESULT_ACCEPT; once those are held it must match them.
// One of a slot that is over is dropped.
func (o *Origin) HandlePublished(_ context.Context, c record.NormalControl) error {
	p, ok := c.Payload.(record.Published)
	if !ok {
		return refused("unexpected control %T", c.Payload)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	leave, err := o.enter()
	if err != nil {
		return err
	}
	defer leave()
	if c.Header != o.peerHeader() {
		return refused("PUBLISHED header is not the installed sequencer session")
	}
	op := o.grants[p.Grant]
	if op == nil && o.lateCut(p.Selected) {
		return nil
	}
	if op == nil {
		return refused("PUBLISHED for unknown grant")
	}
	if op.resultRef != nil && (p.Selected != *op.selected || p.Result != *op.resultRef) {
		return refused("PUBLISHED differs from the durable result")
	}
	op.published = &p
	o.maybeReply(op)
	return nil
}

func (o *Origin) peerHeader() record.ControlHeader {
	return record.ControlHeader{Authority: o.hash, Closure: o.cfg.Authority.Closure, Sender: o.cfg.Authority.Sequencer, Receiver: o.cfg.Launch, Session: o.cfg.Session}
}
