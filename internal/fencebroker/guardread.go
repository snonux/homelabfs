package fencebroker

import (
	"crypto/sha256"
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
	return codec.GuardBinding{Guard: v.guard.Guard, Revision: v.guard.Revision, SHA256: sha256.Sum256(v.raw)}, nil
}
