package fencebroker

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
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

// A tombstone and the operation it names must agree on the VM and the launch.
func TestRevocationNamesItsOwnOperation(t *testing.T) {
	r := newRig(t)
	raw, other := encode(t, request(t, 0, 0x5a)), encode(t, request(t, 1, 0x5b))
	mustComplete(t, r, raw)
	mustComplete(t, r, other)
	vm := uid(0x10)
	for name, rev := range map[string]revocation{
		"operation of another launch": {Launch: codec.NodeLaunch{Node: uid(0x20), Incarnation: uid(0xb0), Launch: uid(0xc0)}, Request: sha256.Sum256(raw)},
		"operation of another VM":     {Launch: oldLaunch(1), Request: sha256.Sum256(other)},
	} {
		v, err := checkVM(r.store, vm)
		if err != nil {
			t.Fatal(err)
		}
		v.guard.Revoked = append(v.guard.Revoked, rev)
		if err := v.checkGuarded(r.store, vm); !errors.Is(err, ErrIncident) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A state is at least where each audit record saw it, and the two terminal
// steps never replace each other.
func TestStateReachesItsAudit(t *testing.T) {
	steps := []Step{0, StepAccepted, StepGuarded, StepStopping, StepObserved, StepCompleted, StepUnknown}
	for ev, want := range map[AuditEvent][]Step{
		EventAccepted:      steps[1:],
		EventGuarded:       steps[2:],
		EventStopSignalled: steps[3:],
		EventStopFailed:    steps[3:],
		EventCompleted:     {StepCompleted},
		EventUnknown:       {StepUnknown},
		EventProofGivenUp:  {StepUnknown},
	} {
		for _, step := range steps {
			if got := (opState{Step: step, Attempts: 1, GuardRevision: 1}).reached(AuditRecord{Event: ev, Attempts: 1}); got != slices.Contains(want, step) {
				t.Errorf("step %d after event %d: %v", step, ev, got)
			}
		}
	}
	if (opState{Step: StepStopping, Attempts: 1}).reached(AuditRecord{Event: EventStopSignalled, Attempts: 2}) {
		t.Error("one attempt reached an audit of two")
	}
	unrevoked := opState{Step: StepUnknown}
	for ev, want := range map[AuditEvent]bool{EventAccepted: true, EventGuarded: false, EventUnknown: true, EventCompleted: false, EventProofGivenUp: false} {
		if got := unrevoked.reached(AuditRecord{Event: ev}); got != want {
			t.Errorf("ended without a tombstone, event %d: %v", ev, got)
		}
	}
}

// A COMPLETED state in place of the UNKNOWN one the audit saw is an incident,
// and so is the opposite.
func TestTerminalStateContradictsItsAudit(t *testing.T) {
	for _, unknown := range []bool{true, false} {
		r := newRig(t)
		if unknown {
			r.exec.exitAfter = -1
		}
		raw := encode(t, request(t, 0, 0x5a))
		if _, err := r.b.Submit(t.Context(), raw); err != nil {
			t.Fatal(err)
		}
		d := sha256.Sum256(raw)
		st, err := readState(r.store, d)
		if err != nil {
			t.Fatal(err)
		}
		if unknown {
			ref := record.Hash(sha256.Sum256([]byte("made up")))
			st.Step, st.Reason, st.Ordinal, st.HostBoot, st.BrokerBoot, st.Attestation = StepCompleted, "", 1, hostBoot, boot, ref
			if err := errors.Join(r.store.Put(ordinalPath, encodeOrdinal(1)), r.store.Put(attestPath(ref), []byte("made up"))); err != nil {
				t.Fatal(err)
			}
		} else {
			st = opState{Request: d, Step: StepUnknown, Attempts: st.Attempts, Started: st.Started, GuardRevision: st.GuardRevision, Reason: "made up"}
			names, err := r.store.List("attest/")
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range names { // which would contradict it as well
				r.store.Delete(n)
			}
		}
		if err := r.b.putState(st); err != nil {
			t.Fatal(err)
		}
		if res, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrIncident) || !strings.Contains(err.Error(), "behind audit") || res.Outcome != 0 {
			t.Errorf("unknown %v: %v, %v", unknown, res.Outcome, err)
		}
	}
}

// changer runs act once, right after the first write of a name with prefix.
type changer struct {
	*MemStore
	prefix string
	act    func()
}

func (c *changer) Put(name string, data []byte) error {
	err := c.MemStore.Put(name, data)
	if c.act != nil && strings.HasPrefix(name, c.prefix) {
		act := c.act
		c.act = nil
		act()
	}
	return err
}

// The ordinal is compared with the operations again when the next one is
// allocated: it can be lost while the stop runs.
func TestOrdinalLostDuringAStopIsNotReused(t *testing.T) {
	r := newRig(t)
	mustComplete(t, r, encode(t, request(t, 0, 0x5a)))
	cfg := r.config()
	cfg.Store = &changer{MemStore: r.store, prefix: guardPath(uid(0x11)), act: func() { r.store.Delete(ordinalPath) }}
	b, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := b.Submit(t.Context(), encode(t, request(t, 1, 0x5b))); !errors.Is(err, ErrIncident) || res.Outcome != 0 {
		t.Errorf("Submit: %v ordinal %d, %v", res.Outcome, res.Ordinal, err)
	}
	if _, err := r.store.Get(ordinalPath); !errors.Is(err, ErrNotFound) {
		t.Errorf("ordinal written: %v", err)
	}
}

// A record that is corrupt but no incident by itself is audited as one.
func TestCorruptRecordIsAuditedAsIncident(t *testing.T) {
	r := newRig(t)
	raw, second := encode(t, request(t, 0, 0x5a)), encode(t, request(t, 0, 0x5b))
	mustComplete(t, r, raw)
	if err := r.store.Put(statePath(sha256.Sum256(raw)), []byte("garbage")); err != nil {
		t.Fatal(err)
	}
	for _, q := range [][]byte{raw, second} { // stored and new
		_, err := r.b.Submit(t.Context(), q)
		if !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrIncident) {
			t.Fatalf("Submit: %v", err)
		}
		if ev := r.audit(); ev[len(ev)-1] != EventIncident {
			t.Errorf("last audit event %d", ev[len(ev)-1])
		}
	}
}

// A completed operation returns exactly the attestation it refers to.
func TestChangedAttestationIsNotReturned(t *testing.T) {
	r := newRig(t)
	raw := encode(t, request(t, 0, 0x5a))
	res := mustComplete(t, r, raw)
	other := mustComplete(t, r, encode(t, request(t, 1, 0x5b)))
	for name, b := range map[string][]byte{"another valid one": other.Attestation, "one byte": append(bytes.Clone(res.Attestation[:len(res.Attestation)-1]), res.Attestation[len(res.Attestation)-1]^1)} {
		if err := r.store.Put(attestPath(res.Ref), b); err != nil {
			t.Fatal(err)
		}
		if got, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCorrupt) || got.Attestation != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Only the grant whose own audit record landed allows a launch. The second
// grant, killed before its record, reuses parts of the first, confirmed one.
func TestUnconfirmedGrantBorrowsNoConfirmation(t *testing.T) {
	fresh := func(vm, n byte) codec.NodeLaunch {
		return codec.NodeLaunch{Node: uid(0x20 + vm), Incarnation: uid(0xb0 + n), Launch: uid(0xc0 + n)}
	}
	auth := func(h byte) record.Artifact {
		return record.Artifact{Kind: 6, ID: uid(0x77), Length: 512, SHA256: hashOf(h)}
	}
	for name, second := range map[string]struct {
		vm     byte
		launch codec.NodeLaunch
		auth   record.Artifact
	}{
		"authorization reused": {0, fresh(0, 1), auth(1)},
		"launch reused":        {0, fresh(0, 0), auth(2)},
		"both, on another VM":  {1, fresh(1, 0), auth(1)},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			mustComplete(t, r, encode(t, request(t, 0, 0x5a)))
			mustComplete(t, r, encode(t, request(t, 1, 0x5b)))
			if err := r.b.AuthorizeRecoveryLaunch(t.Context(), uid(0x10), fresh(0, 0), auth(1)); err != nil {
				t.Fatal(err)
			}
			if err := r.b.CheckLaunch(uid(0x10), fresh(0, 0)); err != nil {
				t.Fatalf("confirmed grant: %v", err)
			}
			r.store.CrashAfter(1)
			vm := uid(0x10 + second.vm)
			if err := r.b.grantAgain(vm, second.launch, second.auth); !errors.Is(err, ErrCrashed) {
				t.Fatal(err)
			}
			r.restart()
			if err := r.b.CheckLaunch(vm, second.launch); !errors.Is(err, ErrInhibited) {
				t.Errorf("unconfirmed: %v", err)
			}
			if err := r.b.AuthorizeRecoveryLaunch(t.Context(), vm, second.launch, second.auth); !errors.Is(err, ErrConflict) {
				t.Errorf("granted once more: %v", err)
			}
			if err := r.b.grantAgain(vm, second.launch, second.auth); err != nil {
				t.Fatal(err)
			}
			if err := r.b.CheckLaunch(vm, second.launch); err != nil {
				t.Errorf("authorized again: %v", err)
			}
			if second.vm != 0 {
				return
			}
			// The newer grant replaced the first, also under its authorization.
			for _, l := range []codec.NodeLaunch{fresh(0, 0), {Node: uid(0x20), Incarnation: uid(0xbf), Launch: second.launch.Launch}} {
				if err := r.b.CheckLaunch(vm, l); l != second.launch && !errors.Is(err, ErrInhibited) {
					t.Errorf("launch %v: %v", l, err)
				}
			}
		})
	}
}

// The confirmation of an earlier grant says nothing about a later one that
// was killed before its own audit record, even under the same names.
func TestEarlierConfirmationIsNotReused(t *testing.T) {
	launch := func(inc, l byte) codec.NodeLaunch {
		return codec.NodeLaunch{Node: uid(0x20), Incarnation: uid(inc), Launch: uid(l)}
	}
	auth := record.Artifact{Kind: 6, ID: uid(0x77), Length: 512, SHA256: hashOf(1)}
	a, b := launch(0xb0, 0xc0), launch(0xb1, 0xc1)
	for name, c := range map[string]struct {
		grants []codec.NodeLaunch
		killed []bool
	}{
		"other incarnation":  {[]codec.NodeLaunch{a, launch(0xb1, 0xc0)}, []bool{false, true}},
		"after another one":  {[]codec.NodeLaunch{a, b, a}, []bool{false, false, true}},
		"after a killed one": {[]codec.NodeLaunch{a, b, a}, []bool{false, true, true}},
		"the same once more": {[]codec.NodeLaunch{a, a}, []bool{false, true}},
	} {
		grants := c.grants
		r := newRig(t)
		mustComplete(t, r, encode(t, request(t, 0, 0x5a)))
		last := len(grants) - 1
		for i, l := range grants {
			if c.killed[i] {
				r.store.CrashAfter(1)
			}
			if err := r.b.grantAgain(uid(0x10), l, auth); (err != nil) != c.killed[i] {
				t.Fatal(err)
			}
			if c.killed[i] {
				r.restart()
			}
		}
		if err := r.b.CheckLaunch(uid(0x10), grants[last]); !errors.Is(err, ErrInhibited) {
			t.Errorf("%s, unconfirmed: %v", name, err)
		}
		if err := r.b.grantAgain(uid(0x10), grants[last], auth); err != nil {
			t.Fatal(err)
		}
		if err := r.b.CheckLaunch(uid(0x10), grants[last]); err != nil {
			t.Errorf("%s, authorized again: %v", name, err)
		}
	}
}
