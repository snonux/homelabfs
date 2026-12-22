package fencebroker

import (
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

// One lost record usually breaks several rules at once. Each rule must also
// hold alone, because more than one record can be lost together.
func TestEachRecordRuleRefusesAlone(t *testing.T) {
	r := newRig(t)
	vm := uid(0x10)
	raw := encode(t, request(t, 0, 0x5a))
	mustComplete(t, r, raw)
	d := sha256.Sum256(raw)
	for name, c := range map[string]struct {
		change func(*vmRecords)
		rule   func(vmRecords) error
	}{
		"audit of a guarded VM without a tombstone": {func(v *vmRecords) { v.exists = false }, func(v vmRecords) error { return v.checkAudited(vm) }},
		"audited operation is gone":                 {func(v *vmRecords) { v.ops = nil }, func(v vmRecords) error { return v.checkAudited(vm) }},
		"guarded operation without a tombstone": {func(v *vmRecords) { v.exists, v.guard = false, tombstone{} },
			func(v vmRecords) error { return v.checkGuarded(r.store, vm) }},
		"operation at a higher guard revision": {func(v *vmRecords) { v.ops[0].state.GuardRevision = v.guard.Revision + 1 },
			func(v vmRecords) error { return v.checkGuarded(r.store, vm) }},
		"operation whose launch is not revoked": {func(v *vmRecords) { v.guard.Revoked = nil },
			func(v vmRecords) error { return v.checkGuarded(r.store, vm) }},
	} {
		v, err := checkVM(r.store, vm)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.rule(v); err != nil {
			t.Fatalf("%s, unchanged: %v", name, err)
		}
		c.change(&v)
		if err := c.rule(v); !errors.Is(err, ErrIncident) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The tombstone alone still names an operation whose state is lost.
	r.store.Delete(statePath(d))
	v := vmRecords{exists: true}
	var err error
	if v.guard, _, _, err = readTombstone(r.store, vm); err != nil {
		t.Fatal(err)
	}
	if err := v.checkGuarded(r.store, vm); !errors.Is(err, ErrIncident) {
		t.Errorf("revoked for an operation without a state: %v", err)
	}
	v.guard.Revoked = []revocation{{Launch: codec.NodeLaunch{}, Request: hashOf(0x77)}}
	if err := v.checkGuarded(r.store, vm); !errors.Is(err, ErrIncident) {
		t.Errorf("revoked for an unknown operation: %v", err)
	}
}
