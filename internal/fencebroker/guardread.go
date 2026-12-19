package fencebroker

import (
	"crypto/sha256"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Getter is the read half of Store: what a consumer of the broker's
// records needs. It grants no way to write or list.
type Getter interface {
	Get(name string) ([]byte, error)
}

// AttestationPath is the store name of the attestation artefact with the
// given SHA-256.
func AttestationPath(ref record.Hash) string { return attestPath(ref) }

// ReadGuard reads the restart-inhibition tombstone of vm without the
// broker and returns its attested binding (guard UUID, revision, SHA-256
// of the exact bytes). It refuses with ErrIncident when the VM has no
// tombstone (it was never fenced, or the record is gone), with ErrCorrupt
// when the record does not decode or belongs to another VM, and with
// ErrInhibited when the tombstone does not revoke launch.
func ReadGuard(s Getter, vm record.UUID, launch codec.NodeLaunch) (codec.GuardBinding, error) {
	raw, err := s.Get(guardPath(vm))
	if errors.Is(err, ErrNotFound) {
		return codec.GuardBinding{}, fmt.Errorf("%w: VM %v has no tombstone", ErrIncident, vm)
	}
	if err != nil {
		return codec.GuardBinding{}, err
	}
	t, err := decodeTombstone(raw)
	if err != nil {
		return codec.GuardBinding{}, err
	}
	if t.VM != vm {
		return codec.GuardBinding{}, fmt.Errorf("%w: tombstone of VM %v stored for %v", ErrCorrupt, t.VM, vm)
	}
	if !t.revokes(launch) {
		return codec.GuardBinding{}, fmt.Errorf("%w: tombstone of VM %v does not revoke launch %v", ErrInhibited, vm, launch.Launch)
	}
	return codec.GuardBinding{Guard: t.Guard, Revision: t.Revision, SHA256: sha256.Sum256(raw)}, nil
}
