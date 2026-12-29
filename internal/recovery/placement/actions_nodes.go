package placement

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

var waitReasons = map[uint16]string{codeP1: ReasonCatchup, codeI6: ReasonQuiesce, codeI7: ReasonOrigin, codeP2: ReasonReadiness,
	codeI8: ReasonPromise, codeI2: ReasonManifest, codeI3: ReasonInstall, codeI5: ReasonInstall, codeV1: ReasonServe}

func waiting(code uint16) transition.Outcome {
	return transition.Outcome{Hold: transition.Waiting, Reason: waitReasons[code]}
}

// participant runs one instance of P1, I6, I7, P2, I8, I2, I3, I5 or V1.
func (a *Actions) participant(ctx context.Context, r transition.Request, pred record.NormalAuthority) (transition.Outcome, error) {
	code, node := r.Step.Code, *r.Instance
	v, err := a.cfg.View(ctx)
	if err != nil {
		return transition.Outcome{}, err
	}
	switch {
	case code == codeP1:
		if ends, err := a.endsBeforeQuiesce(ctx, pred, v); err != nil || ends {
			return transition.Outcome{Superseded: ends}, err
		}
	case code == codeI6 && !pairContinuous(pred, v):
		// The INTENT is written: A may have shut its gate, so an attempt that
		// just ended here would leave nobody whose V1 opens it.
		return waiting(code), nil
	}
	if code == codeI8 || code == codeI2 || code == codeI3 {
		if hold, err := a.voided(ctx); err != nil || hold.Hold != transition.Running {
			return hold, err
		}
	}
	to, ok, err := a.launchOf(ctx, node, pred, v)
	if err != nil {
		return transition.Outcome{}, err
	}
	if !ok {
		return waiting(code), nil
	}
	req, err := a.request(ctx, code, node, pred, v)
	if err != nil {
		return transition.Outcome{}, err
	}
	ans, err := a.cfg.Nodes.Send(ctx, a.key(code, node), to, req)
	switch {
	case errors.Is(err, ErrSuperseded):
		return transition.Outcome{Superseded: true}, nil
	case errors.Is(err, ErrUnreachable), errors.Is(err, ErrNotReady):
		return waiting(code), nil
	case err != nil:
		return transition.Outcome{}, err
	}
	if err := a.accept(ctx, code, to, req, ans, pred); err != nil {
		return transition.Outcome{}, err
	}
	if code == codeI3 && node == pred.Sequencer.Node {
		a.offer(ctx, req, pred, v)
	}
	ev, err := evidenceOf(code, ans)
	return transition.Outcome{Evidence: ev}, err
}

// BeforeIntent asks once more, right before the INTENT of I6, what can only
// fail after it. From the INTENT on the attempt only rolls forward or is
// superseded. A re-install is past that point from its start (PastQuiesce), so
// it is not asked: I6 itself waits or holds.
func (a *Actions) BeforeIntent(ctx context.Context, r transition.Request) (bool, error) {
	if r.Step.Code != codeI6 || a.cfg.Plan.Profile == record.PlacementReinstall {
		return false, nil
	}
	pred, err := a.pred(ctx)
	if err != nil {
		return false, err
	}
	if lost, err := a.lost(ctx, pred); err != nil || lost {
		return lost, err
	}
	v, err := a.cfg.View(ctx)
	if err != nil {
		return false, err
	}
	return a.endsBeforeQuiesce(ctx, pred, v)
}

// endsBeforeQuiesce: before the INTENT of I6 the attempt ends by itself, with
// the volume serving, when it could not finish. A crash path or PARTNER
// attempt has priority over it, so it needs a continuous pair; the records of
// I8 and I2 need a slot of every member under the predecessor; I4 needs the
// policy of the reservation.
func (a *Actions) endsBeforeQuiesce(ctx context.Context, pred record.NormalAuthority, v View) (bool, error) {
	if !pairContinuous(pred, v) || !v.published() {
		return true, nil
	}
	return a.policyChanged(ctx, pred)
}

func pairContinuous(pred record.NormalAuthority, v View) bool {
	return slices.Contains(v.Alive, pred.Sequencer) && slices.Contains(v.Alive, pred.OwnerPartner)
}

// launchOf is the exact launch a step addresses at node: the authority's
// launch for A and B, the readiness record's creator for D once P2
// completed, otherwise the node's current verified launch.
func (a *Actions) launchOf(ctx context.Context, node record.UUID, pred record.NormalAuthority, v View) (record.Launch, bool, error) {
	switch node {
	case pred.Sequencer.Node:
		return pred.Sequencer, true, nil
	case pred.OwnerPartner.Node:
		return pred.OwnerPartner, true, nil
	}
	if a.move() && node == a.cfg.Plan.Target {
		if ans, ok, err := a.cfg.Nodes.Answer(ctx, a.key(codeP2, node), node); err != nil {
			return record.Launch{}, false, err
		} else if ok {
			return ans.Launch, true, nil
		}
	}
	l, ok := v.alive(node)
	return l, ok, nil
}

// voided holds a move whose kind-29 record was created by an incarnation of
// D that is no longer the current one: readiness is void until re-verified,
// and nothing installs or activates on it.
func (a *Actions) voided(ctx context.Context) (transition.Outcome, error) {
	if !a.move() {
		return transition.Outcome{}, nil
	}
	d := a.cfg.Plan.Target
	ans, ok, err := a.cfg.Nodes.Answer(ctx, a.key(codeP2, d), d)
	if err != nil || !ok {
		return transition.Outcome{}, err
	}
	v, err := a.cfg.View(ctx)
	if err != nil {
		return transition.Outcome{}, err
	}
	if cur, alive := v.alive(d); !alive || cur != ans.Launch {
		return transition.Outcome{Hold: transition.Waiting, Reason: ReasonVoided}, nil
	}
	return transition.Outcome{}, nil
}

// quiesced reads A's persisted I6 answer.
func (a *Actions) quiesced(ctx context.Context, pred record.NormalAuthority) (Quiesced, error) {
	ans, ok, err := a.cfg.Nodes.Answer(ctx, a.key(codeI6, pred.Sequencer.Node), pred.Sequencer.Node)
	if err != nil {
		return Quiesced{}, err
	}
	if !ok || ans.Quiesced == nil {
		return Quiesced{}, fmt.Errorf("%w: I6", transition.ErrPlan)
	}
	return *ans.Quiesced, nil
}

// quiesceEvidence is the evidence of an I7 without instance: A's I6
// acknowledgement (no unpublished outside-origin head slot).
func (a *Actions) quiesceEvidence(ctx context.Context, pred record.NormalAuthority) ([]transition.Evidence, error) {
	ans, ok, err := a.cfg.Nodes.Answer(ctx, a.key(codeI6, pred.Sequencer.Node), pred.Sequencer.Node)
	if err != nil || !ok {
		return nil, fmt.Errorf("%w: I6 (%v)", transition.ErrPlan, err)
	}
	return evidenceOf(codeI6, ans)
}

// boundary is b: A's cuts at I6, or the cuts W's I7 answer fixed once the
// head slot was published or resolved. It is sorted by volume.
func (a *Actions) boundary(ctx context.Context, pred record.NormalAuthority) (Quiesced, error) {
	q, err := a.quiesced(ctx, pred)
	if err != nil {
		return q, err
	}
	if q.Head != nil {
		ans, ok, err := a.cfg.Nodes.Answer(ctx, a.key(codeI7, *q.Head), *q.Head)
		if err != nil || !ok || len(ans.Boundary) == 0 {
			return q, fmt.Errorf("%w: I7 (%v)", transition.ErrPlan, err)
		}
		q.Boundary = ans.Boundary
	}
	q.Boundary = slices.Clone(q.Boundary)
	slices.SortFunc(q.Boundary, func(x, y record.NormalCut) int { return bytes.Compare(x.Volume[:], y.Volume[:]) })
	return q, checkBoundary(q, pred, a.cfg.Plan.Authority)
}

// checkBoundary: one cut per member, all under the predecessor and A, and the
// highest is the issued frontier. Slots are numbered over the whole closure and
// a slot without effect has a selection too, so a lower cut means a slot that
// is still open: a write that A may yet acknowledge would be missing in b.
func checkBoundary(q Quiesced, pred record.NormalAuthority, hash record.Hash) error {
	ok := q.IssuedThrough >= 1 && len(q.Boundary) == len(pred.Volumes) && highest(q.Boundary) == q.IssuedThrough
	for i, c := range q.Boundary {
		s := c.Selected.Slot
		ok = ok && s.Authority == hash && s.Sequencer == pred.Sequencer
		ok = ok && slices.ContainsFunc(pred.Volumes, func(v record.NormalVolume) bool { return v.Volume == c.Volume })
		ok = ok && (i == 0 || q.Boundary[i-1].Volume != c.Volume)
	}
	if !ok {
		return fmt.Errorf("placement: boundary is not one predecessor cut per member up to the issued frontier")
	}
	return nil
}

// promise is the attempt's TransitionPromise (I8): the reserved epoch and
// term over the predecessor. Exclusions lists the selection certificates of the
// boundary and proves no close (Takeover, part 7, P1e).
func (a *Actions) promise(ctx context.Context, pred record.NormalAuthority) (record.TransitionPromise, error) {
	rec, _, err := a.reserved(ctx)
	if err != nil {
		return record.TransitionPromise{}, err
	}
	q, err := a.boundary(ctx, pred)
	if err != nil {
		return record.TransitionPromise{}, err
	}
	h := rec.Attempt.Reserved[0].History
	p := record.TransitionPromise{Transition: a.attempt(), PredecessorAuthority: a.cfg.Plan.Authority, RegistryRevision: pred.RegistryRevision, Epoch: h.Epoch, Term: h.CoordinatorTerm}
	for _, c := range q.Boundary {
		p.Exclusions = append(p.Exclusions, c.Selected.Certificate)
	}
	p.Exclusions, err = sortedRefs(p.Exclusions)
	return p, err
}

func sortedRefs(refs []record.NormalRef) ([]record.NormalRef, error) {
	type item struct {
		ref record.NormalRef
		enc []byte
	}
	items := make([]item, 0, len(refs))
	for _, r := range refs {
		b, err := record.EncodeNormalRef(r)
		if err != nil {
			return nil, err
		}
		items = append(items, item{r, b})
	}
	slices.SortFunc(items, func(x, y item) int { return bytes.Compare(x.enc, y.enc) })
	out := make([]record.NormalRef, 0, len(items))
	for i, it := range items {
		if i == 0 || !bytes.Equal(items[i-1].enc, it.enc) {
			out = append(out, it.ref)
		}
	}
	return out, nil
}

// request builds the identical request of one participant instance.
func (a *Actions) request(ctx context.Context, code uint16, node record.UUID, pred record.NormalAuthority, v View) (Request, error) {
	p := a.cfg.Plan
	switch code {
	case codeP1:
		return Request{Catchup: &Catchup{Volume: p.Volume, Predecessor: p.Authority}}, nil
	case codeI6:
		rec, _, err := a.reserved(ctx)
		if err != nil {
			return Request{}, err
		}
		return Request{Quiesce: &Quiesce{Attempt: p.Attempt, Epoch: rec.Attempt.Reserved[0].History.Epoch, Predecessor: p.Authority}}, nil
	case codeI7:
		q, err := a.quiesced(ctx, pred)
		return Request{Close: &OriginClose{Attempt: p.Attempt, Origin: node, IssuedThrough: q.IssuedThrough}}, err
	case codeP2:
		q, err := a.boundary(ctx, pred)
		if err != nil {
			return Request{}, err
		}
		i := slices.IndexFunc(q.Boundary, func(c record.NormalCut) bool { return c.Volume == p.Volume })
		return Request{Readiness: &ReadinessRequest{Attempt: p.Attempt, Volume: p.Volume, Predecessor: p.Authority, Through: q.Boundary[i], Reserve: a.cfg.Reserve}}, nil
	case codeI8:
		pr, err := a.promise(ctx, pred)
		return Request{Promise: &PromiseRequest{Predecessor: pred, Promise: pr}}, err
	case codeI2:
		m, err := a.manifest(ctx, pred)
		return Request{Manifest: &m}, err
	case codeI3:
		in, err := a.installation(ctx, pred, v)
		return Request{Install: &in}, err
	case codeI5:
		_, h, err := a.successor(ctx, pred)
		return Request{Reverify: &h}, err
	case codeV1:
		ans, ok, err := a.cfg.Nodes.Answer(ctx, a.key(codeI2, node), node)
		if err != nil || !ok || ans.Ref == nil {
			return Request{}, fmt.Errorf("%w: I2 at %s (%v)", transition.ErrPlan, node, err)
		}
		return Request{Serve: ans.Ref}, nil
	}
	return Request{}, fmt.Errorf("placement: no participant request for step %d", code)
}

// answers reads the persisted answers of a completed step at nodes.
func (a *Actions) answers(ctx context.Context, code uint16, nodes []record.UUID) ([]Answer, error) {
	out := make([]Answer, 0, len(nodes))
	for _, n := range nodes {
		ans, ok, err := a.cfg.Nodes.Answer(ctx, a.key(code, n), n)
		if err != nil || !ok || ans.Ref == nil {
			return nil, fmt.Errorf("%w: step %d at %s (%v)", transition.ErrPlan, code, n, err)
		}
		out = append(out, ans)
	}
	return out, nil
}

// manifest assembles the kind-28 manifest from the D2 reservation, the I1
// successor, A's boundary and the I8 and P2 answers. Every retry builds the
// identical manifest.
func (a *Actions) manifest(ctx context.Context, pred record.NormalAuthority) (record.PlacementTransition, error) {
	p := a.cfg.Plan
	rec, _, err := a.reserved(ctx)
	if err != nil {
		return record.PlacementTransition{}, err
	}
	_, succ, err := a.successor(ctx, pred)
	if err != nil {
		return record.PlacementTransition{}, err
	}
	q, err := a.boundary(ctx, pred)
	if err != nil {
		return record.PlacementTransition{}, err
	}
	m := record.PlacementTransition{Transition: p.Attempt, Profile: p.Profile, Predecessor: p.Authority, Successor: succ, Reservation: reservationDigest(rec),
		ReservationRevision: uint64(rec.Revision), Sequencer: pred.Sequencer, Partner: pred.OwnerPartner, Supersedes: sortedSet(slices.Clone(p.Supersedes)),
		Boundary: q.Boundary, IssuedThrough: q.IssuedThrough, Frontend: transition.FrontendFor(p.Attempt)}
	promises, err := a.answers(ctx, codeI8, a.required(pred))
	if err != nil {
		return m, err
	}
	for _, ans := range promises {
		m.Promises = append(m.Promises, *ans.Ref)
		if ans.Launch.Node == p.Target && p.Profile != record.PlacementReinstall {
			l := ans.Launch
			m.Target = &l
		}
	}
	if m.Promises, err = sortedRefs(m.Promises); err != nil {
		return m, err
	}
	if a.move() {
		ready, err := a.answers(ctx, codeP2, []record.UUID{p.Target})
		if err != nil {
			return m, err
		}
		m.Move, m.Readiness = &record.PlacementMoveSpec{Volume: p.Volume, Leaving: p.Leaving}, ready[0].Ref
	}
	return m, nil
}

// installation is what I3 installs: the successor over the predecessor, the
// attempt's promise, both kind-28 copies with the creator bytes of every
// promise and readiness ref, and the exact launches of S'. A node of S' that
// is not running is not named: it installs through its own restart and
// discovery path.
func (a *Actions) installation(ctx context.Context, pred record.NormalAuthority, v View) (Install, error) {
	succ, _, err := a.successor(ctx, pred)
	if err != nil {
		return Install{}, err
	}
	pr, err := a.promise(ctx, pred)
	if err != nil {
		return Install{}, err
	}
	m, err := a.manifest(ctx, pred)
	if err != nil {
		return Install{}, err
	}
	copies, err := a.answers(ctx, codeI2, []record.UUID{pred.Sequencer.Node, pred.OwnerPartner.Node})
	if err != nil {
		return Install{}, err
	}
	in := Install{Manifest: m, Graph: record.PlacementGraph{A: copies[0].Frame, B: copies[1].Frame, Successor: succ, Predecessor: pred, Frames: map[record.NormalRef][]byte{}},
		Installation: transition.Installation{Attempt: a.attempt(), Authority: succ, Predecessors: []record.NormalAuthority{pred}, Promise: pr,
			Manifests: []record.NormalRef{*copies[0].Ref, *copies[1].Ref}, Expected: []record.Launch{pred.Sequencer, pred.OwnerPartner}}}
	framed, err := a.answers(ctx, codeI8, a.required(pred))
	if err != nil {
		return in, err
	}
	if a.move() {
		ready, err := a.answers(ctx, codeP2, []record.UUID{a.cfg.Plan.Target})
		if err != nil {
			return in, err
		}
		framed = append(framed, ready...)
	}
	for _, ans := range framed {
		in.Graph.Frames[*ans.Ref] = ans.Frame
	}
	for _, n := range succ.Admitted {
		if n == pred.Sequencer.Node || n == pred.OwnerPartner.Node {
			continue
		}
		if l, ok, err := a.launchOf(ctx, n, pred, v); err != nil {
			return in, err
		} else if ok {
			in.Installation.Expected = append(in.Installation.Expected, l)
		}
	}
	return in, nil
}

// offer sends the installation to every other running node of S' "as
// written". Their answers are not required: an unreachable or refusing node
// installs later through its own restart and discovery path.
func (a *Actions) offer(ctx context.Context, req Request, pred record.NormalAuthority, v View) {
	need := a.required(pred)
	for _, n := range req.Install.Installation.Authority.Admitted {
		if slices.Contains(need, n) {
			continue
		}
		if l, ok := v.alive(n); ok {
			_, _ = a.cfg.Nodes.Send(ctx, a.key(codeI3, n), l, req)
		}
	}
}
