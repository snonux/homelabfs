package fencebroker

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// RecordedStop signs that the guest's launch in q ended and that its revocation still
// stands (docs/spec/Fence-store.md, "Recorded stop"). For a recorded stop it asks no host. It does not know
// whether the attempt or its promise exists. It reads the present inventory for the views, but
// asks no Authorizer: nothing is stopped. It writes at most the record of an incident that
// it met. An error is no statement about the launch. To a question that takes it, it can also sign that the host or the
// guest started again since the launch (endBy), and then the host is asked last, after all that takes time.
func (b *Broker) RecordedStop(ctx context.Context, q codec.StopQuestion) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.mayAsk(q); err != nil {
		return nil, err
	}
	vm := q.Target.VM
	v, err := b.checkStore(vm)
	if err != nil {
		return nil, b.met(vm, err)
	}
	if op, ok := v.open(vm); ok {
		return nil, fmt.Errorf("%w: VM %v has open operation %x", ErrConflict, vm, op.digest[:8])
	}
	s := codec.RecordedStop{Question: q, AllowlistSHA256: b.allowDigest}
	looked, err := b.endBy(ctx, v, &s)
	if err != nil {
		return nil, err
	}
	if err := b.holds(v, vm, q.Floor); err != nil {
		return nil, b.met(vm, err)
	}
	if s.History, err = v.history(uint64(len(v.audits))); err != nil {
		return nil, err
	}
	target, _ := b.enrolled(vm)
	if s.Present, s.Evidence, err = b.cfg.Collateral.Present(ctx, b.allow, target, q.Run); err != nil {
		return nil, fmt.Errorf("%w: present inventory: %v", ErrCollateral, err)
	}
	if err := s.CheckViews(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCollateral, err)
	}
	if err := looked(s.Present); err != nil {
		return nil, err
	}
	return codec.SignRecordedStop(s, b.cfg.Key)
}

// recordedEnd returns the completed stop of t, with no incident of its guest after it.
func (b *Broker) recordedEnd(v vmRecords, t codec.Target) (stored, error) {
	if !v.exists || !v.guard.revokes(t.Launch) {
		return stored{}, fmt.Errorf("%w: launch %v on VM %v is not revoked", ErrNotFound, t.Launch.Launch, t.VM)
	}
	op, err := b.prover().completedStop(v, t)
	if err != nil {
		return stored{}, b.met(t.VM, err)
	}
	if a, ok := v.incidentAfter(op); ok {
		return stored{}, fmt.Errorf("%w: audit %d records one after the stop of launch %v: %q", ErrIncident, a.Sequence, t.Launch.Launch, a.Detail)
	}
	return op, nil
}

// mayAsk requires a whole question about an enrolled guest of an approved run, and a
// store whose tombstones have an external copy.
func (b *Broker) mayAsk(q codec.StopQuestion) error {
	if c, ok := b.cfg.Store.(interface{ HasCopy() bool }); !ok || !c.HasCopy() {
		return fmt.Errorf("%w: no recorded stop without the external tombstone copy", ErrConfig)
	}
	if !q.Valid() {
		return fmt.Errorf("%w: incomplete question", ErrBinding)
	}
	if t, ok := b.enrolled(q.Target.VM); !ok || t.Node != q.Target.Launch.Node {
		return fmt.Errorf("%w: VM %v node %v", ErrTarget, q.Target.VM, q.Target.Launch.Node)
	}
	i := slices.IndexFunc(b.cfg.Plans, func(p Plan) bool { return p.Run == q.Run })
	if i < 0 {
		return fmt.Errorf("%w: run %v not approved", ErrBinding, q.Run)
	}
	if !slices.ContainsFunc(b.cfg.Plans[i].Targets, func(t PlanTarget) bool { return t.VM == q.Target.VM }) {
		return fmt.Errorf("%w: VM %v not eligible in run %v", ErrTarget, q.Target.VM, q.Run)
	}
	return nil
}

// met records an incident that was met outside a stop request, so that it is known after
// somebody has put the records right. The same one again adds nothing, also after others, as long
// as only refusals and incidents of the VM were recorded since. A damaged proof is not recorded.
func (b *Broker) met(vm record.UUID, err error) error {
	if !errors.Is(err, ErrIncident) && !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrDamagedProof) {
		return err
	}
	audits, auditErr := readAudits(b.cfg.Store)
	if auditErr != nil {
		return errors.Join(err, auditErr)
	}
	detail := err.Error()
	detail = detail[:min(len(detail), maxReason)]
	ev := b.eventOf(vm, err)
	if noted(audits, vm, func(a AuditRecord) bool { return a.Event == ev && a.Detail == detail }) {
		return err
	}
	return errors.Join(err, b.audit(ev, record.Hash{}, vm, 0, detail))
}

// noted: since anything else happened to vm there is a refusal or an incident like that already.
func noted(audits []AuditRecord, vm record.UUID, like func(AuditRecord) bool) bool {
	for _, a := range slices.Backward(audits) {
		switch {
		case a.VM != vm:
			continue
		case like(a):
			return true
		case a.Event != EventIncident && a.Event != EventRefused:
			return false
		}
	}
	return false
}

// prover is what a stored attestation is checked with: also by whoever only looks and has no Broker.
type prover struct {
	store Reader
	key   ed25519.PublicKey
	allow record.Hash // the digest of the present allowlist
}

func (b *Broker) prover() prover {
	return prover{store: b.cfg.Store, key: b.cfg.Key.Public().(ed25519.PublicKey), allow: b.allowDigest}
}

// completedStop returns the completed operation on exactly t, after a check of its stored
// attestation. The tombstone may name an earlier request for the launch, one that ended
// UNKNOWN, or one that shares only an identity with it. But the end must have been seen in time.
func (p prover) completedStop(v vmRecords, t codec.Target) (stored, error) {
	i := slices.IndexFunc(v.ops, func(op stored) bool { return op.state.Step == StepCompleted && op.req.Target == t })
	if i < 0 {
		return stored{}, fmt.Errorf("%w: no completed stop of launch %v", ErrNotFound, t.Launch.Launch)
	}
	op := v.ops[i]
	g, err := p.attested(op)
	if err != nil {
		return stored{}, err
	}
	if op.req.AllowlistSHA256 != p.allow {
		return stored{}, fmt.Errorf("%w: launch %v was stopped under another allowlist", ErrTarget, t.Launch.Launch)
	}
	return op, v.seenInTime(t.VM, t.Launch, g)
}

// seenInTime refuses an end of launch l that was seen after another launch of vm had been granted, which
// may have run before. g is the attested guard. Each revision is a grant or a revocation, so the grants up to g
// are its revision less its revocations, whoever was revoked by which request. All of
// them from l's first grant on must be grants of l, and a launch that was never granted is older
// than the first tombstone, so there must be none at all. A grant without its audit record counts as another one.
func (v vmRecords) seenInTime(vm record.UUID, l codec.NodeLaunch, g codec.GuardBinding) error {
	if !v.guard.revokes(l) {
		return fmt.Errorf("%w: launch %v is not revoked", ErrNotFound, l.Launch)
	}
	revoked := v.guard.without(g)
	if revoked == 0 {
		return fmt.Errorf("%w: the tombstone of revision %d, at which the end of launch %v was seen, held a grant for a later launch",
			ErrHistory, g.Revision, l.Launch)
	}
	grants := g.Revision - revoked
	own := v.grantsOf(vm, l) // l is revoked in g, so none came after it
	if len(own) == 0 && grants == 0 || len(own) > 0 && grants-own[0]+1 == uint64(len(own)) {
		return nil
	}
	return fmt.Errorf("%w: the end of launch %v was seen at guard revision %d, after %d grants, and not all from its own on were for it: a later launch may have run before",
		ErrHistory, l.Launch, g.Revision, grants)
}

// grantsOf returns the numbers of the recorded grants of exactly l, in rising order.
func (v vmRecords) grantsOf(vm record.UUID, l codec.NodeLaunch) (own []uint64) {
	for _, a := range v.audits {
		var n uint64
		if a.Event != EventRecoveryLaunch || a.VM != vm || !strings.HasSuffix(a.Detail, grantedLaunchDetail(l)) {
			continue
		}
		if _, err := fmt.Sscanf(a.Detail, "grant %d ", &n); err == nil {
			own = append(own, n)
		}
	}
	slices.Sort(own)
	return slices.Compact(own)
}

// attested returns the guard in the attestation of a completed operation.
func (p prover) attested(op stored) (codec.GuardBinding, error) {
	ref := op.state.Attestation
	raw, err := readAttestation(p.store, op.digest, ref)
	if err != nil {
		return codec.GuardBinding{}, err
	}
	a, err := codec.OpenAttestation(raw, p.key)
	if err != nil {
		return codec.GuardBinding{}, fmt.Errorf("%w: proof %x: %v", ErrIncident, ref[:8], err)
	}
	if g := a.Body.Guard; record.Hash(sha256.Sum256(a.Body.Request)) == op.digest && g.Guard == guardID(op.req.Target.VM) && g.Revision == op.state.GuardRevision {
		return g, nil
	}
	return codec.GuardBinding{}, fmt.Errorf("%w: proof %x is not of its operation", ErrIncident, ref[:8])
}

// without returns with how many of today's revocations, the first ones, g was a tombstone
// without a grant, or 0 if it was none.
func (t tombstone) without(g codec.GuardBinding) uint64 {
	for n := range t.Revoked {
		raw, err := encodeTombstone(tombstone{Guard: t.Guard, VM: t.VM, Revision: g.Revision, Revoked: t.Revoked[:n+1]})
		if err == nil && sha256.Sum256(raw) == g.SHA256 {
			return uint64(n) + 1
		}
	}
	return 0
}

// incidentAfter returns the first incident of the VM that was recorded after the operation
// had ended. An earlier one was settled by then: the end was seen under records that
// agreed. If a kill lost the record of the end, the last one of the operation counts.
func (v vmRecords) incidentAfter(op stored) (AuditRecord, bool) {
	after := v.after(op)
	i := slices.IndexFunc(after, func(a AuditRecord) bool { return a.VM == op.req.Target.VM && a.Event == EventIncident })
	if i < 0 {
		return AuditRecord{}, false
	}
	return after[i], true
}

// after returns the audit records after the last one of the operation.
func (v vmRecords) after(op stored) []AuditRecord {
	from := 0
	for i, a := range v.audits {
		if a.Request == op.digest && a.Event != EventIncident && a.Event != EventRefused {
			from = i + 1
		}
	}
	return v.audits[from:]
}

// checkLookedAt requires that the inventory looked at the guest in the stopped launch or in
// one that was granted after its end. No other one can have run since. A slip in the name would
// else pass for a later launch, whose views say little about the stopped one. In the
// other guests the name decides nothing: a view that is there is refused in any launch.
func (v vmRecords) checkLookedAt(op stored, present []codec.GuestViews) error {
	vm := op.req.Target.VM
	for _, g := range present {
		l := g.Target.Launch
		if g.Target.VM != vm || l == op.req.Target.Launch {
			continue
		}
		if !slices.ContainsFunc(v.after(op), func(a AuditRecord) bool {
			return a.Event == EventRecoveryLaunch && a.VM == vm && strings.HasSuffix(a.Detail, grantedLaunchDetail(l))
		}) {
			return fmt.Errorf("%w: the present inventory looked at VM %v in launch %v, incarnation %v, which was not granted after the end of launch %v",
				ErrCollateral, vm, l.Launch, l.Incarnation, op.req.Target.Launch.Launch)
		}
	}
	return nil
}

func (v vmRecords) binding() codec.GuardBinding {
	return codec.GuardBinding{Guard: v.guard.Guard, Revision: v.guard.Revision, SHA256: sha256.Sum256(v.raw)}
}

// history is that of the first n audit records.
func (v vmRecords) history(n uint64) (h codec.History, err error) {
	for _, a := range v.audits[:n] {
		raw, err := encodeAudit(a) // the only bytes that decode to a
		if err != nil {
			return codec.History{}, err
		}
		h = h.Next(raw)
	}
	return h, nil
}

// holds requires the records to contain what the node accepted last: the history of an
// answer, or the attestation of a guard. A refusal is recorded nowhere, because whoever asks
// can write any floor.
func (b *Broker) holds(v vmRecords, vm record.UUID, f codec.Floor) error {
	if f == (codec.Floor{}) {
		return nil
	}
	guard, history := f.Guard(), f.History()
	lost := fmt.Errorf("%w: the store does not hold what the node accepted at guard revision %d, audit %d", ErrHistory, guard.Revision, history.Length)
	if guard != (codec.GuardBinding{}) && (guard.Guard != v.guard.Guard || guard.Revision > v.guard.Revision || guard.Revision == v.guard.Revision && guard != v.binding()) {
		return lost
	}
	if history != (codec.History{}) {
		if history.Length > uint64(len(v.audits)) {
			return lost
		}
		if h, err := v.history(history.Length); err != nil || h != history {
			return errors.Join(lost, err)
		}
		return nil
	}
	for _, op := range v.ops {
		if op.req.Target.VM != vm || op.state.Step != StepCompleted || op.state.GuardRevision != guard.Revision {
			continue
		}
		if g, err := b.prover().attested(op); err != nil {
			return err
		} else if g == guard {
			return nil
		}
	}
	return lost
}
