package fsservice

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

// ReplicaHistory is what a node holds of the journals of one closure.
type ReplicaHistory interface{ verify.Journals }

// ReplicaSuffix rebuilds the publications after cut through the cut through
// from what a node holds. through must come from A, for a chain of
// certificates that A wrote does not show where A had published to.
//
// It starts at the certificate of through and follows the predecessors to
// cut, so no other certificate of a slot can enter. Each claim is that of A
// except for its private intent, which A never sends: it names the exact
// grant, whose bytes have the request, its credentials and the mutation.
// The digest of the claim follows from it and differs from A's.
//
// It decides nothing. CheckReplicaPublications checks each claim. limit is
// the number of publications that the view takes.
func ReplicaSuffix(cut, through record.SelectedRef, limit int, h ReplicaHistory) (logicalview.PublishedSuffix, error) {
	var none logicalview.PublishedSuffix
	if h == nil || limit < 0 {
		return none, fsapi.Invalid
	}
	if through.Slot.Serial < cut.Slot.Serial || through.Slot.Authority != cut.Slot.Authority || through.Slot.Sequencer != cut.Slot.Sequencer {
		return none, fmt.Errorf("%w: A's published cut is not behind the checkpoint", fsapi.Stale)
	}
	if through.Slot.Serial-cut.Slot.Serial > uint64(limit) {
		return none, logicalview.ErrFull
	}
	var chain []publishedSlot // newest first
	at := through
	for at.Slot.Serial > cut.Slot.Serial {
		s, err := slotAt(at, h)
		if err != nil {
			return none, err
		}
		chain = append(chain, s)
		at = *s.selection.Predecessor
	}
	if at != cut {
		return none, fmt.Errorf("%w: the certificates do not lead to the checkpoint", fsapi.Stale)
	}
	return suffixOf(chain, through, h), nil
}

// suffixOf takes the slots newest first.
func suffixOf(chain []publishedSlot, through record.SelectedRef, h ReplicaHistory) logicalview.PublishedSuffix {
	slices.Reverse(chain)
	next := func(ctx context.Context, i int, before storage.Image) (logicalview.Claim, error) {
		if i < 0 || i >= len(chain) {
			return logicalview.Claim{}, fsapi.Stale
		}
		return chain[i].claim(ctx, before, h)
	}
	return logicalview.PublishedSuffix{Through: through, Next: next}
}

// publishedSlot is one slot of the suffix by its certificate.
type publishedSlot struct {
	cut       record.SelectedRef
	proof     []byte
	selection record.SlotSelection
}

// slotAt reads a slot that has one before it.
func slotAt(cut record.SelectedRef, h ReplicaHistory) (publishedSlot, error) {
	s, err := certificateAt(cut, h)
	if err != nil {
		return publishedSlot{}, err
	}
	if p := s.selection.Predecessor; p == nil || p.Slot.Serial != cut.Slot.Serial-1 {
		return publishedSlot{}, fmt.Errorf("%w: certificate of slot %d names another predecessor", fsapi.Stale, cut.Slot.Serial)
	}
	return s, nil
}

func certificateAt(cut record.SelectedRef, h ReplicaHistory) (publishedSlot, error) {
	raw, p, err := heldPayload[record.SlotSelection](h, cut.Certificate)
	if err != nil {
		return publishedSlot{}, fmt.Errorf("certificate of slot %d: %w", cut.Slot.Serial, err)
	}
	if p.Slot != cut.Slot {
		return publishedSlot{}, fmt.Errorf("%w: certificate of slot %d names another slot", fsapi.Stale, cut.Slot.Serial)
	}
	return publishedSlot{cut: cut, proof: raw, selection: p}, nil
}

// heldPayload reads the exact frame ref, which must have a payload of type P.
func heldPayload[P any](h verify.Frames, ref record.NormalRef) ([]byte, P, error) {
	var none P
	raw, ok := h.Frame(ref)
	if !ok {
		return nil, none, fmt.Errorf("%w: this node does not hold frame %d of origin %s", fsapi.Unavailable, ref.Sequence, ref.Stream.Origin)
	}
	f, ok := exactFrame(h, ref)
	if !ok {
		return nil, none, fsapi.Stale
	}
	p, ok := f.Payload.(P)
	if !ok {
		return nil, none, fsapi.Stale
	}
	return raw, p, nil
}

func (s publishedSlot) claim(ctx context.Context, before storage.Image, h ReplicaHistory) (logicalview.Claim, error) {
	_, g, err := heldPayload[record.NormalGrant](h, s.selection.Grant)
	if err != nil {
		return logicalview.Claim{}, fmt.Errorf("grant of slot %d: %w", s.cut.Slot.Serial, err)
	}
	e, err := s.evidence(h, g.OriginLaunch)
	if err != nil {
		return logicalview.Claim{}, fmt.Errorf("slot %d: %w", s.cut.Slot.Serial, err)
	}
	op, err := publishedOperation(ctx, before, g)
	if err != nil {
		return logicalview.Claim{}, err
	}
	intent, err := json.Marshal(struct {
		Version uint16
		Grant   string
	}{2, hex.EncodeToString(s.selection.Grant.SHA256[:])})
	if err != nil {
		return logicalview.Claim{}, err
	}
	stage := logicalview.Stage{Slot: s.cut.Slot, Previous: s.selection.Predecessor, Origin: g.Origin, OriginLaunch: g.OriginLaunch, Recipient: g.Recipient,
		Claim: g.Operation, Intent: intent, Operations: []storage.Operation{op}}
	return logicalview.ResolvedClaim(stage, e)
}

// evidence finds the two frames that nothing before them names: the result,
// behind the choice in the origin's journal, and its receipt, behind that of
// the choice. A copy is fed from the verified prefix of the origin's journal,
// which the origin synced, so a result held here says as much about the
// origin's disk as the DURABLE that A saw.
func (s publishedSlot) evidence(h ReplicaHistory, origin record.Launch) (logicalview.Evidence, error) {
	p := s.selection
	raw, ok := h.After(p.Choice, func(f record.NormalRecord) bool {
		r, ok := f.Payload.(record.NormalResult)
		return ok && r.Grant == p.Grant && r.Selected == s.cut
	})
	if !ok {
		return logicalview.Evidence{}, fmt.Errorf("%w: this node does not hold the result", fsapi.Unavailable)
	}
	result, err := record.NormalReference(raw)
	if err != nil {
		return logicalview.Evidence{}, err
	}
	accepted, ok := h.After(p.Acceptance, func(f record.NormalRecord) bool {
		a, ok := f.Payload.(record.MemoryAcceptance)
		return ok && a.Grant == p.Grant && a.Phase == 3 && a.Target == result
	})
	if !ok {
		return logicalview.Evidence{}, fmt.Errorf("%w: this node does not hold the receipt of the result", fsapi.Unavailable)
	}
	receipt, err := record.NormalReference(accepted)
	if err != nil {
		return logicalview.Evidence{}, err
	}
	sources := []record.SourceCoverage{sourceThrough(result)}
	if result.Creator != origin {
		last, err := lastOfOrigin(h, p, origin)
		if err != nil {
			return logicalview.Evidence{}, err
		}
		sources = append(sources, sourceThrough(last))
	}
	return logicalview.Evidence{NoEffect: p.Outcome == 2, Selected: s.cut, Proof: s.proof, Result: raw,
		Sources: sources, Acceptances: []record.NormalRef{p.Acceptance, receipt}}, nil
}

func sourceThrough(last record.NormalRef) record.SourceCoverage {
	return record.SourceCoverage{Stream: last.Stream, Holder: last.Creator, Through: last.Sequence, Last: last}
}

// lastOfOrigin is the last frame of a slot that the launch which the grant
// names wrote itself, in a slot that its successor finished: its choice, or
// the fragment if it had not chosen. The successor held the journal through
// the result, the origin through this frame, and a view asks for both.
func lastOfOrigin(h verify.Frames, p record.SlotSelection, origin record.Launch) (record.NormalRef, error) {
	if p.Choice.Creator == origin {
		return p.Choice, nil
	}
	_, c, err := heldPayload[record.OriginChoice](h, p.Choice)
	if err != nil {
		return record.NormalRef{}, err
	}
	if len(c.Fragment) != 1 {
		return record.NormalRef{}, fsapi.Stale
	}
	return c.Fragment[0], nil
}
