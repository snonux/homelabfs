package fencebroker

import (
	"context"
	"crypto/sha256"
	"fmt"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// CheckLaunch is the launcher guard every launch path of an enrolled VM
// calls under the inhibition lock. A VM with a tombstone may start only its
// explicitly authorized recovery launch; revoked launches never start again.
// With an open operation no launch starts, and with contradictory records
// none does until the incident is resolved by hand.
func (b *Broker) CheckLaunch(vm record.UUID, l codec.NodeLaunch) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, err := checkVM(b.cfg.Store, vm)
	if err != nil {
		return err
	}
	if op, ok := v.open(vm); ok {
		return fmt.Errorf("%w: VM %v has open operation %x", ErrInhibited, vm, op.digest[:8])
	}
	if !v.exists || v.granted(vm, l) {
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
	v, err := checkVM(b.cfg.Store, vm)
	if err != nil {
		return err
	}
	if op, ok := v.open(vm); ok {
		return fmt.Errorf("%w: VM %v has open operation %x", ErrConflict, vm, op.digest[:8])
	}
	t := v.guard
	if !v.exists {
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
	return b.audit(EventRecoveryLaunch, auth.SHA256, vm, 0, grantDetail(l))
}

// Current implements codec.GuardState: the attested guard must be the
// VM's durable tombstone at the same revision and exact bytes, and the
// other records must not know a later one.
func (b *Broker) Current(vm record.UUID, g codec.GuardBinding) error {
	v, err := checkVM(b.cfg.Store, vm)
	if err != nil {
		return err
	}
	if !v.exists {
		return fmt.Errorf("%w: VM %v has no tombstone", ErrIncident, vm)
	}
	if g.Guard != v.guard.Guard || g.Revision != v.guard.Revision || g.SHA256 != sha256.Sum256(v.raw) {
		return fmt.Errorf("guard of VM %v is at revision %d, attested %d", vm, v.guard.Revision, g.Revision)
	}
	return nil
}

// Resolve implements codec.Resolver over the stored signed attestations.
func (b *Broker) Resolve(ref record.Hash) ([]byte, error) {
	return b.cfg.Store.Get(attestPath(ref))
}
