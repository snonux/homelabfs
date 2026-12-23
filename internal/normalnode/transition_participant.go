package normalnode

// The transition controller's participant at this node (W1, task 255: the
// y45 split's Y4). The RC12 Installer (transition.Install) sends I3 (the
// successor installation) and V1 (serve) to every node it installs; this
// participant answers them for one node lifetime and so lets the controller
// drive readiness:
//
//   - I3 runs transition.InstallLocal with Replication as its authorizer, so
//     the successor is installed through Replication.Install (sessions
//     dropped, role state reset, closure statuses forgotten: R17 closes every
//     gate on an authority change), not past it into the bare
//     authz.Authorizer. It then reports INSTALLING under the successor's
//     hash: the closure is RECOVERY-ready, never SERVING-ready.
//   - V1 reports SERVING for the install this attempt's I3 made (its hash
//     and Replication's install generation), only for a manifest that
//     installation lists and this launch created. Any later install, of the
//     same authority too, refuses it (ReportReadinessAt), so only the
//     latest install's V1 can open the gate (review round 1: no ABA).
//
// Off by default: only a node with readiness gating builds one, and only
// when asked (Node.TransitionParticipant); no daemon path asks (W1 "Not
// done": no daemon runs a controller). Defaults under Paul's standing rule
// (fail closed, smallest scope): I2 and I5 are not answered here (their
// participants, manifest frames and frontend exclusion, are not wired);
// answers live for the lifetime only (a restarted node is a new incarnation,
// which the controller never addresses with the old launch's keys); a
// replaced A without a sequencer and verifier is refused before anything is
// installed; nodes outside A and B get no V1, so they stay INSTALLING.

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// ErrTransitionRequest refuses a participant request this node does not
// answer: an unwired step (I2, I5), a V1 without this attempt's I3, or a
// different request under an answered key.
var ErrTransitionRequest = errors.New("normalnode: transition request refused")

// TransitionParticipantConfig supplies the replaced-A roles of I3. Both are
// needed only at a successor A whose launch no predecessor names as
// sequencer; nil refuses that installation before it installs anything.
type TransitionParticipantConfig struct {
	Sequencer transition.ReplacedSeeder
	Verifier  transition.Truster
}

// TransitionParticipant answers I3 and V1 for one local launch. It
// implements transition.InstallNodes for that launch: a request addressed to
// another launch is answered with this launch and no effect, which the
// Installer reads as WAITING.
type TransitionParticipant struct {
	repl  *Replication
	local record.Launch
	cfg   TransitionParticipantConfig

	// busy holds one token while a request runs and guards the maps. I3 holds
	// it while it waits for a retention pass, so everyone waits for it under
	// their own context (lock).
	busy     chan struct{}
	answers  map[transition.Key]keptAnswer
	installs map[record.UUID]installedAttempt // by attempt, from its I3
}

// lock takes busy, unless ctx has ended by then.
func (p *TransitionParticipant) lock(ctx context.Context) (unlock func(), err error) {
	select {
	case p.busy <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	unlock = func() { <-p.busy }
	if err := ctx.Err(); err != nil { // both were ready
		unlock()
		return nil, err
	}
	return unlock, nil
}

var _ transition.InstallNodes = (*TransitionParticipant)(nil)

// keptAnswer is an answer and the digest of the request it answered.
type keptAnswer struct {
	request record.Hash
	answer  transition.Answer
}

// installedAttempt is what an attempt's I3 installed here.
type installedAttempt struct {
	closure    record.UUID
	hash       record.Hash
	generation uint64 // Replication's install generation of this I3
	manifests  []record.NormalRef
}

// NewTransitionParticipant binds a participant to r, which must have a
// readiness gate attached.
func NewTransitionParticipant(r *Replication, cfg TransitionParticipantConfig) (*TransitionParticipant, error) {
	if r == nil {
		return nil, fmt.Errorf("normalnode: no replication")
	}
	r.mu.Lock()
	gated, closed := r.gate != nil, r.closed
	r.mu.Unlock()
	switch {
	case !gated:
		return nil, errReadinessOff
	case closed:
		return nil, fmt.Errorf("normalnode: replication closed")
	}
	return &TransitionParticipant{repl: r, local: r.local, cfg: cfg, busy: make(chan struct{}, 1),
		answers: map[transition.Key]keptAnswer{}, installs: map[record.UUID]installedAttempt{}}, nil
}

// TransitionParticipant builds this lifetime's participant, once. It needs
// readiness gating.
func (n *Node) TransitionParticipant(cfg TransitionParticipantConfig) (*TransitionParticipant, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	switch {
	case n.readiness == nil:
		return nil, errReadinessOff
	case n.closed || n.participant != nil:
		return nil, fmt.Errorf("normalnode: closed node or participant already built")
	}
	p, err := NewTransitionParticipant(n.repl, cfg)
	if err == nil {
		n.participant = p
	}
	return p, err
}

// Send answers one I3 or V1 request, idempotently by key: a resend of the
// same request returns the kept answer without a second effect. A request
// whose ctx ends while it waits, for another request or for a retention pass,
// has no effect.
func (p *TransitionParticipant) Send(ctx context.Context, k transition.Key, to record.Launch, r transition.InstallRequest) (transition.Answer, error) {
	if err := ctx.Err(); err != nil {
		return transition.Answer{}, err
	}
	if to != p.local {
		return transition.Answer{Launch: p.local}, nil
	}
	digest, err := requestDigest(r)
	if err != nil {
		return transition.Answer{}, err
	}
	unlock, err := p.lock(ctx)
	if err != nil {
		return transition.Answer{}, err
	}
	defer unlock()
	if kept, ok := p.answers[k]; ok {
		if kept.request != digest {
			return transition.Answer{}, fmt.Errorf("%w: another request under an answered key", ErrTransitionRequest)
		}
		return kept.answer, nil
	}
	var a transition.Answer
	switch {
	case r.Installation != nil && r.Manifest == nil && r.Frontend == nil && r.Serve == nil:
		a, err = p.installLocked(ctx, k, *r.Installation)
	case r.Serve != nil && r.Manifest == nil && r.Frontend == nil && r.Installation == nil:
		a, err = p.serveLocked(k, *r.Serve)
	default:
		err = fmt.Errorf("%w: only I3 and V1 are answered here", ErrTransitionRequest)
	}
	if err != nil {
		return transition.Answer{}, err
	}
	p.answers[k] = keptAnswer{request: digest, answer: a}
	return a, nil
}

// Answer returns the kept answer of k without effect.
func (p *TransitionParticipant) Answer(ctx context.Context, k transition.Key, to record.Launch) (transition.Answer, bool, error) {
	if err := ctx.Err(); err != nil {
		return transition.Answer{}, false, err
	}
	if to != p.local {
		return transition.Answer{}, false, nil
	}
	unlock, err := p.lock(ctx)
	if err != nil {
		return transition.Answer{}, false, err
	}
	defer unlock()
	kept, ok := p.answers[k]
	return kept.answer, ok, nil
}

// installLocked is I3: the successor through Replication.Install, then
// INSTALLING under its hash, all in one change of the authority lease: a
// retention pass ends before the install, and none starts before the roles are
// seeded and the report is made. A failure after the install (seeding, report)
// keeps no answer but leaves the successor installed; a retry repeats I3.
func (p *TransitionParticipant) installLocked(ctx context.Context, k transition.Key, inst transition.Installation) (transition.Answer, error) {
	a := inst.Authority
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return transition.Answer{}, err
	}
	if inst.Attempt != k.Attempt {
		return transition.Answer{}, fmt.Errorf("%w: installation of another attempt", ErrTransitionRequest)
	}
	if p.local == a.Sequencer && replacedSequencer(a, inst.Predecessors) && (p.cfg.Sequencer == nil || p.cfg.Verifier == nil) {
		return transition.Answer{}, fmt.Errorf("%w: replaced A without sequencer or verifier", transition.ErrInstallLocal)
	}
	done, err := p.repl.lease.change(ctx)
	if err != nil {
		return transition.Answer{}, err
	}
	defer done()
	authz := &replicationAuthz{ctx: ctx, r: p.repl}
	roles := transition.Roles{Local: p.local, Authz: authz, Sequencer: p.cfg.Sequencer, Verifier: p.cfg.Verifier}
	digest, err := transition.InstallLocal(roles, inst)
	if err != nil {
		return transition.Answer{}, err
	}
	installing := recovery.Status{Closure: a.Closure, Phase: recovery.Installing, RecoveryReady: true}
	if err := p.repl.ReportReadinessAt(authz.generation, hash, installing); err != nil {
		return transition.Answer{}, err
	}
	p.installs[k.Attempt] = installedAttempt{closure: a.Closure, hash: hash, generation: authz.generation, manifests: slices.Clone(inst.Manifests)}
	return transition.Answer{Launch: p.local, Digest: digest}, nil
}

// serveLocked is V1: SERVING under the install this attempt's I3 made,
// refused once any later install ran, of the same authority too (ABA).
func (p *TransitionParticipant) serveLocked(k transition.Key, ref record.NormalRef) (transition.Answer, error) {
	in, ok := p.installs[k.Attempt]
	switch {
	case !ok:
		return transition.Answer{}, fmt.Errorf("%w: V1 without this attempt's I3 here", ErrTransitionRequest)
	case ref.Creator != p.local || !slices.Contains(in.manifests, ref):
		return transition.Answer{}, fmt.Errorf("%w: V1 of a manifest this installation does not list for this launch", ErrTransitionRequest)
	}
	if err := p.repl.ReportReadinessAt(in.generation, in.hash, recovery.Status{Closure: in.closure, Phase: recovery.Serving, RecoveryReady: true}); err != nil {
		return transition.Answer{}, err
	}
	return transition.Answer{Launch: p.local, Ref: &ref, Digest: transition.ServeDigest(ref, p.local)}, nil
}

// requestDigest binds one request: I3 by its installation digest, V1 by its
// manifest ref. Send computes it before any effect, so an installation that
// does not digest (a promise that does not encode) is refused before
// InstallLocal, which digests only after installing, can install it.
func requestDigest(r transition.InstallRequest) (record.Hash, error) {
	switch {
	case r.Installation != nil:
		return transition.InstallationDigest(*r.Installation)
	case r.Serve != nil:
		return transition.ServeDigest(*r.Serve, record.Launch{}), nil
	}
	return record.Hash{}, fmt.Errorf("%w: only I3 and V1 are answered here", ErrTransitionRequest)
}

// replacedSequencer reports whether no predecessor names a's sequencer
// launch (InstallLocal's replaced-A rule).
func replacedSequencer(a record.NormalAuthority, preds []record.NormalAuthority) bool {
	for _, pa := range preds {
		if pa.Sequencer == a.Sequencer {
			return false
		}
	}
	return true
}

// replicationAuthz is transition.LocalAuthorizer over Replication: Install
// is Replication's, not the bare Authorizer's, inside the change of the
// authority lease that installLocked holds. It keeps the install
// generation InstallLocal's one Install ran as. ctx is I3's: InstallLocal
// takes none, and the install checks it once more after its last wait.
type replicationAuthz struct {
	ctx        context.Context
	r          *Replication
	generation uint64
}

func (a *replicationAuthz) Install(auth record.NormalAuthority) error {
	var err error
	a.generation, err = a.r.installChanging(a.ctx, auth)
	return err
}

func (a *replicationAuthz) ExpectIncarnation(l record.Launch) error { return a.r.ExpectIncarnation(l) }
