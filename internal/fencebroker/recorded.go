package fencebroker

import (
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// RecordedStop signs that the launch in q ended and that its revocation still stands
// (docs/spec/Fence-store.md, "Recorded stop"). It asks no host, changes nothing and
// does not know whether the attempt exists. It does not look at the inventory: the
// inventory names the present launch, and what L held was looked at for the first proof.
// An error is no statement about the launch.
func (b *Broker) RecordedStop(q codec.StopQuestion) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.mayAsk(q); err != nil {
		return nil, err
	}
	vm := q.Target.VM
	v, err := b.checkStore(vm)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(v.audits, func(a AuditRecord) bool { return a.VM == vm && a.Event == EventIncident }) {
		return nil, fmt.Errorf("%w: VM %v had one before, so its guard is not known to be continuous", ErrIncident, vm)
	}
	if op, ok := v.open(vm); ok {
		return nil, fmt.Errorf("%w: VM %v has open operation %x", ErrConflict, vm, op.digest[:8])
	}
	if !v.exists || !v.guard.revokedExactly(q.Target.Launch) {
		return nil, fmt.Errorf("%w: launch %v on VM %v is not revoked", ErrNotFound, q.Target.Launch.Launch, vm)
	}
	if err := b.checkFirstProof(v, q); err != nil {
		return nil, err
	}
	return codec.SignRecordedStop(codec.RecordedStop{Question: q, AllowlistSHA256: b.allowDigest,
		Guard: codec.GuardBinding{Guard: v.guard.Guard, Revision: v.guard.Revision, SHA256: sha256.Sum256(v.raw)}}, b.cfg.Key)
}

// mayAsk requires a whole question about an enrolled guest of an approved run.
func (b *Broker) mayAsk(q codec.StopQuestion) error {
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

// checkFirstProof requires q.Proof to be the stored result of a completed operation on
// the launch, under the present allowlist and key. The tombstone may name an earlier
// request for the launch, one that ended UNKNOWN.
func (b *Broker) checkFirstProof(v vmRecords, q codec.StopQuestion) error {
	i := slices.IndexFunc(v.ops, func(op stored) bool {
		return op.state.Step == StepCompleted && op.state.Attestation == q.Proof && op.req.Target == q.Target
	})
	if i < 0 {
		return fmt.Errorf("%w: no completed stop of launch %v has proof %x", ErrNotFound, q.Target.Launch.Launch, q.Proof[:8])
	}
	op := v.ops[i]
	raw, err := readAttestation(b.cfg.Store, op.digest, q.Proof)
	if err != nil {
		return err
	}
	a, err := codec.OpenAttestation(raw, b.cfg.Key.Public().(ed25519.PublicKey))
	if err != nil {
		return fmt.Errorf("%w: proof %x: %v", ErrIncident, q.Proof[:8], err)
	}
	if record.Hash(sha256.Sum256(a.Body.Request)) != op.digest || a.Body.Guard.Guard != v.guard.Guard || a.Body.Guard.Revision != op.state.GuardRevision {
		return fmt.Errorf("%w: proof %x is not of its operation", ErrIncident, q.Proof[:8])
	}
	if op.req.AllowlistSHA256 != b.allowDigest {
		return fmt.Errorf("%w: the launch was stopped under another allowlist", ErrTarget)
	}
	return nil
}

// revokedExactly reports whether l itself is revoked, not only one of its identities.
func (t tombstone) revokedExactly(l codec.NodeLaunch) bool {
	return slices.ContainsFunc(t.Revoked, func(r revocation) bool { return r.Launch == l })
}
