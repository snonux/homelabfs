package fencebroker

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// guardIncident reports a missing tombstone for a VM whose operations
// passed the guard step: a manual incident, never a fresh start.
func (b *Broker) guardIncident(vm record.UUID) error {
	ops, err := b.operations()
	if err != nil {
		return err
	}
	for _, op := range ops {
		if op.req.Target.VM == vm && op.state.GuardRevision > 0 {
			return fmt.Errorf("%w: VM %v has guarded operations but no tombstone", ErrIncident, vm)
		}
	}
	return nil
}

// guardPresent refuses with ErrIncident when the VM's tombstone is corrupt,
// or absent while a stored operation on it already passed the guard step.
func (b *Broker) guardPresent(vm record.UUID) error {
	_, _, ok, err := b.loadGuard(vm)
	if err != nil || ok {
		return corruptGuardIncident(vm, err)
	}
	return b.guardIncident(vm)
}

// corruptGuardIncident turns a corrupt tombstone into a manual incident
// (Takeover.md "Rejoin inhibition"), the same as checkGuard does, so the
// audit says incident and not refused. Other errors pass unchanged.
func corruptGuardIncident(vm record.UUID, err error) error {
	if errors.Is(err, ErrCorrupt) {
		return fmt.Errorf("%w: tombstone of VM %v corrupt: %w", ErrIncident, vm, err)
	}
	return err
}

// CheckLaunch is the launcher guard every launch path of an enrolled VM
// calls under the inhibition lock. A VM with a tombstone may start only its
// explicitly authorized recovery launch; revoked launches never start again.
func (b *Broker) CheckLaunch(vm record.UUID, l codec.NodeLaunch) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	t, _, ok, err := b.loadGuard(vm)
	if err != nil {
		return err
	}
	if !ok {
		return b.guardIncident(vm)
	}
	if t.Recovery != nil && t.Recovery.Launch == l {
		return nil
	}
	return fmt.Errorf("%w: VM %v launch %v", ErrInhibited, vm, l.Launch)
}

// AuthorizeRecoveryLaunch records one separately authorized fresh launch of
// a fenced VM: a new incarnation and launch identity that boots RECOVERING.
// It is refused while an operation on the VM is open, and for any launch
// that reuses a revoked incarnation or launch identity. It bumps the guard
// revision, so attestations bound to the earlier revision stop verifying.
func (b *Broker) AuthorizeRecoveryLaunch(_ context.Context, vm record.UUID, l codec.NodeLaunch, auth record.Artifact) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	target, ok := b.enrolled(vm)
	if !ok || target.Node != l.Node || !validLaunch(l) {
		return fmt.Errorf("%w: recovery launch %v on VM %v", ErrTarget, l, vm)
	}
	if auth.Kind != 6 || !auth.ID.Valid() || auth.SHA256 == (record.Hash{}) {
		return fmt.Errorf("%w: recovery launch authorization", ErrBinding)
	}
	ops, err := b.operations()
	if err != nil {
		return err
	}
	for _, op := range ops {
		if op.req.Target.VM == vm && op.open {
			return fmt.Errorf("%w: VM %v has open operation %x", ErrConflict, vm, op.digest[:8])
		}
	}
	t, _, exists, err := b.loadGuard(vm)
	if err != nil {
		return err
	}
	if !exists {
		if err := b.guardIncident(vm); err != nil {
			return err
		}
		return fmt.Errorf("%w: VM %v has no tombstone to lift", ErrNotFound, vm)
	}
	if t.revokes(l) {
		return fmt.Errorf("%w: recovery launch reuses a revoked identity", ErrInhibited)
	}
	t.Revision++
	t.Recovery = &recoveryGrant{Launch: l, Authorization: auth}
	raw, err := encodeTombstone(t)
	if err != nil {
		return err
	}
	if err := b.cfg.Store.Put(guardPath(vm), raw); err != nil {
		return err
	}
	return b.audit(EventRecoveryLaunch, auth.SHA256, vm, 0, fmt.Sprintf("launch %v", l.Launch))
}

// Current implements codec.GuardState: the attested guard must be the
// VM's durable tombstone at the same revision and exact bytes.
func (b *Broker) Current(vm record.UUID, g codec.GuardBinding) error {
	t, raw, ok, err := b.loadGuard(vm)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: VM %v has no tombstone", ErrIncident, vm)
	}
	if g.Guard != t.Guard || g.Revision != t.Revision || g.SHA256 != sha256.Sum256(raw) {
		return fmt.Errorf("guard of VM %v is at revision %d, attested %d", vm, t.Revision, g.Revision)
	}
	return nil
}

// Resolve implements codec.Resolver over the stored signed attestations.
func (b *Broker) Resolve(ref record.Hash) ([]byte, error) {
	return b.cfg.Store.Get(attestPath(ref))
}
