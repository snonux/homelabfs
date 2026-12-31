package fencebroker

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Proof is what the records have about the end of the launch that was revoked last. A grant wants one of the last two.
type Proof uint8

const (
	// ProofMissing: only GiveUpProof lets the guest start again, or a new request about that launch that ends COMPLETED.
	ProofMissing Proof = iota
	// ProofGivenUp: a person did.
	ProofGivenUp
	// ProofThere: a stop is COMPLETED, or a later start proves it.
	ProofThere
)

// NextStart is what the records say about the next start of a guest that was fenced.
type NextStart struct {
	// Newest is the launch that the guard started last, or that was revoked last if no start is recorded. Who grants another one says that it is over.
	Newest codec.NodeLaunch
	// Revoked is the launch that was revoked last, and Proof what there is about its end.
	Revoked codec.NodeLaunch
	Proof   Proof
	// Unproven are all launches of the guest that were started and revoked without a proof of their end, beside Revoked. A grant loses the first look at
	// a proof of theirs too.
	Unproven []codec.NodeLaunch
	// Open is the open operation of the guest, zero without one. Until it ends the guard starts no launch.
	Open record.Hash
	// Granted is the launch of the standing grant, nil without a recorded one. Approval names what it was given for, and Started is the audit
	// record of its last start, zero if it never was started.
	Granted  *codec.NodeLaunch
	Approval record.Artifact
	Started  uint64
}

// NextStartOf reads that of vm, for whoever only looks. Nil is a guest that was never fenced: it starts without a grant. An error is one of the store,
// or records that contradict each other.
func NextStartOf(s Reader, vm record.UUID) (*NextStart, error) {
	v, err := checkVM(s, vm)
	if err != nil || !v.exists {
		return nil, err
	}
	last := v.guard.last()
	n := &NextStart{Newest: last.Launch, Revoked: last.Launch}
	switch {
	case v.proven(last.Launch) || v.endedByStart(codec.Target{VM: vm, Launch: last.Launch}):
		n.Proof = ProofThere
	case v.givenUp(last):
		n.Proof = ProofGivenUp
	}
	if g := v.guard.Recovery; g != nil && v.granted(vm, g.Launch) {
		n.Granted, n.Approval = &g.Launch, g.Authorization
	}
	if op, ok := v.open(vm); ok {
		n.Open = op.digest
	}
	for _, r := range v.guard.Revoked {
		t := codec.Target{VM: vm, Launch: r.Launch}
		if _, err := v.startOf(t); err == nil && r.Launch != last.Launch && !slices.Contains(n.Unproven, r.Launch) && !v.proven(r.Launch) && !v.givenUp(r) && !v.endedByStart(t) {
			n.Unproven = append(n.Unproven, r.Launch)
		}
	}
	for _, a := range v.audits {
		if !a.Event.isStart() || a.VM != vm {
			continue
		}
		n.Newest = a.Start.Launch
		if n.Granted != nil && a.Start.Launch == *n.Granted {
			n.Started = a.Sequence
		}
	}
	return n, nil
}

// GrantedFor returns the audit record of the grant that was given for the approval with this digest, zero if none was.
func GrantedFor(s Reader, approval record.Hash) (uint64, error) {
	audits, err := readAudits(s)
	if err != nil {
		return 0, fmt.Errorf("the audit: %w", err)
	}
	for _, a := range audits {
		if a.Event == EventRecoveryLaunch && a.Request == approval {
			return a.Sequence, nil
		}
	}
	return 0, nil
}
