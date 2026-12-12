package memory

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// holding is M's owned copy of one grant's frames plus one accepted
// Memory-pool lease per emitted phase.
type holding struct {
	grantRef, fragmentRef record.NormalRef
	grant                 record.NormalGrant
	fragment              []byte
	dependencies          map[record.NormalRef][]byte
	phase                 Phase
	accepted              []Acceptance
	leases                []*admission.Lease
	bytes                 uint64

	choiceRef           record.NormalRef
	choice              []byte
	outcome             uint8
	result, selection   []byte
	resultRef, selected record.NormalRef
}

func (h *holding) snapshot() Holding {
	s := Holding{Grant: h.grantRef, Slot: h.grant.Slot, Origin: h.grant.OriginLaunch, Phase: h.phase, Outcome: h.outcome, Bytes: h.bytes}
	if h.phase == ResultAccepted {
		s.Selected = record.SelectedRef{Slot: h.grant.Slot, Certificate: h.selected}
	}
	for _, a := range h.accepted {
		s.Accepted = append(s.Accepted, Acceptance{a.Ref, bytes.Clone(a.Frame)})
	}
	return s
}

// obligation names one phase of one grant; it is at most 66 bytes.
func obligation(grant record.NormalRef, phase Phase) string {
	return fmt.Sprintf("%s/%d", hex.EncodeToString(grant.SHA256[:]), phase)
}

// emit reserves credits for owned bytes, binds the lease to its obligation and
// only then allocates a stream position and encodes the acceptance. A refused
// reservation or Accept therefore never burns a position; an encode failure
// releases the accepted lease, since no receipt for it was emitted.
func (r *Recipient) emit(h *holding, phase Phase, owned, dependencies uint64, a record.MemoryAcceptance) (Acceptance, *admission.Lease, error) {
	lease, err := r.budget.Reserve(admission.Request{
		Peer:   hex.EncodeToString(h.grant.OriginLaunch.Node[:]),
		Volume: hex.EncodeToString(h.grant.Origin.Volume[:]),
		Class:  admission.Memory,
		Cost:   admission.Resources{Bytes: owned + dependencies, Operations: 1, OwnerRAM: owned, Dependencies: dependencies},
	})
	if err != nil {
		if errors.Is(err, admission.ErrCapacity) {
			return Acceptance{}, nil, fmt.Errorf("%w: %w", ErrCapacity, err)
		}
		return Acceptance{}, nil, err
	}
	key := obligation(h.grantRef, phase)
	if err := lease.Accept(key); err != nil {
		_ = lease.Release()
		return Acceptance{}, nil, err
	}
	out, err := r.encode(h, phase, a)
	if err != nil {
		if released := r.unemit(lease, key); released != nil {
			return Acceptance{}, nil, errors.Join(err, released)
		}
		return Acceptance{}, nil, err
	}
	return out, lease, nil
}

func (r *Recipient) encode(h *holding, phase Phase, a record.MemoryAcceptance) (Acceptance, error) {
	s, seq, err := r.cfg.Stream.Next(h.grant.Origin, r.cfg.Self)
	if err != nil {
		return Acceptance{}, err
	}
	if s.Origin != r.cfg.Self.Node || !sameHistory(s, h.grant.Origin) {
		return Acceptance{}, fmt.Errorf("memory: allocator returned a foreign stream")
	}
	a.Grant, a.Slot, a.Origin, a.Recipient, a.Phase = h.grantRef, h.grant.Slot, h.grant.Origin, r.cfg.Self, uint8(phase)
	a.Dependencies = []record.NormalRef{a.Target}
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: seq, Operation: h.grant.Operation, Creator: r.cfg.Self, Observed: r.now(), Payload: a})
	if err != nil {
		return Acceptance{}, err
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		return Acceptance{}, err
	}
	return Acceptance{ref, raw}, nil
}

func (h *holding) record(phase Phase, a Acceptance, lease *admission.Lease, owned uint64) Acceptance {
	h.phase = phase
	h.accepted = append(h.accepted, a)
	h.leases = append(h.leases, lease)
	h.bytes += owned
	return Acceptance{a.Ref, bytes.Clone(a.Frame)}
}

func sameHistory(a, b record.OriginStream) bool {
	return a.Cluster == b.Cluster && a.Volume == b.Volume && a.Generation == b.Generation && a.Configuration == b.Configuration && a.Epoch == b.Epoch
}

func sameResult(a, b record.GrantResult) bool {
	return a.Code == b.Code && a.AcceptedBytes == b.AcceptedBytes && slices.Equal(a.Objects, b.Objects) && bytes.Equal(a.Data, b.Data)
}

// checkDurable binds O's Durable assertion to target: it must name O's stream
// and a synced prefix through at least target's position. This is structural
// only; authenticating the assertion is the session's job, not M's.
func checkDurable(d record.Durable, stream record.OriginStream, target record.NormalRef) error {
	if d.Stream != stream || d.Last.Stream != stream || d.Last.Sequence != d.Through || d.Through < target.Sequence || (d.Through == target.Sequence && d.Last != target) {
		return fmt.Errorf("%w: durable assertion does not cover the frame", ErrInvalid)
	}
	return nil
}

// decode returns the exact record and identity of owned frame bytes.
func decode(raw []byte) (record.NormalRecord, record.NormalRef, error) {
	rec, err := record.DecodeNormal(raw)
	if err != nil {
		return rec, record.NormalRef{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		return rec, ref, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return rec, ref, nil
}
