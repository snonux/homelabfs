package loss

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// reserve is L2. From here the old generation can never be reopened. A
// serial not above observed_max_serial (a restored registry reissuing a
// serial) holds at L2 with the reservation kept.
func (m *Machine) reserve(ctx context.Context, f *Facts) (Hold, error) {
	res, err := m.fx.Registry.Reserve(ctx, ReserveRequest{Closure: m.plan.Closure, Transition: m.plan.Transition,
		PolicyRevision: m.plan.PolicyRevision, Predecessors: m.plan.Predecessors})
	if err != nil {
		return HoldNone, err
	}
	if res.Namespace.Generation != res.Generation || !res.Generation.Valid() || res.Revision == 0 {
		return HoldNone, errors.New("loss: malformed reservation")
	}
	for _, a := range m.fx.Lineage.Predecessors() {
		if a.RecoveryGeneration == res.Generation {
			return HoldNone, errors.New("loss: reservation reuses a predecessor generation")
		}
	}
	if res.Namespace.Serial <= m.plan.ObservedMaxSerial {
		return HoldRegistryRollback, nil
	}
	f.Reservation = &res
	return HoldNone, nil
}

// preserve is L3: every listed holder's copy is renamed into the preserved
// tree and its manifest re-verified.
func (m *Machine) preserve(ctx context.Context, f *Facts) error {
	f.Manifests = nil
	for _, p := range m.plan.Preserve {
		h, err := m.fx.Preserver.Preserve(ctx, m.plan.Transition, p)
		if err != nil {
			return err
		}
		if err := m.fx.Preserver.Verify(ctx, m.plan.Transition, p, h); err != nil {
			return err
		}
		f.Manifests = append(f.Manifests, h)
	}
	return nil
}

// fence is L4: re-verify positive exclusion of every former launch, close
// every former domain through the RC08 close machine with those
// attestations, then persist the new promise at the prospective A and B
// before any acknowledgement. Missing exclusion holds here. The promises of a
// rollback stay in memory.
func (m *Machine) fence(ctx context.Context, f *Facts) (Hold, error) {
	res := *f.Reservation
	proofs := map[record.Launch]record.Hash{}
	for _, former := range m.plan.Former {
		x := m.fx.Excluder.Exclude(ctx, former.Launch)
		if x.Route == evidence.RouteNone || x.Attestation == nil {
			return HoldExclusionUnproven, nil
		}
		proofs[former.Launch] = *x.Attestation
	}
	var promises []record.TransitionPromise
	for _, a := range m.fx.Lineage.Predecessors() {
		p := m.fx.Lineage.Promise(a, m.plan.Transition, res)
		if p.Transition != m.plan.Transition || p.RegistryRevision != res.Revision {
			return HoldNone, errors.New("loss: promise of another transition or revision")
		}
		promises = append(promises, p)
	}
	if hold, err := m.close(ctx, promises, proofs); hold != HoldNone || err != nil {
		return hold, err
	}
	if !m.plan.Rollback() {
		if err := m.persistPromises(ctx, promises); err != nil {
			return HoldNone, err
		}
	}
	f.Attestations = nil
	for _, l := range m.plan.formerLaunches() {
		h := proofs[l]
		if !slices.Contains(f.Attestations, h) {
			f.Attestations = append(f.Attestations, h)
		}
	}
	slices.SortFunc(f.Attestations, func(a, b record.Hash) int { return slices.Compare(a[:], b[:]) })
	return HoldNone, nil
}

// close runs the RC08 Closer over every former domain of every predecessor.
func (m *Machine) close(ctx context.Context, promises []record.TransitionPromise, proofs map[record.Launch]record.Hash) (Hold, error) {
	var inventory []fence.Domain
	for _, a := range m.fx.Lineage.Predecessors() {
		h, err := record.NormalAuthorityHash(a)
		if err != nil {
			return HoldNone, err
		}
		inventory = append(inventory, formerDomains(a, h, m.plan.formerLaunches())...)
	}
	c, err := fence.NewCloser(fence.CloserConfig{Promises: promises, Inventory: inventory, Log: m.fx.Fences, Verifier: proofVerifier(proofs)})
	if err != nil {
		return HoldNone, err
	}
	for _, l := range m.plan.formerLaunches() {
		if _, err := c.Fence(ctx, fence.Attestation{Ref: proofs[l], Launch: l}); err != nil {
			return HoldNone, err
		}
	}
	if !c.Status().Complete {
		return HoldExclusionUnproven, nil
	}
	return HoldNone, nil
}

// formerDomains is a predecessor's inventory restricted to the former
// launches: each one's origin-choice right, the old A's grant gate and the
// old B's memory right.
func formerDomains(a record.NormalAuthority, h record.Hash, former []record.Launch) []fence.Domain {
	var out []fence.Domain
	for _, l := range former {
		if !slices.Contains(a.Admitted, l.Node) {
			continue
		}
		out = append(out, fence.Domain{Key: fence.Key{Kind: fence.OriginChoice, Launch: l, Predecessor: h}})
		if l == a.Sequencer {
			out = append(out, fence.Domain{Key: fence.Key{Kind: fence.SequencerGate, Launch: l, Predecessor: h}})
		}
		if l == a.OwnerPartner {
			out = append(out, fence.Domain{Key: fence.Key{Kind: fence.PartnerMemory, Launch: l, Predecessor: h}})
		}
	}
	return out
}

type proofVerifier map[record.Launch]record.Hash

func (v proofVerifier) Verify(a fence.Attestation) error {
	if h, ok := v[a.Launch]; !ok || h != a.Ref {
		return errors.New("loss: attestation is not the re-verified exclusion")
	}
	return nil
}

func (m *Machine) persistPromises(ctx context.Context, promises []record.TransitionPromise) error {
	for _, node := range []record.UUID{m.plan.A.Node, m.plan.B.Node} {
		store := m.fx.Promises[node]
		if store == nil {
			return fmt.Errorf("loss: no promise store for %s", node)
		}
		for i, a := range m.fx.Lineage.Predecessors() {
			r, err := store.Promise(ctx, a, promises[i], nil)
			if err != nil {
				return err
			}
			if r.Outcome != promise.Accepted && r.Outcome != promise.Duplicate {
				return fmt.Errorf("loss: promise at %s: %s", node, r.Outcome)
			}
		}
	}
	return nil
}

// materialize is L5.
func (m *Machine) materialize(ctx context.Context, f *Facts) error {
	r, err := m.fx.Materialize.Materialize(ctx, m.plan, *f.Reservation)
	if err != nil {
		return err
	}
	if r[0] == (record.Hash{}) || r[1] == (record.Hash{}) {
		return errors.New("loss: materialize without both durable receipts")
	}
	f.Receipts = r
	return nil
}

// recordLoss is L6: the kind-19 record directly after the first OriginOpen
// of new A's new-generation stream, verified against the graph rules, then
// a verified durable copy on B.
func (m *Machine) recordLoss(ctx context.Context, f *Facts) error {
	open, loss, err := m.lossFrames(*f)
	if err != nil {
		return err
	}
	for _, holder := range []record.Launch{m.plan.A, m.plan.B} {
		if err := m.fx.Recorder.Write(ctx, holder, open, loss); err != nil {
			return err
		}
		o, l, err := m.fx.Recorder.Read(ctx, holder)
		if err != nil || !bytes.Equal(o, open) || !bytes.Equal(l, loss) {
			return fmt.Errorf("loss: kind-19 copy on %s not verified durable: %v", holder.Node, err)
		}
	}
	f.Loss = sha256.Sum256(loss)
	return nil
}

// install is L7: a rollback first has the old promises retired; then new
// authority, namespace set and rejection mapping; then the loss_hold leaves the
// policy by CAS.
func (m *Machine) install(ctx context.Context) error {
	_, loss, err := m.lossFrames(m.facts)
	if err != nil {
		return err
	}
	if sha256.Sum256(loss) != m.facts.Loss {
		return errors.New("loss: rebuilt kind-19 record differs from the recorded one")
	}
	res := *m.facts.Reservation
	if m.plan.Rollback() {
		if err := m.fx.Retirer.Retire(ctx, loss); err != nil {
			return err
		}
	}
	in := Install{Authority: m.fx.Lineage.Successor(res), Namespaces: AfterLoss(m.plan.Cluster, res.Namespace),
		Rejected: slices.Clone(m.plan.Suffixes), Loss: loss}
	if err := m.fx.Installer.Install(ctx, in); err != nil {
		return err
	}
	return m.fx.Registry.ReleaseHold(ctx, m.plan.Closure, m.plan.Transition)
}

// lossFrames deterministically rebuilds the new stream's first OriginOpen and
// the kind-19 record from the plan and the recorded facts, so a resumed
// machine writes byte-identical frames.
func (m *Machine) lossFrames(f Facts) (open, loss []byte, err error) {
	res := *f.Reservation
	stream := m.fx.Lineage.Stream(res)
	if stream.Generation != res.Generation || stream.Origin != m.plan.A.Node {
		return nil, nil, errors.New("loss: new stream is not new A's of the new generation")
	}
	open, err = record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 1, Operation: derive("open", m.plan.Transition),
		Creator: m.plan.A, Payload: record.OriginOpen{Segment: derive("segment", m.plan.Transition), MaximumBytes: 64 << 20}})
	if err != nil {
		return nil, nil, err
	}
	p := record.NormalLossRecovery{Transition: m.plan.Transition, Closure: m.plan.Closure, NewGeneration: res.Generation,
		Predecessors: m.plan.Predecessors, Cuts: m.plan.Cuts, Baselines: m.plan.Baselines, Excluded: m.plan.Suffixes,
		Uncertain: m.plan.Uncertain, UnknownOutcomes: 1, Namespace: res.Namespace, Exclusions: f.Attestations,
		Evidence: m.plan.Evidence, Plan: m.digest, Approval: f.Approval, Reservation: res.Digest}
	for i, x := range m.plan.Preserve {
		p.Preserved = append(p.Preserved, record.PreservedCopy{Holder: x.Holder, Stream: x.Stream, Through: x.Through, Last: x.Last, Manifest: f.Manifests[i]})
	}
	loss, err = record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 2, Operation: derive("loss", m.plan.Transition), Creator: m.plan.A, Payload: p})
	if err != nil {
		return nil, nil, err
	}
	if _, err := record.VerifyNormalLoss(open, loss, m.fx.Lineage.Successor(res), m.fx.Lineage.Predecessors()); err != nil {
		return nil, nil, err
	}
	return open, loss, nil
}

// TryRecord makes the two frames of L6 for a plan that is not begun. Values that only L1 to L4 bring are others here, of the same size and number, so
// what it refuses L6 would refuse behind L2.
func TryRecord(p Plan, digest record.Hash, l Lineage) (open, frame []byte, err error) {
	res := Reservation{Revision: 1, Digest: record.Hash{1}}
	next := l.Successor(res)
	res.Generation = next.RecoveryGeneration
	res.Namespace = record.NormalNamespace{Registry: next.Registry, Generation: res.Generation, Serial: 1}
	f := Facts{Reservation: &res, Approval: record.Hash{1}, Manifests: make([]record.Hash, len(p.Preserve))}
	for i := range f.Manifests {
		f.Manifests[i] = record.Hash{1}
	}
	for _, x := range p.Former {
		f.Attestations = append(f.Attestations, x.Attestation)
	}
	slices.SortFunc(f.Attestations, func(a, b record.Hash) int { return slices.Compare(a[:], b[:]) })
	f.Attestations = slices.Compact(f.Attestations)
	return (&Machine{plan: p, digest: digest, fx: Effects{Lineage: l}}).lossFrames(f)
}

// derive is a deterministic nonzero UUID for one transition-scoped label.
func derive(label string, transition record.UUID) record.UUID {
	h := sha256.Sum256(fmt.Appendf(nil, "homelabfs/rc17/%s/%s", label, transition))
	var id record.UUID
	copy(id[:], h[:16])
	id[0] |= 1
	return id
}
