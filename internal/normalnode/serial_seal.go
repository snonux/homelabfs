package normalnode

import (
	"bytes"
	"context"
	"io"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// serialExclusion must come from continuous A, independently of the
// submission. The caller has stopped and drained the previous origin,
// excluded further work for it, verified the successor and attestation,
// and supplied all other durable assertions. Live restart requires
// the empty ledger and a single empty origin.
type serialExclusion struct {
	authority      record.NormalAuthority
	old, successor record.Launch
	attempt        record.UUID
	exclusion      record.Hash
	assertions     []segment.DurableAssertion
	continuous     bool
	emptyOnly      bool     // the live path has no witness for other durable lengths
	unfinished     bool     // old may have left one write or one sync open; its successor ends the write
	tail           [][]byte // with unfinished: the last frames of old's journal, which A may lack
	returned       [][]byte // with unfinished: the reports of its earlier returns in that journal
}

// firstSerialSeal runs under the closure lifetime lock with the input
// immutable. Keep the stream and A's right through verification, append
// and readback. A later failure may leave a durable seal. There is no
// retry past such a seal here, and no installation or release.
func (c *closure) firstSerialSeal(ctx context.Context, x serialExclusion, s recovery.Submission, at record.Time) (recovery.Sealed, error) {
	return c.serialSeal(ctx, x, s, at, sealFirst)
}

// replayFirstSerialSeal answers a lost successful reply under the same
// lifetime lock. It never writes a seal or recovers an uncertain append.
func (c *closure) replayFirstSerialSeal(ctx context.Context, x serialExclusion, s recovery.Submission) (recovery.Sealed, error) {
	return c.serialSeal(ctx, x, s, record.Time{}, sealReplay)
}

type sealMode uint8

const (
	sealFirst sealMode = iota
	sealReplay
	sealPublished
)

func (c *closure) serialSeal(ctx context.Context, x serialExclusion, s recovery.Submission, at record.Time, mode sealMode) (recovery.Sealed, error) {
	wait := recovery.Sealed{Hold: recovery.Waiting, Reason: recovery.ReasonSequencer}
	hash, err := record.NormalAuthorityHash(x.authority)
	if err != nil || c.hash != hash || x.old != s.Old || x.successor != s.Successor || x.attempt != s.Attempt || x.exclusion != s.Exclusion {
		return recovery.Sealed{Hold: recovery.Quarantined, Reason: "seal-identity"}, nil
	}
	if !x.continuous || c.issued == nil || c.serial.gate == nil || c.runs != nil || c.source.fenced.Load() {
		return wait, nil
	}
	j, ok := c.source.source.(*SharedJournal)
	if !ok || c.serial.mu != &j.lock || c.serial.Stream() != j.Stream() {
		return wait, nil
	}
	var reply recovery.Sealed
	err = c.serial.Sequence(ctx, func(ctx context.Context) error {
		h, err := c.firstHistory(ctx, j, x)
		if err != nil {
			return err
		}
		if mode == sealReplay {
			reply, err = c.replayTip(ctx, h, s)
			return err
		}
		if mode == sealPublished && (len(s.Reports) != 1 || !c.copiedEvidence(ctx, &h, &s.Reports[0], x)) {
			reply = wait
			return nil
		}
		decision := h.Reconcile(s)
		if decision.Hold != recovery.Running {
			reply = recovery.Sealed{Hold: decision.Hold, Reason: decision.Reason}
			return nil
		}
		if mode == sealPublished && !onlyPublished(decision, h, x.unfinished) || !c.retainedHistory(h, s) {
			reply = recovery.Sealed{Hold: recovery.Quarantined, Reason: "seal-retention"}
			return nil
		}
		reply, err = c.writeFirstSeal(ctx, j, h, decision, at)
		reply.Grant = grantToStage(h, decision)
		return err
	})
	if err != nil {
		return wait, err
	}
	return reply, nil
}

// OriginSource.Append syncs every grant and acceptance. Walk the
// verified prefix of that very source, bounded before retaining bytes.
func (c *closure) firstHistory(ctx context.Context, j *SharedJournal, x serialExclusion) (recovery.SerialHistory, error) {
	var empty recovery.SerialHistory
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if err := j.Err(); err != nil {
		return empty, err
	}
	next := c.serial.Next()
	base, given := c.floor.given()
	var own uint64
	if base != nil {
		own = base.Own
	}
	if x.emptyOnly && next != 1 || !given || next <= own || next-own > 4097 || len(j.Anchors()) != 0 {
		return empty, ErrNotReady
	}
	issued, err := c.issued.Flush(ctx)
	if err != nil {
		return empty, err
	}
	front := &recovery.SerialFrontiers{Next: next, Issued: issued, Published: c.view.Frontiers().Visible}
	h := recovery.SerialHistory{Authority: x.authority, Stream: j.Stream(), Origin: x.old, Continuous: x.continuous, Settled: x.unfinished, Frontiers: front, Base: base, Copies: c.copies != nil,
		Assertions: slices.Concat(x.assertions, c.stated.assertions())}
	cursor, err := j.Cursor(ctx, nil)
	if err != nil {
		return empty, err
	}
	room := 64 << 20
	for n := uint64(1); n < next; n++ {
		raw, ref, err := cursor.Next(ctx)
		if err != nil {
			return empty, err
		}
		if ref.Sequence != n {
			return empty, ErrNotReady
		}
		if n <= own {
			continue
		}
		if len(raw) > room {
			return empty, ErrNotReady
		}
		h.Frames = append(h.Frames, recovery.Frame{Raw: raw, Ref: ref})
		room -= len(raw)
	}
	if _, _, err := cursor.Next(ctx); err != io.EOF {
		return empty, ErrNotReady
	}
	return h, nil
}

// grantToStage is the exact frame of the grant that the successor has to stage, or nil.
func grantToStage(h recovery.SerialHistory, d recovery.Reconciliation) []byte {
	for _, f := range h.Frames {
		if d.Verdicts[f.Ref].Treatment == recovery.TreatStage {
			return bytes.Clone(f.Raw)
		}
	}
	return nil
}

// neverSaved reports whether ref is the fragment that old sent to A and that its disk does
// not have. It is no contradiction to the report: a fragment goes out before old syncs it,
// and says nothing about the disk. The report has checked that the grant is one to stage.
func (c *closure) neverSaved(h recovery.SerialHistory, s recovery.Submission, ref record.NormalRef) bool {
	left, ok := c.machine.LeftBy(h.Origin)
	if !h.Settled || !ok || left.Grant == nil || left.Selected || ref.Kind != record.NormalFragmentKind || ref.Creator != h.Origin {
		return false
	}
	grant, err := record.NormalReference(left.Grant)
	raw, held := c.frames.Frame(ref)
	if err != nil || !held || !ofGrant(raw, grant) {
		return false
	}
	for _, r := range s.Reports {
		for _, frame := range r.Frames {
			if ofGrant(frame, grant) {
				return false
			}
		}
	}
	return true
}

// A self-consistent set of disk frames must still agree with continuous
// A's memory. This path requires the full unretired local ledger.
func (c *closure) retainedHistory(h recovery.SerialHistory, s recovery.Submission) bool {
	seen := make(map[record.NormalRef]bool)
	for _, f := range h.Frames {
		if h.Copies && f.Ref.Kind == record.NormalFrontierKind {
			continue // of A's receiver, and of no slot
		}
		held, ok := c.frames.Frame(f.Ref)
		if !ok {
			held, ok = c.returns.seal(f.Ref)
		}
		if !ok || !bytes.Equal(held, f.Raw) {
			return false
		}
		seen[f.Ref] = true
	}
	for ref := range h.Before { // these are A's own bytes
		seen[ref] = true
	}
	for _, f := range h.Partner {
		held, ok := c.frames.Frame(f.Ref)
		if !ok || !bytes.Equal(held, f.Raw) {
			return false
		}
		seen[f.Ref] = true
	}
	for _, r := range s.Reports {
		for ref, raw := range r.Frames {
			if held, ok := c.frames.Frame(ref); ok && !bytes.Equal(held, raw) {
				return false
			}
			seen[ref] = true
		}
	}
	for _, ref := range c.frames.Refs() {
		if !seen[ref] && !belowBase(h, ref) && !c.neverSaved(h, s, ref) {
			return false
		}
	}
	return true
}

// belowBase reports whether ref lies below the history: the digest of the floor decides there.
func belowBase(h recovery.SerialHistory, ref record.NormalRef) bool {
	b := h.Base
	return b != nil && (ref.Stream == h.Stream && ref.Sequence <= b.Own || ref.Stream == b.Floor.Last.Stream && ref.Sequence <= b.Floor.Through)
}

func (c *closure) writeFirstSeal(ctx context.Context, j *SharedJournal, h recovery.SerialHistory, d recovery.Reconciliation, at record.Time) (recovery.Sealed, error) {
	var empty recovery.Sealed
	raw, ref, err := recovery.SealFrame(d.Seal, h.Stream, h.Frontiers.Next, h.Authority.Sequencer, at)
	if err != nil {
		return empty, err
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if err := c.serial.Ledger().Install(ctx, ref, raw); err != nil {
		return empty, err
	}
	back, err := j.Read(ctx, ref)
	if err != nil {
		return empty, err
	}
	if !bytes.Equal(raw, back) {
		return empty, segment.ErrCorrupt
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	c.firstReceipt = &ref
	return recovery.Sealed{Hold: recovery.Running, Seal: raw, Durable: true, Resend: d.Resend}, nil
}

// Only the synced tip previously read back by this closure is eligible.
// Rebuild the decision from the prefix before it, using today's issued
// and visible frontiers. The original observation time is part of the bytes.
func (c *closure) replayTip(ctx context.Context, h recovery.SerialHistory, s recovery.Submission) (recovery.Sealed, error) {
	wait := recovery.Sealed{Hold: recovery.Waiting, Reason: recovery.ReasonSequencer}
	n := len(h.Frames)
	if c.firstReceipt == nil || n == 0 || h.Frames[n-1].Ref != *c.firstReceipt {
		return wait, nil
	}
	tip := h.Frames[n-1]
	stored, err := record.DecodeNormal(tip.Raw)
	if err != nil {
		return wait, err
	}
	h.Frames = h.Frames[:n-1]
	front := *h.Frontiers
	front.Next--
	h.Frontiers = &front
	d := h.Reconcile(s)
	if d.Hold != recovery.Running {
		return recovery.Sealed{Hold: d.Hold, Reason: d.Reason}, nil
	}
	if !c.retainedHistory(h, s) {
		return recovery.Sealed{Hold: recovery.Quarantined, Reason: "seal-retention"}, nil
	}
	raw, ref, err := recovery.SealFrame(d.Seal, h.Stream, front.Next, h.Authority.Sequencer, stored.Observed)
	if err != nil {
		return wait, err
	}
	if ref != tip.Ref || !bytes.Equal(raw, tip.Raw) {
		return recovery.Sealed{Hold: recovery.Quarantined, Reason: "seal-replay"}, nil
	}
	if err := ctx.Err(); err != nil {
		return wait, err
	}
	return recovery.Sealed{Hold: recovery.Running, Seal: raw, Durable: true, Resend: d.Resend}, nil
}
