package controlledvalidation

import (
	"errors"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
	bolt "go.etcd.io/bbolt"
)

// Reserve hold evidence (task 225 round 1, zq3-r34 R34-1).
//
// Reserve refuses a new CALL with WouldBlock while another operation of the
// same scope is PENDING with a protected plan (checkPendingStage). The
// bridge answers that REJECTED "WouldBlock", and the guest returns it to
// user space as EAGAIN without a log line. It is one candidate for R34-1
// (unproven). So that a recurrence can be attributed, the provider counts
// every such refusal and keeps the latest one in memory. OBSERVE carries it
// in ClaimEvidence.Holds. It is not durable: a restart starts from nothing,
// which is enough for a run's OBSERVEs. Short keys keep 16 providers'
// worst case inside the OBSERVE reply (MaxClaimEvidenceBytes).
type ReserveHoldEvidence struct {
	Count uint64 // refusals since start (saturates)
	Op    string `json:"Op"`  // the refused CALL's opcode
	No    uint64 `json:"No"`  // the refused claim number
	HNo   uint64 `json:"HNo"` // the holding claim's number
	HOp   string `json:"HOp"` // the holding claim's opcode
	// The holder's status is not carried: checkPendingStage refuses only
	// behind a PENDING entry, so it would always read PENDING (e25).
	// LastMs is the latest refusal (Unix ms); HeldMs how long the same
	// holder has held new CALLs back, from its first refusal to LastMs
	// (saturates at about 49 days).
	LastMs int64
	HeldMs uint32
}

// holdText bounds a hold's strings: the longest opcode,
// DESCRIPTION_RELEASE, has 19 bytes.
const holdText = 20

func holdString(s string) string {
	if len(s) > holdText {
		return s[:holdText]
	}
	return s
}

// reserveHolds is the provider's in-memory hold record.
type reserveHolds struct {
	mu      sync.Mutex
	last    *ReserveHoldEvidence
	firstMs int64 // the first refusal by last's holder
}

// errHolderFound ends pendingHolder's walk at the first holder.
var errHolderFound = errors.New("pending holder found")

// pendingHolder returns the first PENDING planned entry of scope other than
// except, the entry checkPendingStage refuses on. It stops there, as the
// former full scan did, so a later candidate's decode error cannot replace
// the WouldBlock (e25).
func (p *Provider) pendingHolder(tx *bolt.Tx, scope guestbridge.Context, except fsapi.UUID) (entry, bool, error) {
	var holder entry
	err := p.forEachPendingCandidate(tx, func(e entry) error {
		if e.Binding.Context == scope && e.Binding.Operation != except && e.Status == "PENDING" && e.Plan != nil && len(e.BridgeState) > 0 {
			holder = e
			return errHolderFound
		}
		return nil
	})
	if errors.Is(err, errHolderFound) {
		return holder, true, nil
	}
	return entry{}, false, err
}

// checkReserveHold is Reserve's checkPendingStage: WouldBlock while scope has
// a PENDING planned operation, which it stores in *held so that Reserve can
// record the refusal after its transaction.
func (p *Provider) checkReserveHold(tx *bolt.Tx, scope guestbridge.Context, held **entry) error {
	holder, found, err := p.pendingHolder(tx, scope, fsapi.UUID{})
	if err == nil && found {
		*held, err = &holder, fsapi.WouldBlock
	}
	return err
}

// noteReserveHeld records held's refusal of b, if any.
func (p *Provider) noteReserveHeld(b guestbridge.Binding, held *entry) {
	if held != nil {
		p.noteReserveHold(b, *held)
	}
}

// noteReserveHold records one Reserve refused because holder held scope.
func (p *Provider) noteReserveHold(b guestbridge.Binding, holder entry) {
	now := p.clock().UnixMilli()
	p.holds.mu.Lock()
	defer p.holds.mu.Unlock()
	next := ReserveHoldEvidence{Count: 1, Op: holdString(b.Call.Intent.Opcode), No: b.Call.Claim.Number,
		HNo: holder.Claim.Number, HOp: holdString(holder.Binding.Call.Intent.Opcode), LastMs: now}
	first := now
	if last := p.holds.last; last != nil {
		next.Count = max(last.Count, last.Count+1) // saturates
		if last.HNo == next.HNo && last.HOp == next.HOp {
			first = p.holds.firstMs
		}
	}
	p.holds.firstMs = first
	if held := now - first; held > 0 {
		next.HeldMs = uint32(min(held, int64(^uint32(0))))
	}
	p.holds.last = &next
}

// reserveHoldEvidence is a copy of the latest hold, or nil.
func (p *Provider) reserveHoldEvidence() *ReserveHoldEvidence {
	p.holds.mu.Lock()
	defer p.holds.mu.Unlock()
	if p.holds.last == nil {
		return nil
	}
	copied := *p.holds.last
	return &copied
}
