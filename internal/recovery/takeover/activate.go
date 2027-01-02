package takeover

// I4, the commit point (task ad5, T12; docs/spec/Takeover/19-the-successor.md, "The authority, its manifest and the
// activation"): one transaction writes the activation of the successor and the grant of B. Behind it the old authority is
// history, and there is no way back.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// serveNotBuilt is why an attempt ends at V1: a node has nothing that serves a successor.
const serveNotBuilt = "serve-not-built"

// reasonMaybeActivated is of an attempt of an earlier launch that began I4 and has no answer in its log.
const reasonMaybeActivated = "activation-unknown"

// reasonNotServed is of an attempt of an earlier launch whose I4 is done, and whose V1 is not at both nodes.
const reasonNotServed = "successor-not-served"

// activates is I4. It reads etcd before the transaction and after every end of it: only that says what became of it, also
// if the answer was lost, late or of an earlier try. etcd takes one at most, as it compares the grant and the activation of D1.
func (a *Attempt) activates(ctx context.Context, r transition.Request) (transition.Outcome, error) {
	ev, err := a.activation(ctx, r)
	if err != nil {
		return a.notRead(ctx, err)
	}
	if ev != nil {
		return transition.Outcome{Evidence: ev}, nil
	}
	if a.past { // etcd had it when this log was read again
		return a.stop(ctx, participant.AskNeedsOperator, reasonRestored)
	}
	if out, ok, err := a.mayActivate(ctx, r); !ok || err != nil {
		return out, err
	}
	q, err := a.activateRequest(r)
	if err != nil {
		return transition.Outcome{}, err
	}
	_, tried := a.c.cfg.Etcd.Activate(ctx, q)
	if ctx.Err() != nil {
		return transition.Outcome{}, ctx.Err()
	}
	if ev, err = a.activation(ctx, r); err != nil {
		return a.notRead(ctx, err)
	}
	if ev != nil {
		return transition.Outcome{Evidence: ev}, nil
	}
	return a.notActivated(ctx, tried)
}

// mayActivate is everything once more, right before there is no way back: no emergency, the pair, etcd and the promises as at
// D5, every launch closed, both recoveries with their views, and what I3 left at both nodes.
func (a *Attempt) mayActivate(ctx context.Context, r transition.Request) (out transition.Outcome, ok bool, err error) {
	if out, err = a.recheck(ctx); err != nil || out.Hold != transition.Running || out.Superseded {
		return out, false, err
	}
	if err = a.readyToActivate(ctx, r); err != nil {
		out, err = a.surveyEnds(ctx, err)
		return out, false, err
	}
	if err = a.looked(r); err != nil {
		return out, false, err
	}
	return a.noEmergency(ctx)
}

func (a *Attempt) readyToActivate(ctx context.Context, r transition.Request) error {
	if ok, err := a.closeStands(ctx); err != nil {
		return err
	} else if !ok {
		return &passing{"discovery", errors.New("not every launch that is known now was closed at C4")}
	}
	if err := a.agrees(ctx); err != nil {
		return err
	}
	q, err := a.toInstall(r, false)
	if err != nil {
		return err
	}
	for _, l := range a.seen.pair {
		if _, err := a.recoveryAt(ctx, record.ReportView, l); err != nil {
			return err
		}
	}
	for _, l := range a.seen.pair {
		if _, err := a.installedAt(ctx, record.ReportStored, l, q); err != nil {
			return err
		}
	}
	return nil
}

// notActivated: etcd has the activation of D1 still, and tried is what the transaction said.
func (a *Attempt) notActivated(ctx context.Context, tried error) (transition.Outcome, error) {
	switch {
	case tried == nil:
		return a.stop(ctx, participant.AskNeedsOperator, reasonRestored)
	case errors.Is(tried, coord.ErrConflict), errors.Is(tried, coord.ErrNotFound):
		out, err := a.recheck(ctx) // it knows what changed, by its name
		if err != nil || out.Hold != transition.Running || out.Superseded {
			return out, err
		}
		return out, WaitFor(BlockEtcdChanged, tried)
	}
	return a.unread(ctx, tried)
}

// notRead is an activation that could not be read, or that is another one than it has to be.
func (a *Attempt) notRead(ctx context.Context, err error) (transition.Outcome, error) {
	if errors.As(err, new(*surveyEnd)) {
		return a.surveyEnds(ctx, err)
	}
	return a.unread(ctx, err)
}

func (a *Attempt) activateRequest(r transition.Request) (q coord.ActivateRequest, err error) {
	m, err := a.manifest(r)
	if err != nil {
		return q, err
	}
	hash, err := record.ManifestHash(m)
	var copies []record.UUID // a takeover may have moved one since the policy was written (Command.CopyTo)
	if from := a.choice.from; from != nil && len(from.Successor.Volumes) == 1 {
		copies = from.Successor.Volumes[0].Replicas
	}
	return coord.ActivateRequest{Attempt: a.id, Copies: copies, Authority: hex.EncodeToString(m.Successor[:]), Manifest: hex.EncodeToString(hash[:]), Sequencer: coord.Launch(m.Sequencer), Partner: coord.Launch(m.Partner),
		Activations: []coord.MemberRevision{{Volume: a.seen.volume(), Revision: a.seen.etcd.Activation.Revision}}}, err
}

// activation is the evidence of I4 from one read of etcd with a quorum, nil if etcd has the activation of another attempt.
func (a *Attempt) activation(ctx context.Context, r transition.Request) ([]transition.Evidence, error) {
	if a.seen == nil || a.reserved == nil {
		return nil, errors.New("takeover: I4 without what D1 found and D2 reserved")
	}
	o, err := a.c.cfg.Etcd.Observe(ctx, a.seen.volume())
	if err != nil && noAnswer(err) {
		return nil, &passing{BlockEtcdAnswer, err}
	}
	if err != nil || o.Activation == nil || o.Activation.Activation.Attempt != a.id {
		return nil, err
	}
	q, err := a.activateRequest(r)
	if err != nil {
		return nil, err
	}
	is := o.Activation.Activation
	want := coord.Activation{Format: 1, Cluster: a.c.cfg.Ask.Cluster, Volume: a.seen.volume(), Attempt: a.id, Authority: q.Authority, Manifest: q.Manifest,
		Sequencer: q.Sequencer, Partner: q.Partner, Lineage: []string{hex.EncodeToString(a.cmd.Authority[:])}}
	if !reflect.DeepEqual(is, want) || !a.granted(o, q.Sequencer) {
		return nil, person("activated-otherwise", fmt.Errorf("etcd has authority %s and manifest %s activated for this attempt, or a grant that does not go with them", is.Authority, is.Manifest))
	}
	raw, err := json.Marshal(is) // coord writes it as this does
	return transition.EtcdEvidence(transition.EtcdRead{Key: []byte(coord.ActivationKey(is.Cluster, is.Volume)), Revision: uint64(o.Activation.Revision), Value: sha256.Sum256(raw)}), err
}

// granted: the grant is of the same write, for the launch of B, with what D2 reserved.
func (a *Attempt) granted(o coord.Observation, to coord.Launch) bool {
	return o.Grant != nil && o.Grant.Revision == o.Activation.Revision && o.Grant.Grant.Owner == to.Node && o.Grant.Grant.Incarnation == to.Incarnation &&
		o.Grant.Grant.History == a.reserved.Attempt.Reserved[0].History
}

// began: the log has an INTENT of the step.
func (a *Attempt) began(code uint16) bool {
	return slices.ContainsFunc(a.log.Records(), func(r transition.Record) bool { return r.Type == transition.TypeIntent && r.Step == code })
}

// looksPast asks etcd once behind each time that a log with an INTENT of I4 was read again. If the activation is there, what the
// steps before rest on may go: a node that was started again since ends nothing any more.
func (a *Attempt) looksPast(ctx context.Context) error {
	if !a.asksPast {
		return nil
	}
	if a.began(codeI4) && a.seen != nil {
		o, err := a.c.cfg.Etcd.Observe(ctx, a.seen.volume())
		if err != nil {
			return WaitFor(BlockEtcdAnswer, err)
		}
		a.past = o.Activation != nil && o.Activation.Activation.Attempt == a.id
	}
	a.asksPast = false
	return nil
}
