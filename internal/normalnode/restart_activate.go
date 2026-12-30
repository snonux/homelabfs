package normalnode

import (
	"bytes"
	"context"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// RestartSeal stays on the accepting connection. A lost session never
// converts a persisted seal into permission to rejoin.
type RestartSeal struct {
	sessions         RestartSessions
	prior            restartPeer
	report           record.NormalRef
	attestation, raw []byte
	exclusion        *serialExclusion
	proposal         []byte
	// Of an open write (restart_finish.go): the certificate that its result needs, A's
	// closure, and the successor's last frame before that result.
	unstaged    []byte // the grant that the successor has to stage, or nil
	certificate []byte
	adopted     *closure
	last        record.NormalRef
}

// SealReplica handles only an empty first report. The witness set is empty
// by construction: no clients, no delivery or trim, no earlier A frames.
// The proposal names both launches. Check them against A's handshake.
func (s RestartSessions) SealReplica(ctx context.Context, peer record.Launch, prior record.UUID, attestation, raw []byte) (*RestartSeal, error) {
	a, h, ok := s.Candidate()
	if !ok || s.Node.Promises() == nil {
		return nil, ErrNotReady
	}
	old := record.Launch{Node: peer.Node, Incarnation: prior}
	sub, err := emptySubmission(old, peer, h, attestation, raw)
	if err != nil {
		return nil, err
	}
	t := &RestartSeal{sessions: s, prior: restartPeer{prior, peer.Incarnation, h}, report: sub.Reports[0].Ref, attestation: bytes.Clone(attestation)}
	r := s.Node.repl
	ctx, release, err := r.lease.takeOver(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	cl, err := t.closure()
	if err != nil {
		return nil, err
	}
	x := serialExclusion{authority: a, old: old, successor: peer, attempt: sub.Attempt, exclusion: sub.Exclusion, continuous: true, emptyOnly: true}
	sealed, err := cl.firstSerialSeal(ctx, x, sub, fsapi.WallClock{}.Now())
	if err != nil {
		return nil, err
	}
	if !sealed.Durable || sealed.Hold != recovery.Running || len(sealed.Resend) != 0 {
		return nil, ErrNotReady
	}
	t.raw = sealed.Seal
	return t, nil
}

func emptySubmission(old, next record.Launch, h record.Hash, proof, raw []byte) (recovery.Submission, error) {
	var empty recovery.Submission
	att, err := segment.DecodeExclusionAttestation(proof)
	if err != nil || att.Old != old || att.Successor != next || att.Clients != segment.ClientsNone ||
		att.LocalCache != segment.CacheBootChanged || len(att.Revocations) != 1 {
		return empty, ErrNotReady
	}
	f, err := record.DecodeNormal(raw)
	if err != nil {
		return empty, err
	}
	p, ok := f.Payload.(record.LifetimeReport)
	if !ok || p.Old != old || p.Successor != next || p.Authority != h || f.Creator != next || f.Sequence != 1 ||
		p.Torn != nil || p.Last != nil || p.VerifiedThrough != 0 || len(p.Fragments)+len(p.Choices)+len(p.Results) != 0 {
		return empty, ErrNotReady
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		return empty, err
	}
	report := recovery.Report{Stream: f.Stream, Ref: ref, Raw: raw, Payload: p}
	return recovery.Submission{Old: old, Successor: next, Attempt: p.Attempt, Exclusion: p.Exclusion, Attestation: proof, Reports: []recovery.Report{report}}, nil
}

func (t *RestartSeal) closure() (*closure, error) {
	r := t.sessions.Node.repl
	r.mu.Lock()
	defer r.mu.Unlock()
	node := t.report.Stream.Origin
	old := record.Launch{Node: node, Incarnation: t.prior.old}
	if !r.restartScopeLocked() || r.local != r.authority.Sequencer || r.roles == nil || r.hash != t.prior.hash ||
		r.exclusion(node) != t.prior || r.auth.Permitted(old) == 0 || r.readyLocked() != nil {
		return nil, ErrNotReady
	}
	return r.roles.closureFor(r.hash)
}

func (t *RestartSeal) Bytes() []byte { return bytes.Clone(t.raw) }

// Activate receives C's readback of its synced report on the session that
// delivered the seal. Seed coverage and install both incarnation expectations
// before allowing an ordinary connection. A partial failure keeps the latch.
func (t *RestartSeal) Activate(ctx context.Context, report record.Hash) error {
	return t.ActivateOpen(ctx, report, nil)
}

// Unstaged is A's exact grant of an open write that never came to the earlier launch's
// disk, or nil. The successor stages it and declines it.
func (t *RestartSeal) Unstaged() []byte { return bytes.Clone(t.unstaged) }

// ActivateOpen is Activate with what the successor wrote behind its report: its DECLINE for
// a write that the seal has as unresolved, before that its fragment if Unstaged. If Certificate is not nil afterwards, only Finish admits the successor.
func (t *RestartSeal) ActivateOpen(ctx context.Context, report record.Hash, added [][]byte) error {
	if t.report.SHA256 != report {
		return ErrNotReady
	}
	if t.exclusion != nil {
		return t.applyPublished(ctx, *t.exclusion, t.proposal, added, true)
	}
	if len(added) != 0 {
		return ErrNotReady
	}
	n := t.sessions.Node
	r := n.repl
	ctx, release, err := r.lease.takeOver(ctx)
	if err != nil {
		return err
	}
	defer release()
	cl, err := t.closure()
	if err != nil {
		return err
	}
	seal, err := record.DecodeNormal(t.raw)
	if err != nil {
		return err
	}
	payload, ok := seal.Payload.(record.LifetimeSeal)
	if !ok || payload.State != 1 || len(payload.Reports) != 1 || payload.Reports[0] != t.report {
		return ErrNotReady
	}
	if err := t.install(ctx, cl, payload); err != nil {
		return err
	}
	return t.admitSuccessor(ctx, payload.Successor)
}

// Both paths retain the authority lease through the endpoint pin.
func (t *RestartSeal) admitSuccessor(ctx context.Context, next record.Launch) error {
	if err := t.admit(ctx, next); err != nil {
		return err
	}
	t.sessions.Node.Client().cameBack()
	t.sessions.Node.repl.roles.producer.Load().cameBack()
	return nil
}

func (t *RestartSeal) admit(ctx context.Context, next record.Launch) error {
	n := t.sessions.Node
	r := n.repl
	r.mu.Lock()
	defer r.mu.Unlock()
	if ctx.Err() != nil || !r.restartScopeLocked() || r.exclusion(next.Node) != t.prior || r.auth.Permitted(next) == 0 ||
		r.readyLocked() != nil {
		return ErrNotReady
	}
	if err := n.Transport().ExpectIncarnation(next.Node, next.Incarnation); err != nil {
		return err
	}
	r.unlatchLocked(t.prior, next.Node)
	return nil
}

// unlatchLocked ends the exclusion of a completed return. The launch before it never comes again.
func (r *Replication) unlatchLocked(prior restartPeer, node record.UUID) {
	r.left = append(r.left, record.Launch{Node: node, Incarnation: prior.old})
	r.excluded.Store(nil)
}

func (t *RestartSeal) install(ctx context.Context, cl *closure, p record.LifetimeSeal) error {
	ref, err := record.NormalReference(t.raw)
	if err != nil {
		return err
	}
	return cl.serial.Sequence(ctx, func(ctx context.Context) error {
		if ctx.Err() != nil || cl.source.fenced.Load() || cl.firstReceipt == nil || *cl.firstReceipt != ref || cl.serial.Next() != 2 {
			return ErrNotReady
		}
		j, ok := cl.source.source.(*SharedJournal)
		if !ok {
			return ErrNotReady
		}
		got, err := j.Read(ctx, ref)
		if err != nil {
			return err
		}
		if !bytes.Equal(got, t.raw) {
			return ErrNotReady
		}
		if err := cl.machine.SeedCoverage([]record.SourceCoverage{recovery.Coverage(p.Successor, t.report)}); err != nil {
			return err
		}
		return recovery.Install(t.sessions.Node.repl.auth, []record.LifetimeSeal{p}, t.attestation, true)
	})
}

// CheckActivation refuses a moved or unavailable pointer at each boundary.
func (s RestartSessions) CheckActivation(ctx context.Context, reader ActivationReader, hash record.Hash, origin record.UUID) error {
	a, h, ok := s.Candidate()
	if !ok || h != hash || reader == nil || recovery.ScopeOf(a, origin).Path != recovery.Restart {
		return ErrNotReady
	}
	if err := s.checkPointer(ctx, reader, a, h, origin); err != nil {
		return err
	}
	// Do not carry an answer across close, reinstallation or a raised floor.
	if _, now, current := s.Candidate(); !current || now != h {
		return ErrNotReady
	}
	return ctx.Err()
}

// checkPointer: etcd names a, which has hash h, for its volume.
func (s RestartSessions) checkPointer(ctx context.Context, reader ActivationReader, a record.NormalAuthority, h record.Hash, origin record.UUID) error {
	var p *recovery.Pointer
	var err error
	if live, ok := reader.(orderedObserver); ok {
		p, err = s.observedPointer(ctx, live, a, origin)
	} else if s.Node.takeover != nil {
		return notInScope("this reader compares neither the grant nor the floor of this node")
	} else {
		// Isolated simulations also supply activation-only readers.
		p, err = restartPointer(ctx, reader, a, origin)
	}
	switch {
	case err != nil:
		return err
	case p == nil:
		return notInScope("etcd did not answer")
	case p.Authority != h:
		return notInScope("etcd names another authority for the volume")
	}
	return nil
}

// The daemon's coord.Client reads both values atomically. Use that
// observation only as a refusal check. It neither fences nor admits.
type orderedObserver interface {
	Observe(context.Context, record.UUID) (coord.Observation, error)
}

var _ orderedObserver = (*coord.Client)(nil)

func (s RestartSessions) observedPointer(ctx context.Context, reader orderedObserver, a record.NormalAuthority, origin record.UUID) (*recovery.Pointer, error) {
	store := s.Node.Promises()
	if store == nil || len(a.Volumes) != 1 {
		return nil, ErrNotReady
	}
	v := a.Volumes[0]
	o, err := reader.Observe(ctx, v.Volume)
	if err != nil {
		return nil, err
	}
	if o.Activation == nil && o.Grant == nil {
		return nil, notInScope("etcd has no authority of the volume; authority-register writes the first one, before the installs")
	}
	if o.Activation == nil || o.Grant == nil || o.Activation.Revision <= 0 || o.Grant.Revision != o.Activation.Revision ||
		!o.Activation.Activation.ValidFor(a.Cluster, v.Volume) {
		return nil, notInScope("the grant and the activation in etcd are not of one write, so another attempt is at work")
	}
	g := o.Grant.Grant
	h := g.History
	if g.Format != 1 || g.Volume != v.Volume || g.Cluster != a.Cluster || g.Owner != a.Sequencer.Node ||
		g.Incarnation != a.Sequencer.Incarnation || h.Generation != a.RecoveryGeneration || h.Configuration != v.Configuration ||
		h.Epoch != v.Epoch || h.CoordinatorTerm == 0 || g.PolicyRevision <= 0 {
		return nil, notInScope("the grant in etcd is of another authority")
	}
	l := promise.Lineage{Cluster: a.Cluster, Generation: a.RecoveryGeneration, Volume: v.Volume}
	floor, err := store.Floor(l)
	if err != nil {
		return nil, err
	}
	want := promise.Counter{Lineage: l, Configuration: h.Configuration, Epoch: h.Epoch, Term: h.CoordinatorTerm,
		GrantRevision: uint64(o.Grant.Revision), PolicyRevision: uint64(g.PolicyRevision)}
	switch {
	case floor.Promise != nil:
		return nil, notInScope("this node promised to end the authority")
	case floor.Counter == nil:
		return nil, notInScope("this node installed the authority before authority-register, so its floor has no grant and this launch never forms")
	case *floor.Counter != want:
		return nil, notInScope("the floor of this node is not at the grant in etcd")
	}
	return activationHint(o.Activation.Activation, a, origin)
}
