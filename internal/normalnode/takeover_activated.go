package normalnode

// I5 and V1 at this node (task ad5, T12; docs/spec/Takeover/19-the-successor.md, "I5 and V1"): it keeps the activation that the
// controller read in etcd, and then the SuccessorServer makes its roles serve.

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// handedOver is what this launch gave to its SuccessorServer. From then on the authority of the node can be the successor, and its
// disk goes on, so what a repeated ask is held against comes from here.
type handedOver struct {
	digest  record.Hash // of the bytes of the promise
	promise record.TransitionPromise
	is      ActivatedSuccessor
	kept    record.Hash // SeenActivationHash
}

// activates answers ReportActivated and ReportServe. An end is an answer too.
func (r *nodeReport) activates(ctx context.Context, what uint8, raw []byte) ([]byte, error) {
	q, err := record.DecodeReportActive(raw)
	if err != nil {
		return nil, fmt.Errorf("what came of the activation cannot be read: %w", err)
	}
	out, err := r.active(ctx, what, q)
	if end := r.endOf(err); end != nil {
		return record.EncodeReportServing(record.ReportServing{Ends: end.name, Damaged: end.damaged, Why: plainText(end.Error(), 512)})
	}
	if err != nil {
		return nil, err
	}
	return record.EncodeReportServing(out)
}

// active keeps the activation at both asks, so nothing is served before that is synced, whoever asks for what.
func (r *nodeReport) active(ctx context.Context, what uint8, q record.ReportActive) (out record.ReportServing, err error) {
	h := r.again
	if h == nil {
		if h, err = r.keeps(ctx, q); err != nil {
			return out, err
		}
	} else if x := h.is.Activation; !sameActivation(q.Activation, x) || q.View != h.is.View || q.Through != h.is.Through {
		return out, endsHere("activation-other", fmt.Errorf("%w: this launch was asked to serve authority %x of attempt %s", ErrOtherActivation, x.Authority[:6], x.Attempt))
	}
	out.Kept = h.kept
	if what == record.ReportActivated {
		return out, nil
	}
	if r.server == nil {
		return out, endsHere("serve-not-built", ErrServeNotBuilt)
	}
	r.memory().disk = nil // the server reads the disk anew
	*r.handed = h         // before the call: it can change the authority of this node and not come back
	says, err := r.server.ServeSuccessor(ctx, h.is)
	if errors.Is(err, ErrServeNotBuilt) {
		return out, endsHere("serve-not-built", err)
	}
	for _, end := range []struct {
		is   error
		name string
	}{{ErrSuccessorLaunch, "successor-launch-over"}, {ErrNotActivated, "activation-other"}, {ErrNotSuccessor, "successor-other"}} {
		if errors.Is(err, end.is) {
			return out, endsHere(end.name, err)
		}
	}
	if err != nil {
		return out, err
	}
	if want := (Served{Authority: h.is.Hash, Launch: r.self, Last: q.Through, View: q.View}); says != want {
		return out, endsHere("serve-differs", fmt.Errorf("this node serves %+v, and it was asked for %+v", says, want))
	}
	out.Authority, out.Last, out.View = says.Authority, says.Last, says.View
	return out, nil
}

// keeps holds all of it against the disk, as at the look of I4, and keeps the activation.
func (r *nodeReport) keeps(ctx context.Context, q record.ReportActive) (*handedOver, error) {
	b, err := r.pair(ctx, q.Install.Survey)
	if err != nil {
		return nil, err
	}
	next, err := r.successorOf(b, q.Install)
	if err != nil {
		return nil, err
	}
	says, err := r.installedOn(ctx, b, record.ReportStored, q.Install)
	if err != nil {
		return nil, err
	}
	recovery, _, err := findOwn(b, r.self, func(p record.NormalRecovery) bool { return p.Authority.Volumes[0].Epoch == r.promise.Epoch })
	if err != nil {
		return nil, err
	}
	kept, err := r.successors.KeepActivation(q.Activation)
	if err != nil {
		return nil, storeEnd(err)
	}
	kept.Lineage = kept.Lineage[:1] // the disk has the lineage back to the authority file, and the controller knows only what etcd has
	hash, err := record.SeenActivationHash(kept)
	if err != nil {
		return nil, err
	}
	raw, err := record.EncodeTransitionPromise(r.promise)
	return &handedOver{digest: sha256.Sum256(raw), promise: r.promise, kept: hash, is: ActivatedSuccessor{Attempt: r.promise.Transition, Authority: next, Hash: q.Activation.Authority,
		Predecessor: r.promise.PredecessorAuthority, Activation: q.Activation, Recovery: *recovery, Manifest: *says.At, Survey: q.Install.Survey, View: q.View, Through: q.Through}}, err
}

// reportAgain is for an ask of I5 or V1 of the very attempt whose successor this launch was asked to serve. The answer to the first one can
// be lost, and this node does not run under the old authority any more.
func (n *Node) reportAgain(ctx context.Context, q participant.ReportRequest) (out record.ReportPart, ok bool) {
	if n.takeover == nil || q.Ask.What < record.ReportActivated {
		return out, false
	}
	if err := ctxlock.Lock(ctx, &n.takeover.reporting); err != nil {
		return reportFailure(err), true
	}
	defer n.takeover.reporting.Unlock()
	h, id := n.takeover.handed, n.lifetime.Identity()
	self := record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	if h == nil || q.Ask.To != self || q.Authority != h.is.Predecessor || q.Closure != h.is.Authority.Closure || q.Ask.Attempt != h.is.Attempt || q.Ask.Promise != h.digest {
		return out, false
	}
	if err := n.barred(); err != nil {
		return reportFailure(err), true
	}
	r := &nodeReport{authority: h.is.Authority, promise: h.promise, self: self, asker: q.From, remembers: &n.takeover.reports, server: n.takeover.serving(), handed: &n.takeover.handed, again: h}
	return r.answer(ctx, q.Ask), true
}
