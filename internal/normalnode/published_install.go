package normalnode

import (
	"bytes"
	"context"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// installPublished handles only the sequencer side of the first published
// report. The caller supplies independent exclusion, C's exact readback on
// the same exchange and all durable assertions.
// Never change the transport pin or release the ordinary session latch.
func (t *RestartSeal) installPublished(ctx context.Context, x serialExclusion, readback []byte) error {
	return t.applyPublished(ctx, x, readback, nil, false)
}

// Only a ticket from this session can finish the transport handoff after
// C acknowledges an exact durable readback of the proposed report.
func (t *RestartSeal) applyPublished(ctx context.Context, x serialExclusion, readback []byte, added [][]byte, activate bool) error {
	h, err := record.NormalAuthorityHash(x.authority)
	if err != nil || h != t.prior.hash || !x.continuous || x.emptyOnly || t.prior.old != x.old.Incarnation ||
		t.prior.next != x.successor.Incarnation || t.report.Stream.Origin != x.old.Node || t.report.Creator != x.successor {
		return ErrNotReady
	}
	sub, ok := publishedSubmission(t.attestation, readback, x.unfinished)
	if !ok || sub.Reports[0].Ref != t.report || sub.Old != x.old || sub.Successor != x.successor ||
		sub.Attempt != x.attempt || sub.Exclusion != x.exclusion {
		return ErrNotReady
	}
	r := t.sessions.Node.repl
	ctx, release, err := r.lease.takeOver(ctx)
	if err != nil {
		return err
	}
	defer release()
	cl, err := t.closure()
	if err != nil {
		return err
	}
	j, shared := cl.source.source.(*SharedJournal)
	if !shared || cl.issued == nil || cl.runs != nil || cl.serial.gate == nil ||
		cl.serial.mu != &j.lock || cl.serial.Stream() != j.Stream() {
		return ErrNotReady
	}
	err = cl.serial.Sequence(ctx, func(ctx context.Context) error {
		p, err := t.publishedTip(ctx, cl, j, x, sub)
		if err != nil {
			return err
		}
		if current, ok := r.auth.Expected(x.old.Node); !ok || current != x.old || ctx.Err() != nil ||
			r.exclusion(x.old.Node) != t.prior || cl.source.fenced.Load() {
			return ErrNotReady
		}
		if err := cl.machine.SeedCoverage([]record.SourceCoverage{recovery.Coverage(x.successor, t.report)}); err != nil {
			return err
		}
		if err := recovery.Install(r.auth, []record.LifetimeSeal{p}, t.attestation, true); err != nil || !x.unfinished {
			return err
		}
		if t.last = t.report; len(added) != 0 {
			if t.last, err = record.NormalReference(added[len(added)-1]); err != nil {
				return err
			}
		}
		t.adopted = cl
		if t.certificate, err = cl.finishLeft(ctx, p, sub.Reports[0], added); err != nil || t.certificate != nil {
			return err
		}
		return cl.completed(t)
	})
	if err != nil || !activate || t.certificate != nil { // with a certificate Finish admits it
		return err
	}
	return t.admitSuccessor(ctx, x.successor)
}

// Under the sequencer right and stream lock, rebuild the decision with
// today's frontiers and the old report. Only the exact acknowledged,
// synced tip can match. No replay of an uncertain append.
func (t *RestartSeal) publishedTip(ctx context.Context, cl *closure, j *SharedJournal, x serialExclusion, sub recovery.Submission) (record.LifetimeSeal, error) {
	var zero record.LifetimeSeal
	h, err := cl.firstHistory(ctx, j, x)
	if err != nil {
		return zero, err
	}
	if !cl.copiedEvidence(ctx, &h, &sub.Reports[0], x) {
		return zero, ErrNotReady
	}
	out, err := cl.replayTip(ctx, h, sub)
	if err != nil {
		return zero, err
	}
	if !out.Durable || out.Hold != recovery.Running || !x.unfinished && len(out.Resend) != 0 || !bytes.Equal(out.Seal, t.raw) {
		return zero, ErrNotReady
	}
	f, err := record.DecodeNormal(out.Seal)
	p, ok := f.Payload.(record.LifetimeSeal)
	earlier := int(p.IssuedThrough-h.Base.Slots()) - len(p.Grants) - len(h.Partner)/3 // serialSeal has counted them
	if err != nil || !ok || p.State != 2 && len(h.Returns) == 0 || len(p.Reports) != 1 || p.Reports[0] != t.report || len(p.Grants) == 0 && len(h.Returns) == 0 ||
		!x.unfinished && (len(p.Unresolved) != 0 || len(p.Retained) != 3*len(p.Grants)) || earlier < 0 || earlier != 0 && len(h.Returns) == 0 {
		return zero, ErrNotReady
	}
	return p, nil
}
