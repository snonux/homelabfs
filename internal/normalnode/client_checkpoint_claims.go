package normalnode

// Claims written once (task 9d5, slice 6c4; docs/design/Core-client-retirement.md,
// "Checkpoint and Restore"). With A's permanent ledger, the key all_origin_retirement, the
// producer beside the clients writes baselines of version 2, or 3 once
// receipts are gone: a checkpoint writes only the
// claims after the newest one that is whole (base) and names the artifacts of the earlier
// ones.
//
// The view gives up what a proven checkpoint holds (client_retire.go), so every claim comes
// from one of two places only: A's view, or an
// artifact that was read back whole in this very pass. Slots that neither has refuse the
// checkpoint.

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// errRetirementKey is the end of every pass over a store of version 2 or 3 without the key.
// Version 1 could not name the claims that only artifacts have.
var errRetirementKey = errors.New("normalnode: the published checkpoint keeps its claims in artifacts of their own, and the key all_origin_retirement is missing: nothing is published")

// errNamelessKey is the end of every pass over a store that was made with the other setting
// of all_origin_nameless_end. A checkpoint over it would mix the two histories.
var errNamelessKey = errors.New("normalnode: the published checkpoint was made with the other setting of the key all_origin_nameless_end: nothing is published")

// keyRefusal is a key of this node that does not fit a checkpoint: the error that names it,
// and the State of admin.Ledger that does.
type keyRefusal struct {
	err   error
	state string
}

// refusedKey holds the keys of A's roles, of which ranged says whether the retirement works,
// to the checkpoint b, and returns the first one that does not fit, or nil. The
// other key needs the retirement, so if both are missing the retirement is named first.
func refusedKey(b baseline.Baseline, ranged, namelessEnd bool) *keyRefusal {
	switch {
	case b.Ranged() && !ranged:
		return &keyRefusal{errRetirementKey, "MISSING(all_origin_retirement)"}
	case b.NamelessEnd() && !namelessEnd:
		return &keyRefusal{fmt.Errorf("%w: it needs the key, which is not set", errNamelessKey), "MISSING(all_origin_nameless_end)"}
	case !b.NamelessEnd() && namelessEnd:
		return &keyRefusal{fmt.Errorf("%w: it was made without the key, which is set", errNamelessKey), "REFUSED(all_origin_nameless_end)"}
	}
	return nil
}

// ranged reports whether the producer writes version 2, 3 or 4.
func (p *checkpointer) ranged() bool { return p.slots > 0 && p.r.roles.cfg.Limits.Ledger > 0 }

// understands refuses a current checkpoint of version 2 to 4 without the key, and lets the
// status say so. It also refuses one with the other setting of all_origin_nameless_end.
func (p *checkpointer) understands(b baseline.Baseline) error {
	wrong := refusedKey(b, p.ranged(), p.r.roles.cfg.NamelessEnd)
	p.r.wrongKey.Store(wrong)
	if wrong != nil {
		return wrong.err
	}
	return nil
}

// dueAfter is how many slots after the current checkpoint make the next one due. With a
// full ledger no slot opens any more, so the last few would never add up to p.slots: then
// each one that is published counts (finding V3).
func (p *checkpointer) dueAfter(cl *closure) uint64 {
	if p.ranged() && cl.view.Ledger().Percent() >= 100 {
		return 1
	}
	return p.slots
}

// base is the checkpoint that the next one takes earlier claims from: the newest whose
// baseline and claim artifacts were all read back just now. Without one the new claims
// start at slot 1.
//
// It need not be proven itself. One that follows a damaged manifest cannot be, but its
// claims are held to their hashes, to their chain and to its cut all the same, and the new
// checkpoint is proven with all of them before anybody may rest on it. If a base had to be
// proven, one damaged manifest after a retirement would end the store for good.
type base struct {
	baseline.Baseline
	found bool
	// damage says why newer ones were passed over.
	damage error
}

// last is the last slot whose claim the base has in an artifact. A base of version 1 has
// none: its claims go into the first artifact.
func (b base) last() uint64 {
	if b.Ranged() {
		return b.Cut.Slot.Serial
	}
	return 0
}

// lastWhole looks for the base, from the current checkpoint back along its predecessors. A
// checkpoint that ends before lowest-1 is of no use, where lowest is the first slot of
// which the view still has the claim: nobody would have the claims in between. So the look
// goes back no further than the view reaches, and stops at once if the view gave claims up.
//
// If only the baseline of the current one is damaged, its list of claim artifacts comes from
// memory: after a full retirement nobody else has it. Each artifact is read all the same.
func (e *checkpointEvidence) lastWhole(ctx context.Context, lowest uint64, ids []logicalview.RecoveryIdentity) (b base, err error) {
	if e.current == nil {
		return b, nil
	}
	for at := *e.current; at.Manifest.Cut.Slot.Serial+1 >= lowest; {
		b.Baseline, err = readContent(ctx, e.store, at.Manifest, &e.p.decoded)
		whole := err == nil
		if !whole {
			whole = e.p.remembered(ctx, e, at.Digest, ids, &b.Baseline)
		}
		if ctx.Err() != nil {
			return b, ctx.Err()
		}
		if whole {
			b.found = true
			return b, nil
		}
		e.p.disprove(at.Digest, at.Manifest.Cut.Slot.Serial, err)
		b.damage = errors.Join(b.damage, fmt.Errorf("the checkpoint at slot %d: %w", at.Manifest.Cut.Slot.Serial, err))
		if at.Manifest.Predecessor == nil {
			break
		}
		if at, err = e.store.Checkpoint(ctx, *at.Manifest.Predecessor); err != nil {
			b.damage = errors.Join(b.damage, fmt.Errorf("the one before it: %w", err))
			break
		}
		if at.Manifest.Authority != e.current.Manifest.Authority {
			break // its slots are others with the same numbers
		}
	}
	return base{damage: b.damage}, ctx.Err()
}

// newClaims sets e.fresh, the claims after the base in the order of their slots, and
// e.ranges, those of the base. Each slot from 1 to k is then in exactly one of the two.
func (e *checkpointEvidence) newClaims(ctx context.Context, state logicalview.RecoveryState, k record.SelectedRef) error {
	claims, err := claimsUpTo(state.Claims, k)
	if err != nil {
		return err
	}
	lowest := k.Slot.Serial + 1
	for claims[lowest-1].Evidence != nil {
		lowest--
	}
	b, err := e.lastWhole(ctx, lowest, state.Identities)
	if err != nil {
		return err
	}
	if b.found && !b.Ranged() {
		if err := carry(claims, b.State.Claims, state.Identities, k.Slot); err != nil {
			return err
		}
	}
	if b.last() >= k.Slot.Serial {
		return fmt.Errorf("%w: the checkpoint before is at slot %d and the cut at %d", errLedger, b.last(), k.Slot.Serial)
	}
	if err := everySlot(claims, b.last()+1, k); err != nil {
		if b.damage != nil {
			err = fmt.Errorf("%w, and the view gave it up: %w", err, b.damage)
		}
		return err
	}
	e.state, e.ranges, e.fresh = state, b.Ranges, nil
	for serial := b.last() + 1; serial <= k.Slot.Serial; serial++ {
		e.fresh = append(e.fresh, claims[serial])
	}
	if first := e.fresh[0].Stage; b.Ranged() && (first.Previous == nil || *first.Previous != b.Cut) {
		return fmt.Errorf("%w: slot %d does not follow the checkpoint before it", errLedger, first.Slot.Serial)
	}
	return nil
}

// putClaims writes the new claims and returns b with them and the earlier ones named.
func (e *checkpointEvidence) putClaims(ctx context.Context, b baseline.Baseline) (baseline.Baseline, error) {
	raw, r, err := baseline.EncodeClaims(e.a.Cluster, e.a.Closure, e.fresh)
	if err != nil {
		return b, err
	}
	if r.Artifact, err = e.store.Put(ctx, raw); err != nil {
		return b, err
	}
	e.p.decoded.Written(r.Artifact) // so the proof reads it, whatever was read before
	e.ranges = append(slices.Clone(e.ranges), r)
	return b.WithRanges(e.ranges)
}

// claimArtifacts are what the store must know as durable beside the manifest's own.
func (e *checkpointEvidence) claimArtifacts() (out []record.ArtifactRef) {
	for _, r := range e.ranges {
		out = append(out, r.Artifact)
	}
	return out
}

// passBytes is what a pass with version 2 needs at most beside the arena of the view,
// which has the copy of the cut (measured; TestPassMemory, TestCheckpointMemory: 19.6 MB of 25.4
// with the daemon's limits). At any time it holds the files twice, as sections and as the artifact or as bytes
// and decoded; the ledger in binary form, decoded, as a set of IDs, and encoded again; the
// claims of one range as bytes, 75 KB for a write of 16 KiB, and one of them decoded; and
// the frames of the new slots. None of it grows with the history. What the producer keeps
// between two passes is counted in answerBytes. For each claim that may leave the view it
// has the names of eight frames and two hashes (leavingBytes).
func passBytes(l logicalview.Limits) uint64 {
	return 4*uint64(l.MaxSnapshotBytes) + passLedgerBytes*uint64(l.Ledger) + (2*uint64(l.MaxClaimBytes)+leavingBytes)*uint64(l.Claims)
}

// RetirementRoom is what A reserves of the class Memory beside the view when it retires: the
// answers table (reserveAnswers) and one pass (reservePass). Without it no pass starts.
func RetirementRoom(l logicalview.Limits) uint64 {
	return passBytes(l) + uint64(l.Ledger)*answerBytes
}

// leavingBytes is for one claim of a retirement (TestLeavingBytes).
const leavingBytes = 8 << 10

// passLedgerBytes is for one ID and one object, in all the forms of a pass together.
const passLedgerBytes = 512

// reservePass counts a pass against the budget of A's view. Without room the pass fails
// before it reads or writes anything, and no client is refused for it.
func (p *checkpointer) reservePass(a record.NormalAuthority, cl *closure) (release func(), err error) {
	if !p.ranged() {
		return func() {}, nil
	}
	cost := passBytes(p.r.roles.cfg.Limits)
	lease, err := cl.budget.Reserve(admission.Request{Peer: a.Sequencer.Node.String(), Volume: a.Volumes[0].Volume.String(), Closure: a.Closure.String(),
		Class: admission.Memory, Cost: admission.Resources{Bytes: cost, OwnerRAM: cost, Operations: 1}})
	if err != nil {
		return nil, fmt.Errorf("normalnode: the memory of a checkpoint pass: %w: %w", fsapi.NoSpace, err)
	}
	return func() { _ = lease.Release() }, nil
}
