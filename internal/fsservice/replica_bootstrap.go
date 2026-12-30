package fsservice

import (
	"context"
	"fmt"
	"math"
	"slices"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

// CheckReplicaPublications validates the ordering of ordinary writes.
// No unresolved grant straddles the checkpoint in this path. Each journal
// position used in a later slot must be beyond all earlier phases, and
// each daemon lifetime writes all its phases to one journal (lifetimes).
// A node may have restarted before the cut or in the suffix.
//
// A write that a successor finished, with its DECLINE or with the result of
// its predecessor's choice, needs A's LifetimeSeal as proof, which verify
// looks for in A's journal (verify.Config.Journals). So does each slot in a journal
// that another launch wrote last, after one return or several. So frames
// must be a ReplicaHistory for both; with any other source they are refused.
//
// retired hands over every claim up to the cut in the order of the slots
// (baseline.EachClaim). It is asked only if the journals of the cut need it
// (cutLifetimes). nil: they are not known, and such a cut is refused.
//
// One exception: B's receipts in a stream of their own exist in RAM only
// (KeptPartners.For), so no cut has that stream. Their positions are
// checked within the suffix, not against receipts before the cut.
//
// The check serves one restore. It advances its positions before the last
// checks, so after an error it refuses even the genuine publication.
func CheckReplicaPublications(m record.ClosureCheckpoint, retired logicalview.RetiredClaims, a record.NormalAuthority, frames verify.Frames) (logicalview.CheckPublication, error) {
	if m.IssuedThrough != m.Cut.Slot.Serial || len(m.Unresolved) != 0 {
		return nil, fsapi.Unsupported
	}
	if frames == nil {
		// The empty suffix needs no frames. Any grant lookup will fail.
		frames = verify.FrameMap{}
	}
	pos, err := cutPositions(m, retired)
	if err != nil {
		return nil, err
	}
	return checkPublications(a, &m.Cut, frames, pos)
}

// checkPublications checks what follows trusted, or with nil all from slot 1 on.
func checkPublications(a record.NormalAuthority, trusted *record.SelectedRef, frames verify.Frames, pos positions) (logicalview.CheckPublication, error) {
	journals, _ := frames.(ReplicaHistory)
	v, err := verify.New(verify.Config{Authority: a, Frames: frames, Trusted: trusted, Journals: journals})
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, before storage.Image, claim logicalview.Claim) error {
		held := &heldFrames{Frames: frames}
		if !ordinaryPublication(claim, held, pos) {
			if ref := held.missing; ref != nil {
				return fmt.Errorf("%w: slot %d: this node does not hold frame %d of origin %s", fsapi.Unavailable, claim.Stage.Slot.Serial, ref.Sequence, ref.Stream.Origin)
			}
			return fmt.Errorf("%w: inconsistent publication in slot %d", fsapi.Stale, claim.Stage.Slot.Serial)
		}
		_, moved := pos.moved[claim.Stage.Origin]
		if err := checkHandover(v, claim, frames, pos); err != nil {
			return err
		}
		if err := v.Check(ctx, logicalview.Check{Authority: a, Phase: logicalview.Publication, Stage: claim.Stage, Evidence: *claim.Evidence}); err != nil {
			return err
		}
		if err := checkReturned(v, claim, frames, pos, moved); err != nil {
			return err
		}
		return checkPublishedRedo(ctx, before, claim, frames)
	}, nil
}

// checkHandover has v prove that A could give the slot of c in a journal which
// another launch wrote last (grant). It notes the slot for the next.
func checkHandover(v *verify.Verifier, c logicalview.Claim, frames verify.Frames, pos positions) error {
	_, p, err := heldPayload[record.SlotSelection](frames, c.Evidence.Selected.Certificate)
	if err != nil {
		return err
	}
	origin := c.Stage.Origin
	if h, ok := pos.moved[origin]; ok {
		_, choice, err := heldPayload[record.OriginChoice](frames, p.Choice)
		if err != nil {
			return err
		}
		if err := v.CheckHandover(h, c.Stage.Slot.Serial, p.Grant, choice.Fragment[0]); err != nil {
			return err
		}
		delete(pos.moved, origin)
	}
	pos.since[origin] = c.Evidence.Selected.Certificate
	return nil
}

// checkReturned compares the reports behind the slot of c with the journal that this
// node holds, if a launch of the origin ended since the slot before: the journal
// has the frames of c there and those of no other write.
func checkReturned(v *verify.Verifier, c logicalview.Claim, frames verify.Frames, pos positions, moved bool) error {
	result, err := record.NormalReference(c.Evidence.Result)
	if err != nil || !moved && result.Creator == c.Stage.OriginLaunch {
		return err
	}
	_, p, err := heldPayload[record.SlotSelection](frames, c.Evidence.Selected.Certificate)
	if err != nil {
		return err
	}
	_, choice, err := heldPayload[record.OriginChoice](frames, p.Choice)
	if err != nil {
		return err
	}
	return v.CheckJournal(pos.prior[c.Stage.Origin], append(slices.Clone(choice.Fragment), p.Choice, result))
}

// heldFrames remembers the first frame that was asked for and is not held: that
// is no contradiction, for this node may just not have it. It is one if the node
// holds another frame in that place, which only a source with holdsOther tells.
type heldFrames struct {
	verify.Frames
	missing *record.NormalRef
}

type holdsOther interface {
	// HoldsOther reports whether another frame than ref is held in its place.
	HoldsOther(ref record.NormalRef) bool
}

func (h *heldFrames) Frame(ref record.NormalRef) ([]byte, bool) {
	raw, ok := h.Frames.Frame(ref)
	if ok || h.missing != nil {
		return raw, ok
	}
	if o, tells := h.Frames.(holdsOther); !tells || !o.HoldsOther(ref) {
		h.missing = &ref
	}
	return nil, false
}

// The proof of a publication names a grant, not the storage afterimages
// in the claim. Rebuild them at the actual predecessor's next position,
// including the candidate of a declined write, and check the stage digest.
// This protects a claim that comes from elsewhere. One that ReplicaSuffix
// derived here has its operation from this same grant and this same code; there
// the exact grant and the revisions in its redo bind the content.
func checkPublishedRedo(ctx context.Context, before storage.Image, c logicalview.Claim, frames verify.Frames) error {
	r, err := record.DecodeNormal(c.Evidence.Result)
	if err != nil {
		return err
	}
	result, ok := r.Payload.(record.NormalResult)
	if !ok {
		return fsapi.Stale
	}
	raw, ok := frames.Frame(result.Grant)
	if !ok {
		return fsapi.Unavailable
	}
	ref, err := record.NormalReference(raw)
	if err != nil || ref != result.Grant {
		return fsapi.Stale
	}
	gr, err := record.DecodeNormal(raw)
	if err != nil {
		return err
	}
	g, ok := gr.Payload.(record.NormalGrant)
	if !ok {
		return fsapi.Stale
	}
	hash, err := record.NormalAuthorityHash(g.Authority)
	if err != nil || hash != c.Stage.Slot.Authority {
		return fsapi.Stale
	}
	op, err := publishedOperation(ctx, before, g)
	if err != nil {
		return err
	}
	c.Stage.Operations = []storage.Operation{op}
	return c.CheckResolved()
}

// publishedOperation is what the view of A staged for g over before.
func publishedOperation(ctx context.Context, before storage.Image, g record.NormalGrant) (storage.Operation, error) {
	if before.Position.Sequence == math.MaxUint64 {
		return storage.Operation{}, fsapi.Stale
	}
	at := before.Position
	at.Sequence++
	catalog := newClosureCatalog([]storage.Image{before})
	op, err := apply.MutationOperation(ctx, catalog, g.Operation, at, g.Mutation)
	if err != nil {
		return storage.Operation{}, err
	}
	restorePublishedText(catalog, op.Objects)
	return op, nil
}

// Require the sequencer's actual certificate and the origin's result.
// A matching slot number alone lets a different selection enter the view.
// The result, or a DECLINE and its result, may be of another launch of the
// origin. Whether that is its proven successor, the caller asks verify.
func ordinaryPublication(c logicalview.Claim, frames verify.Frames, pos positions) bool {
	e, g := c.Evidence, c.Stage
	if e == nil || len(e.Acceptances) != 2 || len(g.Operations) != 1 || len(g.Dependencies) != 0 || len(e.Sources) != 1 {
		return false
	}
	ref, err := record.NormalReference(e.Proof)
	if err != nil || ref != e.Selected.Certificate || ref.Creator != g.Slot.Sequencer {
		return false
	}
	cert, err := record.DecodeNormal(e.Proof)
	if err != nil || cert.Operation != g.Claim {
		return false
	}
	p, ok := cert.Payload.(record.SlotSelection)
	if !ok || p.Slot != g.Slot || !pos.follows(g, p) || len(p.Volumes) != 1 || p.Volumes[0] != g.Origin.Volume {
		return false
	}
	if (p.Outcome == 2) != e.NoEffect || p.Acceptance != e.Acceptances[0] || p.Choice.Creator != g.OriginLaunch && p.Outcome != 2 || p.Choice.Stream != g.Origin {
		return false
	}
	if p.Grant.Kind != record.NormalGrantKind || p.Grant.Creator != ref.Creator || p.Grant.Stream != ref.Stream || p.Grant.Sequence >= ref.Sequence {
		return false
	}
	last := e.Acceptances[1]
	result, err := record.NormalReference(e.Result)
	if err != nil || !publicationRefs(g, ref, p, result, last, frames, pos) || e.Sources[0].Last != result || len(e.Sources[0].Dependencies) != 0 {
		return false
	}
	res, err := record.DecodeNormal(e.Result)
	if err != nil || res.Operation != g.Claim || res.Creator != p.Choice.Creator && p.Choice.Creator != g.OriginLaunch || res.Stream != g.Origin || res.Sequence <= p.Choice.Sequence {
		return false
	}
	value, ok := res.Payload.(record.NormalResult)
	return ok && value.Grant == p.Grant && value.Selected == e.Selected
}

func publicationRefs(g logicalview.Stage, cert record.NormalRef, p record.SlotSelection, result, last record.NormalRef, frames verify.Frames, pos positions) bool {
	if p.Acceptance.Creator != g.Recipient || last.Creator != g.Recipient || last.Kind != record.NormalAcceptanceKind || last.Stream != p.Acceptance.Stream || last.Sequence <= p.Acceptance.Sequence {
		return false
	}
	refs := earlyPositions(frames, p, g)
	if refs == nil || !pos.grant(g.OriginLaunch, g.Origin) {
		return false
	}
	for _, ref := range append(refs, p.Choice, p.Acceptance, cert, result, last) {
		want := g.Origin
		want.Origin, want.Journal = ref.Creator.Node, ref.Stream.Journal
		if ref.Stream != want || ref.SHA256 == (record.Hash{}) || !want.Journal.Valid() {
			return false
		}
		use := pos.take
		if ref.Stream == g.Origin && ref.Creator != g.OriginLaunch {
			use = pos.finish
		}
		if !use(ref) {
			return false
		}
	}
	return true
}

// The choice names two earlier phases that a selection does not name
// directly. A valid single-slot graph cannot establish that their positions are
// still free after the preceding publication. A prepared receipt must also be
// the recipient's own receipt for this grant.
// An ordinary DECLINE has none, so nothing more is required then.
func earlyPositions(frames verify.Frames, p record.SlotSelection, g logicalview.Stage) []record.NormalRef {
	f, ok := exactFrame(frames, p.Choice)
	if !ok {
		return nil
	}
	c, ok := f.Payload.(record.OriginChoice)
	if !ok || len(c.Fragment) != 1 || c.Fragment[0].Stream != g.Origin || c.Fragment[0].Creator != g.OriginLaunch && c.Fragment[0].Creator != p.Choice.Creator {
		return nil
	}
	refs := []record.NormalRef{p.Grant, c.Fragment[0]}
	if c.Prepared != nil {
		if c.Prepared.Stream != p.Acceptance.Stream || !preparedReceipt(frames, *c.Prepared, p, g) {
			return nil
		}
		refs = append(refs, *c.Prepared)
	}
	return refs
}

// The ordinary recipient writes PREPARED_ACCEPT with exactly the grant as
// target and sole dependency (replication/memory, Recipient.encode).
// Another slot or origin would let the receipt stand for a different
// write; another dependency could name a second frame at its own position.
func preparedReceipt(frames verify.Frames, ref record.NormalRef, p record.SlotSelection, g logicalview.Stage) bool {
	f, ok := exactFrame(frames, ref)
	if !ok || ref.Creator != g.Recipient || ref.Kind != record.NormalAcceptanceKind || f.Operation != g.Claim {
		return false
	}
	a, ok := f.Payload.(record.MemoryAcceptance)
	return ok && a.Grant == p.Grant && a.Slot == g.Slot && a.Origin == g.Origin && a.Recipient == g.Recipient &&
		a.Phase == 1 && a.Target == p.Grant && len(a.Dependencies) == 1 && a.Dependencies[0] == p.Grant
}

// exactFrame decodes only a frame whose bytes hash to ref.
func exactFrame(frames verify.Frames, ref record.NormalRef) (record.NormalRecord, bool) {
	raw, ok := frames.Frame(ref)
	if !ok {
		return record.NormalRecord{}, false
	}
	if got, err := record.NormalReference(raw); err != nil || got != ref {
		return record.NormalRecord{}, false
	}
	f, err := record.DecodeNormal(raw)
	return f, err == nil
}
