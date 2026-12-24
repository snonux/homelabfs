package fencebroker

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// AttestationPath is the store name of the attestation artefact with the
// given SHA-256.
func AttestationPath(ref record.Hash) string { return attestPath(ref) }

// TombstonePath is the store name of the tombstone of vm.
func TombstonePath(vm record.UUID) string { return guardPath(vm) }

// ReadGuard reads the restart-inhibition tombstone of vm without the
// broker and returns its attested binding (guard UUID, revision, SHA-256
// of the exact bytes). It refuses with ErrIncident when the VM has no
// tombstone (it was never fenced, or the record is gone) or when the other
// records contradict it, such as an operation or recovery launch from a later
// revision; with ErrCorrupt when a record does not decode or belongs
// elsewhere; and with ErrInhibited when the tombstone does not revoke launch.
// A store put back as a whole contradicts only its external copy, so s should
// be a filestore.Read result. A guard that can be read permits no launch: that
// is PermitLaunch.
func ReadGuard(s Reader, vm record.UUID, launch codec.NodeLaunch) (codec.GuardBinding, error) {
	v, err := checkVM(s, vm)
	if err != nil {
		return codec.GuardBinding{}, err
	}
	if !v.exists {
		return codec.GuardBinding{}, fmt.Errorf("%w: VM %v has no tombstone", ErrIncident, vm)
	}
	if !v.guard.revokes(launch) {
		return codec.GuardBinding{}, fmt.Errorf("%w: tombstone of VM %v does not revoke launch %v", ErrInhibited, vm, launch.Launch)
	}
	return v.binding(), nil
}

// FirstCheck is the guard's part of the first check of an attestation, for whoever verifies one
// beside the broker; s should be a filestore.Read result. The attested guard g must be the VM's durable
// tombstone at the same revision and exact bytes, and the other records must not know a
// later one. The end of the attested launch must have been seen before a later launch was allowed,
// which may have run (Takeover, part 8, T2): the tombstone holds no recovery grant, and
// seenInTime counts those that it held before. It writes nothing.
func FirstCheck(s Reader, vm record.UUID, launch codec.NodeLaunch, g codec.GuardBinding) error {
	v, err := checkVM(s, vm)
	if err != nil {
		return err
	}
	return v.firstCheck(vm, launch, g)
}

func (v vmRecords) firstCheck(vm record.UUID, l codec.NodeLaunch, g codec.GuardBinding) error {
	if !v.exists {
		return fmt.Errorf("%w: VM %v has no tombstone", ErrIncident, vm)
	}
	if g != v.binding() {
		return fmt.Errorf("guard of VM %v is at revision %d, attested %d", vm, v.guard.Revision, g.Revision)
	}
	if r := v.guard.Recovery; r != nil {
		return fmt.Errorf("%w: the attested tombstone of VM %v, revision %d, holds a grant for the later launch %v: no proof of an earlier one is accepted",
			ErrHistory, vm, g.Revision, r.Launch.Launch)
	}
	return v.seenInTime(vm, l, g)
}
