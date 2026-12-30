package takeover

// I5 and V1 (task ad5, T12; docs/spec/Takeover/19-the-successor.md, "I5 and V1"). etcd has the successor. Before anybody serves it,
// every old launch's close is verified again, the broker is asked once more about each stop that this attempt rests on, and both nodes keep
// the activation. Then C serves as the next partner, and B behind it as the next sequencer. There is no way back from here: whatever is
// missing is waited for, or a person sees to it and gives the command again, and the same attempt goes on.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

const (
	codeI5 uint16 = 101
	codeV1 uint16 = 113
)

const (
	// otherLaunchOf is what an ask says of a node whose launch of the pair is over.
	otherLaunchOf = "other-launch:"
	// launchOver is that behind I4: the activation and the grant name that launch, and no other one can take its place in them.
	launchOver = "successor-launch-over:"
	// serveInvalid is a node that says something else of what it keeps or serves than what it was asked for.
	serveInvalid = "serve-invalid:"
)

// InOrder implements transition.Orderer.
func (installer) InOrder(st transition.Step) bool { return st.Code == codeV1 }

var _ transition.Orderer = installer{}

// Participants: at V1 the next partner comes first, so that the sequencer finds it.
func (i installer) Participants(ctx context.Context, r transition.Request) ([]record.UUID, error) {
	both, err := i.discoverer.Participants(ctx, r)
	if err == nil && r.Step.Code == codeV1 {
		slices.Reverse(both)
	}
	return both, err
}

// behindTheCommit is I5 or V1 at one node.
func (a *Attempt) behindTheCommit(ctx context.Context, r transition.Request) (transition.Outcome, error) {
	if out, ok, err := a.noEmergency(ctx); !ok || err != nil {
		return out, err
	}
	q, err := a.toServe(ctx, r)
	if err != nil {
		return a.serveEnds(ctx, err)
	}
	it, _ := a.pairAt(*r.Instance)
	var ev []transition.Evidence
	if r.Step.Code == codeI5 {
		ev, err = a.keepsAt(ctx, it, q)
	} else {
		ev, err = a.servedAt(ctx, it, q)
		if err == nil && it == a.seen.pair[0] {
			err = a.partnerServesStill(ctx, q)
		}
	}
	if err != nil {
		return a.serveEnds(ctx, err)
	}
	return transition.Outcome{Evidence: ev}, nil
}

// serveEnds is surveyEnds with the two ends that are of this place alone.
func (a *Attempt) serveEnds(ctx context.Context, err error) (transition.Outcome, error) {
	end := new(surveyEnd)
	if !errors.As(err, &end) {
		return a.surveyEnds(ctx, err)
	}
	if node, ok := strings.CutPrefix(end.reason, otherLaunchOf); ok {
		return a.surveyEnds(ctx, person(launchOver+node, fmt.Errorf("the activation names a launch of node %s that is over: %w", node, err)))
	}
	if strings.HasPrefix(end.reason, serveNotBuilt+":") {
		a.over = &Stand{Attempt: a.id, Step: "V1", Hold: transition.Waiting, Reason: serveNotBuilt, Over: true, Detail: reasonText(err.Error())}
		return transition.Outcome{Hold: transition.Waiting, Reason: serveNotBuilt}, nil // the log of the attempt has it, for a later process
	}
	return a.surveyEnds(ctx, err)
}

// toServe is what both nodes get, if etcd still has exactly the activation that I4 read.
func (a *Attempt) toServe(ctx context.Context, r transition.Request) (q record.ReportActive, err error) {
	ev, err := a.activation(ctx, r)
	if err != nil {
		return q, err
	}
	if !slices.EqualFunc(ev, a.last(codeI4, nil), sameEvidence) {
		return q, person(reasonRestored, errors.New("etcd has another activation than the one that I4 read"))
	}
	if a.active == nil {
		return q, errors.New("takeover: I5 without what I4 looked at")
	}
	q = *a.active
	m := q.Install.Manifest
	hash, err := record.ManifestHash(m)
	at := ev[0].Locator
	q.Activation = record.SeenActivation{Attempt: a.id, Authority: m.Successor, Manifest: hash, Revision: binary.BigEndian.Uint64(at[len(at)-8:]), Sequencer: m.Sequencer, Partner: m.Partner,
		Lineage: []record.Hash{a.cmd.Authority}}
	return q, err
}

// looked keeps what the look of I4 found, for both nodes. It outlives a log that is read again: once a node serves, nobody makes the
// choice again, and the last look before the transaction was at exactly this.
func (a *Attempt) looked(r transition.Request) error {
	q, err := a.toInstall(r, false)
	if err == nil {
		x := a.choice.from.Agreed
		a.active = &record.ReportActive{Install: q, View: nextview.DigestOf(x.History, x.Ledger), Through: x.Through}
	}
	return err
}

// keepsAt is I5 at one node. The evidence are the broker's new answers and the receipt for the activation.
func (a *Attempt) keepsAt(ctx context.Context, at record.Launch, q record.ReportActive) ([]transition.Evidence, error) {
	n, err := a.closedStill(ctx)
	if err != nil {
		return nil, errors.Join(a.pairOver(ctx), err) // a node that was started again has a launch that nobody closed, and never will
	}
	ev, err := a.c.cfg.Close.Exclusion.Step.Again(ctx, n.Case)
	if err != nil {
		return nil, err
	}
	says, err := a.activeAt(ctx, record.ReportActivated, at, q)
	if err != nil {
		return nil, err
	}
	return append(ev, transition.Evidence{Class: transition.ClassAcknowledge, Digest: says.Kept, Locator: slices.Concat(at.Node[:], at.Incarnation[:])}), nil
}

// closedStill is C4 once more, from what is recorded, and the case that the broker is asked about.
func (a *Attempt) closedStill(ctx context.Context) (n need, err error) {
	if ok, err := a.closeStands(ctx); err != nil {
		return n, err
	} else if !ok {
		return n, &passing{"discovery", errors.New("not every launch that is known now was closed at C4")}
	}
	return a.needs(ctx)
}

// pairOver names the node of the pair that runs as another launch, nil if none says so.
func (a *Attempt) pairOver(ctx context.Context) error {
	for _, l := range a.seen.pair {
		if f, err := a.c.cfg.Facts(ctx, l.Node); err == nil && f.By != l {
			return person(otherLaunchOf+l.Node.String(), fmt.Errorf("it runs as launch %s, and %s is in the activation", f.By.Incarnation, l.Incarnation))
		}
	}
	return nil
}

// servedAt is V1 at one node.
func (a *Attempt) servedAt(ctx context.Context, at record.Launch, q record.ReportActive) ([]transition.Evidence, error) {
	says, err := a.activeAt(ctx, record.ReportServe, at, q)
	if err != nil {
		return nil, err
	}
	if says.Authority != q.Activation.Authority || says.View != q.View || says.Last != q.Through {
		return nil, person(serveInvalid+at.Node.String(), fmt.Errorf("it serves authority %x with a view %x up to slot %d", says.Authority[:6], says.View[:6], says.Last))
	}
	manifest := a.last(codeI2, &at.Node)
	if len(manifest) != 1 {
		return nil, fmt.Errorf("takeover: V1 with %d manifests of node %s", len(manifest), at.Node)
	}
	ref, err := record.DecodeNormalRef(manifest[0].Locator)
	return []transition.Evidence{{Class: transition.ClassAcknowledge, Digest: transition.ServeDigest(ref, at), Locator: slices.Concat(at.Node[:], at.Incarnation[:])}}, err
}

// partnerServesStill is behind the answer of B, which can take long: C is asked once more. If it was started again meanwhile, nobody can
// write, and the attempt must not end as finished. The same ask again changes nothing there.
func (a *Attempt) partnerServesStill(ctx context.Context, q record.ReportActive) error {
	_, err := a.servedAt(ctx, a.seen.pair[1], q)
	return err
}

// activeAt makes one ask at one node. What the node keeps has to be the activation as etcd has it: there is no takeover of a
// successor yet, so no lineage is longer (T14).
func (a *Attempt) activeAt(ctx context.Context, what uint8, at record.Launch, q record.ReportActive) (says record.ReportServing, err error) {
	way, _, err := a.courier()
	if err != nil {
		return says, err
	}
	if says, err = way.Active(ctx, what, at, q); err != nil {
		return says, err
	}
	want, err := record.SeenActivationHash(q.Activation)
	if err == nil && says.Kept != want {
		err = person(serveInvalid+at.Node.String(), errors.New("it keeps another activation than the one in etcd"))
	}
	return says, err
}

// standsBehind is Verify of I5 and V1: etcd still has the activation, and the broker's answers are in the log. The receipts are of
// what a node has synced, or of what it does since, and a node that was started again takes neither back.
func (a *Attempt) standsBehind(ctx context.Context, r transition.Request, ev []transition.Evidence) (bool, error) {
	if _, err := a.toServe(ctx, r); err != nil {
		return verifyFails(err)
	}
	it, _ := a.pairAt(*r.Instance)
	var fences []transition.Evidence
	receipts := 0
	for _, e := range ev {
		if e.Class == transition.ClassFence {
			fences = append(fences, e)
		} else if e.Class == transition.ClassAcknowledge && slices.Equal(e.Locator, slices.Concat(it.Node[:], it.Incarnation[:])) {
			receipts++
		}
	}
	if receipts != 1 || r.Step.Code == codeV1 || len(fences) == 0 {
		return receipts == 1 && r.Step.Code == codeV1, nil
	}
	return a.c.cfg.Close.Exclusion.Step.Verify(ctx, a.id, record.UUID{}, fences)
}

// Active is ReportActivated or ReportServe at one node.
func (c Courier) Active(ctx context.Context, what uint8, at record.Launch, q record.ReportActive) (says record.ReportServing, err error) {
	if q.Install.Look, err = c.NewID(); err != nil {
		return says, err
	}
	raw, err := record.EncodeReportActive(q)
	if err != nil {
		return says, err
	}
	left, err := c.push(ctx, at, record.ReportAsk{What: what}, raw)
	if err = asks(at.Node, at, err); WaitReason(err) != "" && WaitReason(err) != noAnswerOf+at.Node.String() {
		return says, &passing{"serve:" + at.Node.String(), err}
	}
	if err != nil {
		return says, err
	}
	if says, err = record.DecodeReportServing(left); err != nil {
		return says, person(serveInvalid+at.Node.String(), err)
	}
	if says.Ends != "" {
		return says, ends(says.Ends, says.Why, says.Damaged)
	}
	return says, nil
}

// goesOn is the attempt of this launch, if etcd has its successor active and it is not finished: nothing is given up by the command, so
// the same attempt goes on with I5 and V1. Nil for any other case. An attempt that ended as nothing serves here stays so.
func (c *Controller) goesOn(ctx context.Context, cmd Command) (*Attempt, error) {
	a := c.current
	if a == nil || a.cmd.Volume != cmd.Volume || a.cmd.Authority != cmd.Authority || a.over != nil && (a.over.Finished || a.over.Superseded || a.over.Reason == serveNotBuilt) {
		return nil, nil
	}
	if began, _, err := c.cfg.Attempts.Reached(ctx, a.id, codeI4); err != nil || !began {
		return nil, nil // the look names a log that is damaged
	}
	o, err := c.cfg.Etcd.Observe(ctx, cmd.Volume)
	if err != nil || o.Activation == nil || o.Activation.Activation.Attempt != a.id {
		return nil, nil // so too
	}
	if owner, ok, err := c.cfg.Attempts.Owner(ctx, cmd.Volume); err != nil || !ok || owner != a.id {
		return nil, err
	}
	a.over, a.steps, a.log = nil, nil, nil
	return a, nil
}

// behindASuccessor adds what can still be done if etcd has a successor active, and nobody at this node goes on with it.
func (c *Controller) behindASuccessor(ctx context.Context, l *lines, s seen) {
	if s.etcd.Activation == nil || !slices.ContainsFunc(*l, func(x Line) bool { return x.Name == BlockSucceeded }) {
		return
	}
	x := s.etcd.Activation.Activation
	over := false
	for _, named := range []record.Launch{record.Launch(x.Sequencer), record.Launch(x.Partner)} {
		for _, runs := range s.launches {
			if runs.Node == named.Node && runs != named {
				over = true
				l.add(BlockSuccessorOver, "a takeover of the successor, with the node of the old A back: name that authority and node "+x.Sequencer.Node.String()+" as the lost one. The files are on both nodes; remove nothing. "+RestartCost,
					"the activation of attempt %s names launch %s of node %s, and that node runs as %s: it can never serve the successor %s", x.Attempt, named.Incarnation, named.Node, runs.Incarnation, x.Authority)
			}
		}
	}
	rec, err := c.cfg.Etcd.GetAttempt(ctx, x.Attempt)
	if err == nil && !over && record.Launch(rec.Attempt.Controller) != c.self() {
		l.add(BlockSuccessorElsewhere, "give the same command at that node: its controller has what the fence broker signed, and goes on with I5 and V1. "+RestartCost,
			"attempt %s is of the controller at node %s, launch %s", x.Attempt, rec.Attempt.Controller.Node, rec.Attempt.Controller.Incarnation)
	}
}
