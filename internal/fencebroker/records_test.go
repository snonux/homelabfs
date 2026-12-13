package fencebroker

import (
	"errors"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func completedState() opState {
	return opState{Request: hashOf(1), Step: StepCompleted, Attempts: 2, Started: record.Time{Seconds: 5},
		GuardRevision: 3, Ordinal: 9, HostBoot: hostBoot, BrokerBoot: boot,
		Stopped: record.Time{Seconds: 6}, Observed: record.Time{Seconds: 7, Nanoseconds: 1}, Attestation: hashOf(2)}
}

func fixtureTombstone() tombstone {
	return tombstone{Guard: guardID(uid(0x10)), VM: uid(0x10), Revision: 2,
		Revoked:  []revocation{{Launch: oldLaunch(0), Request: hashOf(3)}},
		Recovery: &recoveryGrant{Launch: oldLaunch(1), Authorization: record.Artifact{Kind: 6, ID: uid(1), Length: 1, SHA256: hashOf(4)}}}
}

func TestRecordsRoundTrip(t *testing.T) {
	for _, st := range []opState{
		completedState(),
		{Request: hashOf(1), Step: StepAccepted, Started: record.Time{Seconds: 5}},
		{Request: hashOf(1), Step: StepUnknown, GuardRevision: 1, Reason: "budget"},
	} {
		b, err := encodeState(st)
		if err != nil {
			t.Fatal(err)
		}
		got, err := decodeState(b)
		if err != nil || !reflect.DeepEqual(got, st) {
			t.Fatalf("state %+v -> %+v %v", st, got, err)
		}
	}
	tb, err := encodeTombstone(fixtureTombstone())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := decodeTombstone(tb); err != nil || !reflect.DeepEqual(got, fixtureTombstone()) {
		t.Fatalf("tombstone %+v %v", got, err)
	}
	a := AuditRecord{Sequence: 1, Event: EventUnknown, Request: hashOf(1), VM: uid(0x10), Attempts: 3, Detail: "x"}
	ab, err := encodeAudit(a)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := decodeAudit(ab); err != nil || got != a {
		t.Fatalf("audit %+v %v", got, err)
	}
	if n, err := decodeOrdinal(encodeOrdinal(7)); err != nil || n != 7 {
		t.Fatalf("ordinal %d %v", n, err)
	}
}

// Decoders are strict: framing, CRC, trailing bytes and field invariants.
func TestRecordsRejectMalformed(t *testing.T) {
	good, _ := encodeState(completedState())
	flip := func(i int) []byte { b := append([]byte(nil), good...); b[i] ^= 1; return b }
	for name, b := range map[string][]byte{
		"magic":    flip(0),
		"version":  flip(9),
		"length":   flip(13),
		"payload":  flip(20),
		"crc":      flip(len(good) - 1),
		"trailing": append(append([]byte(nil), good...), 0),
		"short":    good[:10],
	} {
		if _, err := decodeState(b); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := decodeTombstone(good); !errors.Is(err, ErrCorrupt) {
		t.Errorf("state bytes decoded as a tombstone: %v", err)
	}
	if _, err := decodeOrdinal(encodeOrdinal(0)); !errors.Is(err, ErrCorrupt) {
		t.Errorf("ordinal 0: %v", err)
	}
}

// Encoders refuse records that break the step and guard invariants.
func TestRecordsRejectInvalidFields(t *testing.T) {
	bad := map[string]opState{}
	s := completedState()
	s.Attestation = record.Hash{}
	bad["completed without attestation"] = s
	s = completedState()
	s.Step = StepStopping
	bad["stopping with observation"] = s
	s = completedState()
	s.Attempts = Attempts + 1
	bad["four attempts"] = s
	bad["guarded without revision"] = opState{Request: hashOf(1), Step: StepGuarded}
	bad["unknown without reason"] = opState{Request: hashOf(1), Step: StepUnknown, GuardRevision: 1}
	bad["reason outside unknown"] = opState{Request: hashOf(1), Step: StepAccepted, Reason: "x"}
	bad["step 7"] = opState{Request: hashOf(1), Step: 7}
	for name, st := range bad {
		if _, err := encodeState(st); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s encoded: %v", name, err)
		}
	}
	tbad := map[string]func(*tombstone){
		"foreign guard id": func(t *tombstone) { t.Guard = uid(9) },
		"revision 0":       func(t *tombstone) { t.Revision = 0 },
		"no revocation":    func(t *tombstone) { t.Revoked = nil },
		"duplicate incarnation": func(t *tombstone) {
			t.Revoked = append(t.Revoked, revocation{Launch: oldLaunch(0), Request: hashOf(5)})
		},
		"recovery is revoked": func(t *tombstone) { t.Recovery.Launch = oldLaunch(0) },
		"recovery auth kind":  func(t *tombstone) { t.Recovery.Authorization.Kind = 5 },
	}
	for name, mut := range tbad {
		tb := fixtureTombstone()
		g := *tb.Recovery
		tb.Recovery = &g
		mut(&tb)
		if _, err := encodeTombstone(tb); !errors.Is(err, ErrCorrupt) {
			t.Errorf("tombstone %s encoded: %v", name, err)
		}
	}
}
