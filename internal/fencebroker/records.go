package fencebroker

import (
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Step is the durable step of one stop operation.
type Step uint8

const (
	// StepAccepted: the exact request is stored; nothing else happened.
	StepAccepted Step = iota + 1
	// StepGuarded: the tombstone revoking the launch is durable.
	StepGuarded
	// StepStopping: a stop was (perhaps) signalled; Attempts counts them.
	StepStopping
	// StepObserved: positive completion observed; ordinal allocated.
	StepObserved
	// StepCompleted: the signed attestation is stored.
	StepCompleted
	// StepUnknown: the budget ended without positive completion, or the look before the
	// proof refused. With guard revision 0 the launch was not revoked and nothing sent.
	StepUnknown
)

func (s Step) String() string {
	switch s {
	case 0:
		return "no step stored"
	case StepAccepted:
		return "ACCEPTED"
	case StepGuarded:
		return "GUARDED"
	case StepStopping:
		return "STOPPING"
	case StepObserved:
		return "OBSERVED"
	case StepCompleted:
		return "COMPLETED"
	case StepUnknown:
		return "UNKNOWN"
	}
	return fmt.Sprintf("step %d", uint8(s))
}

func (s Step) terminal() bool { return s == StepCompleted || s == StepUnknown }

const maxReason = 256

// opState is the ops/<request sha256 hex>/state record.
type opState struct {
	Request              record.Hash
	Step                 Step
	Attempts             uint8
	Started              record.Time
	GuardRevision        uint64
	Ordinal              uint64
	HostBoot, BrokerBoot record.UUID
	Stopped, Observed    record.Time
	Attestation          record.Hash
	Reason               string
}

func (s opState) observedFieldsZero() bool {
	return s.Ordinal == 0 && !s.HostBoot.Valid() && !s.BrokerBoot.Valid() &&
		s.Stopped == (record.Time{}) && s.Observed == (record.Time{})
}

func (s opState) valid() bool {
	if s.Request == (record.Hash{}) || !validTime(s.Started) || !validTime(s.Stopped) || !validTime(s.Observed) ||
		s.Attempts > Attempts || len(s.Reason) > maxReason || (s.Reason != "") != (s.Step == StepUnknown) ||
		(s.Attestation != record.Hash{}) != (s.Step == StepCompleted) {
		return false
	}
	switch s.Step {
	case StepAccepted:
		return s.Attempts == 0 && s.GuardRevision == 0 && s.observedFieldsZero()
	case StepGuarded:
		return s.Attempts == 0 && s.GuardRevision > 0 && s.observedFieldsZero()
	case StepStopping:
		return s.Attempts > 0 && s.GuardRevision > 0 && s.observedFieldsZero()
	case StepUnknown:
		return (s.Attempts == 0 || s.GuardRevision > 0) && s.observedFieldsZero()
	case StepObserved, StepCompleted:
		return s.Attempts > 0 && s.GuardRevision > 0 && s.Ordinal > 0 && s.HostBoot.Valid() && s.BrokerBoot.Valid()
	}
	return false
}

func encodeState(s opState) ([]byte, error) {
	if !s.valid() {
		return nil, fmt.Errorf("%w: invalid operation state", ErrCorrupt)
	}
	w := &writer{}
	w.hash(s.Request)
	w.u8(uint8(s.Step))
	w.u8(s.Attempts)
	w.time(s.Started)
	w.u64(s.GuardRevision)
	w.u64(s.Ordinal)
	w.uuid(s.HostBoot)
	w.uuid(s.BrokerBoot)
	w.time(s.Stopped)
	w.time(s.Observed)
	w.hash(s.Attestation)
	w.blob([]byte(s.Reason))
	return frame(magicState, w.b), nil
}

func decodeState(b []byte) (opState, error) {
	p, err := unframe(magicState, b)
	if err != nil {
		return opState{}, err
	}
	r := &reader{b: p}
	s := opState{Request: r.hash(), Step: Step(r.u8()), Attempts: r.u8(), Started: r.time(),
		GuardRevision: r.u64(), Ordinal: r.u64(), HostBoot: r.uuid(), BrokerBoot: r.uuid(),
		Stopped: r.time(), Observed: r.time(), Attestation: r.hash()}
	s.Reason = string(r.blob(maxReason))
	if !r.done() || !s.valid() {
		return opState{}, fmt.Errorf("%w: operation state", ErrCorrupt)
	}
	return s, nil
}

// revocation is one launch a stop request revoked for good.
type revocation struct {
	Launch  codec.NodeLaunch
	Request record.Hash
}

// recoveryGrant is the one explicitly authorized fresh recovery launch.
type recoveryGrant struct {
	Launch        codec.NodeLaunch
	Authorization record.Artifact
}

const maxRevoked = 1024

// tombstone is the guard/<vm uuid> restart-inhibition record.
type tombstone struct {
	Guard, VM record.UUID
	Revision  uint64
	Revoked   []revocation
	Recovery  *recoveryGrant
}

func guardID(vm record.UUID) record.UUID { return codec.GuardID(vm) }

// revokes reports whether l is a revoked launch or reuses a revoked
// incarnation or launch identity.
func (t tombstone) revokes(l codec.NodeLaunch) bool {
	for _, r := range t.Revoked {
		if r.Launch == l || r.Launch.Incarnation == l.Incarnation || r.Launch.Launch == l.Launch {
			return true
		}
	}
	return false
}

func (t tombstone) valid() bool {
	if t.Guard != guardID(t.VM) || !t.VM.Valid() || t.Revision == 0 || len(t.Revoked) == 0 || len(t.Revoked) > maxRevoked {
		return false
	}
	for i, r := range t.Revoked {
		if !validLaunch(r.Launch) || r.Request == (record.Hash{}) || (tombstone{Revoked: t.Revoked[:i]}).revokes(r.Launch) {
			return false
		}
	}
	if g := t.Recovery; g != nil {
		return validLaunch(g.Launch) && !t.revokes(g.Launch) && g.Authorization.Kind == 6 &&
			g.Authorization.ID.Valid() && g.Authorization.SHA256 != (record.Hash{})
	}
	return true
}

func encodeTombstone(t tombstone) ([]byte, error) {
	if !t.valid() {
		return nil, fmt.Errorf("%w: invalid tombstone", ErrCorrupt)
	}
	w := &writer{}
	w.uuid(t.Guard)
	w.uuid(t.VM)
	w.u64(t.Revision)
	w.u32(uint32(len(t.Revoked)))
	for _, r := range t.Revoked {
		w.launch(r.Launch)
		w.hash(r.Request)
	}
	if t.Recovery == nil {
		w.u8(0)
	} else {
		w.u8(1)
		w.launch(t.Recovery.Launch)
		w.artifact(t.Recovery.Authorization)
	}
	return frame(magicGuard, w.b), nil
}

func decodeTombstone(b []byte) (tombstone, error) {
	p, err := unframe(magicGuard, b)
	if err != nil {
		return tombstone{}, err
	}
	r := &reader{b: p}
	t := tombstone{Guard: r.uuid(), VM: r.uuid(), Revision: r.u64()}
	n := r.count(maxRevoked, 80)
	for range n {
		t.Revoked = append(t.Revoked, revocation{Launch: r.launch(), Request: r.hash()})
	}
	switch r.u8() {
	case 0:
	case 1:
		t.Recovery = &recoveryGrant{Launch: r.launch(), Authorization: r.artifact()}
	default:
		r.bad = true
	}
	if !r.done() || !t.valid() {
		return tombstone{}, fmt.Errorf("%w: tombstone", ErrCorrupt)
	}
	return t, nil
}

// AuditEvent is the kind of one audit record.
type AuditEvent uint8

const (
	// EventAccepted: a request was stored as a new operation.
	EventAccepted AuditEvent = iota + 1
	// EventRefused: a request was refused before any durable action.
	EventRefused
	// EventGuarded: the tombstone revoking the launch is durable.
	EventGuarded
	// EventStopSignalled: a stop attempt is about to be sent.
	EventStopSignalled
	// EventStopFailed: a stop attempt failed or its reply was lost or late.
	EventStopFailed
	// EventCompleted: positive completion was attested.
	EventCompleted
	// EventUnknown: the operation ended UNKNOWN.
	EventUnknown
	// EventIncident: guard state is missing or inconsistent.
	EventIncident
	// EventRecoveryLaunch: a fresh recovery-only launch was authorized.
	EventRecoveryLaunch
	// EventProofGivenUp: a named person gave up the proof of an UNKNOWN stop.
	EventProofGivenUp
	// EventStarted: the launch guard is about to start a guest. Builds before it answer ErrNewer.
	EventStarted
	// EventStartedInTurn is EventStarted by a guard that starts no launch again once another one of its guest was started. So it says too that
	// every launch before it is over for good. An EventStarted does not: the guard that wrote it could start the one before
	// again. Builds before it answer ErrNewer, so no such guard comes behind it.
	EventStartedInTurn
)

const newestEvent = EventStartedInTurn

// isStart: the record has a Start.
func (e AuditEvent) isStart() bool { return e == EventStarted || e == EventStartedInTurn }

// Kernel is what the kernel of a machine says of itself: which machine it is, and in which boot. Both come from the running
// kernel, neither from a configuration or a clock.
type Kernel struct {
	Host record.Hash
	Boot record.UUID
}

func (k Kernel) valid() bool { return k.Host != record.Hash{} && k.Boot.Valid() }

// Start is one start of a guest: its launch, and the machine and boot in which it ran if it ran at all.
type Start struct {
	Launch codec.NodeLaunch
	Kernel Kernel
}

// AuditRecord is one audit/<sequence> record. Time is diagnostic. Start is only in a record of a start, which has no time: the
// guard asks nobody whether the clock is right, and a time in the future would keep broker-end from its work for good.
type AuditRecord struct {
	Sequence uint64
	Event    AuditEvent
	Request  record.Hash
	VM       record.UUID
	Attempts uint8
	Time     record.Time
	Detail   string
	Start    Start
}

func (a AuditRecord) validStart() bool {
	if !a.Event.isStart() {
		return a.Start == Start{}
	}
	return validLaunch(a.Start.Launch) && a.Start.Kernel.valid() && a.VM.Valid() &&
		a.Request == record.Hash{} && a.Attempts == 0 && a.Time == record.Time{} && a.Detail == ""
}

func (a AuditRecord) valid() bool {
	return a.Sequence > 0 && a.Event >= EventAccepted && a.Event <= newestEvent && a.validStart() &&
		a.Attempts <= Attempts && validTime(a.Time) && len(a.Detail) <= maxReason
}

func encodeAudit(a AuditRecord) ([]byte, error) {
	if !a.valid() {
		return nil, fmt.Errorf("%w: invalid audit record", ErrCorrupt)
	}
	w := &writer{}
	w.u64(a.Sequence)
	w.u8(uint8(a.Event))
	w.hash(a.Request)
	w.uuid(a.VM)
	w.u8(a.Attempts)
	w.time(a.Time)
	w.blob([]byte(a.Detail))
	if a.Event.isStart() {
		w.launch(a.Start.Launch)
		w.hash(a.Start.Kernel.Host)
		w.uuid(a.Start.Kernel.Boot)
	}
	return frame(magicAudit, w.b), nil
}

func decodeAudit(b []byte) (AuditRecord, error) {
	p, err := unframe(magicAudit, b)
	if err != nil {
		return AuditRecord{}, err
	}
	r := &reader{b: p}
	a := AuditRecord{Sequence: r.u64(), Event: AuditEvent(r.u8()), Request: r.hash(), VM: r.uuid(), Attempts: r.u8(), Time: r.time()}
	if !r.bad && a.Event > newestEvent { // what follows may have another layout
		return AuditRecord{}, fmt.Errorf("%w: audit record %d is of kind %d", ErrNewer, a.Sequence, a.Event)
	}
	a.Detail = string(r.blob(maxReason))
	if a.Event.isStart() {
		a.Start = Start{Launch: r.launch(), Kernel: Kernel{Host: r.hash(), Boot: r.uuid()}}
	}
	if !r.done() || !a.valid() {
		return AuditRecord{}, fmt.Errorf("%w: audit record", ErrCorrupt)
	}
	return a, nil
}

func encodeOrdinal(n uint64) []byte {
	w := &writer{}
	w.u64(n)
	return frame(magicOrdinal, w.b)
}

func decodeOrdinal(b []byte) (uint64, error) {
	p, err := unframe(magicOrdinal, b)
	if err != nil {
		return 0, err
	}
	r := &reader{b: p}
	n := r.u64()
	if !r.done() || n == 0 {
		return 0, fmt.Errorf("%w: ordinal", ErrCorrupt)
	}
	return n, nil
}

func wireTime(t time.Time) record.Time {
	return record.Time{Seconds: t.Unix(), Nanoseconds: uint32(t.Nanosecond())}
}

func goTime(t record.Time) time.Time { return time.Unix(t.Seconds, int64(t.Nanoseconds)) }
