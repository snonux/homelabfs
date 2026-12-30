package fencebroker

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Reader is the read half of Store: what a consumer of the broker's records
// needs. It grants no way to write. It lists, because one record alone does
// not show that another was lost or put back to an older version.
type Reader interface {
	Get(name string) ([]byte, error)
	List(prefix string) ([]string, error)
}

// vmRecords is everything the store says about one VM, cross-checked.
type vmRecords struct {
	guard  tombstone
	raw    []byte // exact tombstone bytes
	exists bool
	ops    []stored // of every VM
	audits []AuditRecord
	signed map[record.Hash]bool // requests with a stored attestation
}

// checkVM reads every record and refuses when they contradict each other
// about vm: a manual incident, or corrupt when a record does not belong to
// its path. The broker writes state before its audit record and the tombstone
// before the state that relies on it, so a kill leaves the later record
// missing, never the earlier. Reading in the opposite order keeps that true
// for a reader without the inhibition lock.
func checkVM(s Reader, vm record.UUID) (v vmRecords, err error) {
	if v.audits, err = readAudits(s); err != nil {
		return v, err
	}
	signed, damaged, err := readSigned(s)
	if err != nil {
		return v, err
	}
	v.signed = signed
	if v.ops, err = readOperations(s); err != nil {
		return v, err
	}
	if err := v.checkDamaged(vm, damaged); err != nil {
		return v, err
	}
	if v.guard, v.raw, v.exists, err = readTombstone(s, vm); err != nil {
		return v, err
	}
	if err := v.checkAudited(vm); err != nil {
		return v, err
	}
	return v, v.checkGuarded(s, vm)
}

// checkDamaged refuses vm for a damaged proof that may be about it. If a COMPLETED operation names the file, it is about the
// guest of that one, whose state cannot be behind it: no other guest depends on these bytes. If none does, or those of two
// guests do, so that one state is wrong, it may be the proof of any guest whose state is behind, and all are refused.
func (v vmRecords) checkDamaged(vm record.UUID, damaged []string) error {
	for _, name := range damaged {
		guests := map[record.UUID]bool{}
		for _, op := range v.ops {
			if op.state.Step == StepCompleted && attestPath(op.state.Attestation) == name {
				guests[op.req.Target.VM] = true
			}
		}
		if len(guests) != 1 || guests[vm] {
			return damagedProof(name)
		}
	}
	return nil
}

// checkAudited proves that no state and no tombstone is behind the audit.
func (v vmRecords) checkAudited(vm record.UUID) error {
	grants := uint64(0)
	for _, a := range v.audits {
		if a.VM != vm || a.Event == EventRefused || a.Event == EventIncident || a.Event == EventStarted {
			continue // none presumes a stored operation
		}
		i := slices.IndexFunc(v.ops, func(op stored) bool { return op.digest == a.Request })
		unguarded := a.Event == EventAccepted || a.Event == EventUnknown && i >= 0 && v.ops[i].state.GuardRevision == 0
		if !unguarded && !v.exists {
			return fmt.Errorf("%w: VM %v was guarded (audit %d) but has no tombstone", ErrIncident, vm, a.Sequence)
		}
		if a.Event == EventRecoveryLaunch {
			grants++
			continue
		}
		if i < 0 || !v.ops[i].state.reached(a) {
			return fmt.Errorf("%w: operation %x is behind audit %d", ErrIncident, a.Request[:8], a.Sequence)
		}
	}
	// Every revision is one revocation or one recovery grant.
	if v.exists && v.guard.Revision < uint64(len(v.guard.Revoked))+grants {
		return fmt.Errorf("%w: tombstone of VM %v at revision %d misses a recovery grant", ErrIncident, vm, v.guard.Revision)
	}
	return nil
}

// reached reports whether the state is at least where the audit record saw
// it. A missing state is the zero step.
func (s opState) reached(a AuditRecord) bool {
	step := StepAccepted
	switch a.Event {
	case EventGuarded:
		if s.Step == StepUnknown && s.GuardRevision == 0 {
			return false // ended without a tombstone
		}
		step = StepGuarded
	case EventStopSignalled, EventStopFailed:
		step = StepStopping
	case EventProofGivenUp:
		return s.Step == StepUnknown && s.GuardRevision > 0
	case EventCompleted, EventUnknown:
		// The terminal steps differ; one never becomes the other.
		return s.Step == StepCompleted && a.Event == EventCompleted || s.Step == StepUnknown && a.Event == EventUnknown
	}
	return s.Step >= step && s.Attempts >= a.Attempts
}

// checkGuarded proves that the tombstone and the operations agree.
func (v vmRecords) checkGuarded(s Reader, vm record.UUID) error {
	for _, op := range v.ops {
		if op.req.Target.VM != vm {
			continue
		}
		if v.signed[op.digest] && op.state.Step != StepObserved && op.state.Step != StepCompleted {
			return fmt.Errorf("%w: operation %x is behind its attestation", ErrIncident, op.digest[:8])
		}
		if op.state.GuardRevision == 0 {
			continue
		}
		if !v.exists {
			return fmt.Errorf("%w: VM %v has guarded operations but no tombstone", ErrIncident, vm)
		}
		if op.state.GuardRevision > v.guard.Revision || !v.guard.revokes(op.req.Target.Launch) {
			return fmt.Errorf("%w: tombstone of VM %v at revision %d, operation %x holds %d",
				ErrIncident, vm, v.guard.Revision, op.digest[:8], op.state.GuardRevision)
		}
	}
	for _, r := range v.guard.Revoked {
		op, err := readOperation(s, r.Request)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if err != nil || op.state.Step == 0 || op.state.Step == StepUnknown && op.state.GuardRevision == 0 || op.req.Target.VM != vm || op.req.Target.Launch != r.Launch {
			return fmt.Errorf("%w: tombstone of VM %v names operation %x, whose record is missing or differs", ErrIncident, vm, r.Request[:8])
		}
	}
	return nil
}

// open returns the VM's open operation, if any.
func (v vmRecords) open(vm record.UUID) (stored, bool) {
	i := slices.IndexFunc(v.ops, func(op stored) bool { return op.req.Target.VM == vm && op.open })
	if i < 0 {
		return stored{}, false
	}
	return v.ops[i], true
}

// granted reports whether l is the recorded recovery launch. A grant whose
// audit record never landed was not confirmed to anyone and allows nothing.
// Only the VM's newest grant record counts, and only for the grant with its
// number: the same launch may have been granted before under the same names.
func (v vmRecords) granted(vm record.UUID, l codec.NodeLaunch) bool {
	g := v.guard.Recovery
	if g == nil || g.Launch != l {
		return false
	}
	for _, a := range slices.Backward(v.audits) {
		if a.Event == EventRecoveryLaunch && a.VM == vm {
			return a.Request == g.Authorization.SHA256 && a.Detail == v.guard.grantDetail()
		}
	}
	return false
}

// grantDetail is the audit detail of the standing recovery grant. Every
// revision is one revocation or one grant, so the difference is the number of
// the grant, which later revocations do not change.
func (t tombstone) grantDetail() string {
	return fmt.Sprintf("grant %d", t.Revision-uint64(len(t.Revoked))) + grantedLaunchDetail(t.Recovery.Launch)
}

func grantedLaunchDetail(l codec.NodeLaunch) string {
	return fmt.Sprintf(" launch %v incarnation %v", l.Launch, l.Incarnation)
}

// sharesGrantedIdentity reports whether the detail of a grant names the launch UUID or the incarnation of l.
func sharesGrantedIdentity(detail string, l codec.NodeLaunch) bool {
	return strings.Contains(detail, fmt.Sprintf(" launch %v incarnation ", l.Launch)) || strings.HasSuffix(detail, fmt.Sprintf(" incarnation %v", l.Incarnation))
}

// readTombstone returns the VM's tombstone, its exact bytes and whether it
// exists. A corrupt one, or one of another VM, is also an incident.
func readTombstone(s Reader, vm record.UUID) (tombstone, []byte, bool, error) {
	raw, err := s.Get(guardPath(vm))
	if errors.Is(err, ErrNotFound) {
		return tombstone{}, nil, false, nil
	}
	if err != nil {
		return tombstone{}, nil, false, err
	}
	t, err := decodeTombstone(raw)
	if err == nil && t.VM != vm {
		err = fmt.Errorf("%w: tombstone of VM %v stored for %v", ErrCorrupt, t.VM, vm)
	}
	if err != nil {
		return tombstone{}, nil, false, fmt.Errorf("%w: tombstone of VM %v: %w", ErrIncident, vm, err)
	}
	return t, raw, true, nil
}

// readState returns the state of operation d, or ErrNotFound.
func readState(s Reader, d record.Hash) (opState, error) {
	raw, err := s.Get(statePath(d))
	if err != nil {
		return opState{}, err
	}
	st, err := decodeState(raw)
	if err == nil && st.Request != d {
		err = fmt.Errorf("%w: state of request %x stored for %x", ErrCorrupt, st.Request[:8], d[:8])
	}
	return st, err
}

// readOperation returns operation d, or ErrNotFound without its request. An
// operation without a state is open at step zero: a kill between the two
// writes, unless another record says that the state existed.
func readOperation(s Reader, d record.Hash) (stored, error) {
	raw, err := s.Get(requestPath(d))
	if err != nil {
		return stored{}, err
	}
	if sha256.Sum256(raw) != d {
		return stored{}, fmt.Errorf("%w: stored request differs from its digest %x", ErrCorrupt, d[:8])
	}
	req, err := decodeRequest(raw)
	if err != nil {
		return stored{}, fmt.Errorf("%w: stored request %x: %v", ErrCorrupt, d[:8], err)
	}
	st, err := readState(s, d)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return stored{}, err
	}
	return stored{digest: d, req: req, state: st, open: !st.Step.terminal()}, nil
}

// readOperations lists every durable operation. A state without its request
// is an incident.
func readOperations(s Reader) ([]stored, error) {
	names, err := s.List("ops/")
	if err != nil {
		return nil, err
	}
	var out []stored
	for _, name := range names {
		dir, _, _ := strings.Cut(strings.TrimPrefix(name, "ops/"), "/")
		d, ok := requestDigestOf("ops/" + dir + "/request.bin")
		if !ok || name != requestPath(d) && name != statePath(d) {
			return nil, fmt.Errorf("%w: unknown record %q", ErrCorrupt, name)
		}
		if name == statePath(d) {
			if !slices.Contains(names, requestPath(d)) {
				return nil, fmt.Errorf("%w: %s has no request", ErrIncident, name)
			}
			continue
		}
		op, err := readOperation(s, d)
		if err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	return out, nil
}

// auditNames returns the names of the audit records, which must be numbered
// from 1 without a gap. A lost newest record cannot be noticed here.
func auditNames(s Reader) ([]string, error) {
	names, err := s.List("audit/")
	if err != nil {
		return nil, err
	}
	if n := len(names); n > 0 && names[n-1] != auditPath(uint64(n)) {
		return nil, fmt.Errorf("%w: %d audit records end at %s", ErrIncident, n, names[n-1])
	}
	return names, nil
}

func readAudits(s Reader) ([]AuditRecord, error) {
	names, err := auditNames(s)
	if err != nil {
		return nil, err
	}
	out := make([]AuditRecord, 0, len(names))
	for i, n := range names {
		raw, err := s.Get(n)
		if err != nil {
			return nil, err
		}
		a, err := decodeAudit(raw)
		if err != nil {
			return nil, err
		}
		if a.Sequence != uint64(i)+1 {
			return nil, fmt.Errorf("%w: audit record %d stored as %s", ErrCorrupt, a.Sequence, n)
		}
		out = append(out, a)
	}
	return out, nil
}

// readOrdinal returns the last allocated ordinal, which no stored operation
// may exceed: it is written before the state that uses it.
func readOrdinal(s Reader, ops []stored) (n uint64, err error) {
	raw, err := s.Get(ordinalPath)
	switch {
	case err == nil:
		if n, err = decodeOrdinal(raw); err != nil {
			return 0, err
		}
	case !errors.Is(err, ErrNotFound):
		return 0, err
	}
	for _, op := range ops {
		if op.state.Ordinal > n {
			return 0, fmt.Errorf("%w: ordinal %d is behind operation %x with %d", ErrIncident, n, op.digest[:8], op.state.Ordinal)
		}
	}
	return n, nil
}

// readSigned returns the requests that have a stored attestation, and the names of the damaged ones. A kill can
// leave one whose completion never reached the audit. Bytes that are not those of their name are
// damaged. Other whole bytes stored there (an attestation set of the takeover side) say nothing here.
func readSigned(s Reader) (out map[record.Hash]bool, damaged []string, err error) {
	names, err := s.List("attest/")
	if err != nil {
		return nil, nil, err
	}
	out = map[record.Hash]bool{}
	for _, n := range names {
		raw, err := s.Get(n)
		if err != nil {
			return nil, nil, err
		}
		if n != attestPath(sha256.Sum256(raw)) {
			damaged = append(damaged, n)
			continue
		}
		for _, form := range []uint8{codec.Form1, codec.Form2} {
			if a, err := codec.DecodeAttestation(raw, form); err == nil {
				out[sha256.Sum256(a.Body.Request)] = true
			}
		}
	}
	return out, damaged, nil
}

// ErrDamagedProof: the bytes of a stored proof do not match its name. It is an ErrCorrupt that
// is never recorded: the name says which bytes were there, so the same file can be put back, and an incident beside it
// would cost the answers about a guest for good.
const ErrDamagedProof = constError("damaged proof")

type damagedProof string // the name of the file

func (d damagedProof) Error() string {
	return fmt.Sprintf("%v: the bytes of the proof %s are damaged", ErrCorrupt, string(d))
}
func (d damagedProof) Unwrap() []error { return []error{ErrCorrupt, ErrDamagedProof} }

// readAttestation returns the exact bytes a completed operation refers to.
func readAttestation(s Reader, d, ref record.Hash) ([]byte, error) {
	att, err := s.Get(attestPath(ref))
	if errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("%w: attestation of completed operation %x is missing", ErrIncident, d[:8])
	}
	if err != nil {
		return nil, err
	}
	if h := sha256.Sum256(att); !bytes.Equal(h[:], ref[:]) {
		return nil, fmt.Errorf("%w: stored attestation differs from its reference", ErrCorrupt)
	}
	return att, nil
}
