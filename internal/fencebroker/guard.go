package fencebroker

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// PermitLaunch decides whether launch l of vm may start. Nil from it, and from
// nothing else, is the permission; every error refuses. It refuses a VM
// outside the store's allowlist and a launch of another node. A VM with a
// tombstone may start only its explicitly authorized recovery launch; revoked
// launches never start again. With an open operation no launch starts, and
// with contradictory records none does until the incident is resolved by hand.
//
// The answer holds only while the broker cannot write. A process other than
// the broker must first take the exclusion, then get s from filestore.Read and
// ask, then launch, and release the exclusion only when the new bhyve is
// visible.
func PermitLaunch(s Reader, vm record.UUID, l codec.NodeLaunch) error {
	raw, err := s.Get(AllowlistPath)
	if err != nil {
		return fmt.Errorf("%w: allowlist: %v", ErrConfig, err)
	}
	allow, err := codec.DecodeAllowlist(raw)
	if err != nil {
		return fmt.Errorf("%w: allowlist: %v", ErrConfig, err)
	}
	if !validLaunch(l) || !slices.ContainsFunc(allow.Targets, func(t codec.EnrolledTarget) bool { return t.VM == vm && t.Node == l.Node }) {
		return fmt.Errorf("%w: launch %v on VM %v", ErrTarget, l, vm)
	}
	v, err := checkVM(s, vm)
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

// CheckLaunch is PermitLaunch for a caller inside the broker process. It writes at most
// the record of an incident that it met; PermitLaunch by itself cannot.
func (b *Broker) CheckLaunch(vm record.UUID, l codec.NodeLaunch) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.met(vm, PermitLaunch(b.cfg.Store, vm, l))
}

// AuthorizeRecoveryLaunch records one separately authorized fresh launch of
// a fenced VM: a new incarnation and launch identity that boots RECOVERING.
// It is refused while an operation on the VM is open, and for any launch
// that reuses a revoked incarnation or launch identity. Without a COMPLETED stop of the
// launch before it is refused too, unless GiveUpProof was called. It bumps the guard
// revision, so an attestation bound to the earlier revision is not accepted for the
// first time any more; whoever recorded it before asks for a recorded stop.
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
		return b.met(vm, err)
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
	if err := v.checkProof(); err != nil {
		return err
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
	return b.audit(EventRecoveryLaunch, auth.SHA256, vm, 0, t.grantDetail())
}

// Current implements codec.GuardState: the attested guard must be the
// VM's durable tombstone at the same revision and exact bytes, and the
// other records must not know a later one. The end of the attested launch l must have been
// seen before a later launch was allowed, which may have run (Takeover, part 8, T2): the tombstone
// holds no recovery grant, and its revision is the one at which l was revoked. It is only the first check of an attestation.
func (b *Broker) Current(vm record.UUID, l codec.NodeLaunch, g codec.GuardBinding) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, err := checkVM(b.cfg.Store, vm)
	if err != nil {
		return b.met(vm, err)
	}
	if !v.exists {
		return fmt.Errorf("%w: VM %v has no tombstone", ErrIncident, vm)
	}
	if g.Guard != v.guard.Guard || g.Revision != v.guard.Revision || g.SHA256 != sha256.Sum256(v.raw) {
		return fmt.Errorf("guard of VM %v is at revision %d, attested %d", vm, v.guard.Revision, g.Revision)
	}
	if r := v.guard.Recovery; r != nil {
		return fmt.Errorf("%w: the attested tombstone of VM %v, revision %d, holds a grant for the later launch %v: no proof of an earlier one is accepted",
			ErrHistory, vm, g.Revision, r.Launch.Launch)
	}
	return b.met(vm, b.seenInTime(v, l, g))
}

// Resolve implements codec.Resolver over the stored signed attestations.
func (b *Broker) Resolve(ref record.Hash) ([]byte, error) {
	return b.cfg.Store.Get(attestPath(ref))
}
