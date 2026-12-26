package fsservice

import (
	"context"
	"fmt"
	"math"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

// BootstrapReplica builds a private view from one installed checkpoint and
// every subsequent ordinary publication. No caller admits clients yet.
// The caller holds the closure and lifetime gates, proves current policy,
// supplies the authenticated publication frontier independently of the
// claims and authenticates sources, retention and private request bindings
// through the view verifier. Exact retained frames additionally prove the
// protocol links and the redo. No durable obligation ends at bootstrap.
func BootstrapReplica(ctx context.Context, r *receiver.Receiver, in receiver.RestoreInput) (*logicalview.Store, error) {
	if r == nil || in.Published == nil {
		return nil, fsapi.Unavailable
	}
	if in.CheckPublished != nil {
		return nil, fsapi.Invalid
	}
	in.CheckPublished = func(m record.ClosureCheckpoint) (logicalview.CheckPublication, error) {
		return checkPublications(m, in.View.Authority, in.Frames)
	}
	view, _, err := r.RestoreInstalled(ctx, in)
	return view, err
}

// No unresolved grant straddles the checkpoint in this path. Each journal
// position used in a later slot must be beyond all earlier phases.
func checkPublications(m record.ClosureCheckpoint, a record.NormalAuthority, frames verify.Frames) (logicalview.CheckPublication, error) {
	if m.IssuedThrough != m.Cut.Slot.Serial || len(m.Unresolved) != 0 {
		return nil, fsapi.Unsupported
	}
	if frames == nil {
		// The empty suffix needs no frames. Any grant lookup will fail.
		frames = verify.FrameMap{}
	}
	v, err := verify.New(verify.Config{Authority: a, Frames: frames, Trusted: &m.Cut})
	if err != nil {
		return nil, err
	}
	ends := make(map[record.OriginStream]uint64)
	for _, sc := range m.Sources {
		ends[sc.Stream] = sc.Through
	}
	return func(ctx context.Context, before storage.Image, claim logicalview.Claim) error {
		if !ordinaryPublication(claim, ends) {
			return fmt.Errorf("%w: inconsistent publication in slot %d", fsapi.Stale, claim.Stage.Slot.Serial)
		}
		if err := v.Check(ctx, logicalview.Check{Authority: a, Phase: logicalview.Publication, Stage: claim.Stage, Evidence: *claim.Evidence}); err != nil {
			return err
		}
		return checkPublishedRedo(ctx, before, claim, frames)
	}, nil
}

// The proof of a publication names a grant, not the storage afterimages
// in the claim. Rebuild them at the actual predecessor's next position,
// including the candidate of a declined write, and check the stage digest.
func checkPublishedRedo(ctx context.Context, before storage.Image, c logicalview.Claim, frames verify.Frames) error {
	r, err := record.DecodeNormal(c.Evidence.Result)
	if err != nil {
		return err
	}
	result, ok := r.Payload.(record.NormalResult)
	if !ok || before.Position.Sequence == math.MaxUint64 {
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
	at := before.Position
	at.Sequence++
	catalog := newClosureCatalog([]storage.Image{before})
	op, err := apply.MutationOperation(ctx, catalog, g.Operation, at, g.Mutation)
	if err != nil {
		return err
	}
	restorePublishedText(catalog, op.Objects)
	c.Stage.Operations = []storage.Operation{op}
	return c.CheckResolved()
}

// Require the sequencer's actual certificate and the origin's result.
// A matching slot number alone lets a different selection enter the view.
func ordinaryPublication(c logicalview.Claim, ends map[record.OriginStream]uint64) bool {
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
	if !ok || p.Slot != g.Slot || p.Predecessor == nil || g.Previous == nil || *p.Predecessor != *g.Previous || len(p.Volumes) != 1 || p.Volumes[0] != g.Origin.Volume {
		return false
	}
	if (p.Outcome == 2) != e.NoEffect || p.Acceptance != e.Acceptances[0] || p.Choice.Creator != g.OriginLaunch || p.Choice.Stream != g.Origin {
		return false
	}
	if p.Grant.Kind != record.NormalGrantKind || p.Grant.Creator != ref.Creator || p.Grant.Stream != ref.Stream || p.Grant.Sequence >= ref.Sequence {
		return false
	}
	last := e.Acceptances[1]
	result, err := record.NormalReference(e.Result)
	if err != nil || e.Sources[0].Last != result || len(e.Sources[0].Dependencies) != 0 || !publicationRefs(g, ref, p, result, last, ends) {
		return false
	}
	res, err := record.DecodeNormal(e.Result)
	if err != nil || res.Operation != g.Claim || res.Creator != g.OriginLaunch || res.Stream != g.Origin || res.Sequence <= p.Choice.Sequence {
		return false
	}
	value, ok := res.Payload.(record.NormalResult)
	return ok && value.Grant == p.Grant && value.Selected == e.Selected
}

func publicationRefs(g logicalview.Stage, cert record.NormalRef, p record.SlotSelection, result, last record.NormalRef, ends map[record.OriginStream]uint64) bool {
	if p.Acceptance.Creator != g.Recipient || last.Creator != g.Recipient || last.Kind != record.NormalAcceptanceKind || last.Stream != p.Acceptance.Stream || last.Sequence <= p.Acceptance.Sequence {
		return false
	}
	for _, ref := range []record.NormalRef{p.Grant, p.Choice, p.Acceptance, cert, result, last} {
		want := g.Origin
		want.Origin, want.Journal = ref.Creator.Node, ref.Stream.Journal
		if ref.Stream != want || ref.SHA256 == (record.Hash{}) || !want.Journal.Valid() || ref.Sequence <= ends[ref.Stream] {
			return false
		}
		ends[ref.Stream] = ref.Sequence
	}
	return true
}
